package yi

import (
	"testing"
	"time"

	"github.com/DADAFSAF/yi/evolution"
	"github.com/DADAFSAF/yi/temporal"
)

// These are confirmed transitions, independent of the corrected observation fixture.
func TestYiThreeStateIDs(t *testing.T) {
	t.Parallel()
	step := func(id string, us int64, from, to evolution.StateID) evolution.Change {
		return evolution.Change{Timing: temporal.Record{ID: id, OccurredAt: time.UnixMicro(us).UTC()}, From: from, To: to}
	}
	got, err := evolution.Evolve(evolution.Input{
		Key:          evolution.TrackKey{ObjectID: "SKU-17", Track: "price"},
		InitialState: "10000",
		Changes:      []evolution.Change{step("adjust", 20, "8000", "7999"), step("sale", 10, "10000", "8000")},
	})
	if err != nil || got.FinalState != "7999" || len(got.Applied) != 2 ||
		got.Applied[0].Timing.ID != "sale" || got.Applied[1].Timing.ID != "adjust" {
		t.Fatalf("unexpected three-state replay: %+v %v", got, err)
	}
}
