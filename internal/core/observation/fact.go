package observation

import (
	"errors"
	"reflect"
	"sort"
	"time"

	"github.com/DADAFSAF/water/internal/core/model"
)

// Fact is a source assertion about a property or a directed relationship.
type Fact struct {
	Source    string           `json:"source"`
	ID        string           `json:"id"`
	Revision  int              `json:"revision"`
	Subject   model.ObjectRef  `json:"subject"`
	Name      string           `json:"name"`
	Value     *model.Value     `json:"value,omitempty"`
	Target    *model.ObjectRef `json:"target,omitempty"`
	Occurred  time.Time        `json:"occurred_at"`
	Available time.Time        `json:"available_at"`
	Evidence  string           `json:"evidence_ref"`
	Retracted bool             `json:"retracted,omitempty"`
}

func (f Fact) valid() bool {
	if f.Source == "" || f.ID == "" || f.Revision < 1 || f.Name == "" || f.Evidence == "" || f.Occurred.IsZero() {
		return false
	}
	if f.Retracted {
		return f.Value == nil && f.Target == nil
	}
	if f.Target != nil {
		_, err := f.Target.Index()
		return err == nil && f.Value == nil
	}
	return f.Value != nil && f.Value.TypeCode != "" && (!f.Value.Null || f.Value.Text == "")
}

type record struct{ source, id string }
type version struct {
	record
	revision int
}

// AsOf selects one subject's visible revisions before applying occurrence time.
func AsOf(subject model.ObjectRef, at time.Time, facts []Fact) ([]Fact, error) {
	key, err := subject.Index()
	if err != nil || at.IsZero() {
		return nil, errors.New("missing subject or cutoff")
	}
	latest := make(map[record]Fact)
	seen := make(map[version]Fact)
	for _, f := range facts {
		if f.Available.IsZero() {
			return nil, errors.New("missing availability")
		}
		if f.Available.After(at) {
			continue
		}
		ref, err := f.Subject.Index()
		if err != nil {
			return nil, err
		}
		if ref != key {
			continue
		}
		if !f.valid() {
			return nil, errors.New("invalid assertion")
		}
		f.Occurred = f.Occurred.UTC()
		f.Available = f.Available.UTC()
		id := record{f.Source, f.ID}
		v := version{id, f.Revision}
		if old, ok := seen[v]; ok && !reflect.DeepEqual(old, f) {
			return nil, errors.New("conflicting revision")
		}
		seen[v] = f
		if latest[id].Revision < f.Revision {
			latest[id] = f
		}
	}
	return ordered(latest, at), nil
}

func ordered(latest map[record]Fact, at time.Time) []Fact {
	out := make([]Fact, 0, len(latest))
	for _, f := range latest {
		if !f.Retracted && !f.Occurred.After(at) {
			out = append(out, f)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if !a.Occurred.Equal(b.Occurred) {
			return a.Occurred.Before(b.Occurred)
		}
		if a.Source != b.Source {
			return a.Source < b.Source
		}
		return a.ID < b.ID
	})
	return out
}
