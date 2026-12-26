package workflow

import (
	"testing"

	"github.com/DADAFSAF/water/internal/core/metric"
	"github.com/DADAFSAF/water/internal/core/model"
)

func TestBoundDurationAndGaps(t *testing.T) {
	d, q, data := fixture()
	step := Step{ID: "latency", Op: "average", Property: "x", Type: "elapsed", Kind: model.Duration, Unit: "ms"}
	p := Plan{Roles: []string{"finish"}, Steps: []Step{step}}
	for i, v := range []model.Value{{TypeCode: "elapsed", Text: "0", Unit: "ms"}, {TypeCode: "elapsed", Text: "0.2"}, {TypeCode: "elapsed", Null: true}, {}} {
		r := row(string(rune('a'+i)), "", "")
		if i == 3 {
			delete(r.Values, "x")
		} else {
			r.Values["x"] = v
		}
		data.Rows = append(data.Rows, r)
	}
	out, err := p.Run(t.Context(), d, q, data)
	if err != nil || out.Results[0].Measure.Gaps[model.MissingUnit] != 1 {
		t.Fatal(out, err)
	}
	p.Steps[0].BoundUnit = "s"
	for _, strict := range []bool{false, true} {
		q.Strict = strict
		out, err = p.Run(t.Context(), d, q, data)
		if err != nil {
			t.Fatal(err)
		}
		r := out.Results[0]
		if r.Measure.Valid != 2 || r.Measure.Gaps[model.NullValue] != 1 || r.Measure.Gaps[metric.MissingProperty] != 1 || r.Semantics.CanDerive || r.Reason != "incomplete_measure" {
			t.Fatal(r.Measure)
		}
		if strict && r.Value != nil || !strict && (r.Value == nil || r.Value.RatString() != "100") {
			t.Fatal(r)
		}
	}
}

func TestRejectIdentityAndInvalidBoundUnits(t *testing.T) {
	d, _, _ := fixture()
	p := Plan{Roles: []string{"finish"}, Steps: []Step{measure("sum", "sum")}}
	p.Steps[0].Property = "id"
	if p.AcceptsRoot(d) {
		t.Error("summed a subject identity")
	}
	p.Steps[0].Property = "member"
	p.EntityKeys = []string{"site", "member"}
	if p.Valid() {
		t.Error("summed an entity key")
	}
	p.EntityKeys = nil
	p.Steps[0].BoundUnit = "s"
	if p.Valid() {
		t.Error("allowed seconds as kilograms")
	}
	p.Steps[0] = Step{ID: "people", Op: "distinct", BoundUnit: "kg"}
	if p.Valid() {
		t.Error("allowed unit on a count")
	}
}

func TestBoundUnitUsedInDecomposition(t *testing.T) {
	p, data := pairedPlan(), periodData()
	for _, i := range []int{1, 2} {
		p.Steps[i].Kind = model.Duration
		p.Steps[i].Unit = "ms"
		p.Steps[i].BoundUnit = "s"
	}
	for key, b := range data.Periods {
		b.Unit = "ms"
		data.Periods[key] = b
	}
	for i, r := range data.Rows {
		v := r.Values["x"]
		v.Unit = ""
		if i == 0 {
			v.Unit = "ms"
		}
		r.Values["x"] = v
	}
	out := runPair(t, p, data)
	if out[1].Value == nil || out[1].Value.RatString() != "40060" || out[5].Reason != "" || len(out[5].Contributions) != 2 {
		t.Fatal(out[1], out[5])
	}
}
