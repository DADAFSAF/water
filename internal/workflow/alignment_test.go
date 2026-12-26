package workflow

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/DADAFSAF/water/internal/source"
)

func TestCommonCoveredPeriod(t *testing.T) {
	d, q, _ := fixture()
	p, data := pairedPlan(), periodData()
	p.TimeZone = "Asia/Shanghai"
	for name, basis := range data.Periods {
		basis.Zone = p.TimeZone
		if name == "current" {
			basis.Complete = false
			basis.CoveredUntil = instant(8)
		}
		data.Periods[name] = basis
	}
	report, err := p.Run(t.Context(), d, q, data)
	if err != nil {
		t.Fatal(err)
	}
	r := report.Results
	if report.Complete || *r[1].End != 3 || *r[2].End != 8 || r[1].Value.RatString() != "40" || r[2].Value.RatString() != "50" || r[4].Value.RatString() != "10" || len(r[5].Contributions) != 2 || data.Periods["current"].Complete {
		t.Fatal(report)
	}
	q.Strict = true
	strict, err := p.Run(t.Context(), d, q, data)
	if err != nil || strict.Results[4].Value != nil || *strict.Results[1].End != 5 {
		t.Fatal(strict, err)
	}
	q.Strict = false
	b := data.Periods["current"]
	b.CoveredUntil = instant(11)
	data.Periods["current"] = b
	if _, err = p.Run(t.Context(), d, q, data); err == nil {
		t.Fatal("out-of-window coverage")
	}
}

func TestPublishedMetricCapabilities(t *testing.T) {
	p := pairedPlan()
	p.Metrics = []MetricCapability{{Property: "x", Additive: true, Operations: []string{"sum", "compare", "decompose"}}}
	if !p.Valid() {
		t.Fatal("declared additive metric rejected")
	}
	for _, ops := range [][]string{{"sum", "compare"}, {"sum", "decompose"}, {"average"}, {"sum", "sum", "compare", "decompose"}} {
		p.Metrics[0].Operations = ops
		if p.Valid() {
			t.Fatal(ops)
		}
	}
	p.Metrics[0].Operations = []string{"sum", "compare", "decompose"}
	p.Metrics[0].Additive = false
	if p.Valid() {
		t.Fatal("non-additive decomposition allowed")
	}
	p.Steps = []Step{measure("a", "average")}
	p.Metrics[0].Operations = []string{"average"}
	if !p.Valid() {
		t.Fatal("explicit average rejected")
	}
	p.TimeZone = "Local"
	if p.Valid() {
		t.Fatal("host dependent zone")
	}
}

func TestMetricDeclarationCannotBeSilentlyRelaxed(t *testing.T) {
	for _, raw := range []string{`null`, `[]`, `[{"property":"x","operations":["sum"]}]`, `[{"property":"x","operations":["average"],"additive":true,"unknown":1}]`} {
		var c MetricCapabilities
		if err := json.Unmarshal([]byte(raw), &c); err == nil {
			t.Fatal(raw)
		}
	}
	plan := Plan{Roles: []string{"finish"}, Metrics: MetricCapabilities{{Property: "x", Additive: true, Operations: []string{"sum", "average", "ratio"}}},
		Steps: []Step{measure("a", "sum"), measure("b", "average"), {ID: "rate", Op: "ratio", Inputs: []string{"a", "b"}}}}
	if plan.Valid() {
		t.Fatal("ratio of pre-averaged values")
	}
	plan.Steps[1] = measure("b", "sum")
	if !plan.Valid() {
		t.Fatal("declared totals")
	}
	plan.Metrics[0].Operations = []string{"sum"}
	if plan.Valid() {
		t.Fatal("undeclared ratio")
	}
}

func TestIndependentPeriodScope(t *testing.T) {
	d, q, _ := fixture()
	p, data := pairedPlan(), periodData()
	b := data.Periods["current"]
	b.Complete = false
	b.CoveredUntil = instant(8)
	data.Periods["current"] = b
	extra := measure("extra", "sum")
	extra.Period = "previous"
	p.Steps = append(p.Steps, extra)
	r, err := p.Run(t.Context(), d, q, data)
	if err != nil {
		t.Fatal(err)
	}
	x := r.Results[7]
	if *x.End != 5 || x.Value.RatString() != "100" || *r.Results[1].End != 3 {
		t.Errorf("independent sum %v through %d", x.Value, *x.End)
	}
	p.Steps = []Step{p.Steps[2]}
	b.Complete = true
	data.Periods["current"] = b
	q.Strict = true
	if _, err = p.Run(t.Context(), d, q, data); err == nil {
		t.Error("contradictory standalone watermark accepted")
	}
}

