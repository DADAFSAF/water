package workflow

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/DADAFSAF/water/internal/core/observation"
)

func scopedFixture() (Plan, Snapshot) {
	_, _, data := fixture()
	data.Links = []observation.Link{edge("group-B", ref("group", "G"), ref("B", "b")), edge("B-C", ref("B", "b"), ref("C", "c"))}
	item, total, foreign := row("1", "A", "3"), row("2", "", "8"), row("3", "", "99")
	total.Total, foreign.Total = new("G"), new("Other")
	data.Rows = []Row{item, total, foreign}
	plan := Plan{Roles: []string{"finish"}, Path: []Hop{hop("group", "B", "group-B"), hop("B", "C", "B-C")},
		Steps: []Step{{ID: "links", Op: "relations"}, measure("total", "scope_total"), measure("sum", "sum"), {ID: "count", Op: "distinct"}}}
	plan.Steps[1].Requires = "links"
	return plan, data
}

func TestScopedClockGaps(t *testing.T) {
	d, q, _ := fixture()
	q.Strict = true
	for missing := range 3 {
		p, data := scopedFixture()
		data.Rows[missing].Times = nil
		got, err := p.Run(t.Context(), d, q, data)
		if err != nil || got.Complete || got.MissingTime != 1 {
			t.Fatal(missing, got, err)
		}
		rel, total, sum, count := got.Results[0], got.Results[1], got.Results[2], got.Results[3]
		if !rel.Semantics.Available || len(got.Path) != 2 {
			t.Errorf("row %d changed relationship: %s", missing, rel.Reason)
		}
		if (sum.Value == nil) != (missing == 0) || (count.Value == nil) != (missing == 0) {
			t.Errorf("row %d: sum=%v count=%v", missing, sum.Value, count.Value)
		}
		if missing == 1 {
			if total.Value != nil || total.Semantics.Coverage != "incomplete" {
				t.Errorf("missing total: %+v", total)
			}
			continue
		}
		want := 1
		if missing == 0 {
			want = 0
		}
		if total.Value == nil || total.Value.RatString() != "8" || !slices.Equal(total.Semantics.RecordRefs, []int{want}) {
			t.Errorf("row %d: total=%v refs=%v", missing, total.Value, total.Semantics.RecordRefs)
		}
	}
}

func TestMissingLinkEvidenceIsLocal(t *testing.T) {
	d, q, _ := fixture()
	p, data := scopedFixture()
	data.Links = nil
	p.Steps[2].Optional = []string{"links"}
	for _, stop := range []bool{false, true} {
		p.Steps[1].Stop = stop
		got, err := p.Run(t.Context(), d, q, data)
		if err != nil || got.Complete || len(got.Path) != 0 {
			t.Fatal(err, got)
		}
		a, b, c := got.Results[0], got.Results[1], got.Results[2]
		if a.Reason != "missing_evidence" || b.Reason != "prerequisite_unavailable" || !b.Skipped {
			t.Fatal(a, b)
		}
		if stop {
			if c.Reason != "stopped" || c.Value != nil || got.Results[3].Reason != "stopped" {
				t.Fatal(c)
			}
		} else if !slices.Equal(c.Missing, []string{"links"}) || c.Value == nil || c.Value.RatString() != "3" {
			t.Fatal(c)
		}
	}
	data.Links = []observation.Link{}
	got, err := p.Run(t.Context(), d, q, data)
	if err != nil || len(got.Path) != 1 || got.Path[0].Gap != "missing_link" {
		t.Fatal(err, got)
	}
}

func TestMeasureCoverageDoesNotRewriteSource(t *testing.T) {
	d, q, data := fixture()
	data.Rows = []Row{row("1", "A", "4"), row("2", "B", "bad")}
	p := Plan{Roles: []string{"finish"}, Steps: []Step{measure("s", "sum"), measure("a", "average"), {ID: "ratio", Op: "ratio", Inputs: []string{"s", "a"}}, {ID: "n", Op: "distinct"}}}
	for _, strict := range []bool{true, false} {
		q.Strict = strict
		got, err := p.Run(t.Context(), d, q, data)
		if err != nil || !got.Complete {
			t.Fatal(err, got)
		}
		for _, r := range got.Results[:2] {
			if r.Measure.Valid != 1 || r.Measure.Observed != 2 || r.Measure.Complete || r.Semantics.Coverage != "incomplete" || r.Semantics.Available || r.Semantics.CanDerive || (r.Value == nil) != strict || (r.Measure.Value == nil) != strict || !slices.Equal(r.Semantics.RecordRefs, []int{0, 1}) {
				t.Fatal(r)
			}
		}
		if got.Results[2].Reason != "operand_unavailable" || got.Results[2].Value != nil || got.Results[3].Value.RatString() != "1" {
			t.Fatal(got)
		}
	}
}

func TestProvisionalScopeMeasure(t *testing.T) {
	p, data := scopedFixture()
	p.Steps[1].Requires = ""
	data.Complete = confirmed(false)
	result := runPair(t, p, data)[1]
	if result.Value == nil || result.Measure.Complete || result.Measure.Expected != nil || result.Semantics.CanDerive {
		t.Fatal(result)
	}
}

