package postgres

import (
	"context"
	"database/sql"

	"github.com/DADAFSAF/water/internal/catalog"
	"github.com/DADAFSAF/water/internal/source"
)

type fieldReader interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

type dependency struct{ field, column, expected, metric string }
type dependencies []dependency

func (deps *dependencies) add(field, column, metric string) {
	if column == "" || column == catalog.DedicatedScope {
		return
	}
	kind := "present"
	switch field {
	case "outcome_known", "outcome_failed":
		kind = "boolean"
	case "outcome_raw":
		kind = "text"
	case "occurred_at_us", "available_at_us", "module_id", "endpoint_id", "duration_us":
		kind = "integer"
	}
	*deps = append(*deps, dependency{field, column, kind, metric})
}

func (d dependency) accepts(actual string) bool {
	switch d.expected {
	case "integer":
		return actual == "int2" || actual == "int4" || actual == "int8"
	case "boolean":
		return actual == "bool"
	case "text[]":
		return actual == "_text" || actual == "_varchar" || actual == "_bpchar"
	case "jsonb":
		return actual == "jsonb"
	case "text":
		return actual == "text" || actual == "varchar" || actual == "bpchar"
	default:
		return d.expected == "present" && actual != ""
	}
}

type relationFields struct {
	relation string
	fields   dependencies
}

type relationChecks []relationFields
type columnKey struct{ relation, column string }
type columnTypes map[columnKey]string

// Inspect all requested pairs in a single catalog read. No business values
// are sampled, and columns of unrelated relations cannot satisfy a dependency.
func (checks relationChecks) inspect(ctx context.Context, db fieldReader, schema string) (columnTypes, error) {
	var relations, columns []string
	types := columnTypes{}
	for _, check := range checks {
		for _, d := range check.fields {
			key := columnKey{check.relation, d.column}
			if _, seen := types[key]; seen {
				continue
			}
			types[key] = ""
			relations = append(relations, check.relation)
			columns = append(columns, d.column)
		}
	}
	rows, err := db.QueryContext(ctx, `SELECT c.relname, a.attname, t.typname
 FROM unnest($2::text[], $3::text[]) AS wanted(rel, col)
 JOIN pg_catalog.pg_namespace n ON n.nspname=$1
 JOIN pg_catalog.pg_class c ON c.relnamespace=n.oid AND c.relname=wanted.rel::name
 JOIN pg_catalog.pg_attribute a ON a.attrelid=c.oid AND a.attname=wanted.col::name
 JOIN pg_catalog.pg_type t ON t.oid=a.atttypid
 WHERE a.attnum>0 AND NOT a.attisdropped`, schema, relations, columns)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var key columnKey
		var kind string
		if err := rows.Scan(&key.relation, &key.column, &kind); err != nil {
			return nil, err
		}
		types[key] = kind
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return types, nil
}

func (checks relationChecks) validate(types columnTypes, dataset string) error {
	for _, check := range checks {
		for _, d := range check.fields {
			actual := types[columnKey{check.relation, d.column}]
			if d.accepts(actual) {
				continue
			}
			if actual == "" {
				actual = "missing"
			}
			return &source.FieldDrift{Dataset: dataset, Metric: d.metric, Field: d.field, Column: d.column, Expected: d.expected, Actual: actual}
		}
	}
	return nil
}

func (checks relationChecks) check(ctx context.Context, db fieldReader, schema, dataset string) error {
	types, err := checks.inspect(ctx, db, schema)
	if err != nil {
		return err
	}
	return checks.validate(types, dataset)
}

func (r countReader) dependencies(metric string, filters map[string]string) dependencies {
	var deps dependencies
	deps.add("project_id", r.scope, metric)
	deps.add("occurred_at_us", r.occurred, metric)
	deps.add("available_at_us", r.available, metric)
	if filters["module_id"] != "" {
		deps.add("module_id", r.module, metric)
	}
	if filters["endpoint_id"] != "" {
		deps.add("endpoint_id", r.endpoint, metric)
	}
	if metric != "trend" || filters["outcome"] != "" {
		deps.add("outcome_known", r.known, "failure_rate")
		deps.add("outcome_failed", r.failed, "failure_rate")
		deps.add("outcome_raw", r.raw, "failure_rate")
	}
	if metric != "trend" || filters["min_duration_us"] != "" {
		deps.add("duration_us", r.duration, "average_duration_us")
	}
	if metric == "details" {
		deps.add("record_id", r.record, metric)
	}
	return deps
}

func templateDependencies(b catalog.DatasetBinding) dependencies {
	var deps dependencies
	for _, fields := range [][]string{{"project_id", "occurred_at_us", "available_at_us", "record_id"}, b.Query.Fields, b.Query.Filters} {
		for _, name := range fields {
			deps.add(name, b.Fields[name], "template")
		}
	}
	return deps
}
