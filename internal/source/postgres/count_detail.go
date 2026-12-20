package postgres

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"

	"github.com/DADAFSAF/water/internal/source"
)

// SupportsDetails requires both deployment opt-in and a published row key.
func (r countReader) SupportsDetails() bool { return r.record != "" }

// StatisticsDetails returns a bounded page with the same predicates as the count.
func (r countReader) StatisticsDetails(ctx context.Context, q source.AggregateQuery, page, size int) (source.StatisticsDetailPage, error) {
	if !r.SupportsDetails() {
		return source.StatisticsDetailPage{}, source.ErrStatisticsDetailsUnsupported
	}
	if q.Project != r.project || q.StartUS >= q.EndUS || page < 1 || page > 1000000 || size < 1 || size > 200 {
		return source.StatisticsDetailPage{}, source.ErrAggregateFilterUnsupported
	}
	plan, err := r.statisticsPlan(q, "details")
	if err != nil {
		return source.StatisticsDetailPage{}, err
	}
	if err := r.statisticsFields(plan.deps, q, false).check(ctx, r.db, r.schema, r.dataset); err != nil {
		return source.StatisticsDetailPage{}, err
	}
	args := append([]any{q.Project, q.StartUS, q.EndUS, q.AsOfUS}, plan.args...)
	order := fmt.Sprintf(" ORDER BY %s DESC,%s DESC LIMIT $%d OFFSET $%d", quote(r.occurred), quote(r.record), len(args)+1, len(args)+2)
	rows, err := r.db.QueryContext(ctx, plan.prefix+r.detailProjection()+plan.extra+plan.from+order, append(args, size+1, (page-1)*size)...)
	if err != nil {
		return source.StatisticsDetailPage{}, err
	}
	defer func() { _ = rows.Close() }()
	return scanStatisticsDetails(rows, size, q.Reassign())
}

func (r countReader) detailProjection() string {
	outcome := "'unknown'"
	if r.known != "" {
		outcome = "CASE WHEN " + r.outcomePredicate("failed") + " THEN 'failed' WHEN " + r.outcomePredicate("succeeded") + " THEN 'succeeded' ELSE 'unknown' END"
	}
	duration := "NULL::bigint"
	if r.duration != "" {
		duration = quote(r.duration)
	}
	raw := "NULL::text"
	if r.raw != "" {
		raw = quote(r.raw)
	}
	return "SELECT " + quote(r.record) + "::text," + quote(r.occurred) + "," + quote(r.available) + "," + outcome + "," + duration + "," + raw
}

func scanStatisticsDetails(rows *sql.Rows, size int, reassign bool) (source.StatisticsDetailPage, error) {
	page := source.StatisticsDetailPage{Rows: make([]source.StatisticsDetail, 0, size)}
	for rows.Next() {
		if len(page.Rows) == size {
			page.HasMore = true
			break
		}
		var row source.StatisticsDetail
		var assignment []byte
		fields := []any{&row.ID, &row.Occurred, &row.Available, &row.Outcome, &row.Duration, &row.Raw}
		if reassign {
			fields = append(fields, &assignment)
		}
		if err := rows.Scan(fields...); err != nil {
			return source.StatisticsDetailPage{}, err
		}
		if reassign {
			if err := json.Unmarshal(assignment, &row.Assignment); err != nil {
				return source.StatisticsDetailPage{}, err
			}
		}
		page.Rows = append(page.Rows, row)
	}
	return page, rows.Err()
}
