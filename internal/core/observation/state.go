package observation

import (
	"errors"
	"time"

	"github.com/DADAFSAF/water/internal/core/model"
)

// StateRule describes a property observed as state and its optional authoritative source.
// Values must already be normalized to the declared type and unit.
type StateRule struct {
	Property  string
	Authority string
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
	if r.Property == "" {
		return State{}, errors.New("missing state property")
	}
	facts, err := FactsAt(subject, at, cutoff, rows)
	if err != nil {
		return State{}, err
	}
	var out State
	latest := make(map[string]time.Time)
	for _, f := range facts {
		if f.Name != r.Property {
			continue
		}
		if f.Value == nil {
			return State{}, errors.New("state property requires a value")
		}
		latest[f.Source] = f.Occurred
	}
	for _, f := range facts {
		if f.Name == r.Property && f.Occurred.Equal(latest[f.Source]) {
			out.Evidence = append(out.Evidence, f)
		}
	}
	out.resolve(r.Authority)
	return out, nil
}

func (s *State) resolve(authority string) {
	var anyValue, authoritative *model.Value
	authorityConflict := false
	for _, f := range s.Evidence {
		if anyValue != nil && *anyValue != *f.Value {
			s.Conflict = true
		}
		anyValue = f.Value
		if f.Source == authority {
			if authoritative != nil && *authoritative != *f.Value {
				authorityConflict = true
			}
			authoritative = f.Value
		}
	}
	switch {
	case authoritative != nil && !authorityConflict:
		s.AuthorityUsed = authority
		s.Value = authoritative
	case !s.Conflict:
		s.Value = anyValue
	}
	if s.Value != nil {
		value := *s.Value
		s.Value = &value
	}
}
