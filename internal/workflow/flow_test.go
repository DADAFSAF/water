package workflow

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/DADAFSAF/water/internal/core/analysis"
)

func pairedPlan() Plan {
	a, b := measure("a", "sum"), measure("b", "sum")
	a.Period, b.Period = "previous", "current"
	return Plan{Roles: []string{"finish"}, Steps: []Step{
		{ID: "check", Op: "coverage"}, a, b,
		{ID: "event", Op: "timeline"},
		{ID: "delta", Op: "compare", Inputs: []string{"a", "b"}, Required: []string{"check"}, Optional: []string{"event"}},
		{ID: "parts", Op: "decompose", Inputs: []string{"delta"}},
		{ID: "up", Op: "distinct", When: &Condition{Ref: "delta", Test: "positive"}},
	}}
}

func periodData() Snapshot {
	_, _, data := fixture()
	basis := analysis.Period{Metric: "x", Version: "v1", Unit: "kg", Grain: "row", Members: "fixed", Identity: "id", Dedup: "latest_revision", Dimension: "group", Anchor: "finish", Zone: "UTC", Maturity: "final", Complete: true, Additive: true}
	data.Periods = map[string]analysis.Period{"previous": basis, "current": basis}
	data.Rows = []Row{row("1", "A", "60"), row("2", "B", "40"), row("3", "A", "50"), row("4", "B", "50")}
	data.Rows[0].Times["finish"] = instant(4)
	data.Rows[1].Times["finish"] = instant(0)
	data.Rows[2].Times["finish"] = instant(5)
	data.Rows[1].Entity = "b"
	data.Rows[3].Entity = "b"
	return data
}

func runPair(t *testing.T, p Plan, data Snapshot) []Result {
	t.Helper()
	d, q, _ := fixture()
	report, err := p.Run(t.Context(), d, q, data)
	if err != nil {
		t.Fatal(err)
	}
	return report.Results
}

func TestZeroNetChange(t *testing.T) {
	out := runPair(t, pairedPlan(), periodData())
	c := out[5].Contributions
	if len(c) != 2 || c["A"].Delta.RatString() != "-10" || c["B"].Delta.RatString() != "10" || c["A"].Share != nil || c["B"].Share != nil {
		t.Fatal(out)
	}
	if !out[6].Skipped || out[6].Reason != "condition_false" || len(out[4].Missing) != 1 || out[4].Missing[0] != "event" {
		t.Fatal(out)
	}
}

func TestPublishedScaleAndBasis(t *testing.T) {
	p, data := pairedPlan(), periodData()
	b := data.Periods["current"]
	b.Version = "v2"
	data.Periods["current"] = b
	result := runPair(t, p, data)
	if result[4].Value != nil || result[4].Change.Previous.RatString() != "100" || !result[5].Skipped {
		t.Fatal(result)
	}
	p.Steps[4].Rule = &analysis.Conversion{Version: "rule1", Metric: "x", From: "v1", To: "v2", Grain: "row", Numerator: 1, Denominator: 2}
	out := runPair(t, p, data)
	c := out[4].Change
	if c.Converted.RatString() != "50" || c.Delta.RatString() != "50" || c.Percent.RatString() != "100" || out[5].Contributions["A"].Share.RatString() != "2/5" || out[6].Skipped {
		t.Fatal(out)
	}
	for _, field := range []string{"members", "grain", "maturity", "missing"} {
		alt := b
		switch field {
		case "members":
			alt.Members = "closing"
		case "grain":
			alt.Grain = "subject"
		case "maturity":
			alt.Maturity = "partial"
		case "missing":
			alt.Dimension = ""
		}
		data.Periods["current"] = alt
		out = runPair(t, p, data)
		if out[4].Value != nil || !out[5].Skipped || out[4].Change.Current == nil || out[4].Change.Applied != nil || out[4].Change.Converted != nil {
			t.Fatal(field, out)
		}
	}
}

