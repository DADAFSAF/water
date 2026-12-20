//go:build integration

package integration

import (
	"database/sql"
	"fmt"
	"strings"
	"testing"

	"github.com/DADAFSAF/water/internal/catalog"
	pg "github.com/DADAFSAF/water/internal/source/postgres"
	"github.com/DADAFSAF/water/internal/storage/postgres"
	"github.com/DADAFSAF/water/internal/transport"
)

func TestStatisticsSliceAndFacts(t *testing.T) {
	withCatalog(t, func(t *testing.T, db *sql.DB, store postgres.Store) {
		h, path, token := sliceRouter(t, db, store)
		verifyStatisticsSlices(t, h, path, token)
		verifyForeignFilters(t, h, path, token)
	})
}

func sliceRouter(t *testing.T, db *sql.DB, store postgres.Store) (datasetHTTP, string, string) {
	t.Helper()
	var schema string
	requireDirectorySQL(t, db.QueryRowContext(t.Context(), "SELECT current_schema()").Scan(&schema))
	_, err := db.ExecContext(t.Context(), `INSERT INTO modules(id,project_id,name,active_from) OVERRIDING SYSTEM VALUE VALUES (1,'P','test',now()),(2,'P','other',now()),(3,'Q','foreign',now());
INSERT INTO endpoints(id,module_id,name,description,method,path,active_from) OVERRIDING SYSTEM VALUE VALUES (101,1,'a','','GET','/a',now()),(102,2,'b','','GET','/b',now()),(103,3,'c','','GET','/c',now());
CREATE TABLE slice_progress(project_id text,window_start_us bigint,window_end_us bigint,available_at_us bigint,
watermark_us bigint,required_partitions text[],ready_partitions text[]);
CREATE TABLE slice_summary(project_id text,window_start_us bigint,window_end_us bigint,available_at_us bigint,
filters jsonb,rule_version text,request_count bigint);
CREATE TABLE stats_slice (
project text, row_id text, occurred bigint, visible bigint, module bigint, endpoint bigint,
known boolean, failed boolean, duration bigint, PRIMARY KEY (project,row_id));
INSERT INTO stats_slice VALUES
('P','short',1,1,1,101,true,true,50),
('P','long',2,2,1,101,true,true,100),
('P','other-module',3,3,2,102,true,true,250),
('P','unknown',4,4,1,101,false,true,100),
('P','success',5,5,1,101,true,false,110),
('P','late',2,20,1,101,true,true,150),
('Q','foreign',2,2,1,101,true,true,250);`)
	requireDirectorySQL(t, err)
	fields := map[string]string{"project_id": "project", "record_id": "row_id", "occurred_at_us": "occurred", "available_at_us": "visible",
		"module_id": "module", "endpoint_id": "endpoint", "outcome_known": "known", "outcome_failed": "failed", "duration_us": "duration", "dimension_channel": "module", "dimension_kind": "endpoint"}
	binding := catalog.DatasetBinding{Dataset: "requests", Adapter: "postgres", Source: "pg", Resource: "fixture", DatasetMapping: catalog.DatasetMapping{Version: "v1", Fields: fields}}
	noDetails := binding
	noDetails.Dataset, noDetails.Resource = "aggregate-only", "summary"
	draft := catalog.BoundDraft{Scope: "P", Datasets: []catalog.DatasetBinding{binding, noDetails}}
	id, err := store.SaveBound(t.Context(), "tester", "stats", []byte("namespace: P\nsubject: request\nidentity: [id]\naxis: request\nstart: open\ntarget: closed"), 0, draft)
	requireDirectorySQL(t, err)
	_, err = store.Switch(t.Context(), catalog.Change{Definition: id, Scope: "P", Actor: "tester", RequestID: "publish", Revision: 1})
	requireDirectorySQL(t, err)
	sources, err := pg.NewCountRegistry(db, fmt.Sprintf(`[
{"scope":"P","source_ref":"pg","resource_ref":"fixture","version":"v1","schema":%q,"relation":"stats_slice","assignment_relation":"assignments","details":true,"progress_relation":"slice_progress","summary_relation":"slice_summary"},
{"scope":"P","source_ref":"pg","resource_ref":"summary","version":"v1","schema":%q,"relation":"stats_slice"}]`, schema, schema))
	requireDirectorySQL(t, err)
	token := strings.Repeat("t", 32)
	router := (transport.Directory{Store: store, Bindings: store, CountSources: sources}).Routes(store, nil,
		[]transport.Client{{Name: "console", Scope: "P", Token: token, Queries: true}}, nil, nil, nil)
	return datasetHTTP{router}, "/v1/projects/P/definitions/" + id + "/counts/", token
}

