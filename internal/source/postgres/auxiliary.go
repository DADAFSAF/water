package postgres

import "github.com/DADAFSAF/water/internal/source"

// Auxiliary views have fixed column names. Keep them separate from the
// published fact projection, even when both relations contain the same name.
func auxiliaryFields(metric string) dependencies {
	var fields dependencies
	add := func(kind string, names ...string) {
		for _, name := range names {
			fields = append(fields, dependency{field: name, column: name, expected: kind, metric: metric})
		}
	}
	if metric == "assignment" {
		add("text", "project_id")
	} else {
		add("present", "project_id")
	}
	add("integer", "available_at_us")
	if metric == "assignment" {
		add("integer", "original_module_id", "original_endpoint_id", "revision", "valid_from_us", "valid_to_us", "module_id", "endpoint_id")
		add("text", "link_id", "evidence_ref")
		add("boolean", "retracted")
		return fields
	}
	add("integer", "window_start_us", "window_end_us")
	switch metric {
	case "coverage":
		add("integer", "watermark_us")
		add("text[]", "required_partitions", "ready_partitions")
	case "daily_summary":
		add("jsonb", "filters")
		add("text", "rule_version")
		add("integer", "request_count")
	}
	return fields
}

func (r countReader) statisticsFields(facts dependencies, q source.AggregateQuery, progress bool) relationChecks {
	checks := relationChecks{{r.relation, facts}}
	if q.Reassign() {
		checks = append(checks, relationFields{r.assignment, auxiliaryFields("assignment")})
	}
	if progress && r.progress != "" {
		checks = append(checks, relationFields{r.progress, auxiliaryFields("coverage")})
	}
	return checks
}
