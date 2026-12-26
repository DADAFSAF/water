//go:build integration

package integration

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/DADAFSAF/water/internal/catalog"
	"github.com/DADAFSAF/water/internal/source/elasticsearch"
	pgsource "github.com/DADAFSAF/water/internal/source/postgres"
	"github.com/DADAFSAF/water/internal/storage/postgres"
	"github.com/DADAFSAF/water/internal/transport"
)

func TestBoundSourceCapabilities(t *testing.T) {
	withCatalog(t, func(t *testing.T, pool *sql.DB, store postgres.Store) {
		pg := attributionDB(t)
		var schema string
		requireDirectorySQL(t, pool.QueryRowContext(t.Context(), "select current_schema()").Scan(&schema))
		table := schema + ".test_requests"
		_, err := pool.ExecContext(t.Context(), "CREATE TABLE "+table+"(project text, occurred bigint, available bigint); INSERT INTO "+table+" VALUES ('P',1,2),('Q',1,2),('P',10,2),('P',2,5)")
		requireDirectorySQL(t, err)
		var esTimedOut atomic.Bool
		es := httptest.NewServer(http.HandlerFunc(searchAttemptLog(t, &esTimedOut)))
		defer es.Close()
		pub := publishSourceCapabilities(t, store)
		h, token := capabilityRouter(t, store, pg, schema, es.URL)
		base := "/v1/projects/P/publications/" + pub
		window := map[string]any{"start_us": 0, "end_us": 10, "as_of_us": 3}
		for _, want := range []float64{1, 4} {
			got := h.call(t, token, "POST", base+"/counts/requests", window, 200)
			if got["count"] != want {
				t.Fatal(got)
			}
			if want == 1 {
				_, err = pool.ExecContext(t.Context(), "INSERT INTO "+table+" VALUES ('P',3,2),('P',4,2),('P',5,2)")
				requireDirectorySQL(t, err)
			}
		}
		assertAttemptPages(t, h, token, base)
		assertAnalysisParts(t, h, token, base, "ok", "ok")
		assertAbsentRegistries(t, store, token, base, window)
		assertAnalysisParts(t, h, token, base, "ok", "ok")
		esTimedOut.Store(true)
		assertAnalysisParts(t, h, token, base, "ok", "timeout")
		detail := h.call(t, token, "POST", base+"/observations/attempts", attemptPageRequest(), 504)
		if _, ok := detail["page"]; ok {
			t.Fatal("timed-out Elasticsearch response returned an observation page", detail)
		}
		count := h.call(t, token, "POST", base+"/counts/requests", window, 200)
		if count["count"] != float64(4) {
			t.Fatal("Elasticsearch timeout changed the PostgreSQL count", count)
		}

		esTimedOut.Store(false)
		closeDB(t, pg)
		assertAnalysisParts(t, h, token, base, "unavailable", "ok")
		failed := h.call(t, token, "POST", base+"/counts/requests", window, 502)
		if _, ok := failed["count"]; ok {
			t.Fatal("failed PostgreSQL query returned a count", failed)
		}
		assertAttemptPages(t, h, token, base)
	})
}

func assertAnalysisParts(t *testing.T, h datasetHTTP, token, base, count, evidence string) {
	t.Helper()
	body := map[string]any{"object_id": "R", "start_us": 0, "end_us": 10, "as_of_us": 3, "page_size": 2, "evidence_dataset": "attempts"}
	got := h.call(t, token, "POST", base+"/analysis/requests", body, 200)
	a, e := got["aggregate"].(map[string]any), got["evidence"].(map[string]any)
	if a["status"] != count || e["status"] != evidence || got["partial"] != (count != "ok" || evidence != "ok") {
		t.Fatal(got)
	}
	if count == "ok" && a["count"] != float64(4) || count != "ok" && a["count"] != nil {
		t.Fatal(got)
	}
	if (e["page"] != nil) != (evidence == "ok") {
		t.Fatal(got)
	}
}

func capabilityRouter(t *testing.T, store postgres.Store, db *sql.DB, schema, origin string) (datasetHTTP, string) {
	t.Helper()
	return searchFixtureRouter(t, store, db, schema, searchFixture(t, origin, "attempts", ""))
}

func searchFixtureRouter(t *testing.T, store postgres.Store, db *sql.DB, schema string, es *elasticsearch.Registry) (datasetHTTP, string) {
	t.Helper()
	count, err := pgsource.NewCountRegistry(db, fmt.Sprintf(`[{"scope":"P","source_ref":"pg","resource_ref":"requests","version":"v1","schema":%q,"relation":"test_requests"}]`, schema))
	requireDirectorySQL(t, err)
	token := strings.Repeat("a", 32)
	d := transport.Directory{Store: store, Bindings: store, CountSources: count, SearchSources: es, ProjectExists: func(context.Context, string) (bool, error) { return true, nil }}
	return datasetHTTP{d.Routes(store, nil, []transport.Client{{Name: "reader", Scope: "P", Token: token, Queries: true}}, nil, nil, nil)}, token
}

func searchFixture(t *testing.T, origin, index, keyEnv string) *elasticsearch.Registry {
	t.Helper()
	es, err := elasticsearch.NewRegistry(fmt.Sprintf(`[{"scope":"P","source_ref":"es","resource_ref":"attempts","version":"v1","url":%q,"live_paging":true,"index":%q,"api_key_env":%q}]`, origin, index, keyEnv))
	requireDirectorySQL(t, err)
	return es
}

