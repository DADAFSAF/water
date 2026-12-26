package metric

import (
	"math"
	"testing"
)

func TestElapsedSelection(t *testing.T) {
	a := ElapsedCandidate{ID: "a", Revision: 1, OccurredUS: 7, AvailableUS: 1}
	updated := ElapsedCandidate{ID: "a", Revision: 2, OccurredUS: 9, AvailableUS: 2}
	conflict := a
	conflict.OccurredUS, conflict.AvailableUS = 5, 8
	withdrawn := updated
	withdrawn.Retracted = true
	for _, tc := range []struct {
		records      []ElapsedCandidate
		cutoff, want int64
		reason       string
	}{
		{[]ElapsedCandidate{updated, a, conflict}, 9, 0, "conflicting_revision"},
		{[]ElapsedCandidate{a, conflict, withdrawn}, 9, 0, "conflicting_revision"},
		{[]ElapsedCandidate{conflict, a, updated}, 7, 0, "missing_observation"},
		{[]ElapsedCandidate{updated, a, updated}, 9, 9, ""},
		{[]ElapsedCandidate{updated, a}, 1, 0, "missing_observation"},
		{[]ElapsedCandidate{withdrawn, a}, 9, 0, "missing_observation"},
		{[]ElapsedCandidate{withdrawn, updated, a}, 9, 0, "conflicting_revision"},
	} {
		if at, reason := SelectElapsedEvent(tc.records, tc.cutoff); at != tc.want || reason != tc.reason {
			t.Errorf("got %d/%s, want %d/%s", at, reason, tc.want, tc.reason)
		}
	}
	if _, reason := ElapsedUS(math.MinInt64, 0); reason != "duration_overflow" {
		t.Fatal(reason)
	}
	if _, reason := ElapsedUS(2, 1); reason != "end_before_start" {
		t.Fatal(reason)
	}
}
