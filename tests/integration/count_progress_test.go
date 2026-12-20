//go:build integration

package integration

import (
	"database/sql"
	"fmt"
	"testing"
	"time"

	"github.com/DADAFSAF/water/internal/catalog"
	"github.com/DADAFSAF/water/internal/query"
	"github.com/DADAFSAF/water/internal/source"
	pg "github.com/DADAFSAF/water/internal/source/postgres"
	"github.com/DADAFSAF/water/internal/storage/postgres"
)

func TestCountProgressLatePartition(t *testing.T) {
	withCatalog(t, func(t *testing.T, db *sql.DB, _ postgres.Store) {
		zone := time.FixedZone("Shanghai", 8*3600)
		midnight := time.Date(2026, 12, 2, 0, 0, 0, 0, zone)
		arrived := midnight.Add(8 * time.Hour).UnixMicro()
		window, err := query.BusinessWindow("yesterday", zone, midnight)
		requireDirectorySQL(t, err)
		start, end, _ := window.Bounds()
		reader := progressSource(t, db, end)
		_, err = db.ExecContext(t.Context(), "INSERT INTO source_counts VALUES ('P',$1,$1),('P',$2,$2)", start, end)
		requireDirectorySQL(t, err)
		recordProgress(t, db, start, end, arrived-1, false)
		q := source.AggregateQuery{Project: "P", StartUS: start, EndUS: end, AsOfUS: arrived - 60*1000000}
		expectProgress(t, reader, q, 1, "window_coverage_unavailable")
		q.AsOfUS = arrived - 1
		expectProgress(t, reader, q, 1, "required_partitions_missing")
		q.AsOfUS = arrived
		expectProgress(t, reader, q, 1, "required_partitions_missing")
		_, err = db.ExecContext(t.Context(), "INSERT INTO source_counts VALUES ('P',$1,$2)", end-2*60*1000000, arrived)
		requireDirectorySQL(t, err)
		recordProgress(t, db, start, end, arrived, true)
		expectProgress(t, reader, q, 2, "")
		q.StartUS, q.EndUS = end, end+24*60*60*1000000
		expectProgress(t, reader, q, 1, "window_coverage_unavailable")
	})
}

func progressSource(t *testing.T, db *sql.DB, midnight int64) source.AggregateReader {
	t.Helper()
	var schema string
	requireDirectorySQL(t, db.QueryRowContext(t.Context(), "SELECT current_schema()").Scan(&schema))
	ddl := fmt.Sprintf(`
 CREATE TABLE source_counts(project text, occurred bigint, ingested bigint) PARTITION BY RANGE(ingested);
 CREATE TABLE counts_prior PARTITION OF source_counts FOR VALUES FROM (MINVALUE) TO (%d);
 CREATE TABLE counts_current PARTITION OF source_counts FOR VALUES FROM (%d) TO (MAXVALUE);
 CREATE TABLE source_progress(project_id text,window_start_us bigint,window_end_us bigint,available_at_us bigint,watermark_us bigint,required_partitions text[],ready_partitions text[]);`, midnight, midnight)
	_, err := db.ExecContext(t.Context(), ddl)
	requireDirectorySQL(t, err)
	registry, err := pg.NewCountRegistry(db, fmt.Sprintf(`[{"scope":"P","source_ref":"pg","resource_ref":"counts","version":"v1","schema":%q,"relation":"source_counts","progress_relation":"source_progress"}]`, schema))
	requireDirectorySQL(t, err)
	reader, err := registry.Resolve("P", catalog.DatasetBinding{Source: "pg", Resource: "counts", DatasetMapping: catalog.DatasetMapping{Version: "v1", Fields: map[string]string{
		"project_id": "project", "occurred_at_us": "occurred", "available_at_us": "ingested",
	}}})
	requireDirectorySQL(t, err)
	return reader
}

func recordProgress(t *testing.T, db *sql.DB, start, end, available int64, ready bool) {
	t.Helper()
	_, err := db.ExecContext(t.Context(), `INSERT INTO source_progress VALUES ('P',$1,$2,$3,$2::bigint+10,ARRAY['prior','current'],
 CASE WHEN $4 THEN ARRAY['prior','current'] ELSE ARRAY['prior'] END)`, start, end, available, ready)
	requireDirectorySQL(t, err)
}

func expectProgress(t *testing.T, reader source.AggregateReader, q source.AggregateQuery, count int64, reason string) {
	t.Helper()
	got, err := reader.Aggregate(t.Context(), q)
	if err != nil || len(got.Groups) != 1 || got.Groups[0].Count == nil || *got.Groups[0].Count != count || got.Coverage.Reason != reason {
		t.Fatalf("got %+v %v, want %d %s", got, err, count, reason)
	}
	switch reason {
	case "required_partitions_missing":
		if got.Coverage.Complete == nil || *got.Coverage.Complete || got.Coverage.WatermarkUS == nil ||
			*got.Coverage.WatermarkUS <= q.EndUS || len(got.Coverage.MissingPartitions) != 1 || got.Coverage.MissingPartitions[0] != "current" {
			t.Fatal(got)
		}
	case "":
		if got.Coverage.Complete == nil || !*got.Coverage.Complete {
			t.Fatal(got)
		}
	default:
		if got.Coverage.Complete != nil || got.Coverage.WatermarkUS != nil {
			t.Fatal(got)
		}
	}
}
