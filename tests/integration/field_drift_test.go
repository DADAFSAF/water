//go:build integration

package integration

import (
	"context"
	"database/sql"
	"fmt"
	"testing"

	"github.com/DADAFSAF/water/internal/catalog"
	pg "github.com/DADAFSAF/water/internal/source/postgres"
	"github.com/DADAFSAF/water/internal/storage/postgres"
	"github.com/DADAFSAF/water/internal/transport"
)

func TestStatusDriftAndRecovery(t *testing.T) {
	withCatalog(t, func(t *testing.T, db *sql.DB, store postgres.Store) {
		var schema string
		requireDirectorySQL(t, db.QueryRowContext(t.Context(), "select current_schema()").Scan(&schema))
		exec := func(statement string) {
			t.Helper()
			_, err := db.ExecContext(t.Context(), statement)
			requireDirectorySQL(t, err)
		}
		exec(`CREATE TABLE status_rows AS SELECT 'P'::text AS project,n::text AS id,n AS occurred,n AS available,
 '200'::text AS status,true AS known,false AS failed FROM generate_series(1,10) n`)
		reg, err := pg.NewCountRegistry(db, fmt.Sprintf(`[{"scope":"P","source_ref":"pg","resource_ref":"facts","version":"v1","schema":%q,"relation":"status_rows","details":true}]`, schema))
		requireDirectorySQL(t, err)
		d := transport.Directory{CountSources: reg, ProjectExists: func(context.Context, string) (bool, error) { return true, nil }}
		store.ValidateSources = d.ValidateSources
		d.Store, d.Bindings = store, store
		h := adapterHTTP(d, store)
		id, first := publishStatus(t, store, "status", "")
		root := "/v1/projects/P/definitions/" + id + "/counts/"
		window := map[string]any{"start_us": 0, "end_us": 30, "as_of_us": 30}
		read := func(dataset string, n float64) {
			t.Helper()
			got := h.call(t, adapterToken, "POST", root+dataset, window, 200)
			if got["count"] != n {
				t.Fatal(got)
			}
		}
		read("requests", 10)
		exec("DELETE FROM status_rows WHERE occurred>1")
		read("requests", 1)
		exec(`INSERT INTO status_rows VALUES('P','2',2,2,'599',false,false),('P','3',3,3,'pending',true,NULL),('P','4',4,4,'500',true,true)`)
		checkStatusOutcomes(t, h, root)
		exec("ALTER TABLE status_rows DROP COLUMN status")
		checkStatusDrift(t, h, root+"requests", "missing")
		read("volume", 4)
		exec("ALTER TABLE status_rows ADD COLUMN status integer DEFAULT 200")
		checkStatusDrift(t, h, root+"requests", "int4")
		read("volume", 4)
		exec("ALTER TABLE status_rows ADD COLUMN corrected text DEFAULT 'ok'")
		_, next := publishStatus(t, store, "corrected", first)
		got := h.call(t, adapterToken, "POST", root+"requests", window, 200)
		if got["publication_id"] != next || next == first || got["count"] != float64(4) {
			t.Fatal(got)
		}
		checkStatusDrift(t, h, "/v1/projects/P/publications/"+first+"/counts/requests", "int4")
	})
}

func publishStatus(t *testing.T, store postgres.Store, column, previous string) (string, string) {
	t.Helper()
	makeBinding := func(dataset string) catalog.DatasetBinding {
		return catalog.DatasetBinding{Dataset: dataset, Source: "pg", Resource: "facts", Adapter: "postgres", DatasetMapping: catalog.DatasetMapping{Version: "v1", Fields: map[string]string{"project_id": "project", "occurred_at_us": "occurred", "available_at_us": "available", "record_id": "id"}}}
	}
	b := makeBinding("requests")
	b.Fields["outcome_raw"], b.Fields["outcome_known"], b.Fields["outcome_failed"] = column, "known", "failed"
	draft := catalog.BoundDraft{Scope: "P", Datasets: []catalog.DatasetBinding{b, makeBinding("volume")}}
	rev := int64(0)
	if previous != "" {
		rev = 1
	}
	id, err := store.SaveProjectDraft(t.Context(), "writer", "stats", []byte("namespace: P\nsubject: request\nidentity: [id]\naxis: state\nstart: began\ntarget: done"), rev, draft)
	requireDirectorySQL(t, err)
	pub, err := store.SwitchProjectDraft(t.Context(), catalog.Change{Definition: id, Scope: "P", Revision: rev + 1, Actor: "writer", RequestID: "publish-" + column, ExpectedPublication: previous})
	requireDirectorySQL(t, err)
	return id, pub
}

func checkStatusDrift(t *testing.T, h datasetHTTP, path, actual string) {
	t.Helper()
	got := h.call(t, adapterToken, "POST", path, map[string]any{"start_us": 0, "end_us": 30, "as_of_us": 30}, 422)
	d, ok := got["drift"].(map[string]any)
	if !ok || got["code"] != "field_drift" || d["field"] != "outcome_raw" || d["column"] != "status" || d["metric"] != "failure_rate" || d["dataset"] != "requests" || d["expected"] != "text" || d["actual"] != actual || got["count"] != nil {
		t.Fatal(got)
	}
}

func checkStatusOutcomes(t *testing.T, h datasetHTTP, root string) {
	t.Helper()
	query := map[string]any{"start_us": 0, "end_us": 30, "as_of_us": 30}
	got := h.call(t, adapterToken, "POST", root+"requests", query, 200)
	stats := got["statistics"].(map[string]any)
	coverage := got["coverage"].(map[string]any)
	if got["count"] != float64(4) || stats["known"] != float64(2) || stats["failed"] != float64(1) || coverage["complete"] != nil || coverage["reason"] != "window_coverage_unavailable" {
		t.Fatal(got)
	}
	query["outcome"] = "unknown"
	query["page"], query["page_size"] = 1, 20
	details := h.call(t, adapterToken, "POST", root+"requests/details", query, 200)
	rows := details["rows"].([]any)
	if len(rows) != 2 {
		t.Fatal(rows)
	}
	for i, raw := range []string{"pending", "599"} {
		row := rows[i].(map[string]any)
		if row["outcome"] != "unknown" || row["outcome_raw"] != raw {
			t.Fatal(row)
		}
	}
}
