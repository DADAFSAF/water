package workflow

import "slices"

// Missing role times only affect operators that could select those records.
// State, relationships and history use their own effective times.
func (e *execution) inputCovered(s Step) bool {
	if !*e.data.Complete {
		return false
	}
	switch s.Op {
	case "scope_total":
		return !e.missingClock[e.scope()]
	case "distinct", "sum", "average":
		return e.ordinaryRowsCovered()
	}
	return true
}

func (e *execution) missingInput(s Step) bool {
	switch s.Op {
	case "state":
		return e.data.PrimaryFactsMissing || e.data.Facts == nil
	case "timeline":
		return e.data.Events == nil
	case "relations":
		return e.data.Links == nil
	case "scope_total":
		return e.data.Links == nil || e.data.Rows == nil
	case "sum", "average", "distinct":
		return e.data.Rows == nil
	}
	return false
}

// Full coverage describes the requested source scope. It says nothing about
// the validity of individual property values or the success of a calculation.
func (e *execution) fullCoverage() bool {
	return *e.data.Complete && e.report.MissingTime == 0 && !e.data.StateGap && e.aligned == 0 &&
		e.periodsCovered() && !slices.ContainsFunc(e.plan.Steps, e.missingInput)
}

func (e *execution) ordinaryRowsCovered() bool {
	return *e.data.Complete && e.data.Rows != nil && !e.missingClock[""]
}

func (e *execution) declaredEvidenceGap(s Step) bool {
	// A scope total also consumes the declared relationship check implicitly.
	if s.Op == "scope_total" && e.data.Links == nil && e.data.Rows != nil && e.plan.Includes("relations") {
		return true
	}
	for _, consumer := range e.plan.Steps {
		if consumer.When != nil && consumer.When.Ref == s.ID {
			return true
		}
		if consumer.Requires == s.ID || slices.Contains(consumer.Required, s.ID) || slices.Contains(consumer.Optional, s.ID) {
			return true
		}
	}
	return false
}

// Retain only the two populations a plan can consume, even when the
// source supplies totals for many other scopes.
func missingScopes(rows []Row, role, scope string) map[string]bool {
	gaps := make(map[string]bool, 2)
	for _, r := range rows {
		total := r.totalScope()
		if (total == "" || total == scope) && r.Times[role] == nil {
			gaps[total] = true
		}
	}
	return gaps
}
