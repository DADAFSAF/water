//go:build integration

package integration

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/DADAFSAF/water/internal/core/semantic"
	"github.com/DADAFSAF/water/internal/query"
)

// Replayed reports remain in detail while the project count uses request keys.
const dailyLifecycleSQL = `
WITH reports AS (
 SELECT n AS id,
        CASE WHEN n=106 THEN $2::bigint ELSE $1::bigint END AS occurred,
        CASE WHEN n<=100 THEN $1::bigint ELSE $2::bigint+1 END AS available
 FROM generate_series(1,106) AS n
 UNION ALL SELECT 101,$1::bigint,$2::bigint+1
)
SELECT count(DISTINCT id), count(*) FROM reports
WHERE occurred >= $1 AND occurred < $2 AND available <= $3`

type dailyPG struct {
	db          *sql.DB
	detailCount int
}

func (s *dailyPG) Active(_ context.Context, _, _ string, at time.Time) (query.Publication, error) {
	version := "v1"
	if at.UnixMicro() >= time.Date(2026, 12, 2, 1, 0, 0, 0, time.UTC).UnixMicro() {
		version = "v2"
	}
	return query.Publication{ID: version, Roles: semantic.TimeRoles{Allowed: []string{"occurred"}}}, nil
}

func (s *dailyPG) ReadDay(ctx context.Context, p query.DayPlan) (query.DailyData, error) {
	start, end, _ := p.Window.Bounds()
	var n int64
	err := s.db.QueryRowContext(ctx, dailyLifecycleSQL, start, end, p.AsOfUS).Scan(&n, &s.detailCount)
	if err != nil {
		return query.DailyData{}, err
	}
	return query.DailyData{Count: &n}, nil
}

func TestDailyLifecyclePostgres(t *testing.T) {
	source := &dailyPG{db: attributionDB(t)}
	midnight := time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		at       time.Time
		expected int64
		detail   int
		version  string
	}{
		{midnight, 100, 100, "v1"},
		{midnight.Add(time.Hour), 105, 106, "v2"},
	} {
		got, err := query.ReadDay(t.Context(), query.DayRequest{Project: "demo", Measure: "requests", Zone: time.UTC, Started: tc.at}, source)
		if err != nil || got.Data.Count == nil || *got.Data.Count != tc.expected || got.Plan.Publication != tc.version || source.detailCount != tc.detail {
			t.Fatalf("got %+v, details %d: %v", got, source.detailCount, err)
		}
	}
}
