package transport

import (
	"testing"

	"github.com/DADAFSAF/water/internal/catalog"
	"github.com/DADAFSAF/water/internal/source"
)

func TestUnknownWithdrawalStopsElapsed(t *testing.T) {
	complete := true
	page := source.Page{Coverage: source.Coverage{Complete: &complete}, Items: []source.Record{{RetractionUnknown: true}}}
	if _, reason := elapsedEvent(page, 10); reason != "retraction_unknown" {
		t.Fatal(reason)
	}
}

func TestElapsedOutputUnit(t *testing.T) {
	for _, tc := range []struct {
		unit string
		us   int64
		want string
	}{
		{"", 10, "10"}, {"us", 0, "0"}, {"ms", 1234, "1.234"}, {"s", 1000001, "1.000001"}, {"min", 3660000000, "61"}, {"h", 1, "0.000000000278"},
	} {
		spec := catalog.ElapsedSpec{Start: "a", End: "b", Unit: tc.unit}
		result := evaluateElapsed(spec, source.Query{}, func(name string) elapsedSide {
			if name == "a" {
				return elapsedSide{}
			}
			return elapsedSide{at: tc.us}
		})
		unit := tc.unit
		if unit == "" {
			unit = "us"
		}
		if result.Unit != unit || result.Elapsed == nil || *result.Elapsed != tc.us || result.Value == nil || *result.Value != tc.want {
			t.Fatalf("%+v: %+v", tc, result)
		}
	}
}

func TestElapsedIncompleteHasNoConvertedValue(t *testing.T) {
	spec := catalog.ElapsedSpec{Start: "a", End: "b", Unit: "min"}
	r := evaluateElapsed(spec, source.Query{}, func(string) elapsedSide { return elapsedSide{Reason: "missing"} })
	if r.Unit != "min" || r.Elapsed != nil || r.Value != nil || r.Reason != "incomplete_evidence" {
		t.Fatal(r)
	}
}
