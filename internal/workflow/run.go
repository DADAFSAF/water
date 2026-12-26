package workflow

import (
	"context"
	"errors"
	"math/big"
	"slices"
	"time"

	"github.com/DADAFSAF/water/internal/core/analysis"
	"github.com/DADAFSAF/water/internal/core/hierarchy"
	"github.com/DADAFSAF/water/internal/core/metric"
	"github.com/DADAFSAF/water/internal/core/model"
	"github.com/DADAFSAF/water/internal/core/observation"
	"github.com/DADAFSAF/water/internal/core/semantic"
	"github.com/DADAFSAF/water/internal/core/timeline"
	"github.com/DADAFSAF/water/internal/source"
)

// Report retains selected input revisions once for all steps.
type Report struct {
	Subject      model.ObjectRef  `json:"subject"`
	StateSources []string         `json:"declared_state_sources,omitempty"`
	Path         []Traversal      `json:"relation_path,omitempty"`
	Request      Request          `json:"request"`
	Complete     bool             `json:"complete"`
	MissingTime  int              `json:"missing_role_time"`
	Records      []Row            `json:"records"`
	Relations    *hierarchy.Match `json:"relations,omitempty"`
	Results      []Result         `json:"steps"`
}

// Result distinguishes skipped dependencies from a missing or zero value.
type Result struct {
	Semantics     ResultSemantics `json:"semantics"`
	observed      *big.Rat
	Output        string                           `json:"output_ref"`
	Used          []string                         `json:"input_refs,omitempty"`
	Missing       []string                         `json:"missing_optional,omitempty"`
	Change        *analysis.Change                 `json:"comparison,omitempty"`
	Contributions map[string]analysis.Contribution `json:"contributions,omitempty"`
	Start         *int64                           `json:"start_us,omitempty"`
	End           *int64                           `json:"end_us,omitempty"`
	Step          Step                             `json:"step"`
	Reason        string                           `json:"reason,omitempty"`
	Skipped       bool                             `json:"skipped,omitempty"`
	Value         *big.Rat                         `json:"value"`
	Measure       *metric.Result                   `json:"measure,omitempty"`
	State         *observation.State               `json:"state,omitempty"`
	History       *timeline.History                `json:"history,omitempty"`
	Groups        map[string]int                   `json:"group_distinct,omitempty"`
}

// Run executes an ordered plan against a single pinned observation set.
func (p Plan) Run(ctx context.Context, d semantic.Definition, q Request, data Snapshot) (Report, error) {
	e, err := p.start(ctx, d, q, data, "")
	if err != nil {
		return Report{}, err
	}
	return e.runSteps(ctx)
}

func (p Plan) start(ctx context.Context, d semantic.Definition, q Request, data Snapshot, dataset string) (*execution, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !p.Valid() || !p.AcceptsRoot(d) || q.At == nil || q.Cutoff == nil || q.Start == nil || q.End == nil {
		return nil, errSnapshot
	}
	if data.Complete == nil {
		return nil, source.MissingField("complete", "boolean")
	}
	q = q.copyForRun()
	data.Periods = copyPeriods(data.Periods)
	e := execution{plan: p, def: d, req: q, at: time.UnixMicro(*q.At), cutoff: time.UnixMicro(*q.Cutoff), data: data}
	subject, err := q.Subject(d)
	if err != nil {
		return nil, err
	}
	e.subject = subject
	e.report.Subject = subject
	e.report.Request = q
	e.report.StateSources = slices.Clone(p.StateSources)
	err = e.prepare(ctx, dataset)
	if err == nil {
		err = e.alignPeriods()
	}
	if err != nil {
		return nil, err
	}
	return &e, nil
}

