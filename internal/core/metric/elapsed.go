package metric

import "math"

// ElapsedCandidate is a visible revision reported by one observation source.
type ElapsedCandidate struct {
	ID                      string
	Revision                int
	OccurredUS, AvailableUS int64
	Retracted               bool
}

// SelectElapsedEvent keeps the latest revision of each record, then requires
// exactly one live event. A same-revision disagreement is not a tie breaker.
func SelectElapsedEvent(records []ElapsedCandidate, cutoff int64) (int64, string) {
	type entry struct {
		record   ElapsedCandidate
		conflict bool
	}
	latest := make(map[string]entry)
	for _, r := range records {
		if r.AvailableUS > cutoff {
			continue
		}
		prior, exists := latest[r.ID]
		if !exists || prior.record.Revision < r.Revision {
			latest[r.ID] = entry{record: r}
		} else if prior.record.Revision == r.Revision && prior.record != r {
			prior.conflict = true
			latest[r.ID] = prior
		}
	}
	var count int
	var at int64
	var conflict bool
	for _, e := range latest {
		conflict = conflict || e.conflict
		if !e.record.Retracted && e.record.OccurredUS <= cutoff {
			count++
			at = e.record.OccurredUS
		}
	}
	switch {
	case conflict:
		return 0, "conflicting_revision"
	case count == 0:
		return 0, "missing_observation"
	case count > 1:
		return 0, "ambiguous_observation"
	default:
		return at, ""
	}
}

// ElapsedUS calculates a duration without wrapping or producing negative time.
func ElapsedUS(start, end int64) (int64, string) {
	if end < start {
		return 0, "end_before_start"
	}
	if start < 0 && end > math.MaxInt64+start {
		return 0, "duration_overflow"
	}
	return end - start, ""
}
