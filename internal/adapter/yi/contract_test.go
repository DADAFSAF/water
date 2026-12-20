package yi

import (
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/DADAFSAF/water/internal/core/observation"
	"github.com/DADAFSAF/water/internal/core/semantic"
	"github.com/DADAFSAF/water/internal/core/timeline"
	"github.com/DADAFSAF/yi/errcode"
	"github.com/DADAFSAF/yi/evolution"
	"github.com/DADAFSAF/yi/temporal"
)

// Use independently confirmed transitions. Rounds and snapshots cannot supply a missing step.
func TestYiObservationReplay(t *testing.T) {
	t.Parallel()
	at := func(us int64) time.Time { return time.UnixMicro(us).UTC() }
	definition := semantic.Definition{Namespace: "test", Subject: "item", Axis: "phase",
		Identity: []string{"key"}, Start: "A", Target: "B"}
	events := []observation.Event{
		{Object: "X", ID: "return", Revision: 1, State: "A", Occurred: at(30), Available: at(40)},
		{Object: "X", ID: "base", Revision: 1, State: "A", Occurred: at(10), Available: at(10)},
		{Object: "X", ID: "enter", Revision: 1, State: "B", Occurred: at(20), Available: at(20)},
	}
	for _, tc := range []struct {
		cut   int64
		ids   []string
		final evolution.StateID
	}{
		{39, []string{"base", "enter"}, "B"},
		{40, []string{"base", "enter", "return"}, "A"},
		{39, []string{"base", "enter"}, "B"},
	} {
		cutoff := at(tc.cut)
		h, err := timeline.Build(definition, "X", events, observation.Coverage{}, cutoff)
		if err != nil || !slices.Equal(h.IDs, tc.ids) {
			t.Fatalf("Water at %d: %v %v", tc.cut, h.IDs, err)
		}
		id, err := h.Subject.Index()
		if err != nil {
			t.Fatal(err)
		}
		step := func(e observation.Event, from evolution.StateID) evolution.Change {
			return evolution.Change{Timing: temporal.Record{ID: e.ID, OccurredAt: e.Occurred,
				AvailableAt: &e.Available}, From: from, To: evolution.StateID(e.State)}
		}
		in := evolution.Input{Key: evolution.TrackKey{ObjectID: id, Track: definition.Axis},
			InitialState: evolution.StateID(events[1].State), Time: temporal.BatchOptions{AsOf: &cutoff},
			Changes: []evolution.Change{step(events[0], "B"), step(events[2], "A")}}
		got, err := evolution.Evolve(in)
		if err != nil || got.FinalState != tc.final || len(got.Applied) != len(tc.ids)-1 {
			t.Fatalf("Yi at %d: %+v %v", tc.cut, got, err)
		}
		for i, c := range got.Applied {
			if c.Timing.ID != tc.ids[i+1] {
				t.Fatalf("unexpected step %d: %v", i, c)
			}
		}
		want := []temporal.Exclusion{}
		if tc.cut < 40 {
			want = append(want, temporal.Exclusion{ID: "return", Reason: temporal.AfterCutoff})
		}
		if !slices.Equal(got.Excluded, want) {
			t.Fatalf("excluded: %v", got.Excluded)
		}
	}
}

func TestYiMissingPredecessor(t *testing.T) {
	t.Parallel()
	in := evolution.Input{Key: evolution.TrackKey{ObjectID: "X", Track: "phase"}, InitialState: "A",
		Changes: []evolution.Change{{Timing: temporal.Record{ID: "return", OccurredAt: time.UnixMicro(30)}, From: "B", To: "A"}}}
	got, err := evolution.Evolve(in)
	var broken *evolution.Error
	if !errors.As(err, &broken) || broken.Code != errcode.BrokenChain || broken.ChangeID != "return" ||
		!reflect.DeepEqual(got, evolution.Result{}) {
		t.Fatalf("missing predecessor: %+v %v", got, err)
	}
}
