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
