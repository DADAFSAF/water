package postgres

import (
	"context"
	"database/sql"
	"errors"

	"github.com/DADAFSAF/water/internal/core/metric"
	"github.com/DADAFSAF/water/internal/source"
)

// OutcomeGroup preserves an unassigned group as a nil key.
type OutcomeGroup = source.AggregateGroup

// ReadOutcomes executes the declared aggregate against the supplied read-only source.
// A duplicate or missing fact key rejects the result instead of returning inflated counts.
func ReadOutcomes(ctx context.Context, db *sql.DB, plan OutcomePlan, complete bool) (_ []OutcomeGroup, err error) {
	if db == nil || plan.plan.SQL == "" {
		return nil, errors.New("missing source connection or outcome plan")
	}
	rows, err := db.QueryContext(ctx, plan.plan.SQL, plan.plan.Args...)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	out := []OutcomeGroup{}
	for rows.Next() {
		group, err := scanOutcome(rows, complete)
		if err != nil {
			return nil, err
		}
		out = append(out, group)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func scanOutcome(rows *sql.Rows, complete bool) (OutcomeGroup, error) {
	var g OutcomeGroup
	var counts metric.OutcomeCounts
	var valid bool
	if err := rows.Scan(&g.Key, &counts.Total, &counts.Known, &counts.Failed, &valid); err != nil {
		return OutcomeGroup{}, err
	}
	if !valid {
		return OutcomeGroup{}, errors.New("source rows violate declared outcome grain")
	}
	rate, err := counts.Rate(complete)
	g.Rate = rate
	return g, err
}