func (e *execution) runSteps(ctx context.Context) (Report, error) {
	done := map[string]Result{}
	stop := false
	for _, s := range e.plan.Steps {
		if err := ctx.Err(); err != nil {
			return Report{}, err
		}
		r := Result{Step: s.copyForReport(), Output: s.ID}
		switch {
		case stop:
			r.Skipped = true
			r.Reason = "stopped"
		case !r.ready(done):
			r.Skipped = true
		}
		e.describe(&r, done)
		if !r.Skipped {
			if err := e.calculate(&r, done); err != nil {
				return Report{}, err
			}
		}
		e.finalize(&r)
		if s.Stop && r.Reason != "" && r.Reason != "condition_false" {
			stop = true
		}
		e.report.Results = append(e.report.Results, r)
		done[s.ID] = r
	}
	e.report.Complete = e.fullCoverage()
	if err := ctx.Err(); err != nil {
		return Report{}, err
	}
	return e.report, nil
}

func (e *execution) prepare(ctx context.Context, dataset string) error {
	if err := e.selectRows(ctx); err != nil {
		return err
	}
	scope := e.scope()
	for _, event := range e.data.Events {
		if event.Available.IsZero() {
			return source.MissingField("events.available_at", "RFC3339 timestamp")
		}
		if !event.Available.After(e.cutoff) && event.Object != scope {
			return errSnapshot
		}
	}
	if err := e.checkFactSubjects(ctx, dataset); err != nil {
		return err
	}
	return e.resolveLinks()
}

func (e *execution) checkFactSubjects(ctx context.Context, dataset string) error {
	key, err := e.subject.Index()
	if err != nil {
		return err
	}
	for _, f := range e.data.Facts {
		if err := ctx.Err(); err != nil {
			return err
		}
		if f.Available.IsZero() {
			return source.MissingField("facts.available_at", "RFC3339 timestamp")
		}
		if f.Available.After(e.cutoff) {
			continue
		}
		if err := validateVisibleFact(f, key, dataset); err != nil {
			return err
		}
	}
	return nil
}

func validateVisibleFact(f observation.Fact, key, dataset string) error {
	if !model.ValidIdentityText(f.Source) || dataset != "" && f.Source != dataset {
		return source.MissingField("facts.source", "published dataset")
	}
	if !model.ValidIdentityText(f.ID) {
		return source.MissingField("facts.id", "identifier without surrounding whitespace")
	}
	if !model.ValidIdentityText(f.Evidence) {
		return source.MissingField("facts.evidence_ref", "evidence reference without surrounding whitespace")
	}
	if err := validateFactPayload(f); err != nil {
		return err
	}
	k, err := f.Subject.Index()
	if err != nil || k != key {
		return source.MissingField("facts.subject", "requested object key")
	}
	return nil
}

func (e *execution) resolveLinks() error {
	switch {
	case e.data.Links == nil:
		// A legacy relation can be declared without a consuming step.
		if e.plan.Relation != nil && !e.plan.Includes("relations") && !e.plan.Includes("scope_total") {
			return errSnapshot
		}
		return nil
	case len(e.plan.Path) > 0:
		return e.traverse()
	case e.plan.Relation == nil:
		return nil
	}
	return e.resolveSingleRelation()
}

func (e *execution) resolveSingleRelation() error {
	rel := *e.plan.Relation
	if !e.validRootKeys(rel) {
		return errSnapshot
	}
	idx, err := hierarchy.Build(rel, e.at, e.cutoff, e.data.Links)
	if err != nil {
		return err
	}
	match, err := idx.Lookup(rel.Forward.Name, e.subject)
	if err == nil {
		e.report.Relations = &match
	}
	return err
}

