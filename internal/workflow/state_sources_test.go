package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/DADAFSAF/water/internal/core/model"
	"github.com/DADAFSAF/water/internal/core/observation"
)

func stateSample(src, id, text string, at int64) observation.Fact {
	f := fact(src)
	f.ID = id
	f.Value = &model.Value{TypeCode: "label", Text: text}
	f.Occurred = time.UnixMicro(at)
	return f
}

func TestStateMergeChronology(t *testing.T) {
	d, q, data := fixture()
	data.Facts = []observation.Fact{stateSample("main", "primary", "off", 8)}
	p := Plan{Roles: []string{"finish"}, StateSources: []string{"z", "a"}, Steps: []Step{
		{ID: "s", Op: "state", Type: "label", Kind: "text", Property: "status", Authority: "a"},
	}}
	a := Snapshot{Complete: confirmed(true), Facts: []observation.Fact{
		stateSample("a", "x", "off", 7), stateSample("a", "old", "old", 1), stateSample("a", "b", "on", 7),
	}}
	z := Snapshot{Complete: confirmed(true), Facts: []observation.Fact{stateSample("z", "first", "on", 2)}}
	for _, order := range [][]string{{"a", "z"}, {"z", "a"}} {
		t.Run(order[0], func(t *testing.T) {
			t.Parallel()
			prepared, err := p.PrepareStates(t.Context(), d, q, data, "main")
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			if err = prepared.Add(ctx, "a", a); !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
			if err = prepared.Add(t.Context(), "unbound", a); err == nil {
				t.Fatal("undeclared dataset")
			}
			for _, src := range order {
				batch := z
				if src == "a" {
					batch = a
				}
				if err = prepared.Add(t.Context(), src, batch); err != nil {
					t.Fatal(err)
				}
				if err = prepared.Add(t.Context(), src, batch); err == nil {
					t.Fatal("duplicate dataset")
				}
			}
			result, err := prepared.Run(t.Context())
			if err != nil || !result.Complete {
				t.Fatal(result, err)
			}
			s := result.Results[0].State
			if !s.Conflict || s.Value != nil || s.AuthorityUsed != "" || len(s.Evidence) != 4 {
				t.Fatal(s)
			}
			for i, id := range []string{"first", "b", "x", "primary"} {
				if s.Evidence[i].ID != id {
					t.Fatal(s.Evidence)
				}
			}
			s.Evidence[1].Value.Text = "mutated"
			if a.Facts[2].Value.Text != "on" {
				t.Fatal("evidence changed source")
			}
		})
	}
}

func TestStateEvidenceIsolation(t *testing.T) {
	d, q, data := fixture()
	data.Facts = []observation.Fact{stateSample("main", "a", "off", 1)}
	p := Plan{Roles: []string{"finish"}, StateSources: []string{"extra"}, Steps: []Step{
		{ID: "selected", Op: "state", Type: "label", Kind: "text", Property: "status", Authority: "extra"},
		{ID: "alternative", Op: "state", Type: "label", Kind: "text", Property: "status", Authority: "main"},
	}}
	prepared, err := p.PrepareStates(t.Context(), d, q, data, "main")
	if err != nil {
		t.Fatal(err)
	}
	extra := Snapshot{Complete: confirmed(true), Facts: []observation.Fact{stateSample("extra", "b", "on", 2)}}
	if err = prepared.Add(t.Context(), "extra", extra); err != nil {
		t.Fatal(err)
	}
	first, err := prepared.Run(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	first.Results[0].State.Evidence[1].Value.Text = "changed"
	first.Results[0].State.Evidence[1].Subject.Key[0].Value = "wrong"
	peer := first.Results[1].State.Evidence[1]
	if peer.Value.Text != "on" || peer.Subject.Key[0].Value != "G" {
		t.Error("mutation reached another step")
	}
	again, err := prepared.Run(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	state := again.Results[0].State
	if state.Value.Text != "on" || state.Evidence[1].Subject.Key[0].Value != "G" {
		t.Error("mutation reached replay")
	}
}

// Reusing a prepared query must not expose mutable report data to later runs.
func TestPreparedReportIsolation(t *testing.T) {
	d, q, _ := fixture()
	p, data := scopedFixture()
	p.StateSources = []string{"extra"}
	p.Steps = append(p.Steps, Step{ID: "status", Op: "state", Property: "status", Type: "label", Kind: "text"})
	data.Facts = []observation.Fact{stateSample("main", "m", "ok", 1)}
	prepared, err := p.PrepareStates(t.Context(), d, q, data, "main")
	if err != nil {
		t.Fatal(err)
	}
	if err = prepared.Add(t.Context(), "extra", Snapshot{Complete: confirmed(true), Facts: []observation.Fact{}}); err != nil {
		t.Fatal(err)
	}
	first, err := prepared.Run(t.Context())
	if err != nil || first.Results[2].Value.RatString() != "3" {
		t.Fatal(err)
	}
	want, err := json.Marshal(first)
	if err != nil {
		t.Fatal(err)
	}
	first.Subject.Key[0].Value = "foreign"
	*first.Request.Cutoff = 0
	first.StateSources[0] = "other"
	*first.Records[0].Times["finish"] = 100
	*first.Records[1].Total = "other"
	delete(first.Records[0].Values, "x")
	first.Path[0].Match.Links[0].Target.Key[0].Value = "other"
	first.Path[0].To.Key[0].Value = "other"
	again, err := prepared.Run(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	got, err := json.Marshal(again)
	if err != nil || string(got) != string(want) {
		t.Fatal("editing report changed the next calculation", err)
	}
}

func TestPreparedPeriodIsolation(t *testing.T) {
	d, q, _ := fixture()
	p, data := pairedPlan(), periodData()
	b := data.Periods["current"]
	b.Complete, b.CoveredUntil = false, instant(8)
	data.Periods["current"] = b
	p.StateSources = []string{"extra"}
	p.Steps = append(p.Steps, Step{ID: "status", Op: "state", Property: "status", Type: "label", Kind: "text"})
	data.Facts = []observation.Fact{}
	prepared, err := p.PrepareStates(t.Context(), d, q, data, "main")
	if err != nil {
		t.Fatal(err)
	}
	if err = prepared.Add(t.Context(), "extra", Snapshot{Complete: confirmed(true), Facts: []observation.Fact{}}); err != nil {
		t.Fatal(err)
	}
	first, err := prepared.Run(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	*first.Results[2].Semantics.Basis.CoveredUntil = 0
	if *first.Results[4].Change.After.CoveredUntil != 8 {
		t.Error("comparison shares the input watermark")
	}
	first.Results[2].Value.SetInt64(0)
	if first.Results[4].Change.Current.RatString() != "50" {
		t.Error("comparison shares the input value")
	}
	again, err := prepared.Run(t.Context())
	if err != nil || *again.Results[2].Semantics.Basis.CoveredUntil != 8 {
		t.Error("replay lost the watermark", err)
	}
}
