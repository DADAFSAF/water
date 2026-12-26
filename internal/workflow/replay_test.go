package workflow

import (
	"context"
	"errors"
	"testing"

	"github.com/DADAFSAF/water/internal/core/observation"
)

func TestReturnedEvidenceCannotRewriteReplay(t *testing.T) {
	d, q, _ := fixture()
	d.Identity = []string{"site", "id"}
	q.Object, q.Key = "", pair("01", "g")
	p, data := pairedPlan(), periodData()
	p.EntityKeys = d.Identity
	data.Events = []observation.Event{}
	for i := range data.Rows {
		r := &data.Rows[i]
		r.Key = pair("01", "g")
		r.EntityKey = pair("site", r.Entity)
		r.Entity = ""
	}
	before := data.Periods["previous"]
	before.CoveredUntil = instant(5)
	data.Periods["previous"] = before
	first, err := p.Run(t.Context(), d, q, data)
	if err != nil {
		t.Fatal(err)
	}
	*first.Request.Cutoff = 0
	first.Subject.Key[0].Value = "edited"
	*first.Records[0].Times["finish"] = 99
	*first.Records[0].Available = 90
	first.Records[0].Key[0].Value = "edited"
	first.Records[0].EntityKey[1].Value = "edited"
	*first.Results[1].Semantics.Basis.CoveredUntil = 0
	first.Results[4].Step.Inputs[0] = "other"
	if *q.Cutoff != 20 || q.Key[0].Value != "01" {
		t.Error("request mutated")
	}
	r := data.Rows[0]
	if *r.Available != 10 || *r.Times["finish"] != 4 || r.Key[0].Value != "01" || r.EntityKey[1].Value != "a" {
		t.Error("snapshot mutated")
	}
	if *before.CoveredUntil != 5 || p.Steps[4].Inputs[0] != "a" {
		t.Error("basis or definition mutated")
	}
	replay, err := p.Run(t.Context(), d, q, data)
	if err != nil || replay.Results[1].Value.RatString() != "100" || replay.Results[4].Change.Delta.Sign() != 0 {
		t.Fatal(replay, err)
	}
}

func TestCancellationBeforeRevisionSelection(t *testing.T) {
	d, q, data := fixture()
	p := Plan{Roles: []string{"finish"}, Steps: []Step{measure("total", "sum")}}
	data.Rows = []Row{{}}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	got, err := p.Run(ctx, d, q, data)
	if !errors.Is(err, context.Canceled) || len(got.Results) != 0 {
		t.Fatal(got, err)
	}
}
