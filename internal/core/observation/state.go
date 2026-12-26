package observation

import (
	"errors"
	"time"

	"github.com/DADAFSAF/water/internal/core/model"
)

// StateRule describes a property observed as state and its optional authoritative source.
// Values use the declared unit. A zero Type keeps exact text comparison.
type StateRule struct {
	Property  string
	Authority string
	Type      model.Scalar
}

// State retains the latest evidence from each source even on disagreement.
// A nil Value means no state could be resolved. A non-nil null is explicit evidence.
type State struct {
	Value         *model.Value
	Evidence      []Fact
	Conflict      bool
	AuthorityUsed string
}

// At resolves the last visible property assertions at the effective time.
// An absent authority leaves the decision to the available evidence.
func (r StateRule) At(subject model.ObjectRef, at, cutoff time.Time, rows []Fact) (State, error) {
	facts, err := FactsAt(subject, at, cutoff, rows)
	if err != nil {
		return State{}, err
	}
	return r.FromVisible(facts)
}

// ErrMissingStateValue distinguishes a relationship from a state assertion.
var ErrMissingStateValue = errors.New("state property requires a value")

// FromVisible resolves a property from the ordered output of FactsAt.
// Callers can share one revision selection across several state properties.
func (r StateRule) FromVisible(facts []Fact) (State, error) {
	if r.Property == "" {
		return State{}, errors.New("missing state property")
	}
	var out State
	latest := make(map[string]time.Time)
	for _, f := range facts {
		if f.Name != r.Property {
			continue
		}
		if f.Value == nil {
			return State{}, ErrMissingStateValue
		}
		latest[f.Source] = f.Occurred
	}
	for _, f := range facts {
		if f.Name == r.Property && f.Occurred.Equal(latest[f.Source]) {
			out.Evidence = append(out.Evidence, f.clone())
		}
	}
	out.resolve(r)
	return out, nil
}

func (s *State) resolve(rule StateRule) {
	var anyValue, authoritative *model.Value
	authorityConflict := false
	for _, f := range s.Evidence {
		value := *f.Value
		if value.Null && value.Unit == "" {
			value.Unit = rule.Type.Unit
		} else if !value.Null {
			value.Text = rule.Type.ComparisonText(value.Text)
		}
		if anyValue != nil && *anyValue != value {
			s.Conflict = true
		}
		anyValue = &value
		if f.Source == rule.Authority {
			if authoritative != nil && *authoritative != value {
				authorityConflict = true
			}
			authoritative = &value
		}
	}
	switch {
	case authoritative != nil && !authorityConflict:
		s.AuthorityUsed = rule.Authority
		s.Value = authoritative
	case !s.Conflict:
		s.Value = anyValue
	}
}
