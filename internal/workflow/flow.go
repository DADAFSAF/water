package workflow

import (
	"math/big"
	"slices"
	"strings"

	"github.com/DADAFSAF/water/internal/core/analysis"
)

// Condition branches on an earlier outcome or the sign of its numeric output.
type Condition struct {
	Ref  string `json:"ref"`
	Test string `json:"test"`
}

func (s Step) validFlow(seen map[string]Step) bool {
	refs := append(slices.Clone(s.Required), s.Optional...)
	for _, id := range s.Optional {
		if s.Requires == id || slices.Contains(s.Inputs, id) {
			return false
		}
	}
	if len(refs) > 0 && !validNames(refs) {
		return false
	}
	for _, id := range refs {
		if seen[id].ID == "" {
			return false
		}
	}
	if s.When != nil && !s.When.valid(seen[s.When.Ref]) {
		return false
	}
	return s.validOperator(seen)
}

func (s Step) validOperator(seen map[string]Step) bool {
	if s.Period != "" && (s.Op != "sum" || s.Period != "previous" && s.Period != "current") {
		return false
	}
	if s.Rule != nil && s.Op != "compare" {
		return false
	}
	switch s.Op {
	case "compare":
		return s.validPair(seen)
	case "decompose":
		return len(s.Inputs) == 1 && seen[s.Inputs[0]].Op == "compare"
	default:
		return len(s.Inputs) == 0 || s.Op == "ratio"
	}
}

func (s Step) validPair(seen map[string]Step) bool {
	if len(s.Inputs) != 2 {
		return false
	}
	a, b := seen[s.Inputs[0]], seen[s.Inputs[1]]
	if a.Period != "previous" || b.Period != "current" || a.Property != b.Property || a.Kind != b.Kind || a.Type != b.Type {
		return false
	}
	v := s.Rule
	return v == nil || name.MatchString(v.Version) && v.Metric == a.Property && name.MatchString(v.Grain) && name.MatchString(v.From) && name.MatchString(v.To) && v.Numerator > 0 && v.Denominator > 0
}

func (c Condition) valid(s Step) bool {
	if s.ID == "" {
		return false
	}
	if c.Test == "available" || c.Test == "missing" {
		return true
	}
	return slices.Contains([]string{"positive", "negative", "zero"}, c.Test) && slices.Contains([]string{"sum", "average", "ratio", "scope_total", "distinct", "compare"}, s.Op)
}

func (c Condition) matches(v Result) bool {
	if c.Test == "missing" {
		return !v.Semantics.Available
	}
	if !v.Semantics.Available {
		return false
	}
	if c.Test == "available" {
		return true
	}
	return v.Semantics.CanDerive && v.Value.Sign() == map[string]int{"positive": 1, "negative": -1, "zero": 0}[c.Test]
}

func (r *Result) ready(done map[string]Result) bool {
	s := r.Step
	if s.When != nil {
		r.Used = append(r.Used, s.When.Ref)
		if !s.When.matches(done[s.When.Ref]) {
			r.Reason = "condition_false"
			return false
		}
	}
	for _, id := range append([]string{s.Requires}, s.Required...) {
		if id == "" {
			continue
		}
		r.Used = append(r.Used, id)
		if !done[id].Semantics.Available {
			r.Reason = "prerequisite_unavailable"
			return false
		}
	}
	for _, id := range s.Optional {
		if !done[id].Semantics.Available {
			r.Missing = append(r.Missing, id)
		} else {
			r.Used = append(r.Used, id)
		}
	}
	r.Used = append(r.Used, s.Inputs...)
	return true
}

func (e *execution) periodBounds(s Step) (*int64, *int64) {
	start, end := *e.req.Start, *e.req.End
	mid := start + (end-start)/2
	if s.Period == "previous" {
		end = mid
	} else {
		start = mid
	}
	if e.alignedInput(s.ID) {
		end = start + e.aligned
	}
	return &start, &end
}

func (e *execution) compare(r *Result, done map[string]Result) {
	a, b := done[r.Step.Inputs[0]], done[r.Step.Inputs[1]]
	c := &analysis.Change{Before: copyBasis(e.basis(a.Step)), After: copyBasis(e.basis(b.Step)), Previous: copyRat(a.observed), Current: copyRat(b.observed)}
	r.Change = c
	if !a.Semantics.CanDerive || !b.Semantics.CanDerive {
		c.Issues = append(c.Issues, "operand_unavailable")
	}
	if a.Start == nil || b.Start == nil || *a.End-*a.Start != *b.End-*b.Start {
		c.Issues = append(c.Issues, "window")
	}
	if !e.matchesPeriod(c.Before, a.Step) || !e.matchesPeriod(c.After, b.Step) {
		c.Issues = append(c.Issues, "basis_mismatch")
	}
	c.Compare(copyValue(r.Step.Rule))
	r.Value = c.Delta
	if len(c.Issues) > 0 {
		r.Reason = "incomparable"
	}
}

func (e *execution) matchesPeriod(p analysis.Period, s Step) bool {
	for _, field := range []string{p.Version, p.Grain, p.Members, p.Identity, p.Dimension} {
		if strings.TrimSpace(field) == "" {
			return false
		}
	}
	return p.Metric == s.Property && p.MatchesUnit(s.Unit) && p.Anchor == e.report.Request.Role && p.Zone == e.plan.zone() && p.Dedup == "latest_revision" && p.Maturity == "final"
}

func (e *execution) decompose(r *Result, done map[string]Result) {
	cmp := done[r.Step.Inputs[0]]
	if !cmp.Semantics.CanDerive || cmp.Change == nil {
		r.Reason = "incomparable"
		r.Skipped = true
		return
	}
	if !cmp.Change.Before.Additive || !cmp.Change.After.Additive {
		r.Reason = "non_additive"
		return
	}
	a, gap := e.groupValues(done[cmp.Step.Inputs[0]])
	if gap != "" {
		r.Reason = gap
		return
	}
	b, gap := e.groupValues(done[cmp.Step.Inputs[1]])
	if gap != "" {
		r.Reason = gap
		return
	}
	r.Contributions, r.Reason = cmp.Change.Decompose(a, b)
}

func (e *execution) groupValues(period Result) (map[string]*big.Rat, string) {
	groups := map[string]*big.Rat{}
	owners := map[string]string{}
	for _, i := range period.Semantics.RecordRefs {
		row := e.report.Records[i]
		key := row.entityIndex
		if key == "" {
			key = row.Entity
		}
		if strings.TrimSpace(row.Group) == "" {
			return nil, "unassigned_group"
		}
		if old, ok := owners[key]; ok && old != row.Group {
			return nil, "overlapping_groups"
		}
		owners[key] = row.Group
		value, gap := period.Step.scalar().Parse(row.Values[period.Step.Property], period.Step.BoundUnit)
		if gap != "" {
			return nil, "missing_value"
		}
		if groups[row.Group] == nil {
			groups[row.Group] = new(big.Rat)
		}
		groups[row.Group].Add(groups[row.Group], value)
	}
	return groups, ""
}
