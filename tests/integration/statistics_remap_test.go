//go:build integration

package integration

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/DADAFSAF/water/internal/catalog"
	pg "github.com/DADAFSAF/water/internal/source/postgres"
	"github.com/DADAFSAF/water/internal/storage/postgres"
	"github.com/DADAFSAF/water/internal/transport"
)

// Both versions read the same facts through different physical column names.
func TestPublishedStatisticsRemapping(t *testing.T) {
	withCatalog(t, func(t *testing.T, db *sql.DB, store postgres.Store) {
		sliceRouter(t, db, store)
		registry := remapRegistry(t, db)
		store.ValidateTemplates = registry.ValidateTemplates
		h := adapterHTTP(transport.Directory{Store: store, Bindings: store, CountSources: registry, ProjectExists: func(context.Context, string) (bool, error) { return true, nil }}, store)
		var previous, oldSQL string
		for i, resource := range []string{"stats_slice", "renamed"} {
			b := remapBinding(resource)
			fields := []string{"record_id"}
			sqlText, err := registry.GenerateTemplate("P", b, fields, nil)
			requireDirectorySQL(t, err)
			if sqlText == oldSQL {
				t.Fatal("physical query was not rebound")
			}
			if oldSQL != "" {
				b.Query = &catalog.QueryTemplate{Fields: fields, Generated: oldSQL, SQL: oldSQL}
				if err := registry.ValidateTemplates(catalog.BoundDraft{Scope: "P", Datasets: []catalog.DatasetBinding{b}}); !errors.Is(err, catalog.ErrInvalidBinding) {
					t.Fatal("stale physical SQL accepted", err)
				}
			}
			b.Query = &catalog.QueryTemplate{Fields: fields, Generated: sqlText, SQL: sqlText}
			draft := catalog.BoundDraft{Scope: "P", Datasets: []catalog.DatasetBinding{b}}
			raw := []byte("namespace: P\nsubject: request\nidentity: [id]\naxis: request\nstart: open\ntarget: closed")
			id, err := store.SaveProjectDraft(t.Context(), "tester", "remap", raw, int64(i), draft)
			requireDirectorySQL(t, err)
			pub, err := store.SwitchProjectDraft(t.Context(), catalog.Change{Definition: id, Scope: "P", Actor: "tester", RequestID: resource, Revision: int64(i + 1), ExpectedPublication: previous})
			requireDirectorySQL(t, err)
			if pub == previous {
				t.Fatal("missing new publication")
			}
			// The publication clock is PostgreSQL's. Start the current-version
			// request only once its recorded lower bound is visible to Go.
			var effective time.Time
			requireDirectorySQL(t, db.QueryRowContext(t.Context(), "SELECT effective_from FROM publications WHERE id=$1", pub).Scan(&effective))
			if delay := time.Until(effective); delay > time.Second {
				t.Fatalf("publication clock is ahead by %v", delay)
			} else if delay > 0 {
				time.Sleep(delay)
			}
			checkRemappedStatistics(t, h, id, pub)
			previous, oldSQL = pub, sqlText
		}
	})
}

func remapRegistry(t *testing.T, db *sql.DB) *pg.CountRegistry {
	t.Helper()
	var schema string
	requireDirectorySQL(t, db.QueryRowContext(t.Context(), "SELECT current_schema()").Scan(&schema))
	_, err := db.ExecContext(t.Context(), `CREATE VIEW renamed AS SELECT project AS tenant,row_id AS event_id,occurred AS event_time,
 visible AS seen_time,module AS area, endpoint AS route, known AS classified,failed AS error_flag,duration AS latency FROM stats_slice;
 INSERT INTO slice_progress VALUES
 ('P',57600000000,144000000000,1,144000000000,'{a}','{a}'),
 ('P',144000000000,230400000000,1,230400000000,'{a}','{a}');
 INSERT INTO stats_slice VALUES
 ('P','prior',57600000001,57600000001,1,101,true,true,100),
 ('P','now-a',144000000001,144000000001,1,101,true,true,100),
 ('P','now-b',144000000002,144000000002,2,102,true,true,100);`)
	requireDirectorySQL(t, err)
	registry, err := pg.NewCountRegistry(db, fmt.Sprintf(`[
{"scope":"P","source_ref":"pg","resource_ref":"stats_slice","version":"v1","schema":%q,"relation":"stats_slice","details":true,"progress_relation":"slice_progress"},
{"scope":"P","source_ref":"pg","resource_ref":"renamed","version":"v1","schema":%q,"relation":"renamed","details":true,"progress_relation":"slice_progress"}]`, schema, schema))
	requireDirectorySQL(t, err)
	return registry
}

