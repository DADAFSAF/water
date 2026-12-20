package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/DADAFSAF/water/internal/source"
)

const halfHourUS = int64(30 * time.Minute / time.Microsecond)

// Only aligned fact windows reach this path. Group once in PostgreSQL so the
// plotted counts and total share the same visibility and directory filters.
func (r trendRead) readHalfHours(ctx context.Context, p *TrendPoint, args []any) (int64, error) {
	span := p.End - p.Start
	if span <= 0 || span > 48*halfHourUS {
		return 0, errors.New("invalid aligned trend window")
	}
	const projection = `SELECT jsonb_build_object('slots',jsonb_object_agg(slot,n))`
	const partition = ` FROM (SELECT (`
	sqlText := r.prefix + projection + r.extra + partition + quote(r.reader.occurred) + ` - $2::bigint)/1800000000 AS slot,count(*) AS n` + r.from + ` GROUP BY 1) AS bins`
	var raw []byte
	if err := r.tx.QueryRowContext(ctx, sqlText, args...).Scan(&raw); err != nil {
		return 0, err
	}
	var result struct {
		Slots      map[int]int64             `json:"slots"`
		Assignment *source.AssignmentSummary `json:"assignment"`
	}
	if err := json.Unmarshal(raw, &result); err != nil {
		return 0, err
	}
	if err := r.validateTrendAssignment(result.Assignment); err != nil {
		return 0, err
	}
	p.Assignment = result.Assignment
	// Absent groups mean zero only after coverage and alignment checks.
	p.HalfHours = make([]int64, (span+halfHourUS-1)/halfHourUS)
	var total int64
	for i, n := range result.Slots {
		if i < 0 || i >= len(p.HalfHours) || n < 0 {
			return 0, errors.New("invalid trend interval")
		}
		p.HalfHours[i] = n
		total += n
	}
	return total, nil
}
