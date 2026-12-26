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
	AsOfUS   *int64 `json:"as_of_us,omitempty"`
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
	return BuildAsOf(d, values, events, c, at, at)
}

// BuildAsOf selects revisions at cutoff before applying the effective time at.
func BuildAsOf(d semantic.Definition, values []string, events []observation.Event, c observation.Coverage, at, cutoff time.Time) (History, error) {
	var h History
	if err := validateTimeline(d, values, at, cutoff); err != nil {
		return h, err
	}
	h.Subject = model.ObjectRef{Namespace: d.Namespace, TypeCode: d.Subject}
	for i, k := range d.Identity {
		h.Subject.Key = append(h.Subject.Key, model.KeyPart{Name: k, Value: values[i]})
	}
	object, err := h.Subject.Index()
	if err != nil {
		return History{}, &InputError{Kind: InvalidIdentity}
	}
	if len(values) == 1 {
		object = values[0]
	}
	h.At = at
	if !cutoff.Equal(at) {
		us := cutoff.UnixMicro()
		// A distinct cutoff must survive a round trip through the history contract.
		if !time.UnixMicro(us).Equal(cutoff) {
			return History{}, &InputError{Kind: MissingCutoff}
		}
		h.AsOfUS = &us
	}
	if !c.Available.IsZero() && !c.Available.After(cutoff) {
		h.Coverage = c
	}
	rows, err := visibleEvents(events, object, at, cutoff)
	if err != nil {
		return History{}, err
	}
	if err := h.appendRounds(d, rows); err != nil {
		return History{}, err
	}
	return h, nil
}

// Keep request positions through revision selection and chronological sorting.
type indexedEvent struct {
	observation.Event
	index int
}

func visibleEvents(events []observation.Event, object string, at, cutoff time.Time) ([]indexedEvent, error) {
	type rev struct {
		id string
		n  int
	}
	seen := map[rev]indexedEvent{}
	latest := map[string]indexedEvent{}
	for i, e := range events {
		if e.Object != object {
			continue
		}
		if e.Available.IsZero() {
			return nil, eventError(MissingAvailability, i)
		}
		if e.Available.After(cutoff) {
			continue
		}
		switch {
		case e.ID == "":
			return nil, eventError(MissingEventID, i)
		case e.Revision < 1:
			return nil, eventError(InvalidRevision, i)
		case e.Occurred.IsZero():
			return nil, eventError(MissingOccurrence, i)
		}
		k := rev{e.ID, e.Revision}
		e.Occurred = e.Occurred.UTC()
		e.Available = e.Available.UTC()
		if old, ok := seen[k]; ok {
			if old.Event != e {
				return nil, eventError(RevisionConflict, old.index, i)
			}
			continue
		}
		seen[k] = indexedEvent{e, i}
		if latest[e.ID].Revision < e.Revision {
			latest[e.ID] = seen[k]
		}
	}
	var rows []indexedEvent
	for _, e := range latest {
		if !e.Retracted && !e.Occurred.After(at) {
			rows = append(rows, e)
		}
	}
	sort.Slice(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		if a.Occurred.Equal(b.Occurred) {
			if a.Sequence == b.Sequence {
				return a.index < b.index
			}
			return a.Sequence < b.Sequence
		}
		return a.Occurred.Before(b.Occurred)
	})

	return rows, nil
}

func (h *History) appendRounds(d semantic.Definition, rows []indexedEvent) error {
	open := false
	for i, e := range rows {
		if i > 0 && rows[i-1].Occurred.Equal(e.Occurred) && rows[i-1].Sequence == e.Sequence {
			return eventError(AmbiguousSequence, rows[i-1].index, e.index)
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
			if !d.AllowsState(e.State) {
				return eventError(UnknownState, e.index)
			}
		}
	}
	return nil
}

func validateTimeline(d semantic.Definition, values []string, at, cutoff time.Time) error {
	if d.Start == "" || d.Target == "" {
		return &InputError{Kind: MissingAxis}
	}
	if len(d.Identity) == 0 || len(values) != len(d.Identity) {
		return &InputError{Kind: InvalidIdentity}
	}
	if at.IsZero() {
		return &InputError{Kind: MissingAt}
	}
	if cutoff.IsZero() {
		return &InputError{Kind: MissingCutoff}
	}
	return nil
}
