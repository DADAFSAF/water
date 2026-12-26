package workflow

import "github.com/DADAFSAF/water/internal/core/analysis"

// Window is an actual half-open operand interval, in Unix microseconds.
type Window struct {
	Start int64 `json:"start_us"`
	End   int64 `json:"end_us"`
}

// ResultSemantics describes one step in the report's subject and publication scope.
// Derived steps reference their operands rather than copying the evidence rows.
type ResultSemantics struct {
	Metric     string           `json:"metric,omitempty"`
	Unit       string           `json:"unit"`
	Role       string           `json:"time_role,omitempty"`
	Zone       string           `json:"time_zone"`
	At         int64            `json:"at_us"`
	Cutoff     int64            `json:"as_of_us"`
	Windows    []Window         `json:"windows,omitempty"`
	Basis      *analysis.Period `json:"basis,omitempty"`
	RecordRefs []int            `json:"record_refs,omitempty"`
	Coverage   string           `json:"coverage"`
	Available  bool             `json:"available"`
	CanDerive  bool             `json:"can_derive"`
}

func (e *execution) describe(r *Result, done map[string]Result) {
	s := r.Step
	m := &r.Semantics
	m.At, m.Cutoff, m.Zone = *e.req.At, *e.req.Cutoff, e.plan.zone()
	m.Unit, m.Metric = s.Unit, s.Property
	if r.Skipped {
		return
	}
	switch s.Op {
	case "sum", "average", "scope_total", "distinct":
		m.Role = e.report.Request.Role
		win := Window{Start: *e.req.Start, End: *e.req.End}
		if s.Period != "" {
			r.Start, r.End = e.periodBounds(s)
			win = Window{Start: *r.Start, End: *r.End}
			if basis, ok := e.data.Periods[s.Period]; ok {
				m.Basis = new(copyBasis(basis))
			}
		}
		// A basis mismatch may block execution before the measure can
		// classify a known gap. Only the effective window counts here.
		if !e.inputCovered(s) || m.Basis != nil && !e.basis(s).Complete {
			m.Coverage = "incomplete"
		}
		m.Windows = []Window{win}
		m.RecordRefs = e.recordRefs(s, win)
		if s.Op == "distinct" {
			m.Unit = "count"
		}
	case "ratio", "compare", "decompose":
		for _, id := range s.Inputs {
			operand := done[id].Semantics
			if operand.Coverage == "incomplete" {
				m.Coverage = "incomplete"
			}
			m.Role = operand.Role
			m.Windows = append(m.Windows, operand.Windows...)
			if s.Op != "ratio" {
				m.Metric, m.Unit = operand.Metric, operand.Unit
			}
		}
	}
}

func (e *execution) recordRefs(s Step, win Window) []int {
	var refs []int
	total := ""
	if s.Op == "scope_total" {
		total = e.scope()
	}
	for i, row := range e.report.Records {
		if row.totalScope() != total {
			continue
		}
		at := row.Times[e.report.Request.Role]
		if at != nil && *at >= win.Start && *at < win.End {
			refs = append(refs, i)
		}
	}
	return refs
}

// finalize separates observed evidence from values eligible for downstream use.
func (e *execution) finalize(r *Result) {
	m := &r.Semantics
	if r.Skipped || m.Coverage == "" {
		m.Coverage = "unknown"
	}
	if r.Skipped {
		return
	}
	r.observed = r.Value
	if r.Reason == "basis_mismatch" {
		r.Value = nil
		r.Measure = nil
	}
	if r.Reason == "" {
		m.Available = true
		m.Coverage = "complete"
		m.CanDerive = r.Value != nil
		return
	}
	switch r.Reason {
	case "missing_link", "unassigned_group", "incomplete_period", "incomplete_measure", "incomplete_coverage", "incomplete_state_sources", "missing_evidence":
		m.Coverage = "incomplete"
		if e.strict() {
			r.Value = nil
			r.Groups = nil
		}
	case "zero_denominator", "no_samples", "explicit_null":
		m.Coverage = "complete"
	}
}

func sameRatioWindow(a, b Result) bool {
	x, y := a.Semantics, b.Semantics
	return len(x.Windows) == 1 && len(y.Windows) == 1 && x.Windows[0] == y.Windows[0] && x.Role == y.Role && x.Zone == y.Zone && x.Cutoff == y.Cutoff
}
