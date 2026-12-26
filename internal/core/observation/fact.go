package observation

import (
	"errors"
	"iter"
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

type record struct{ subject, source, id string }
type version struct {
	record
	revision int
}

// AsOf selects one subject's visible revisions before applying occurrence time.
func AsOf(subject model.ObjectRef, at time.Time, facts []Fact) ([]Fact, error) {
	return FactsAt(subject, at, at, facts)
}

// FactsAt resolves visible revisions for a separate effective time and knowledge cutoff.
// Returned evidence values and keys are independent of the supplied facts.
func FactsAt(subject model.ObjectRef, at, cutoff time.Time, facts []Fact) ([]Fact, error) {
	rows, err := selectVisible(subject, at, cutoff, func(yield func(PropertyRecord) bool) {
		for _, f := range facts {
			if !yield(PropertyRecord{Fact: f}) {
				return
			}
		}
	})
	if err != nil {
		return nil, err
	}
	out := make([]Fact, len(rows))
	for i, row := range rows {
		out[i] = row.clone().Fact
	}
	return out, nil
}

// Compare revisions by instant, independent of source zone or monotonic clock.
func (r PropertyRecord) utc() PropertyRecord {
	r.Occurred = r.Occurred.UTC()
	r.Available = r.Available.UTC()
	return r
}

func selectVisible(subject model.ObjectRef, at, cutoff time.Time, facts iter.Seq[PropertyRecord]) ([]PropertyRecord, error) {
	key, err := subject.Index()
	if err != nil || at.IsZero() || cutoff.IsZero() {
		return nil, errors.New("missing subject or cutoff")
	}
	selected := newRevisionSet[PropertyRecord]()
	for f := range facts {
		if f.Available.IsZero() {
			return nil, errors.New("missing availability")
		}
		if f.Available.After(cutoff) {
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
		f = f.utc()
		if err := selected.add(key, f.Fact, f); err != nil {
			return nil, err
		}
	}
	return ordered(selected, at), nil
}

func ordered(selected revisionSet[PropertyRecord], at time.Time) []PropertyRecord {
	out := make([]PropertyRecord, 0, len(selected.latest))
	for _, v := range selected.latest {
		f := selected.seen[v]
		if !f.Retracted && !f.Occurred.After(at) {
			out = append(out, f)
		}
	}
	sort.Slice(out, func(i, j int) bool { return earlier(out[i].Fact, out[j].Fact) })
	return out
}

func earlier(a, b Fact) bool {
	if !a.Occurred.Equal(b.Occurred) {
		return a.Occurred.Before(b.Occurred)
	}
	if a.Source != b.Source {
		return a.Source < b.Source
	}
	return a.ID < b.ID
}

// MergeVisible merges disjoint sources already selected by FactsAt. Keeping
// chronological order preserves all ties for authoritative state resolution.
func MergeVisible(left, right []Fact) []Fact {
	if len(left) == 0 {
		return right
	}
	if len(right) == 0 {
		return left
	}
	out := make([]Fact, 0, len(left)+len(right))
	for len(left) > 0 && len(right) > 0 {
		if earlier(right[0], left[0]) {
			out = append(out, right[0])
			right = right[1:]
		} else {
			out = append(out, left[0])
			left = left[1:]
		}
	}
	out = append(out, left...)
	return append(out, right...)
}

// ErrConflictingRevision identifies different assertions of one revision.
var ErrConflictingRevision = errors.New("conflicting revision")

type revisionSet[T any] struct {
	latest map[record]version
	seen   map[version]T
}

func newRevisionSet[T any]() revisionSet[T] {
	return revisionSet[T]{latest: make(map[record]version), seen: make(map[version]T)}
}

func (s revisionSet[T]) add(subject string, f Fact, item T) error {
	id := record{subject, f.Source, f.ID}
	v := version{id, f.Revision}
	if old, ok := s.seen[v]; ok && !reflect.DeepEqual(old, item) {
		return ErrConflictingRevision
	}
	s.seen[v] = item
	if s.latest[id].revision < f.Revision {
		s.latest[id] = v
	}
	return nil
}
