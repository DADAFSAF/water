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
	type version struct {
		id       string
		revision int
	}
	seen := make(map[version]ElapsedCandidate)
	latest := make(map[string]ElapsedCandidate)
	for _, r := range records {
		if r.AvailableUS > cutoff {
			continue
		}
		key := version{r.ID, r.Revision}
		if previous, ok := seen[key]; ok && previous != r {
			return 0, "conflicting_revision"
		}
		seen[key] = r
		if prior, ok := latest[r.ID]; !ok || prior.Revision < r.Revision {
			latest[r.ID] = r
		}
	}
	var count int
	var at int64
	for _, r := range latest {
		if !r.Retracted && r.OccurredUS <= cutoff {
			count++
			at = r.OccurredUS
		}
	}
	switch {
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
