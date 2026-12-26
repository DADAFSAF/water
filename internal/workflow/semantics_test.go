package workflow

import (
	"slices"
	"testing"
)

func TestStepSemantics(t *testing.T) {
	p, data := pairedPlan(), periodData()
	b := data.Periods["current"]
	b.Complete = false
	b.CoveredUntil = instant(8)
	data.Periods["current"] = b
	out := runPair(t, p, data)
	if !out[0].Semantics.Available || out[0].Semantics.CanDerive {
		t.Fatal(out[0])
	}
	for i, win := range []Window{{0, 3}, {5, 8}} {
		m := out[i+1].Semantics
		if m.Metric != "x" || m.Unit != "kg" || m.Cutoff != 20 || m.At != 9 || m.Role != "finish" || !m.CanDerive || m.Coverage != "complete" || !slices.Equal(m.Windows, []Window{win}) || !slices.Equal(m.RecordRefs, []int{i + 1}) {
			t.Fatal(m)
		}
	}
	if !out[4].Semantics.CanDerive || !out[5].Semantics.Available || out[5].Semantics.CanDerive || !slices.Equal(out[4].Semantics.Windows, out[5].Semantics.Windows) {
		t.Fatal(out)
	}
	if out[3].Semantics.Available || out[3].Semantics.Coverage != "incomplete" {
		t.Fatal(out[3])
	}
}

func TestProvisionalValueCannotFeedBranches(t *testing.T) {
	p, data := pairedPlan(), periodData()
	data.Complete = confirmed(false)
	p.Steps = []Step{measure("raw", "sum"), {ID: "branch", Op: "distinct", When: &Condition{Ref: "raw", Test: "positive"}}, {ID: "rate", Op: "ratio", Inputs: []string{"raw", "raw"}}}
	out := runPair(t, p, data)
	m := out[0].Semantics
	if out[0].Value == nil || m.CanDerive || m.Available || m.Coverage != "incomplete" || !out[1].Skipped || out[1].Semantics.Coverage != "unknown" || out[2].Value != nil || out[2].Semantics.CanDerive {
		t.Fatal(out)
	}
}

func TestMissingBasisBlocksDerivation(t *testing.T) {
	p := pairedPlan()
	p.Steps = append(p.Steps, Step{ID: "rate", Op: "ratio", Inputs: []string{"b", "b"}})
	for _, field := range []string{"version", "grain", "members", "identity", "dimension"} {
		data := periodData()
		b := data.Periods["current"]
		fields := map[string]*string{"version": &b.Version, "grain": &b.Grain, "members": &b.Members, "identity": &b.Identity, "dimension": &b.Dimension}
		*fields[field] = " "
		data.Periods["current"] = b
		out := runPair(t, p, data)
		if out[2].Reason != "basis_mismatch" || out[2].Semantics.CanDerive || out[2].Value != nil || out[7].Value != nil || out[7].Reason != "operand_unavailable" {
			t.Errorf("%s: sum=%v ratio=%v", field, out[2].Value, out[7].Value)
		}
		if out[4].Change == nil || out[4].Change.Current == nil || out[4].Change.Current.RatString() != "100" || out[4].Value != nil {
			t.Fatal(out[4])
		}
	}
}

func TestDerivedCoveragePreservesKnownGap(t *testing.T) {
	p, data := pairedPlan(), periodData()
	p.Steps[4].Required = nil
	p.Steps = append(p.Steps, Step{ID: "rate", Op: "ratio", Inputs: []string{"b", "b"}})
	b := data.Periods["current"]
	b.Complete = false
	data.Periods["current"] = b
	out := runPair(t, p, data)
	for _, idx := range []int{2, 4, 7} {
		m := out[idx].Semantics
		if m.Coverage != "incomplete" || m.Available || m.CanDerive {
			t.Errorf("step %d: %+v", idx, m)
		}
	}
	if out[1].Semantics.Coverage != "complete" || out[5].Semantics.Coverage != "unknown" {
		t.Fatal(out)
	}
}

func TestAbsentPeriodDoesNotInventBasis(t *testing.T) {
	p, data := pairedPlan(), periodData()
	p.Steps = p.Steps[2:3]
	delete(data.Periods, "current")
	r := runPair(t, p, data)[0]
	if r.Semantics.Basis != nil || r.Semantics.Available || r.Reason != "basis_mismatch" {
		t.Fatal(r)
	}
}
