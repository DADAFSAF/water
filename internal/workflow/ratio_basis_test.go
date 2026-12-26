package workflow

import (
	"slices"
	"testing"
)

func TestRatioUsesActualWindow(t *testing.T) {
	p, data := pairedPlan(), periodData()
	full := measure("full", "sum")
	full.Period = "previous"
	p.Steps = append(p.Steps, full,
		Step{ID: "rate", Op: "ratio", Inputs: []string{"a", "full"}},
		Step{ID: "reverse", Op: "ratio", Inputs: []string{"full", "a"}},
		Step{ID: "same", Op: "ratio", Inputs: []string{"a", "a"}},
		Step{ID: "dependent", Op: "distinct", Requires: "rate"})
	out := runPair(t, p, data)
	if out[8].Value == nil || out[8].Value.RatString() != "1" || out[11].Skipped {
		t.Fatal(out)
	}
	current := data.Periods["current"]
	current.Complete = false
	current.CoveredUntil = instant(8)
	data.Periods["current"] = current
	out = runPair(t, p, data)
	if *out[1].End != 3 || *out[7].End != 5 || out[4].Value.RatString() != "10" || out[10].Value.RatString() != "1" {
		t.Fatal(out)
	}
	for _, r := range out[8:10] {
		if r.Value != nil || r.Reason != "window_mismatch" {
			t.Errorf("mixed windows: %+v", r)
		}
	}
	if !out[11].Skipped || out[11].Reason != "prerequisite_unavailable" {
		t.Fatal(out[11])
	}
}

func TestInvalidBasisOnlySuppliesComparisonEvidence(t *testing.T) {
	p, data := pairedPlan(), periodData()
	p.Steps = append(p.Steps, Step{ID: "rate", Op: "ratio", Inputs: []string{"b", "b"}},
		Step{ID: "positive", Op: "distinct", When: &Condition{Ref: "b", Test: "positive"}},
		Step{ID: "dependent", Op: "distinct", Required: []string{"b"}},
		Step{ID: "independent", Op: "distinct"})
	current := data.Periods["current"]
	current.Metric = "other"
	data.Periods["current"] = current
	out := runPair(t, p, data)
	b := out[2]
	if b.Reason != "basis_mismatch" || b.Value != nil || (b.Measure != nil && b.Measure.Value != nil) {
		t.Errorf("invalid aggregate: %+v", b)
	}
	if out[4].Reason != "incomparable" || out[4].Change.Current == nil || out[4].Change.Current.RatString() != "100" || out[4].Change.Delta != nil || out[5].Contributions != nil {
		t.Fatal(out[4])
	}
	if out[7].Value != nil || out[7].Reason != "operand_unavailable" || !out[8].Skipped || !out[9].Skipped || out[10].Value.RatString() != "2" {
		t.Fatal(out[7:])
	}
}

// One correction loses its role clock, the next restores it at the Unix
// epoch. No query may reuse an earlier aggregate or shift evidence indexes.
func TestRevisionReopensAlignedPeriod(t *testing.T) {
	d, q, _ := fixture()
	p, data := pairedPlan(), periodData()
	full := measure("full", "sum")
	full.Period = "previous"
	p.Steps = append(p.Steps, full,
		Step{ID: "mixed", Op: "ratio", Inputs: []string{"a", "full"}},
		Step{ID: "same", Op: "ratio", Inputs: []string{"a", "a"}})
	current := data.Periods["current"]
	current.Complete, current.CoveredUntil = false, instant(8)
	data.Periods["current"] = current
	gap, fix := row("2", "B", "70"), row("2", "B", "80")
	gap.Entity, gap.Available, gap.Revision, gap.Times["finish"] = "b", instant(21), 2, nil
	fix.Entity, fix.Available, fix.Revision, fix.Times["finish"] = "b", instant(22), 3, instant(0)
	data.Rows = append([]Row{fix, gap}, data.Rows...)
	for _, tc := range []struct {
		cut        int64
		sum, delta string
		rev        int
	}{
		{20, "40", "10", 1}, {21, "", "", 2}, {22, "80", "-30", 3}, {20, "40", "10", 1},
	} {
		q.Cutoff = instant(tc.cut)
		report, err := p.Run(t.Context(), d, q, data)
		if err != nil {
			t.Fatal(err)
		}
		steps := report.Results
		a, change, mixed, same := steps[1], steps[4], steps[8], steps[9]
		if report.Complete || a.Semantics.Cutoff != tc.cut {
			t.Fatal("original scope or cutoff changed")
		}
		if tc.cut == 21 {
			if report.MissingTime != 1 || a.Semantics.CanDerive || !change.Skipped || change.Value != nil ||
				steps[5].Contributions != nil || mixed.Reason != "operand_unavailable" || same.Semantics.Coverage != "incomplete" {
				t.Fatalf("clock gap leaked into derived results: %+v", steps)
			}
			continue
		}
		if report.MissingTime != 0 || !slices.Equal(a.Semantics.RecordRefs, []int{1}) ||
			report.Records[1].Revision != tc.rev || a.Value == nil || a.Value.RatString() != tc.sum ||
			change.Value == nil || change.Value.RatString() != tc.delta || !change.Semantics.CanDerive ||
			mixed.Reason != "window_mismatch" || same.Value == nil || same.Value.RatString() != "1" {
			t.Fatalf("cutoff %d: wrong aligned evidence or result: %+v", tc.cut, steps)
		}
	}
}
