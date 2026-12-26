package workflow

import (
	"maps"
	"math/big"
	"slices"

	"github.com/DADAFSAF/water/internal/core/analysis"
	"github.com/DADAFSAF/water/internal/core/hierarchy"
)

// Only use for optional scalar values and structs without reference fields.
func copyValue[T any](v *T) *T {
	if v == nil {
		return nil
	}
	return new(*v)
}

func (q Request) copyForRun() Request {
	q.Key = slices.Clone(q.Key)
	q.At, q.Cutoff = copyValue(q.At), copyValue(q.Cutoff)
	q.Start, q.End = copyValue(q.Start), copyValue(q.End)
	return q
}

func (s Step) copyForReport() Step {
	s.Inputs = slices.Clone(s.Inputs)
	s.Optional = slices.Clone(s.Optional)
	s.Required = slices.Clone(s.Required)
	s.Rule = copyValue(s.Rule)
	s.When = copyValue(s.When)
	return s
}

// Copy clocks only for selected records. Values are projected separately.
func (r Row) copyEvidence() Row {
	r.Key = slices.Clone(r.Key)
	r.EntityKey = slices.Clone(r.EntityKey)
	r.Total = copyValue(r.Total)
	r.Available = copyValue(r.Available)
	r.Times = maps.Clone(r.Times)
	for role, at := range r.Times {
		r.Times[role] = copyValue(at)
	}
	return r
}

func copyPeriods(periods map[string]analysis.Period) map[string]analysis.Period {
	out := maps.Clone(periods)
	for name, basis := range out {
		out[name] = copyBasis(basis)
	}
	return out
}

func copyRat(value *big.Rat) *big.Rat {
	if value == nil {
		return nil
	}
	return new(big.Rat).Set(value)
}

func copyBasis(b analysis.Period) analysis.Period {
	b.CoveredUntil = copyValue(b.CoveredUntil)
	return b
}

func copyMatch(m hierarchy.Match) hierarchy.Match {
	m.Links = slices.Clone(m.Links)
	for i, l := range m.Links {
		m.Links[i] = l.Clone()
	}
	m.Opposite = maps.Clone(m.Opposite)
	return m
}

// A prepared query can be run again. Its selected records and relationships
// stay private even if a consumer edits an earlier report in place.
func (r Report) copyPrepared() Report {
	r.Request = r.Request.copyForRun()
	r.Subject.Key = slices.Clone(r.Subject.Key)
	r.StateSources = slices.Clone(r.StateSources)
	r.Records = slices.Clone(r.Records)
	for i, row := range r.Records {
		r.Records[i] = row.copyEvidence()
		r.Records[i].Values = maps.Clone(row.Values)
	}
	if r.Relations != nil {
		r.Relations = new(copyMatch(*r.Relations))
	}
	r.Path = slices.Clone(r.Path)
	for i, step := range r.Path {
		step.From.Key = slices.Clone(step.From.Key)
		if step.To != nil {
			target := *step.To
			target.Key = slices.Clone(target.Key)
			step.To = &target
		}
		step.Match = copyMatch(step.Match)
		r.Path[i] = step
	}
	return r
}