func (e *execution) calculate(r *Result, done map[string]Result) error {
	s := r.Step
	switch {
	case e.missingInput(s):
		// Only an executed step requires its collection. Never turn an
		// omitted standalone collection into a confirmed empty population.
		if !e.declaredEvidenceGap(s) {
			return errSnapshot
		}
		if s.Op == "state" && (len(e.data.Facts) > 0 || len(e.visibleFacts) > 0) {
			return e.state(r)
		}
		r.Reason = "missing_evidence"
	case s.Op == "coverage":
		if !e.coverageReady(s.ID) {
			r.Reason = "incomplete_coverage"
		}
	case s.Op == "compare":
		e.compare(r, done)
	case s.Op == "decompose":
		e.decompose(r, done)
	default:
		return e.calculateMeasure(r, done)
	}
	return nil
}

func (e *execution) calculateMeasure(r *Result, done map[string]Result) error {
	s := r.Step
	switch s.Op {
	case "distinct":
		e.distinct(r)
	case "ratio":
		r.ratio(done[s.Inputs[0]], done[s.Inputs[1]])
	case "sum", "average":
		return e.aggregate(r)
	case "scope_total":
		return e.total(r)
	case "relations":
		r.Reason = e.relationGap()
	case "timeline":
		if err := e.history(r); err != nil {
			return err
		}
	case "state":
		if err := e.state(r); err != nil {
			return err
		}
	}
	if !e.inputCovered(s) {
		r.Semantics.Coverage = "incomplete"
		if r.Reason == "" {
			r.Reason = "incomplete_coverage"
		}
	}
	return nil
}

func (e *execution) strict() bool { return e.req.Strict || e.plan.RequireComplete }

func (e *execution) readState(s Step) (observation.State, error) {
	if e.visibleFacts == nil {
		facts, err := observation.FactsAt(e.subject, e.at, e.cutoff, e.data.Facts)
		if errors.Is(err, observation.ErrConflictingRevision) {
			return observation.State{}, source.MissingField("facts.revision", "consistent contents for the same revision")
		}
		if err != nil {
			return observation.State{}, err
		}
		e.visibleFacts = facts
	}
	rule := observation.StateRule{Property: s.Property, Authority: s.Authority, Type: s.scalar()}
	state, err := rule.FromVisible(e.visibleFacts)
	if errors.Is(err, observation.ErrMissingStateValue) {
		return observation.State{}, ErrStateValue
	}
	if err != nil {
		return observation.State{}, err
	}
	for _, f := range state.Evidence {
		if !validState(s, f.Value) {
			return observation.State{}, ErrStateValue
		}
	}
	return state, nil
}

func (e *execution) state(r *Result) error {
	state, err := e.readState(r.Step)
	if err != nil {
		return err
	}
	r.State = &state
	if e.data.PrimaryFactsMissing || e.data.StateGap || !*e.data.Complete {
		state.Value = nil
		state.AuthorityUsed = ""
		r.Reason = "incomplete_state_sources"
		if e.data.PrimaryFactsMissing {
			r.Reason = "missing_evidence"
		}
		return nil
	}
	if state.Value != nil && state.Value.Null {
		r.Reason = "explicit_null"
	}
	if state.Value == nil {
		r.Reason = "state_unknown"
		if state.Conflict {
			r.Reason = "state_conflict"
		}
	}
	return nil
}

func (e *execution) distinct(r *Result) {
	all := map[string]bool{}
	groups := map[[2]string]bool{}
	r.Groups = map[string]int{}
	for _, i := range r.Semantics.RecordRefs {
		row := e.report.Records[i]
		entity := row.Entity
		if row.entityIndex != "" {
			entity = row.entityIndex
		}
		all[entity] = true
		pair := [2]string{row.Group, entity}
		if !groups[pair] {
			groups[pair] = true
			r.Groups[row.Group]++
		}
	}
	if len(all) > 0 || e.inputCovered(r.Step) {
		r.Value = big.NewRat(int64(len(all)), 1)
	}
}

func (s Step) measure() metric.Measure {
	op := metric.Sum
	if s.Op == "average" {
		op = metric.Average
	}
	return metric.Measure{Property: s.Property, Type: s.scalar(), BoundUnit: s.BoundUnit, Allowed: []metric.Operation{op}}
}

