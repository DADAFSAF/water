package workflow

import (
	"encoding/json"
	"testing"
)

func TestRoleTimeJSON(t *testing.T) {
	d, q, data := fixture()
	p := Plan{Roles: []string{"finish", "start"}, Steps: []Step{{ID: "n", Op: "distinct"}}}
	for _, tc := range []struct {
		name, times       string
		start             int64
		missing, included bool
	}{
		{"null at epoch", `{"finish":null}`, 0, true, false},
		{"null outside epoch", `{"finish":null}`, 1, true, false},
		{"absent role", `{"start":0}`, 0, true, false},
		{"null map", "null", 0, true, false},
		{"zero with unused null", `{"start":null,"finish":0}`, 0, false, true},
		{"before epoch", `{"finish":-1}`, -1, false, true},
		{"exclusive end", `{"finish":10}`, 0, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q.Start = instant(tc.start)
			q.Strict = true
			var item Row
			if err := json.Unmarshal([]byte(`{"source":"s","record_id":"r","entity_id":"u","revision":1,"available_at_us":1,"times_us":`+tc.times+`}`), &item); err != nil {
				t.Fatal(err)
			}
			data.Rows = []Row{item}
			report, err := p.Run(t.Context(), d, q, data)
			if err != nil {
				t.Fatal(err)
			}
			n := report.Results[0]
			if tc.missing {
				if report.MissingTime != 1 || report.Complete || n.Value != nil || len(report.Records) != 0 || n.Reason != "incomplete_coverage" {
					t.Fatal(report)
				}
				return
			}
			if report.MissingTime != 0 || !report.Complete || n.Value == nil || (n.Value.Sign() > 0) != tc.included {
				t.Fatal(report)
			}
		})
	}
}

func TestNullTimeCorrection(t *testing.T) {
	d, q, data := fixture()
	p := Plan{Roles: []string{"finish"}, Steps: []Step{measure("sum", "sum")}}
	old := row("1", "A", "7")
	corrected := row("1", "A", "7")
	corrected.Available = instant(20)
	corrected.Revision = 2
	if err := json.Unmarshal([]byte(`{"finish":null}`), &corrected.Times); err != nil {
		t.Fatal(err)
	}
	data.Rows = []Row{old, corrected, row("2", "B", "3")}
	for _, tc := range []struct {
		cutoff  int64
		strict  bool
		want    string
		missing int
	}{
		{19, true, "10", 0}, {20, false, "3", 1}, {20, true, "", 1},
	} {
		q.Cutoff = instant(tc.cutoff)
		q.Strict = tc.strict
		report, err := p.Run(t.Context(), d, q, data)
		if err != nil {
			t.Fatal(err)
		}
		var got string
		if v := report.Results[0].Value; v != nil {
			got = v.RatString()
		}
		if got != tc.want || report.MissingTime != tc.missing || report.Complete != (tc.missing == 0) {
			t.Fatal(tc, report)
		}
	}
}
