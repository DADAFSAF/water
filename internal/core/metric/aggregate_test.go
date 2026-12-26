package metric

import (
	"reflect"
	"testing"

	"github.com/DADAFSAF/water/internal/core/model"
)

func sample(v model.Value) model.Thing {
	return model.Thing{Properties: map[string]model.Value{"v": v}}
}

func durationMeasure() Measure {
	return Measure{Property: "v", Type: model.Scalar{Code: "elapsed", Kind: model.Duration, Unit: "ms"}, Allowed: []Operation{Average}}
}

func TestDurationCoverage(t *testing.T) {
	expected := 4
	p := Population{Scope: "A-D", Expected: &expected, Samples: []model.Thing{
		sample(model.Value{TypeCode: "elapsed", Text: "0", Unit: "ms"}),
		sample(model.Value{TypeCode: "elapsed", Text: "0.2", Unit: "s"}),
		sample(model.Value{TypeCode: "elapsed", Null: true}), {},
	}}
	m := durationMeasure()
	for _, tc := range []struct{ request, definition bool }{{false, false}, {true, false}, {false, true}} {
		m.RequireComplete = tc.definition
		r, err := m.Aggregate(p, Average, tc.request)
		if err != nil {
			t.Fatal(err)
		}
		if r.Unit != "ms" || r.Scope != "A-D" || r.Valid != 2 || r.Complete || r.Expected == nil || *r.Expected != 4 ||
			!reflect.DeepEqual(r.Gaps, map[model.Gap]int{MissingProperty: 1, model.NullValue: 1}) {
			t.Fatalf("coverage %+v", r)
		}
		if tc.request || tc.definition {
			if r.Value != nil {
				t.Fatal("partial average escaped strict mode")
			}
		} else if r.Value == nil || r.Value.RatString() != "100" {
			t.Fatalf("average %v", r.Value)
		}
	}
}

func TestIncompatibleBoundUnitRejectedBeforeReadingSamples(t *testing.T) {
	m := durationMeasure()
	m.BoundUnit = "kg"
	if _, err := m.Aggregate(Population{Scope: "empty"}, Average, false); err == nil {
		t.Fatal("invalid binding accepted")
	}
}

func TestBindingAndInvalidValues(t *testing.T) {
	for _, tc := range []struct {
		text, unit, binding string
		gap                 model.Gap
	}{
		{"0.2", "", "", model.MissingUnit}, {"0.2", "", "s", ""}, {"200", "ms", "s", ""},
		{"bad", "s", "", model.InvalidFormat}, {"0.2", "%", "s", model.WrongUnit},
	} {
		m := durationMeasure()
		m.BoundUnit = tc.binding
		p := Population{Scope: "B-D", Samples: []model.Thing{
			sample(model.Value{TypeCode: "elapsed", Text: tc.text, Unit: tc.unit}),
			sample(model.Value{TypeCode: "elapsed", Null: true}), {},
		}}
		r, err := m.Aggregate(p, Average, false)
		if err != nil || r.Expected != nil || r.Complete || r.Gaps[MissingProperty] != 1 || r.Gaps[model.NullValue] != 1 {
			t.Fatalf("gaps changed: %+v %v", r, err)
		}
		if tc.gap != "" {
			if r.Value != nil || r.Gaps[tc.gap] != 1 {
				t.Fatalf("expected %s, got %+v", tc.gap, r)
			}
		} else if r.Value == nil || r.Value.RatString() != "200" {
			t.Fatalf("conversion: %v", r.Value)
		}
	}
}

func TestUnknownAndAbsentPopulation(t *testing.T) {
	m := durationMeasure()
	p := Population{Scope: "A", Samples: []model.Thing{sample(model.Value{TypeCode: "elapsed", Text: "0", Unit: "ms"})}}
	r, err := m.Aggregate(p, Average, true)
	if err != nil || r.Complete || r.Value != nil {
		t.Fatalf("unknown denominator: %+v %v", r, err)
	}
	count := 2
	p.Expected = &count
	r, err = m.Aggregate(p, Average, false)
	if err != nil || r.Gaps[MissingSample] != 1 || r.Value == nil || r.Value.Sign() != 0 {
		t.Fatalf("missing: %+v %v", r, err)
	}
	count = 1
	if *r.Expected != 2 {
		t.Fatal("result aliases expected count")
	}
	r, err = m.Aggregate(p, Average, true)
	if err != nil || !r.Complete || r.Value == nil || r.Value.Sign() != 0 {
		t.Fatalf("zero: %+v %v", r, err)
	}
	count = 0
	if _, err = m.Aggregate(p, Average, false); err == nil {
		t.Fatal("inconsistent count")
	}
}

func TestDeclaredArithmetic(t *testing.T) {
	m := Measure{Property: "v", Type: model.Scalar{Code: "amount", Kind: model.Decimal, Unit: "CNY"}, Allowed: []Operation{Sum}}
	p := Population{Scope: "group", Samples: []model.Thing{
		sample(model.Value{TypeCode: "amount", Text: "0.1", Unit: "CNY"}),
		sample(model.Value{TypeCode: "amount", Text: "0.2", Unit: "CNY"}),
		sample(model.Value{TypeCode: "ratio", Text: "90", Unit: "%"}),
		sample(model.Value{TypeCode: "amount", Text: "90", Unit: "%"}),
	}}
	r, err := m.Aggregate(p, Sum, false)
	if err != nil || r.Value == nil || r.Value.RatString() != "3/10" || r.Gaps[model.WrongType] != 1 || r.Gaps[model.WrongUnit] != 1 {
		t.Fatalf("mixed or rounded: %+v %v", r, err)
	}
	if _, err = m.Aggregate(p, Average, false); err == nil {
		t.Fatal("undeclared average")
	}
	m.Type = model.Scalar{Kind: model.Integer, Code: "id", Identifier: true}
	if _, err = m.Aggregate(p, Sum, false); err == nil {
		t.Fatal("identity sum")
	}
}
