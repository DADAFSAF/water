package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"

	"github.com/DADAFSAF/water/internal/catalog"
	"github.com/DADAFSAF/water/internal/jsoncheck"
	"github.com/DADAFSAF/water/internal/source"
)

// ErrAggregateUnconfigured indicates no configured PG resource for the binding.
var ErrAggregateUnconfigured = errors.New("configured PostgreSQL aggregate source unavailable")

type countResource struct {
	Assignment string `json:"assignment_relation,omitempty"`
	Dedicated  bool   `json:"dedicated,omitempty"`
	Scope      string `json:"scope"`
	Source     string `json:"source_ref"`
	Resource   string `json:"resource_ref"`
	Version    string `json:"version"`
	Schema     string `json:"schema"`
	Relation   string `json:"relation"`
	Progress   string `json:"progress_relation,omitempty"`
	Summary    string `json:"summary_relation,omitempty"`
	Details    bool   `json:"details,omitempty"`
}
type countKey struct{ scope, source, resource, version string }

// CountRegistry resolves trusted project views used for aggregate-only reads.
type CountRegistry struct {
	load      func() *CountRegistry
	db        *sql.DB
	resources map[countKey]countResource
}

// DeferredCountRegistry resolves trusted registrations only when this adapter is used.
func DeferredCountRegistry(load func() *CountRegistry) *CountRegistry {
	return &CountRegistry{load: load}
}

func (r *CountRegistry) resolved() *CountRegistry {
	if r != nil && r.load != nil {
		return r.load()
	}
	return r
}

// NewCountRegistry validates registered views on a separate source connection.
func NewCountRegistry(db *sql.DB, raw string) (*CountRegistry, error) {
	var items []countResource
	if db == nil || !jsoncheck.Decode([]byte(raw), &items, jsoncheck.NonNull) || len(items) == 0 {
		return nil, errors.New("invalid PostgreSQL aggregate registry")
	}
	registry := &CountRegistry{db: db, resources: make(map[countKey]countResource, len(items))}
	owners := make(map[[2]string]countResource)
	for _, item := range items {
		physical := [2]string{item.Schema, item.Relation}
		if prev, ok := owners[physical]; ok && (item.Dedicated || prev.Dedicated) && (prev.Scope != item.Scope || prev.Dedicated != item.Dedicated) {
			return nil, errors.New("conflicting PostgreSQL project ownership")
		}
		owners[physical] = item
		key := countKey{item.Scope, item.Source, item.Resource, item.Version}
		if !catalog.ValidRegistration(key.scope, key.source, key.resource, key.version) ||
			!identifier.MatchString(item.Schema) || !identifier.MatchString(item.Relation) || (item.Progress != "" && !identifier.MatchString(item.Progress)) {
			return nil, errors.New("invalid PostgreSQL aggregate resource")
		}
		for _, auxiliary := range []string{item.Assignment, item.Summary} {
			if auxiliary != "" && !identifier.MatchString(auxiliary) {
				return nil, errors.New("invalid auxiliary relation")
			}
		}
		if _, exists := registry.resources[key]; exists {
			return nil, errors.New("duplicate PostgreSQL aggregate resource")
		}
		registry.resources[key] = item
	}
	return registry, nil
}

type countReader struct {
	assignment                                                      string
	dataset, raw                                                    string
	dimensions                                                      map[string]string
	summary                                                         string
	db                                                              *sql.DB
	project, schema, relation, scope, occurred, available, progress string
	module, endpoint                                                string
	known, failed, duration                                         string
	record                                                          string
}

// Resolve selects a registered view and the published scope/time columns.
func (r *CountRegistry) Resolve(project string, b catalog.DatasetBinding) (source.AggregateReader, error) {
	r = r.resolved()
	// Direct count readers predate the dataset/adapter envelope.
	if b.Adapter != "" && (b.Adapter != "postgres" || b.Validate() != nil) {
		return nil, catalog.ErrInvalidBinding
	}
	view, ok := r.resource(project, b)
	if !ok {
		return nil, ErrAggregateUnconfigured
	}
	if view.Dedicated != (b.Fields["project_id"] == catalog.DedicatedScope) {
		return nil, catalog.ErrProjectMapping
	}
	reader := countReader{assignment: view.Assignment, dataset: b.Dataset, raw: b.Fields["outcome_raw"],
		summary: view.Summary, db: r.db, project: project, schema: view.Schema, relation: view.Relation, progress: view.Progress,
		scope: b.Fields["project_id"], occurred: b.Fields["occurred_at_us"], available: b.Fields["available_at_us"],
		module: b.Fields["module_id"], endpoint: b.Fields["endpoint_id"],
		known: b.Fields["outcome_known"], failed: b.Fields["outcome_failed"], duration: b.Fields["duration_us"],
	}
	reader.dimensions = publishedDimensions(b.Fields)
	if view.Details {
		reader.record = b.Fields["record_id"]
		if reader.record != "" && !identifier.MatchString(reader.record) {
			return nil, catalog.ErrInvalidBinding
		}
	}
	if !b.ValidOutcomeMapping() || !reader.validMeasures() || (!view.Dedicated && !identifier.MatchString(reader.scope)) || !identifier.MatchString(reader.occurred) || !identifier.MatchString(reader.available) {
		return nil, catalog.ErrInvalidBinding
	}
	return reader, nil
}

