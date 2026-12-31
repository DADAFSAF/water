//go:build integration && elastic_smoke

package integration

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/DADAFSAF/water/internal/transport"

	"github.com/DADAFSAF/water/internal/source/elasticsearch"
	"github.com/DADAFSAF/water/internal/storage/postgres"
)

// TestLiveElasticsearchPIT exercises the production default on the same read-only
// attempts fixture as TestLiveElasticsearch. No writes are made to the index.
func TestLiveElasticsearchPIT(t *testing.T) {
	origin := os.Getenv("WATER_TEST_ES_URL")
	if origin == "" || os.Getenv("WATER_TEST_ES_KEY") == "" {
		t.Fatal("missing isolated Elasticsearch fixture")
	}
	withCatalog(t, func(t *testing.T, db *sql.DB, store postgres.Store) {
		var schema string
		requireDirectorySQL(t, db.QueryRowContext(t.Context(), "SELECT current_schema()").Scan(&schema))
		pub := publishSourceCapabilities(t, store)
		root := "/v1/projects/P/publications/" + pub
		path := root + "/observations/attempts"
		start := func() (datasetHTTP, string) {
			es, err := elasticsearch.NewRegistry(fmt.Sprintf(`[{"scope":"P","source_ref":"es","resource_ref":"attempts","version":"v1","url":%q,"index":"attempts","api_key_env":"WATER_TEST_ES_KEY"}]`, origin))
			requireDirectorySQL(t, err)
			return searchFixtureRouter(t, store, db, schema, es)
		}
		h, token := start()
		meta := h.call(t, token, "POST", root+"/source-capabilities", map[string]any{"datasets": []string{"attempts"}}, 200)
		ops := contractOperations(t, meta, "attempts")
		for _, name := range []string{"observations", "snapshot", "history", "aggregate", "elapsed"} {
			if ops[name].(map[string]any)["supported"] != (name == "observations") {
				t.Fatal(name, ops)
			}
		}
		first := h.call(t, token, "POST", path, attemptPageRequest(), 200)
		ref, cursor := assertLivePITPage(t, first, pub, "a", "b")
		req := attemptPageRequest()
		req["cursor"] = cursor
		raw, err := json.Marshal(req)
		requireDirectorySQL(t, err)
		restarted, _ := start()
		assertRestartRequired(t, pitResponse(restarted, path, token, raw))
		next := claimLiveCursor(t, h, path, token, raw)
		nextRef, _ := assertLivePITPage(t, next, pub, "c")
		if nextRef != ref {
			t.Fatal("snapshot changed on continuation")
		}
		fresh := restarted.call(t, token, "POST", path, attemptPageRequest(), 200)
		newRef, newCursor := assertLivePITPage(t, fresh, pub, "a", "b")
		if ref == newRef || cursor == newCursor {
			t.Fatal("reused prior snapshot on restart")
		}
		req["cursor"] = newCursor
		last := restarted.call(t, token, "POST", path, req, 200)
		lastRef, _ := assertLivePITPage(t, last, pub, "c")
		if lastRef != newRef {
			t.Fatal("recovery changed snapshot")
		}
		for _, field := range []string{"binding_id", "binding_digest"} {
			if first[field] == nil || next[field] != first[field] || fresh[field] != first[field] || last[field] != first[field] {
				t.Fatal("unstable publication binding", field)
			}
		}
	})
}

func assertLivePITPage(t *testing.T, v map[string]any, pub string, expected ...string) (string, string) {
	t.Helper()
	page := v["page"].(map[string]any)
	rows := page["items"].([]any)
	ref, _ := page["snapshot_ref"].(string)
	cursor, _ := page["next_cursor"].(string)
	if v["publication_id"] != pub || ref == "" || len(rows) != len(expected) || (len(expected) == 2) != (cursor != "") {
		t.Fatal("unexpected page scope or pagination", v)
	}
	if page["snapshot_as_of_us"] != float64(3) || page["observed_max_available_us"] != float64(2) || page["coverage"].(map[string]any)["complete"] != false {
		t.Fatal("wrong visibility or coverage", page)
	}
	for i, id := range expected {
		row := rows[i].(map[string]any)
		if row["record_id"] != id || row["object_id"] != "R" || row["revision"] != float64(1) || row["occurred_at_us"] != float64(1) || row["available_at_us"] != float64(2) {
			t.Fatal("wrong observation", row)
		}
	}
	return ref, cursor
}

func pitResponse(h datasetHTTP, path, token string, body []byte) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(body))
	req = transport.WithClient(req, token)
	req.Header.Set("Accept", "application/json")
	w := httptest.NewRecorder()
	h.handler.ServeHTTP(w, req)
	return w
}

func assertRestartRequired(t *testing.T, w *httptest.ResponseRecorder) {
	t.Helper()
	var result map[string]any
	requireDirectorySQL(t, json.Unmarshal(w.Body.Bytes(), &result))
	if w.Code != 400 || w.Header().Get("Water-Cursor-Action") != "restart-query" || result["page"] != nil {
		t.Fatal("expected cursor rejection", w.Code, result)
	}
}

func claimLiveCursor(t *testing.T, h datasetHTTP, path, token string, body []byte) map[string]any {
	t.Helper()
	start := make(chan struct{})
	results := make(chan *httptest.ResponseRecorder, 2)
	for range 2 {
		go func() { <-start; results <- pitResponse(h, path, token, body) }()
	}
	close(start)
	ok, rejected := <-results, <-results
	if ok.Code != 200 {
		ok, rejected = rejected, ok
	}
	assertRestartRequired(t, rejected)
	if ok.Code != 200 {
		t.Fatal("neither request obtained the next page", ok.Code, ok.Body.String())
	}
	var result map[string]any
	requireDirectorySQL(t, json.Unmarshal(ok.Body.Bytes(), &result))
	return result
}
