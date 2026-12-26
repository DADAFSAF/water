package workflow

import (
	"slices"
	"testing"

	"github.com/DADAFSAF/water/internal/core/observation"
)

func TestEvidenceCheckedOnlyOnExecutedBranch(t *testing.T) {
	d, q, data := fixture()
	data.Rows = []Row{row("x", "A", "0")}
	p := Plan{Roles: []string{"finish"}, Steps: []Step{
		measure("amount", "sum"),
		{ID: "history", Op: "timeline", Stop: true, When: &Condition{Ref: "amount", Test: "positive"}},
		{ID: "population", Op: "distinct"},
	}}
	out, err := p.Run(t.Context(), d, q, data)
	if err != nil {
		t.Fatal(err)
	}
	skipped := out.Results[1]
	if skipped.Reason != "condition_false" || !skipped.Skipped || skipped.Semantics.Coverage != "unknown" || out.Results[2].Value.RatString() != "1" {
		t.Fatal(out)
	}
	data.Rows = []Row{row("x", "A", "1")}
	if _, err = p.Run(t.Context(), d, q, data); err == nil {
		t.Error("executed timeline accepted omitted events")
	}
	data.Events = []observation.Event{}
	out, err = p.Run(t.Context(), d, q, data)
	if err != nil || out.Results[1].Reason != "no_visible_events" || out.Results[2].Reason != "stopped" {
		t.Fatal(out, err)
	}
}

func TestStopBeforeUnrequestedEvidence(t *testing.T) {
	d, q, data := fixture()
	data.Rows = []Row{row("x", "A", "0")}
	p := Plan{Roles: []string{"finish"}, Steps: []Step{
		measure("amount", "sum"),
		{ID: "rate", Op: "ratio", Inputs: []string{"amount", "amount"}, Stop: true},
		{ID: "history", Op: "timeline"},
	}}
	out, err := p.Run(t.Context(), d, q, data)
	if err != nil {
		t.Fatal(err)
	}
	rate, last := out.Results[1], out.Results[2]
	if rate.Reason != "zero_denominator" || rate.Semantics.Coverage != "complete" || rate.Semantics.CanDerive || last.Reason != "stopped" || last.History != nil || last.Semantics.Available {
		t.Fatal(out)
	}
}

func TestMissingConditionSelectsFallback(t *testing.T) {
	d, q, data := fixture()
	p := Plan{Roles: []string{"finish"}, Steps: []Step{
		{ID: "history", Op: "timeline"},
		{ID: "fallback", Op: "distinct", When: &Condition{Ref: "history", Test: "missing"}},
		{ID: "dependent", Op: "distinct", Requires: "history"},
	}}
	out, err := p.Run(t.Context(), d, q, data)
	if err != nil {
		t.Fatal(err)
	}
	a, b, c := out.Results[0], out.Results[1], out.Results[2]
	if out.Complete || a.Reason != "missing_evidence" || a.Semantics.Available || b.Value == nil || b.Value.Sign() != 0 || !slices.Equal(b.Used, []string{"history"}) || c.Reason != "prerequisite_unavailable" {
		t.Fatal(out)
	}
	p.Steps = p.Steps[:2]
	out, err = p.Run(t.Context(), d, q, data)
	if err != nil || out.Results[0].Reason != "missing_evidence" || out.Results[1].Value == nil {
		t.Fatal(out, err)
	}
}

func TestPrimaryStateCollectionRequiredOnlyWhenExecuted(t *testing.T) {
	d, q, data := fixture()
	data.PrimaryFactsMissing = true
	data.Facts = []observation.Fact{}
	data.Rows = []Row{row("x", "A", "0")}
	p := Plan{Roles: []string{"finish"}, StateSources: []string{"second"}, Steps: []Step{
		measure("amount", "sum"),
		{ID: "status", Op: "state", Property: "status", Kind: "text", Type: "label", When: &Condition{Ref: "amount", Test: "positive"}},
	}}
	got, err := p.Run(t.Context(), d, q, data)
	if err != nil || got.Complete || got.Results[1].Reason != "condition_false" || got.Results[1].State != nil {
		t.Fatal(err, got)
	}
	data.Rows = []Row{row("x", "A", "1")}
	if _, err = p.Run(t.Context(), d, q, data); err == nil {
		t.Fatal("standalone state requires primary facts")
	}
	p.Steps = append(p.Steps, Step{ID: "check", Op: "distinct", Required: []string{"status"}})
	got, err = p.Run(t.Context(), d, q, data)
	if err != nil || got.Complete || got.Results[1].Reason != "missing_evidence" || got.Results[2].Reason != "prerequisite_unavailable" {
		t.Fatal(err, got)
	}
	data.PrimaryFactsMissing = false
	got, err = p.Run(t.Context(), d, q, data)
	if err != nil || !got.Complete || got.Results[1].Reason != "state_unknown" {
		t.Fatal(err, got)
	}
}