func (e *execution) periodsCovered() bool {
	for _, s := range e.plan.Steps {
		if s.Period != "" && (!e.basis(s).Complete || !e.matchesPeriod(e.basis(s), s)) {
			return false
		}
	}
	return true
}

func (e *execution) aggregate(r *Result) error {
	basisMismatch := r.Step.Period != "" && !e.matchesPeriod(e.basis(r.Step), r.Step)
	if basisMismatch && !e.comparisonInput(r.Step.ID) {
		r.Reason = "basis_mismatch"
		return nil
	}
	samples := make([]model.Thing, 0, len(r.Semantics.RecordRefs))
	for _, i := range r.Semantics.RecordRefs {
		samples = append(samples, model.Thing{Properties: e.report.Records[i].Values})
	}
	n := len(samples)
	p := metric.Population{Scope: e.scope(), Samples: samples}
	periodGap := r.Step.Period != "" && !e.basis(r.Step).Complete
	if e.inputCovered(r.Step) && !periodGap {
		p.Expected = &n
	}
	out, err := r.Step.measure().Aggregate(p, metric.Operation(r.Step.Op), e.strict())
	if err != nil {
		return err
	}
	if basisMismatch {
		if !out.Complete {
			r.Semantics.Coverage = "incomplete"
		}
		r.Value = out.Value
		r.Reason = "basis_mismatch"
		return nil
	}
	r.Measure = &out
	r.Value = out.Value
	if periodGap {
		r.Reason = "incomplete_period"
	} else if !out.Complete {
		r.Reason = "incomplete_measure"
	} else if out.Value == nil {
		r.Reason = "no_samples"
	}
	return nil
}

func (e *execution) total(r *Result) error {
	if gap := e.pathGap(); gap != "" {
		r.Reason = gap
		return nil
	}
	var totals []metric.Result
	for _, i := range r.Semantics.RecordRefs {
		row := e.report.Records[i]
		n := 1
		p := metric.Population{Scope: row.totalScope(), Expected: &n, Samples: []model.Thing{{Properties: row.Values}}}
		out, err := r.Step.measure().Aggregate(p, metric.Sum, true)
		if err != nil {
			return err
		}
		totals = append(totals, out)
	}
	total, err := analysis.ScopeTotal(e.scope(), e.checks(), totals)
	if err != nil {
		r.Semantics.Coverage = "incomplete"
		r.Reason = err.Error()
		return nil
	}
	if !e.inputCovered(r.Step) {
		total.Expected = nil
		total.Complete = false
		r.Reason = "incomplete_coverage"
		if e.strict() {
			return nil
		}
	}
	r.Measure = total
	r.Value = total.Value
	return nil
}

func (r *Result) ratio(a, b Result) {
	if !a.Semantics.CanDerive || !b.Semantics.CanDerive {
		r.Reason = "operand_unavailable"
	} else if !sameRatioWindow(a, b) {
		r.Reason = "window_mismatch"
	} else if b.Value.Sign() == 0 {
		r.Reason = "zero_denominator"
	} else {
		r.Value = new(big.Rat).Quo(a.Value, b.Value)
	}
}

func (e *execution) history(r *Result) error {
	h, err := timeline.BuildAsOf(e.def, e.values(), e.data.Events, observation.Coverage{}, e.at, e.cutoff)
	if err != nil {
		return err
	}
	h.AsOfUS = copyValue(e.req.Cutoff)
	r.History = &h
	if len(h.IDs) == 0 {
		r.Reason = "no_visible_events"
	}
	return nil
}

func validState(s Step, v *model.Value) bool {
	if v == nil || len(v.Text) > 4096 {
		return false
	}
	_, gap := s.scalar().Parse(*v, "")
	if gap == model.NullValue {
		return v.Unit == "" || v.Unit == s.Unit
	}
	return gap == "" && v.Unit == s.Unit
}