func TestComparisonUnaffectedByIndependentGap(t *testing.T) {
	d, q, _ := fixture()
	p, data := pairedPlan(), periodData()
	b := data.Periods["current"]
	b.Complete = false
	b.CoveredUntil = instant(8)
	data.Periods["current"] = b
	extra := measure("extra", "sum")
	extra.Period = "current"
	p.Steps = append(p.Steps, extra)
	r, err := p.Run(t.Context(), d, q, data)
	if err != nil || r.Complete || r.Results[4].Value == nil || r.Results[4].Value.RatString() != "10" || r.Results[7].Reason != "incomplete_period" || *r.Results[7].End != 10 {
		t.Fatal(r, err)
	}
}
func TestOnlyReferencedPeriodsValidateWatermarks(t *testing.T) {
	d, q, _ := fixture()
	for i, name := range []string{"previous", "current"} {
		p, data := pairedPlan(), periodData()
		b := data.Periods[name]
		b.CoveredUntil = instant(11)
		data.Periods[name] = b
		used := p.Steps[i+1]
		p.Steps = []Step{p.Steps[2-i]}
		r, err := p.Run(t.Context(), d, q, data)
		if err != nil || !r.Complete || !r.Results[0].Semantics.CanDerive {
			t.Fatal(name, r, err)
		}
		p.Steps = []Step{used}
		if _, err := p.Run(t.Context(), d, q, data); err == nil {
			t.Fatal("accepted invalid watermark", name)
		}
		p.Steps = []Step{{ID: "users", Op: "distinct"}}
		if r, err := p.Run(t.Context(), d, q, data); err != nil || !r.Complete {
			t.Fatal(name, r, err)
		}
	}
}

func TestStandaloneBasis(t *testing.T) {
	d, q, _ := fixture()
	p, data := pairedPlan(), periodData()
	p.Steps = p.Steps[2:3]
	base := data.Periods["current"]
	for _, field := range []string{"metric", "zone", "unit", "role", "dedup", "maturity"} {
		b := base
		switch field {
		case "metric":
			b.Metric = "other"
		case "zone":
			b.Zone = "Local"
		case "unit":
			b.Unit = "cm"
		case "role":
			b.Anchor = "start"
		case "dedup":
			b.Dedup = "all"
		case "maturity":
			b.Maturity = "partial"
		}
		data.Periods["current"] = b
		r, err := p.Run(t.Context(), d, q, data)
		if err != nil || r.Complete || r.Results[0].Value != nil || r.Results[0].Reason != "basis_mismatch" {
			t.Fatal(field, r, err)
		}
	}
}
func TestStrictDistinctGroups(t *testing.T) {
	d, q, data := fixture()
	data.Complete = confirmed(false)
	data.Rows = []Row{row("1", "A", "1")}
	p := Plan{Roles: []string{"finish"}, Steps: []Step{{ID: "n", Op: "distinct"}}}
	for _, strict := range []bool{true, false} {
		q.Strict = strict
		r, err := p.Run(t.Context(), d, q, data)
		if err != nil || (len(r.Results[0].Groups) == 0) != strict || (r.Results[0].Value == nil) != strict || len(r.Records) != 1 {
			t.Fatal(r, err)
		}
	}
}
func TestRequiresMissingEvidence(t *testing.T) {
	p := pairedPlan()
	p.Steps[4].Optional = nil
	p.Steps[4].Requires = "event"
	out := runPair(t, p, periodData())
	if out[3].Reason != "missing_evidence" || out[4].Reason != "prerequisite_unavailable" || out[1].Value == nil {
		t.Fatal(out)
	}
}

func TestWatermarkAtKnowledgeCutoff(t *testing.T) {
	d, q, _ := fixture()
	for i, name := range []string{"previous", "current"} {
		p, data := pairedPlan(), periodData()
		p.Steps = []Step{p.Steps[i+1]}
		end := int64(5 * (i + 1))
		b := data.Periods[name]
		b.CoveredUntil = instant(end)
		data.Periods[name] = b
		for _, cut := range []int64{end, end - 1, end} {
			q.Cutoff = instant(cut)
			got, err := p.Run(t.Context(), d, q, data)
			if cut == end {
				if err != nil || len(got.Results) != 1 {
					t.Fatalf("%s accepted boundary: %v", name, err)
				}
				continue
			}
			var drift *source.FieldDrift
			if !errors.As(err, &drift) || drift.Field != "periods."+name+".covered_until_us" || len(got.Results) > 0 {
				t.Fatalf("%s after cutoff: %v", name, err)
			}
		}
	}
}
