//go:build integration

package integration

import (
	"database/sql"
	"fmt"
	"math/big"
	"testing"

	"github.com/DADAFSAF/water/internal/catalog"
	"github.com/DADAFSAF/water/internal/source"
	pg "github.com/DADAFSAF/water/internal/source/postgres"
	"github.com/DADAFSAF/water/internal/storage/postgres"
)

func TestScopedStatistics(t *testing.T) {
	withCatalog(t, func(t *testing.T, db *sql.DB, _ postgres.Store) {
		reader := statisticsSource(t, db)
		for _, tc := range []struct {
			filters              map[string]string
			count, known, failed int64
			rate, average        string
		}{
			{nil, 125, 125, 1, "0.00800000000000000000", "630"},
			{map[string]string{"module_id": "1"}, 25, 25, 1, "0.04000000000000000000", "130"},
			{map[string]string{"module_id": "1", "endpoint_id": "1"}, 1, 1, 1, "1.00000000000000000000", "10"},
			{map[string]string{"module_id": "2", "endpoint_id": "1"}, 0, 0, 0, "", ""},
		} {
			page, err := reader.Aggregate(t.Context(), source.AggregateQuery{Project: "P", StartUS: 0, EndUS: 10, AsOfUS: 10, Filters: tc.filters})
			requireDirectorySQL(t, err)
			g := page.Groups[0]
			if *g.Count != tc.count || *g.Statistics.Known != tc.known || *g.Statistics.Failed != tc.failed {
				t.Fatal(g)
			}
			if tc.count == 0 {
				assertDecimal(t, g.Statistics.ResultCoverage, "")
			}
			assertDecimal(t, g.Statistics.FailureRate, tc.rate)
			assertDecimal(t, g.Statistics.AverageDurationUS, tc.average)
		}
	})
}

func TestScopedStatisticsCoverage(t *testing.T) {
	withCatalog(t, func(t *testing.T, db *sql.DB, _ postgres.Store) {
		reader := statisticsSource(t, db)
		_, err := db.ExecContext(t.Context(), `DELETE FROM measures WHERE endpoint>100; UPDATE measures SET known=endpoint<=80, failed=endpoint<=10 OR endpoint>80`)
		requireDirectorySQL(t, err)
		for _, tc := range []struct {
			outcome                       string
			strict                        bool
			count, known, unknown, failed int64
			coverage, rate                string
		}{
			{"", false, 100, 80, 20, 10, "0.8", "0.125"},
			{"", true, 100, 80, 20, 10, "0.8", ""},
			{"unknown", false, 20, 0, 20, 0, "0", ""},
			{"failed", false, 10, 10, 0, 10, "1", "1"},
			{"failed", true, 10, 10, 0, 10, "1", ""}, // Window progress unavailable.
		} {
			filters := map[string]string{}
			if tc.outcome != "" {
				filters["outcome"] = tc.outcome
			}
			page, err := reader.Aggregate(t.Context(), source.AggregateQuery{
				Project: "P", EndUS: 10, AsOfUS: 10, Filters: filters, RequireComplete: tc.strict,
			})
			requireDirectorySQL(t, err)
			g := page.Groups[0]
			s := g.Statistics
			if *g.Count != tc.count || *s.Known != tc.known || *s.Unknown != tc.unknown || *s.Failed != tc.failed {
				t.Fatalf("unexpected counts for %+v", tc)
			}
			assertDecimal(t, s.ResultCoverage, tc.coverage)
			assertDecimal(t, s.FailureRate, tc.rate)
		}
	})
}

