package timeline

import (
	"fmt"
	"sort"
	"time"

	"github.com/DADAFSAF/water/internal/core/model"
	"github.com/DADAFSAF/water/internal/core/observation"
	"github.com/DADAFSAF/water/internal/core/semantic"
)

// Round holds observed boundaries. A zero time denotes a missing boundary.
type Round struct{ Start, End time.Time }

// History contains only observations visible at the requested cutoff.
type History struct {
	Subject  model.ObjectRef
	At       time.Time
	IDs      []string
	Rounds   []Round
	Coverage observation.Coverage
}

// Build requires a single authorized source and identity scope.
func Build(d semantic.Definition, object string, events []observation.Event, c observation.Coverage, at time.Time) (History, error) {
	if len(d.Identity) != 1 {
		return History{}, fmt.Errorf("single key required; use BuildFor for composite keys")
	}
	return BuildFor(d, []string{object}, events, c, at)
}

// BuildFor accepts key values in declaration order. Composite event IDs use ObjectRef.Index.
func BuildFor(d semantic.Definition, values []string, events []observation.Event, c observation.Coverage, at time.Time) (History, error) {
	var h History
	if len(d.Identity) == 0 || len(values) != len(d.Identity) || at.IsZero() {
		return h, fmt.Errorf("missing identity or cutoff")
	}
	h.Subject = model.ObjectRef{Namespace: d.Namespace, TypeCode: d.Subject}
	for i, k := range d.Identity {
		h.Subject.Key = append(h.Subject.Key, model.KeyPart{Name: k, Value: values[i]})
	}
	object, err := h.Subject.Index()
	if err != nil {
		return History{}, err
	}
	if len(values) == 1 {
		object = values[0]
	}
	h.At = at
	if !c.Available.IsZero() && !c.Available.After(at) {
		h.Coverage = c
	}
	rows, err := visibleEvents(events, object, at)
	if err != nil {
		return History{}, err
	}
	if err := h.appendRounds(d, rows); err != nil {
		return History{}, err
	}
	return h, nil
}

func visibleEvents(events []observation.Event, object string, at time.Time) ([]observation.Event, error) {
	type rev struct {
		id string
		n  int
	}
	seen := map[rev]observation.Event{}
	latest := map[string]observation.Event{}
	for _, e := range events {
		if e.Object != object {
			continue
		}
		if e.Available.IsZero() {
			return nil, fmt.Errorf("missing availability")
		}
		if e.Available.After(at) {
			continue
		}
		if e.ID == "" || e.Revision < 1 || e.Occurred.IsZero() {
			return nil, fmt.Errorf("invalid event %q", e.ID)
		}
		k := rev{e.ID, e.Revision}
		e.Occurred = e.Occurred.UTC()
		e.Available = e.Available.UTC()
		if old, ok := seen[k]; ok && old != e {
			return nil, fmt.Errorf("conflicting revision %v", k)
		}
		seen[k] = e
		if latest[e.ID].Revision < e.Revision {
			latest[e.ID] = e
		}
	}
	var rows []observation.Event
	for _, e := range latest {
		if !e.Retracted && !e.Occurred.After(at) {
			rows = append(rows, e)
		}
	}
	sort.Slice(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		if a.Occurred.Equal(b.Occurred) {
			return a.Sequence < b.Sequence
		}
		return a.Occurred.Before(b.Occurred)
	})

	return rows, nil
}

func (h *History) appendRounds(d semantic.Definition, rows []observation.Event) error {
	open := false
	for i, e := range rows {
		if i > 0 && rows[i-1].Occurred.Equal(e.Occurred) && rows[i-1].Sequence == e.Sequence {
			return fmt.Errorf("ambiguous sequence")
		}
		h.IDs = append(h.IDs, e.ID)
		n := len(h.Rounds)
		switch e.State {
		case d.Start:
			if !open || !e.Snapshot {
				var r Round
				if !e.Snapshot {
					r.Start = e.Occurred
				}
				h.Rounds = append(h.Rounds, r)
				open = true
			}
		case d.Target:
			// A target snapshot ends the observed state, but cannot date its exit.
			if e.Snapshot {
				open = false
				continue
			}
			if n == 0 {
				h.Rounds = append(h.Rounds, Round{End: e.Occurred})
			} else if open {
				h.Rounds[n-1].End = e.Occurred
				open = false
			}
		default:
			return fmt.Errorf("unknown state %q", e.State)
		}
	}
	return nil
}
