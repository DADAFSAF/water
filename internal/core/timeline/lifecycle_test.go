package timeline_test

import (
	"encoding/json"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/DADAFSAF/water/internal/core/observation"
	"github.com/DADAFSAF/water/internal/core/semantic"
	"github.com/DADAFSAF/water/internal/core/timeline"
)

func TestLifecycleAsOf(t *testing.T) {
	read := func(name string) []byte {
		b, e := os.ReadFile("../../../testdata/lifecycle/" + name)
		if e != nil {
			t.Fatal(e)
		}
		return b
	}
	d, err := semantic.Parse(read("definition.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var events []observation.Event
	var c observation.Coverage
	var cases []struct {
		At      time.Time
		IDs     []string
		Seconds *int
	}
	for file, dst := range map[string]any{"observations": &events, "coverage": &c, "expected": &cases} {
		if e := json.Unmarshal(read(file+".json"), dst); e != nil {
			t.Fatal(e)
		}
	}
	if len(cases) != 4 {
		t.Fatal("expected four cases")
	}
	for _, w := range cases {
		t.Run(w.At.Format("15-04"), func(t *testing.T) {
			r, e := timeline.Build(d, "X", events, c, w.At)
			if e != nil {
				t.Fatal(e)
			}
			if !slices.Equal(r.IDs, w.IDs) {
				t.Fatal(r.IDs)
			}
			elapsed, ok := r.Elapsed(0)
			if ok != (w.Seconds != nil) || ok && elapsed != time.Duration(*w.Seconds)*time.Second {
				t.Fatalf("elapsed=%v known=%v", elapsed, ok)
			}
			if r.Coverage.Available.IsZero() != w.At.Before(c.Available) {
				t.Fatal("wrong coverage snapshot")
			}
		})
	}
	at := cases[2].At
	check := func(es []observation.Event, coverage observation.Coverage, want time.Duration, known bool) {
		t.Helper()
		h, err := timeline.Build(d, "X", es, coverage, at)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(h.IDs, []string{"E1", "E2"}) {
			t.Fatalf("lost evidence: %v", h.IDs)
		}
		if got, ok := h.Elapsed(0); got != want || ok != known {
			t.Fatalf("elapsed=%v known=%v", got, ok)
		}
	}
	check(append(events, events[0]), c, 40*time.Minute, true)
	check(events, observation.Coverage{}, 0, false)
	v := events[0]
	v.Occurred = v.Occurred.Add(-10 * time.Minute)
	check([]observation.Event{events[1], v}, c, 30*time.Minute, true)
	if _, err := timeline.Build(d, "X", append(events, v), c, at); err == nil {
		t.Fatal("conflict")
	}
	v.Occurred = events[1].Occurred
	check([]observation.Event{events[1], v}, c, 0, true)
	v = events[1]
	v.Snapshot = true
	check([]observation.Event{v, events[0]}, c, 0, false)
}
