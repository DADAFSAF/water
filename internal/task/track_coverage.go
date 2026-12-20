package task

import "math"

// TrackCoverage records the source witness of the start state and window coverage.
type TrackCoverage struct {
	Initial  string `json:"initial_state"`
	Complete bool   `json:"complete"`
	Evidence string `json:"evidence_ref"`
}

// ClosedInterval is derived from two confirmed transitions in the window.
type ClosedInterval struct {
	Start    int64 `json:"start_us"`
	End      int64 `json:"end_us"`
	Duration int64 `json:"duration_us"`
}

func closedIntervals(applied []Change, active, target string, coverage *TrackCoverage) []ClosedInterval {
	if coverage == nil || !coverage.Complete {
		return nil
	}
	var intervals []ClosedInterval
	var start *int64
	for _, change := range applied {
		if change.Occurred == nil {
			continue
		}
		if change.To == active && change.From != active {
			start = change.Occurred
		}
		if change.To != target || start == nil {
			continue
		}
		end := *change.Occurred
		if end >= *start && (*start >= 0 || end <= math.MaxInt64+*start) {
			intervals = append(intervals, ClosedInterval{Start: *start, End: end, Duration: end - *start})
		}
		start = nil
	}
	return intervals
}