func publishSourceCapabilities(t *testing.T, store postgres.Store, bindings ...catalog.HTTPBinding) string {
	t.Helper()
	form := catalog.BoundDraft{Scope: "P", HTTP: bindings, Datasets: []catalog.DatasetBinding{
		{Dataset: "requests", Adapter: "postgres", Source: "pg", Resource: "requests", DatasetMapping: catalog.DatasetMapping{Version: "v1",
			Fields: map[string]string{"project_id": "project", "occurred_at_us": "occurred", "available_at_us": "available", "module_id": "module"}}},
		attemptDataset(),
	}}
	data := []byte("namespace: P\nsubject: request\nidentity: [id]\naxis: state\nstart: began\ntarget: done")
	id, err := store.SaveProjectDraft(t.Context(), "writer", "capabilities", data, 0, form)
	requireDirectorySQL(t, err)
	pub, err := store.SwitchProjectDraft(t.Context(), catalog.Change{Definition: id, Scope: "P", Actor: "writer", Revision: 1, RequestID: "capabilities"})
	requireDirectorySQL(t, err)
	return pub
}

func searchAttemptLog(t *testing.T, timedOut *atomic.Bool) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			Size  int
			After []json.RawMessage `json:"search_after"`
			Query json.RawMessage
		}
		if r.Method != "POST" || r.URL.Path != "/attempts/_search" || r.URL.Query().Get("allow_partial_search_results") != "false" ||
			json.NewDecoder(r.Body).Decode(&q) != nil || q.Size != 3 {
			t.Error("invalid ES search")
			w.WriteHeader(400)
			return
		}
		for _, part := range []string{`"project":"P"`, `"object":"R"`, `"occurred":{"gte":0,"lt":10}`, `"available":{"lte":3}`} {
			if !strings.Contains(string(q.Query), part) {
				t.Error("missing ES scope filter", part)
			}
		}
		ids := []string{"a", "b", "c"}
		if len(q.After) > 0 {
			if len(q.After) != 2 || string(q.After[0]) != "1" || string(q.After[1]) != `"b"` {
				t.Error("bad ES cursor")
			}
			ids = ids[2:]
		}
		hits := make([]map[string]any, 0, len(ids))
		for _, id := range ids {
			hits = append(hits, map[string]any{"sort": []any{1, id}, "fields": map[string]any{"project": []string{"P"}, "object": []string{"R"}, "row": []string{id},
				"occurred": []int{1}, "available": []int{2}, "revision": []int{1}, "message": []string{"same content"}}})
		}
		err := json.NewEncoder(w).Encode(map[string]any{"timed_out": timedOut.Load(), "_shards": map[string]int{"failed": 0}, "hits": map[string]any{"hits": hits}})
		if err != nil {
			t.Error(err)
		}
	}
}

func attemptPageRequest() map[string]any {
	return map[string]any{"object_id": "R", "start_us": 0, "end_us": 10, "as_of_us": 3, "limit": 2}
}

func assertAttemptPages(t *testing.T, h datasetHTTP, token, base string) {
	t.Helper()
	req := attemptPageRequest()
	path := base + "/observations/attempts"
	first := h.call(t, token, "POST", path, req, 200)["page"].(map[string]any)
	req["cursor"] = first["next_cursor"]
	second := h.call(t, token, "POST", path, req, 200)["page"].(map[string]any)
	rows := append(first["items"].([]any), second["items"].([]any)...)
	if len(rows) != 3 || second["next_cursor"] != nil {
		t.Fatal(first, second)
	}
	for i, item := range rows {
		r := item.(map[string]any)
		if r["record_id"] != []string{"a", "b", "c"}[i] || r["message"] != "same content" ||
			r["object_id"] != "R" || r["revision"] != float64(1) || r["occurred_at_us"] != float64(1) || r["available_at_us"] != float64(2) || r["retracted"] != false {
			t.Fatal(rows)
		}
	}
	req["object_id"] = "other"
	h.call(t, token, "POST", path, req, 400)
}

func attemptDataset() catalog.DatasetBinding {
	return catalog.DatasetBinding{Dataset: "attempts", Adapter: "elasticsearch", Source: "es", Resource: "attempts", DatasetMapping: catalog.DatasetMapping{Version: "v1",
		Fields: map[string]string{"project_id": "project", "object_id": "object", "occurred_at_us": "occurred", "available_at_us": "available", "record_id": "row", "revision": "revision", "message": "message"}}}
}

func assertAbsentRegistries(t *testing.T, store postgres.Store, token, base string, window map[string]any) {
	t.Helper()
	d := transport.Directory{Bindings: store}
	clients := []transport.Client{{Name: "reader", Scope: "P", Token: token, Queries: true}}
	h := datasetHTTP{d.Routes(store, nil, clients, nil, nil, nil)}
	for path, body := range map[string]any{"/counts/requests": window, "/observations/attempts": attemptPageRequest()} {
		got := h.call(t, token, "POST", base+path, body, 503)
		if got["code"] != "source_unconfigured" || got["count"] != nil || got["page"] != nil {
			t.Fatal(path, got)
		}
	}
	h.call(t, token, "POST", base+"/observations/missing", attemptPageRequest(), 404)
	h.call(t, token, "POST", base+"/observations/requests", attemptPageRequest(), 422)
	assertAnalysisParts(t, h, token, base, "unavailable", "unavailable")
}
