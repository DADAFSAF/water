package acceptance

import (
	"encoding/json"
	"os"
	"slices"
	"testing"
)

// Isolated structured report. No query result is archived by the service.
type reportFixture struct {
	Version string
	Cutoff  int64 `json:"cutoff_us"`
	Facts   map[string]int
	Steps   []struct {
		ID, Reference, Failure string
		Members                []string
		Expected               *int
	}
	Candidate report
}

type report struct {
	Version string
	Cutoff  int64 `json:"cutoff_us"`
	Changed bool  `json:"membership_changed"`
	Growth  *int
	Lines   []reportLine
}

type reportLine struct {
	ID, Reference, Failure string
	Members                []string
	Value                  *int
}

// Recompute from the frozen member lists before inspecting the candidate.
func (f reportFixture) baseline(t *testing.T) []reportLine {
	t.Helper()
	var expected []reportLine
	for _, s := range f.Steps {
		line := reportLine{ID: s.ID, Failure: s.Failure, Reference: s.Reference, Members: s.Members}
		if s.Failure == "" {
			sum := 0
			for _, member := range s.Members {
				v, ok := f.Facts[member]
				if !ok {
					t.Fatalf("missing fact %s", member)
				}
				sum += v
			}
			if s.Expected == nil || sum != *s.Expected || s.Reference == "" {
				t.Fatalf("invalid hand baseline for %s", s.ID)
			}
			line.Value = &sum
		}
		expected = append(expected, line)
	}
	return expected
}

func reviewReport(f reportFixture, expected []reportLine, got report) string {
	if got.Version != f.Version || got.Cutoff != f.Cutoff {
		return "scope"
	}
	for i, want := range expected {
		if i >= len(got.Lines) || got.Lines[i].ID != want.ID {
			return want.ID + "/missing_step"
		}
		if reason := reviewLine(want, got.Lines[i]); reason != "" {
			return want.ID + "/" + reason
		}
	}
	if len(got.Lines) != len(expected) {
		return "extra_step"
	}
	if !slices.Equal(expected[0].Members, expected[1].Members) && (!got.Changed || got.Growth != nil) {
		return "changed_membership"
	}
	return ""
}

func reviewLine(want, got reportLine) string {
	switch {
	case got.Failure != want.Failure:
		return "failure"
	case got.Reference != want.Reference:
		return "reference"
	case !slices.Equal(got.Members, want.Members):
		return "members"
	case (got.Value == nil) != (want.Value == nil) || want.Value != nil && *got.Value != *want.Value:
		return "value"
	}
	return ""
}

func TestIsolatedReportReview(t *testing.T) {
	data, err := os.ReadFile("../../testdata/lifecycle/report-review.json")
	if err != nil {
		t.Fatal(err)
	}
	var f reportFixture
	if err = json.Unmarshal(data, &f); err != nil {
		t.Fatal(err)
	}
	expected := f.baseline(t)
	if len(expected) != 3 || f.Facts["A"] != 5 || f.Facts["C"] != 7 || f.Facts["D"] != 7 {
		t.Fatal("invalid group fixture")
	}
	for _, tc := range []struct {
		name, reason string
		inject       func(*report)
	}{
		{"wrong number", "closing/value", func(r *report) { *r.Lines[1].Value = 13 }},
		{"wrong member same total", "closing/members", func(r *report) { r.Lines[1].Members[1] = "D" }},
		{"missing failed step", "detail/missing_step", func(r *report) { r.Lines = r.Lines[:2] }},
		{"hidden timeout", "detail/failure", func(r *report) { r.Lines[2].Failure = "" }},
		{"timeout as zero", "detail/value", func(r *report) { r.Lines[2].Value = new(int) }},
		{"stale reference", "closing/reference", func(r *report) { r.Lines[1].Reference = "snapshot-1" }},
		{"wrong cutoff", "scope", func(r *report) { r.Cutoff++ }},
		{"hidden regrouping", "changed_membership", func(r *report) { r.Changed = false }},
		{"growth claim", "changed_membership", func(r *report) { v := 50; r.Growth = &v }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var copyFixture reportFixture
			if err := json.Unmarshal(data, &copyFixture); err != nil {
				t.Fatal(err)
			}
			tc.inject(&copyFixture.Candidate)
			if got := reviewReport(f, expected, copyFixture.Candidate); got != tc.reason {
				t.Fatalf("first difference %q, want %q", got, tc.reason)
			}
			if got := reviewReport(f, expected, f.Candidate); got != "" {
				t.Fatalf("corrected report rejected: %s", got)
			}
			t.Logf("baseline=%s refs=%s,%s rejected=%s corrected=accepted", f.Version, expected[0].Reference, expected[1].Reference, tc.reason)
		})
	}
}