func TestInvalidPartitionsAndBranches(t *testing.T) {
	for _, want := range []string{"overlapping_groups", "unassigned_group", "non_additive"} {
		data := periodData()
		switch want {
		case "overlapping_groups":
			data.Rows[1].Entity = "a"
		case "unassigned_group":
			data.Rows[0].Group = ""
		case "non_additive":
			b := data.Periods["current"]
			b.Additive = false
			data.Periods["current"] = b
		}
		out := runPair(t, pairedPlan(), data)
		if out[5].Reason != want || out[5].Contributions != nil || out[4].Value == nil {
			t.Fatal(want, out)
		}
	}
	p := pairedPlan()
	p.Steps[5].Required = []string{"event"}
	out := runPair(t, p, periodData())
	if !out[5].Skipped || out[4].Value == nil {
		t.Fatal(out)
	}
	p.Steps[5].Required = []string{"up"}
	if p.Valid() {
		t.Fatal("forward reference")
	}
	p = pairedPlan()
	p.Steps[5].Inputs = []string{"a"}
	if p.Valid() {
		t.Fatal("decomposition without comparison")
	}
	data := periodData()
	data.Complete = confirmed(false)
	out = runPair(t, pairedPlan(), data)
	if !out[4].Skipped || !out[5].Skipped || out[1].Value == nil {
		t.Fatal(out)
	}
}

func TestPeriodCoverageAndEvidenceRoles(t *testing.T) {
	p, data := pairedPlan(), periodData()
	d, q, _ := fixture()
	b := data.Periods["current"]
	b.Complete = false
	data.Periods["current"] = b
	for _, strict := range []bool{false, true} {
		q.Strict = strict
		report, err := p.Run(t.Context(), d, q, data)
		if err != nil {
			t.Fatal(err)
		}
		steps := report.Results
		if report.Complete || steps[0].Reason != "incomplete_coverage" || steps[2].Measure.Complete || steps[2].Measure.Expected != nil || !steps[4].Skipped {
			t.Fatal(report)
		}
		if steps[1].Value == nil || (steps[2].Value == nil) != strict {
			t.Fatal(steps)
		}
	}
	p.Steps[4].Optional = []string{"a"}
	if p.Valid() {
		t.Fatal("numeric operand marked optional")
	}
	p.Steps[4].Optional = []string{"event"}
	p.Steps[4].Requires = "event"
	if p.Valid() {
		t.Fatal("conflicting evidence roles")
	}
}

func TestOptionalRowsCannotBecomeConfirmedZero(t *testing.T) {
	d, q, data := fixture()
	data.Rows = nil
	p := Plan{Roles: []string{"finish"}, Steps: []Step{{ID: "n", Op: "distinct"}, {ID: "status", Op: "coverage", Optional: []string{"n"}}}}
	report, err := p.Run(t.Context(), d, q, data)
	if err != nil || report.Results[0].Value != nil || report.Results[0].Reason != "missing_evidence" || len(report.Results[1].Missing) != 1 {
		t.Fatal(report, err)
	}
}

func TestDimensionlessComparison(t *testing.T) {
	p, data := pairedPlan(), periodData()
	for _, i := range []int{1, 2} {
		p.Steps[i].Unit = ""
		key := p.Steps[i].Period
		b := data.Periods[key]
		b.Unit = ""
		data.Periods[key] = b
	}
	for _, r := range data.Rows {
		v := r.Values["x"]
		v.Unit = ""
		r.Values["x"] = v
	}
	out := runPair(t, p, data)
	if out[4].Value == nil || out[4].Value.Sign() != 0 || len(out[5].Contributions) != 2 {
		t.Fatal(out)
	}
	raw, err := json.Marshal(data.Periods["previous"])
	if err != nil {
		t.Fatal(err)
	}
	for _, replacement := range []string{`"unit":null,`, ""} {
		input := bytes.Replace(raw, []byte(`"unit":"",`), []byte(replacement), 1)
		for pass := 0; pass < 2; pass++ {
			var missing analysis.Period
			if err = json.Unmarshal(input, &missing); err != nil {
				t.Fatal(err)
			}
			data.Periods["previous"] = missing
			standalone := p
			standalone.Steps = p.Steps[1:2]
			if got := runPair(t, standalone, data)[0]; got.Value != nil || got.Reason != "basis_mismatch" {
				t.Fatal(got)
			}
			failed := runPair(t, p, data)
			if failed[4].Value != nil || !failed[5].Skipped {
				t.Fatal(failed)
			}
			input, err = json.Marshal(failed[4].Change.Before)
			if err != nil || !bytes.Contains(input, []byte(`"unit":null`)) {
				t.Fatalf("unit lost: %s, %v", input, err)
			}
		}
	}
}