func TestStatisticsDetailClocksAndFilters(t *testing.T) {
	withCatalog(t, func(t *testing.T, db *sql.DB, store postgres.Store) {
		h, prefix, token := sliceRouter(t, db, store)
		path := prefix + "requests/details"
		q := map[string]any{"day": "1970-01-01", "time_zone": "UTC", "page": 1, "page_size": 20, "outcome": "failed"}
		for _, tc := range []struct {
			module, endpoint string
			minimum, cutoff  int
			want             string
		}{
			{"", "", -1, 10, "other-module,long,short"},
			{"1", "", -1, 10, "long,short"},
			{"1", "101", 100, 10, "long"},
			{"1", "101", 100, 20, "long,late"},
			{"", "", -1, 20, "other-module,long,late,short"},
			{"1", "101", 100, 0, ""},
			{"1", "101", 100, -1, "long,late"},
		} {
			delete(q, "module_id")
			delete(q, "endpoint_id")
			delete(q, "min_duration_us")
			delete(q, "as_of_us")
			if tc.module != "" {
				q["module_id"] = tc.module
			}
			if tc.endpoint != "" {
				q["endpoint_id"] = tc.endpoint
			}
			if tc.minimum >= 0 {
				q["min_duration_us"] = tc.minimum
			}
			if tc.cutoff >= 0 {
				q["as_of_us"] = tc.cutoff
			}
			got := h.call(t, token, "POST", path, q, 200)
			cutoff := float64(tc.cutoff)
			if tc.cutoff < 0 {
				cutoff = got["queried_at_us"].(float64)
			}
			if got["start_us"] != float64(0) || got["end_us"] != float64(86400000000) || got["as_of_us"] != cutoff || got["queried_at_us"] == nil {
				t.Fatalf("unexpected window for %v: %v", q, got)
			}
			var ids []string
			for _, item := range got["rows"].([]any) {
				ids = append(ids, item.(map[string]any)["record_id"].(string))
			}
			if strings.Join(ids, ",") != tc.want {
				t.Fatalf("query %v got %v want %s", q, ids, tc.want)
			}
		}
	})
}

func verifyStatisticsSlices(t *testing.T, h datasetHTTP, prefix, token string) {
	t.Helper()
	path := prefix + "requests"
	query := map[string]any{"start_us": 0, "end_us": 10, "as_of_us": 10, "outcome": "failed"}
	result := h.call(t, token, "POST", path, query, 200)
	if result["count"] != float64(3) || result["details_supported"] != true {
		t.Fatal(result)
	}
	query["module_id"] = "1"
	if got := h.call(t, token, "POST", path, query, 200); got["count"] != float64(2) {
		t.Fatal(got)
	}
	query["endpoint_id"], query["min_duration_us"] = "101", 80
	if got := h.call(t, token, "POST", path, query, 200); got["count"] != float64(1) {
		t.Fatal(got)
	}
	verifySliceFacts(t, h, prefix, token, query)
	delete(query, "min_duration_us")
	delete(query, "module_id")
	delete(query, "endpoint_id")
	query["outcome"] = "unknown"
	if got := h.call(t, token, "POST", path, query, 200); got["count"] != float64(1) || got["statistics"].(map[string]any)["failure_rate"] != nil {
		t.Fatal(got)
	}
	query["min_duration_us"] = 10
	h.call(t, token, "POST", path, query, 400)
}

func verifySliceFacts(t *testing.T, h datasetHTTP, prefix, token string, query map[string]any) {
	t.Helper()
	query["page"], query["page_size"] = 1, 1
	check := func(wantID string, more bool) {
		t.Helper()
		view := h.call(t, token, "POST", prefix+"requests/details", query, 200)
		rows := view["rows"].([]any)
		if len(rows) != 1 || rows[0].(map[string]any)["record_id"] != wantID || view["has_more"] != more {
			t.Fatal(view)
		}
	}
	check("long", false)
	query["as_of_us"] = 20
	check("long", true)
	query["page"] = 2
	check("late", false)
	h.call(t, token, "POST", prefix+"aggregate-only/details", query, 422)
	delete(query, "page")
	delete(query, "page_size")
	query["as_of_us"] = 10
}

func verifyForeignFilters(t *testing.T, h datasetHTTP, prefix, token string) {
	t.Helper()
	path := prefix + "requests"
	query := map[string]any{"start_us": 0, "end_us": 10, "as_of_us": 10, "endpoint_id": "101"}
	h.call(t, token, "POST", path, query, 200)
	query["endpoint_id"] = "103"
	h.call(t, token, "POST", path, query, 404)
	query["module_id"] = "1"
	h.call(t, token, "POST", path, query, 404)
	query["endpoint_id"] = "102"
	h.call(t, token, "POST", path, query, 404)
	delete(query, "endpoint_id")
	query["module_id"] = "3"
	h.call(t, token, "POST", path, query, 404)
}
