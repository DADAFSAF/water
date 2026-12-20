package postgres

import (
	"context"
	"database/sql"

	"github.com/DADAFSAF/water/internal/source"
)

// OutcomeReader reads aggregates through a resolved read-only PG binding.
type OutcomeReader struct {
	DB      *sql.DB
	Spec    OutcomeSpec
	Binding OutcomeBinding
}

var _ source.AggregateReader = OutcomeReader{}

// Aggregate uses the declared PG plan. The fact query cannot prove time coverage.
func (r OutcomeReader) Aggregate(ctx context.Context, q source.AggregateQuery) (source.AggregatePage, error) {
	if q.Reassign() {
		return source.AggregatePage{}, source.ErrAggregateFilterUnsupported
	}
	plan, err := GenerateOutcomes(r.Spec, r.Binding, OutcomeRequest{
		Request: Request{ProjectID: q.Project, StartUS: &q.StartUS, EndUS: &q.EndUS, Filters: q.Filters},
		Role:    q.Role, Group: q.Group, AsOfUS: &q.AsOfUS, UnknownOnly: q.UnknownOnly,
	})
	if err != nil {
		return source.AggregatePage{}, err
	}
	groups, err := ReadOutcomes(ctx, r.DB, plan, q.RequireComplete)
	if err != nil {
		return source.AggregatePage{}, err
	}
	if q.RequireComplete {
		for i := range groups {
			groups[i].Rate.FailureRate = nil
		}
	}
	return source.AggregatePage{Role: plan.Role, Group: plan.Group, Groups: groups, Coverage: source.Coverage{Reason: "window_coverage_unavailable"}}, nil
}