func statisticsSource(t *testing.T, db *sql.DB) source.AggregateReader {
	t.Helper()
	var schema string
	requireDirectorySQL(t, db.QueryRowContext(t.Context(), "SELECT current_schema()").Scan(&schema))
	_, err := db.ExecContext(t.Context(), `CREATE TABLE measures AS SELECT 'P'::text AS project,1::bigint AS occurred,1::bigint AS available,
 CASE WHEN n<=25 THEN 1 ELSE 2 END::bigint AS module,n::bigint AS endpoint,true AS known,n=1 AS failed,n*10 AS duration FROM generate_series(1,125) n`)
	requireDirectorySQL(t, err)
	r, err := pg.NewCountRegistry(db, fmt.Sprintf(`[{"scope":"P","source_ref":"pg","resource_ref":"metrics","version":"v1","schema":%q,"relation":"measures"}]`, schema))
	requireDirectorySQL(t, err)
	reader, err := r.Resolve("P", catalog.DatasetBinding{Source: "pg", Resource: "metrics", DatasetMapping: catalog.DatasetMapping{Version: "v1", Fields: map[string]string{
		"project_id": "project", "occurred_at_us": "occurred", "available_at_us": "available", "module_id": "module", "endpoint_id": "endpoint",
		"outcome_known": "known", "outcome_failed": "failed", "duration_us": "duration",
	}}})
	requireDirectorySQL(t, err)
	return reader
}

func assertDecimal(t *testing.T, value *string, expected string) {
	t.Helper()
	if expected == "" {
		if value != nil {
			t.Fatal(value)
		}
		return
	}
	if value == nil {
		t.Fatal("missing decimal", expected)
	}
	got, ok := new(big.Rat).SetString(*value)
	want, _ := new(big.Rat).SetString(expected)
	if !ok || got.Cmp(want) != 0 {
		t.Fatalf("got %s want %s", *value, expected)
	}
}

// The fixture owns the as-of revision and membership rules, as a registered
// source view would. Snapshot selection precedes the event-window filter.
const deviceStatisticsSQL = `
WITH revisions(id,rev,occurred,available,failed) AS (
 VALUES ('r1',1,959,1005,true),('r2',1,1000,1005,false),
        ('r3',1,1001,1005,false),('r1',2,954,1010,true)
), latest AS (
 SELECT DISTINCT ON (id) * FROM revisions WHERE available<=$1 ORDER BY id,rev DESC
), scoped AS (
 SELECT failed, CASE WHEN COALESCE($2::integer,occurred)<1000 THEN 'A' ELSE 'B' END AS member
 FROM latest WHERE occurred>=955 AND occurred<1005
), grouped AS (
 SELECT member,count(*) FILTER (WHERE failed) AS errors,count(*) AS total FROM scoped GROUP BY member
), shown AS (
 SELECT * FROM grouped ORDER BY errors DESC,member LIMIT $3
)
SELECT (SELECT count(*) FILTER (WHERE failed) || '/' || count(*) FROM scoped),
       (SELECT coalesce(string_agg(member || ':' || errors || '/' || total, ',' ORDER BY member),'') FROM shown),
       (SELECT count(*) FROM grouped) - (SELECT count(*) FROM shown)
`

func TestDeviceStatisticsScopeAndRevision(t *testing.T) {
	db := attributionDB(t)
	anchor := 1003
	for _, tc := range []struct {
		name            string
		cutoff          int
		anchor          *int
		limit           int
		project, groups string
		hidden          int
	}{
		{"event structure", 1005, nil, 2, "1/3", "A:1/1,B:0/2", 0},
		{"snapshot structure", 1005, &anchor, 2, "1/3", "B:1/3", 0},
		{"top group", 1005, nil, 1, "1/3", "A:1/1", 1},
		{"corrected outside window", 1010, nil, 2, "0/2", "B:0/2", 0},
		{"earlier cutoff replay", 1005, nil, 2, "1/3", "A:1/1,B:0/2", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var project, groups string
			var hidden int
			err := db.QueryRowContext(t.Context(), deviceStatisticsSQL, tc.cutoff, tc.anchor, tc.limit).Scan(&project, &groups, &hidden)
			if err != nil || project != tc.project || groups != tc.groups || hidden != tc.hidden {
				t.Fatal(project, groups, hidden, err)
			}
		})
	}
}
