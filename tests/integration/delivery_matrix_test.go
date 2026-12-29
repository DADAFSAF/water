//go:build integration

package integration

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/DADAFSAF/water/internal/acceptance"
	"github.com/DADAFSAF/water/internal/catalog"
	"github.com/DADAFSAF/water/internal/source/httpobs"
	pg "github.com/DADAFSAF/water/internal/source/postgres"
	"github.com/DADAFSAF/water/internal/storage/postgres"
	"github.com/DADAFSAF/water/internal/transport"
)

// The test source owns the one-request grain. The HTTP reader sees every
// delivery of that same request, including disagreements within a revision.
func TestDeliveryAndCoverageMatrix(t *testing.T) {
	withCatalog(t, func(t *testing.T, db *sql.DB, store postgres.Store) {
		exec := func(stmt string) {
			t.Helper()
			_, err := db.ExecContext(t.Context(), stmt)
			requireDirectorySQL(t, err)
		}
		fixture, err := os.ReadFile("../../testdata/lifecycle/delivery-v1.sql")
		requireDirectorySQL(t, err)
		exec(string(fixture))
		service := httptest.NewServer(deliveryHandler(db))
		defer service.Close()
		router, root := deliveryRoutes(t, db, store, service.URL)
		api := httptest.NewServer(router.handler)
		defer api.Close()
		verify := deliveryVerifier(t, api.URL, root)
		for _, tc := range []struct {
			name, mutation string
			times          []int
			complete       bool
		}{
			{"baseline", "", []int{8}, true},
			{"duplicate", "INSERT INTO deliveries VALUES(2,'r',8)", []int{8, 8}, true},
			{"conflict", "UPDATE deliveries SET happened=7 WHERE seq=2", []int{8, 7}, true},
			{"repaired", "UPDATE deliveries SET happened=8 WHERE seq=2", []int{8, 8}, true},
			{"partition_missing", "UPDATE progress SET ready_partitions='{a}'", []int{8, 8}, false},
			{"partition_restored", "UPDATE progress SET ready_partitions='{a,b}'", []int{8, 8}, true},
		} {
			// Apply earlier steps even when -run selects one checkpoint.
			if tc.mutation != "" {
				exec(tc.mutation)
			}
			t.Run(tc.name, func(t *testing.T) {
				var deliveries, requests int
				requireDirectorySQL(t, db.QueryRowContext(t.Context(), "SELECT count(*),count(DISTINCT id) FROM deliveries").Scan(&deliveries, &requests))
				if deliveries != len(tc.times) || requests != 1 {
					t.Fatalf("unexpected source rows=%d requests=%d", deliveries, requests)
				}
				verifyDeliveryEvidence(t, router, root, tc.times, tc.name == "conflict")
				verifyDeliveryCount(t, router, root, tc.complete)
				verify(t, tc.name == "conflict")
				t.Logf("delivery-v1 mutation=%q source=%d/%d raw=%v coverage=%t first_difference=none", tc.mutation, deliveries, requests, tc.times, tc.complete)
			})
		}
	})
}

func deliveryVerifier(t *testing.T, base, root string) func(*testing.T, bool) {
	t.Helper()
	input, err := os.Open("../../testdata/lifecycle/delivery-v1.json")
	requireDirectorySQL(t, err)
	defer func() { _ = input.Close() }()
	plan, err := acceptance.ReadElapsedPlan(input)
	requireDirectorySQL(t, err)
	if len(plan.Cases) != 2 {
		t.Fatal("expected known and conflicting delivery fixtures")
	}
	verifier, err := acceptance.NewElapsedVerifier(base, "P", strings.TrimPrefix(root, "/v1/projects/P/publications/"), adapterToken)
	requireDirectorySQL(t, err)
	return func(t *testing.T, conflict bool) {
		t.Helper()
		sample := plan.Cases[0]
		if conflict {
			sample = plan.Cases[1]
		}
		if err := verifier.Verify(t.Context(), sample); err != nil {
			t.Fatalf("%s first_difference=%v", sample.Name, err)
		}
	}
}

func deliveryHandler(db *sql.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/start" {
			_, _ = w.Write([]byte(`{"object_id":"x","existence":"present","coverage":{"complete":true},"items":[{"object_id":"x","record_id":"s","revision":1,"occurred_at_us":1,"available_at_us":2,"retracted":false}]}`))
			return
		}
		var items json.RawMessage
		err := db.QueryRowContext(r.Context(), `SELECT json_agg(json_build_object('record_id',id,'object_id','x',
   'revision',1,'occurred_at_us',happened,'available_at_us',9,'retracted',false) ORDER BY seq) FROM deliveries`).Scan(&items)
		if err != nil || r.URL.Path != "/stop" {
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
			return
		}
		_, _ = fmt.Fprintf(w, `{"object_id":"x","existence":"present","coverage":{"complete":true},"items":%s}`, items)
	}
}

