package timeline

import (
	"testing"
	"time"

	"github.com/DADAFSAF/water/internal/core/observation"
	"github.com/DADAFSAF/water/internal/core/semantic"
)

func TestRevisions(t *testing.T) {
	at := time.Unix(10000, 0)
	d := semantic.Definition{Namespace: "test", Subject: "item", Identity: []string{"key"}, Start: "A", Target: "B"}
	event := func(id, state string, n int) observation.Event {
		return observation.Event{Object: "X", ID: id, State: state, Revision: 1, Occurred: at.Add(time.Duration(n) * time.Minute), Available: at.Add(time.Duration(n) * time.Minute)}
	}
	a, b := event("1", "A", 0), event("2", "B", 1)
	c := b
	c.Revision++
	c.Retracted = true
	c.Available = at.Add(2 * time.Minute)
	build := func(n int, rows ...observation.Event) History {
		h, e := Build(d, "X", rows, observation.Coverage{}, at.Add(time.Duration(n)*time.Minute))
		if e != nil {
			t.Fatal(e)
		}
		return h
	}
	if len(build(1, c, b, a).IDs) != 2 || len(build(2, c, b, a).IDs) != 1 {
		t.Fatal("retraction leaked or lost")
	}
	h := build(4, b, event("4", "B", 4), a, event("3", "A", 3))
	if len(h.Rounds) != 2 || !h.Rounds[0].End.Equal(b.Occurred) || h.Rounds[1].End.Sub(h.Rounds[1].Start) != time.Minute {
		t.Fatal(h)
	}
	if _, e := Build(d, "X", []observation.Event{a, event("2", "B", 0)}, observation.Coverage{}, at); e == nil {
		t.Fatal("ambiguous order")
	}
}

func TestComposite(t *testing.T) {
	d := semantic.Definition{Namespace: "test", Subject: "thing", Identity: []string{"x", "y"}, Start: "A", Target: "B"}
	at := time.Unix(10000, 0)
	build := func(key []string, rows ...observation.Event) History {
		h, e := BuildFor(d, key, rows, observation.Coverage{}, at)
		if e != nil {
			t.Fatal(e)
		}
		return h
	}
	key := []string{"a:b", "c"}
	id, err := build(key).Subject.Index()
	if err != nil {
		t.Fatal(err)
	}
	e := observation.Event{Object: id, ID: "1", State: "A", Occurred: at, Available: at, Revision: 1}
	if len(build(key, e).IDs) != 1 || len(build([]string{"a", "b:c"}, e).IDs) != 0 {
		t.Fatal("identity mismatch")
	}
}

func TestFreshEntryDoesNotCompleteEarlierRound(t *testing.T) {
	at := time.UnixMicro
	coverage := observation.Coverage{Start: at(0), End: at(50), Available: at(50)}
	for _, domain := range []string{"device", "job"} {
		d := semantic.Definition{Namespace: "test", Subject: domain, Identity: []string{"id"}, Start: "A", Target: "B"}
		event := func(id, state string, tick int64, snapshot bool) observation.Event {
			return observation.Event{ID: id, Object: "X", State: state, Occurred: at(tick), Available: at(tick), Revision: 1, Snapshot: snapshot}
		}
		for _, tc := range []struct {
			name   string
			middle []observation.Event
		}{
			{"new entry", nil},
			{"target snapshot", []observation.Event{event("snapshot", "B", 15, true)}},
			{"late target after snapshot", []observation.Event{event("snapshot", "B", 15, true), event("target", "B", 17, false)}},
		} {
			t.Run(domain+"/"+tc.name, func(t *testing.T) {
				rows := append([]observation.Event{event("start", "A", 10, false)}, tc.middle...)
				rows = append(rows, event("restart", "A", 20, false), event("check", "A", 21, true), event("end", "B", 30, false))
				h, err := Build(d, "X", rows, coverage, at(50))
				if err != nil || len(h.Rounds) != 2 || !h.Rounds[0].Start.Equal(at(10)) || !h.Rounds[0].End.IsZero() {
					t.Fatal(h, err)
				}
				if _, known := h.Elapsed(0); known {
					t.Fatal("invented first end")
				}
				if elapsed, known := h.Elapsed(1); !known || elapsed != 10*time.Microsecond {
					t.Fatal(h)
				}
			})
		}
	}
}