// Aggregate counts rows in the registered view at the published grain.
func (r countReader) Aggregate(ctx context.Context, q source.AggregateQuery) (source.AggregatePage, error) {
	if q.Project != r.project || q.StartUS >= q.EndUS || q.Group != "" ||
		(q.Role != "" && q.Role != "occurred_at_us") || q.UnknownOnly {
		return source.AggregatePage{}, errors.New("invalid PostgreSQL count query")
	}
	plan, err := r.statisticsPlan(q, "count")
	if err != nil {
		return source.AggregatePage{}, err
	}
	if err := r.statisticsFields(plan.deps, q, true).check(ctx, r.db, r.schema, r.dataset); err != nil {
		return source.AggregatePage{}, err
	}
	result, coverage, err := r.readCount(ctx, q, plan.prefix+"SELECT "+r.statisticsProjection()+plan.extra+plan.from, plan.args)
	if err != nil {
		return source.AggregatePage{}, err
	}
	if result.Assignment != nil && result.Assignment.Conflicts > 0 && (q.Filters["module_id"] != "" || q.Filters["endpoint_id"] != "") {
		return source.AggregatePage{}, source.ErrAssignmentConflict
	}
	if stats := result.Statistics; q.RequireComplete && stats != nil {
		if coverage.Complete == nil || !*coverage.Complete || stats.Unknown == nil || *stats.Unknown != 0 {
			stats.FailureRate = nil
		}
	}
	return source.AggregatePage{Assignment: result.Assignment, Role: "occurred_at_us", Groups: []source.AggregateGroup{{Count: &result.Count, Statistics: result.Statistics}}, Coverage: coverage}, nil
}

func (r countReader) scopeSQL(filters map[string]string) (string, []any, error) {
	base := " FROM " + quote(r.schema) + "." + quote(r.relation) + " WHERE " +
		projectPredicate(r.scope, r.scope == catalog.DedicatedScope) + " AND " + quote(r.occurred) + ">=$2 AND " + quote(r.occurred) + "<$3 AND " + quote(r.available) + "<=$4"
	clauses, args, err := r.filterPredicates(filters)
	return base + clauses, args, err
}

func (r countReader) filterPredicates(filters map[string]string) (string, []any, error) {
	var sql string
	var args []any
	used := 0
	for _, f := range []struct{ key, column string }{{"module_id", r.module}, {"endpoint_id", r.endpoint}, {"min_duration_us", r.duration}} {
		raw, ok := filters[f.key]
		if !ok {
			continue
		}
		number, err := strconv.ParseInt(raw, 10, 64)
		op := "="
		if f.key == "min_duration_us" {
			op = ">="
		}
		if err != nil || number < 0 || (number == 0 && op == "=") || !identifier.MatchString(f.column) {
			return "", nil, source.ErrAggregateFilterUnsupported
		}
		args = append(args, number)
		used++
		sql += fmt.Sprintf(" AND %s%s$%d", quote(f.column), op, len(args)+4)
	}
	if outcome, ok := filters["outcome"]; ok {
		condition := r.outcomePredicate(outcome)
		if condition == "" {
			return "", nil, source.ErrAggregateFilterUnsupported
		}
		sql += " AND " + condition
		used++
	}
	if used != len(filters) {
		return "", nil, source.ErrAggregateFilterUnsupported
	}
	return sql, args, nil
}

func (r countReader) outcomePredicate(value string) string {
	if r.known == "" || r.failed == "" {
		return ""
	}
	known := r.knownPredicate()
	switch value {
	case "failed":
		return known + " AND " + quote(r.failed) + " IS TRUE"
	case "succeeded":
		return known + " AND " + quote(r.failed) + " IS FALSE"
	case "unknown":
		return "NOT (" + known + ")"
	default:
		return ""
	}
}

func (r *CountRegistry) resource(scope string, b catalog.DatasetBinding) (countResource, bool) {
	if r == nil {
		return countResource{}, false
	}
	v, ok := r.resources[countKey{scope, b.Source, b.Resource, b.Version}]
	return v, ok
}