func deliveryRoutes(t *testing.T, db *sql.DB, store postgres.Store, origin string) (datasetHTTP, string) {
	t.Helper()
	var schema string
	requireDirectorySQL(t, db.QueryRowContext(t.Context(), "SELECT current_schema()").Scan(&schema))
	counts, err := pg.NewCountRegistry(db, fmt.Sprintf(`[{"scope":"P","source_ref":"pg","resource_ref":"requests","version":"v1","schema":%q,"relation":"request_facts","progress_relation":"progress"}]`, schema))
	requireDirectorySQL(t, err)
	obs, err := httpobs.NewRegistry(fmt.Sprintf(`[{"scope":"P","service":"log","contract":"v1","url":%q},{"scope":"P","service":"log","contract":"v1","url":%q}]`, origin+"/start", origin+"/stop"))
	requireDirectorySQL(t, err)
	d := transport.Directory{CountSources: counts, ObservationSources: obs, Store: store, Bindings: store}
	draft := catalog.BoundDraft{Scope: "P", HTTP: []catalog.HTTPBinding{
		{Dataset: "begin", Service: "log", Contract: "v1", Path: "/start"}, {Dataset: "finish", Service: "log", Contract: "v1", Path: "/stop"},
	}, Elapsed: &catalog.ElapsedSpec{Start: "begin", End: "finish"}, Datasets: []catalog.DatasetBinding{
		{Dataset: "requests", Adapter: "postgres", Source: "pg", Resource: "requests", DatasetMapping: catalog.DatasetMapping{Version: "v1", Fields: map[string]string{
			"project_id": "project", "occurred_at_us": "occurred", "available_at_us": "available", "outcome_known": "known", "outcome_failed": "failed",
		}}},
	}}
	id, err := store.SaveBound(t.Context(), "tester", "delivery", []byte("namespace: P\nsubject: request\nidentity: [id]\naxis: request\nstart: open\ntarget: closed"), 0, draft)
	requireDirectorySQL(t, err)
	pub, err := store.Switch(t.Context(), catalog.Change{Definition: id, Scope: "P", Actor: "tester", RequestID: "delivery-v1", Revision: 1})
	requireDirectorySQL(t, err)
	client := transport.Client{Name: "reader", Scope: "P", Token: adapterToken, Queries: true}
	return datasetHTTP{d.Routes(store, nil, []transport.Client{client}, nil, nil, nil)}, "/v1/projects/P/publications/" + pub
}

func verifyDeliveryEvidence(t *testing.T, h datasetHTTP, root string, times []int, conflict bool) {
	t.Helper()
	q := map[string]any{"object_id": "x", "start_us": 0, "end_us": 10, "as_of_us": 10}
	raw := h.call(t, adapterToken, "POST", root+"/observations/finish", q, 200)
	result := h.call(t, adapterToken, "POST", root+"/elapsed", q, 200)
	end := result["end"].(map[string]any)
	for _, side := range []map[string]any{raw, end} {
		rows := side["page"].(map[string]any)["items"].([]any)
		if len(rows) != len(times) {
			t.Fatalf("delivery count=%d want %d", len(rows), len(times))
		}
		for i, item := range rows {
			row := item.(map[string]any)
			if row["record_id"] != "r" || row["object_id"] != "x" || row["revision"] != float64(1) || row["occurred_at_us"] != float64(times[i]) || row["available_at_us"] != float64(9) {
				t.Fatalf("first different delivery at %d: %v", i, row)
			}
		}
	}
	if conflict {
		if end["reason"] != "conflicting_revision" || result["reason"] != "incomplete_evidence" || result["elapsed_us"] != nil || result["elapsed_value"] != nil {
			t.Fatal(result)
		}
	} else if result["elapsed_us"] != float64(7) || result["elapsed_value"] != "7" || result["elapsed_unit"] != "us" {
		t.Fatal(result)
	}
}

func verifyDeliveryCount(t *testing.T, h datasetHTTP, root string, complete bool) {
	t.Helper()
	q := map[string]any{"start_us": 0, "end_us": 10, "as_of_us": 10, "require_complete": true}
	got := h.call(t, adapterToken, "POST", root+"/counts/requests", q, 200)
	stats := got["statistics"].(map[string]any)
	coverage := got["coverage"].(map[string]any)
	if got["count"] != float64(1) || stats["known"] != float64(1) || stats["failed"] != float64(1) || coverage["complete"] != complete {
		t.Fatal(got)
	}
	if complete {
		rate, _ := stats["failure_rate"].(string)
		assertDecimal(t, &rate, "1")
	} else if coverage["reason"] != "required_partitions_missing" || !reflect.DeepEqual(coverage["missing_partitions"], []any{"b"}) || stats["failure_rate"] != nil {
		t.Fatal(got)
	}
}
