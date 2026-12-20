package postgres

import "github.com/DADAFSAF/water/internal/source"

type countResult struct {
	Assignment *source.AssignmentSummary `json:"assignment,omitempty"`
	Count      int64                     `json:"count"`
	Statistics *source.Statistics        `json:"statistics"`
}

func (r countReader) validMeasures() bool {
	if (r.known == "") != (r.failed == "") || r.raw != "" && r.known == "" {
		return false
	}
	for _, name := range []string{r.known, r.failed, r.duration, r.raw} {
		if name != "" && !identifier.MatchString(name) {
			return false
		}
	}
	return true
}

func (r countReader) knownPredicate() string {
	predicate := quote(r.known) + " IS TRUE AND " + quote(r.failed) + " IS NOT NULL"
	if r.raw != "" {
		predicate += " AND " + quote(r.raw) + " IS NOT NULL"
	}
	return predicate
}

func (r countReader) statisticsProjection() string {
	if r.known == "" && r.duration == "" {
		return "jsonb_build_object('count', count(*))"
	}
	metrics := "NULL"
	if r.known != "" {
		known := "count(*) FILTER (WHERE " + r.knownPredicate() + ")"
		failed := "count(*) FILTER (WHERE " + r.outcomePredicate("failed") + ")"
		metrics = "'known', " + known + ", 'unknown', count(*) - (" + known + "), 'failed', " + failed +
			", 'result_coverage', ((" + known + ")::numeric / NULLIF(count(*),0))::text" +
			", 'failure_rate', ((" + failed + ")::numeric / NULLIF((" + known + "),0))::text"
	}
	if r.duration != "" {
		average := "'average_duration_us', avg(" + quote(r.duration) + ")::text"
		if metrics == "NULL" {
			metrics = average
		} else {
			metrics += ", " + average
		}
	}
	return "jsonb_build_object('count', count(*), 'statistics', jsonb_build_object(" + metrics + "))"
}
