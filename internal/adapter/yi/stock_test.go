package yi

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/DADAFSAF/yi/errcode"
	"github.com/DADAFSAF/yi/evolution"
	"github.com/DADAFSAF/yi/temporal"
)

// Balances are supplied by the caller. Yi must not repair a stale predecessor.
func TestYiStockChain(t *testing.T) {
	t.Parallel()
	step := func(id string, minute int, from, to evolution.StateID) evolution.Change {
		at := time.Date(2026, 1, 1, 10, minute, 0, 0, time.UTC)
		return evolution.Change{Timing: temporal.Record{ID: id, OccurredAt: at}, From: from, To: to}
	}
	ship := step("ship", 10, "100", "90")
	receive := step("receive", 20, "90", "110")
	in := evolution.Input{Key: evolution.TrackKey{ObjectID: "W1/SKU-17", Track: "stock"}, InitialState: "100",
		Changes: []evolution.Change{receive, ship}}
	before, err := evolution.Evolve(in)
	if err != nil || before.FinalState != "110" || len(before.Applied) != 2 {
		t.Fatal(before, err)
	}
	in.Changes = append(in.Changes, step("loss", 15, "90", "85"))
	got, err := evolution.Evolve(in)
	var broken *evolution.Error
	if !errors.As(err, &broken) || broken.Code != errcode.BrokenChain || broken.ChangeID != "receive" ||
		broken.CurrentState != "85" || broken.RequiredState != "90" || !reflect.DeepEqual(got, evolution.Result{}) {
		t.Fatalf("stale balance accepted: %+v %v", got, err)
	}
	in.Changes[0] = step("receive", 20, "85", "105")
	after, err := evolution.Evolve(in)
	if err != nil || after.FinalState != "105" || len(after.Applied) != 3 || after.Applied[1].Timing.ID != "loss" ||
		before.Applied[1].To != "110" {
		t.Fatal(before, after, err)
	}
}
