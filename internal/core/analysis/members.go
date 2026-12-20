package analysis

import (
	"errors"
	"time"

	"github.com/DADAFSAF/water/internal/core/hierarchy"
	"github.com/DADAFSAF/water/internal/core/metric"
	"github.com/DADAFSAF/water/internal/core/model"
	"github.com/DADAFSAF/water/internal/core/observation"
	"github.com/DADAFSAF/water/internal/core/semantic"
)

// Membership selects the subjects of a declared member-to-group relation.
// Complete must come from the relation source, independently of value coverage.
type Membership struct {
	Group      model.ObjectRef
	Relation   semantic.Relation
	At, Cutoff time.Time
	Complete   bool
}

// MemberTotal retains the selection clocks and every supporting relation revision.
type MemberTotal struct {
	At, Cutoff time.Time
	Links      []observation.Link
	Result     metric.Result
}

// Sum uses one already resolved value per member at the caller's observation
// time. Changing the membership anchor does not move that observation time.
func (m Membership) Sum(links []observation.Link, values []model.Thing, measure metric.Measure) (MemberTotal, error) {
	idx, err := hierarchy.Build(m.Relation, m.At, m.Cutoff, links)
	if err != nil {
		return MemberTotal{}, err
	}
	match, err := idx.Lookup(m.Relation.Inverse.Name, m.Group)
	if err != nil {
		return MemberTotal{}, err
	}
	if !match.Usable() {
		return MemberTotal{}, errors.New("unresolved membership")
	}
	scope, err := m.Group.Index()
	if err != nil {
		return MemberTotal{}, err
	}
	population, err := selectMembers(scope, match.Links, values, m.Complete)
	if err != nil {
		return MemberTotal{}, err
	}
	result, err := measure.Aggregate(population, metric.Sum, true)
	return MemberTotal{At: m.At, Cutoff: m.Cutoff, Links: match.Links, Result: result}, err
}

func selectMembers(scope string, links []observation.Link, values []model.Thing, complete bool) (metric.Population, error) {
	selected := make(map[string]bool, len(links))
	for _, link := range links {
		key, err := link.Subject.Index()
		if err != nil {
			return metric.Population{}, err
		}
		selected[key] = false
	}
	p := metric.Population{Scope: scope}
	if complete {
		expected := len(selected)
		p.Expected = &expected
	}
	for _, v := range values {
		key, err := v.Ref.Index()
		if err != nil {
			return metric.Population{}, err
		}
		seen, member := selected[key]
		if !member {
			continue
		}
		if seen {
			return metric.Population{}, errors.New("multiple resolved samples for one member")
		}
		selected[key] = true
		p.Samples = append(p.Samples, v)
	}
	return p, nil
}