func TestMissingOptionalCollectionAffectsReportOnly(t *testing.T) {
	d, q, _ := fixture()
	p, data := pairedPlan(), periodData()
	got, err := p.Run(t.Context(), d, q, data)
	if err != nil || got.Complete || got.Results[3].Reason != "missing_evidence" || !got.Results[4].Semantics.CanDerive || got.Results[4].Value.Sign() != 0 {
		t.Fatal(err, got.Complete, got.Results[3].Reason)
	}
}

func TestKnownGapSurvivesBasisMismatch(t *testing.T) {
	plan, data := pairedPlan(), periodData()
	current := data.Periods["current"]
	current.Complete = false
	current.Version = ""
	data.Periods["current"] = current
	plan.Steps[4].Required = nil
	plan.Steps = append(plan.Steps, Step{ID: "ratio", Op: "ratio", Inputs: []string{"b", "b"}})
	out := runPair(t, plan, data)
	if out[2].Reason != "basis_mismatch" || out[4].Change.Applied != nil || out[4].Change.Delta != nil {
		t.Fatal(out)
	}
	for _, idx := range []int{2, 4, 7} {
		s := out[idx]
		if s.Semantics.Coverage != "incomplete" || s.Semantics.CanDerive || s.Value != nil {
			t.Errorf("%d: unexpected eligibility %+v", idx, s.Semantics)
		}
	}
}

func TestSampleGapSurvivesBasisMismatch(t *testing.T) {
	d, q, _ := fixture()
	p, data := pairedPlan(), periodData()
	current := data.Periods["current"]
	current.Version = ""
	data.Periods["current"] = current
	delete(data.Rows[2].Values, "x")
	p.Steps = append(p.Steps, Step{ID: "ratio", Op: "ratio", Inputs: []string{"b", "b"}})
	for _, strict := range []bool{false, true} {
		q.Strict = strict
		got, err := p.Run(t.Context(), d, q, data)
		if err != nil {
			t.Fatal(err)
		}
		out := got.Results
		change := out[4].Change
		if out[2].Reason != "basis_mismatch" || change == nil || change.Applied != nil || change.Delta != nil ||
			(strict && change.Current != nil) || (!strict && (change.Current == nil || change.Current.RatString() != "50")) {
			t.Fatal(out[2], change)
		}
		for _, idx := range []int{2, 4, 7} {
			r := out[idx]
			if r.Semantics.Coverage != "incomplete" || r.Semantics.CanDerive || r.Value != nil {
				t.Errorf("strict=%t step=%s coverage=%s", strict, r.Output, r.Semantics.Coverage)
			}
		}
	}
}

func TestIncompleteSourceWithSpecificEvidenceGaps(t *testing.T) {
	d, q, _ := fixture()
	p, data := scopedFixture()
	another := data.Links[0].Clone()
	another.ID = "second"
	another.Target.Key[0].Value = "other"
	data.Links = append(data.Links, another)
	data.Events = []observation.Event{}
	data.Complete = confirmed(false)
	p.Steps[1].Requires = ""
	p.Steps = append(p.Steps, Step{ID: "events", Op: "timeline"}, Step{ID: "after", Op: "distinct", Requires: "events"})
	for _, strict := range []bool{false, true} {
		q.Strict = strict
		got, err := p.Run(t.Context(), d, q, data)
		if err != nil || got.Complete {
			t.Fatal(err, got)
		}
		for idx, reason := range map[int]string{0: "multiple_links", 1: "multiple_links", 4: "no_visible_events", 5: "prerequisite_unavailable"} {
			result := got.Results[idx]
			want := "incomplete"
			if idx == 5 {
				want = "unknown"
			}
			if result.Reason != reason || result.Semantics.Coverage != want || result.Semantics.Available || result.Value != nil {
				t.Errorf("strict=%t %s: reason %s, coverage %s", strict, result.Output, result.Reason, result.Semantics.Coverage)
			}
		}
	}
}

func TestVisibleTotalNeedsScope(t *testing.T) {
	d, q, _ := fixture()
	p, data := scopedFixture()
	var ambiguous Row
	if err := json.Unmarshal([]byte(`{"total_for":"","source":"s","record_id":"4","revision":1,"available_at_us":21,"times_us":{"finish":7},"entity_id":"a","values":{"x":{"TypeCode":"qty","Text":"999","Unit":"kg"}}}`), &ambiguous); err != nil {
		t.Fatal(err)
	}
	data.Rows = append(data.Rows, ambiguous)
	for _, cut := range []int64{20, 21, 20} {
		q.Cutoff = instant(cut)
		report, err := p.Run(t.Context(), d, q, data)
		if cut == 21 {
			if err == nil {
				t.Errorf("unscoped total entered ordinary sum: %v", report.Results[2].Value)
			}
			continue
		}
		if err != nil || report.Results[1].Value.RatString() != "8" || report.Results[2].Value.RatString() != "3" || len(report.Records) != 3 {
			t.Fatal(report, err)
		}
		*report.Records[1].Total = "changed"
		if *data.Rows[1].Total != "G" {
			t.Fatal("changing report scope changed the source")
		}
	}
}