func remapBinding(resource string) catalog.DatasetBinding {
	fields := map[string]string{"project_id": "project", "record_id": "row_id", "occurred_at_us": "occurred", "available_at_us": "visible", "module_id": "module", "endpoint_id": "endpoint", "outcome_known": "known", "outcome_failed": "failed", "duration_us": "duration", "dimension_channel": "module"}
	if resource == "renamed" {
		fields = map[string]string{"project_id": "tenant", "record_id": "event_id", "occurred_at_us": "event_time", "available_at_us": "seen_time", "module_id": "area", "endpoint_id": "route", "outcome_known": "classified", "outcome_failed": "error_flag", "duration_us": "latency", "dimension_channel": "area"}
	}
	return catalog.DatasetBinding{Dataset: "requests", Adapter: "postgres", Source: "pg", Resource: resource, DatasetMapping: catalog.DatasetMapping{Version: "v1", Fields: fields}}
}

func checkRemappedStatistics(t *testing.T, h datasetHTTP, id, pub string) {
	t.Helper()
	read := func(path string, q map[string]any) map[string]any {
		t.Helper()
		got := h.call(t, adapterToken, "POST", "/v1/projects/P/definitions/"+id+path, q, 200)
		if got["publication_id"] != pub {
			t.Fatalf("expected publication %s at %s, got %v", pub, path, got)
		}
		return got
	}
	q := map[string]any{"start_us": 0, "end_us": 10, "as_of_us": 10, "outcome": "failed"}
	path := "/counts/requests"
	if got := read(path, q); got["count"] != float64(3) {
		t.Fatal(got)
	}
	q["module_id"] = "1"
	if got := read(path, q); got["count"] != float64(2) {
		t.Fatalf("module filter %v: %v", q, got)
	}
	q["endpoint_id"], q["min_duration_us"] = "101", 80
	q["page"], q["page_size"] = 1, 10
	details := read(path+"/details", q)
	rows := details["rows"].([]any)
	if len(rows) != 1 || rows[0].(map[string]any)["record_id"] != "long" {
		t.Fatal(details)
	}
	result := read("/sql-results/requests", map[string]any{"start_us": 0, "end_us": 10, "as_of_us": 1, "page": 1, "page_size": 10})
	if fmt.Sprint(result["rows"]) != "[[short]]" {
		t.Fatal(result)
	}
	trend := read(path+"/trend", map[string]any{"day": "1970-01-03", "time_zone": "Asia/Shanghai", "outcome": "failed", "group_by": "channel"})
	if trend["delta"] != float64(1) || trend["change_percent"] != "100.00" || len(trend["groups"].([]any)) != 2 ||
		trend["previous"].(map[string]any)["count"] != float64(1) || trend["current"].(map[string]any)["count"] != float64(2) {
		t.Fatal(trend)
	}
	for _, field := range []string{"time_anchor", "dedup_key"} {
		bad := map[string]any{"day": "1970-01-03", "time_zone": "Asia/Shanghai", field: "other"}
		h.call(t, adapterToken, "POST", "/v1/projects/P/definitions/"+id+path+"/trend", bad, 400)
	}
}
