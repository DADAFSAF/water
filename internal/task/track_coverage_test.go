package task

import "testing"

func TestIntervalsRequireObservedBoundariesAcrossIntermediateStates(t *testing.T) {
	var changes []Change
	for i, state := range []string{"A", "C", "B", "A", "C", "A", "C", "B", "A"} {
		if i == 0 {
			continue
		}
		at := int64(i)
		from := "A"
		if i > 1 {
			from = changes[i-2].To
		}
		changes = append(changes, Change{From: from, To: state, Occurred: &at})
	}
	coverage := &TrackCoverage{Initial: "A", Complete: true}
	got := closedIntervals(changes, "A", "B", coverage)
	if len(got) != 1 || got[0] != (ClosedInterval{Start: 5, End: 7, Duration: 2}) {
		t.Fatal(got)
	}
	coverage.Complete = false
	if invalid := closedIntervals(changes, "A", "B", coverage); len(invalid) != 0 {
		t.Fatal(invalid)
	}
}
