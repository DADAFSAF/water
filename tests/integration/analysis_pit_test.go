//go:build integration

package integration

import (
	"database/sql"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/DADAFSAF/water/internal/source/elasticsearch"
	"github.com/DADAFSAF/water/internal/storage/postgres"
)

func TestAnalysisEvidenceContinuation(t *testing.T) {
	withCatalog(t, func(t *testing.T, pool *sql.DB, store postgres.Store) {
		pg := attributionDB(t)
		defer closeDB(t, pg)
		var schema string
		requireDirectorySQL(t, pool.QueryRowContext(t.Context(), "select current_schema()").Scan(&schema))
		_, err := pool.ExecContext(t.Context(), "CREATE TABLE "+schema+".test_requests(project text, occurred bigint, available bigint); INSERT INTO "+schema+".test_requests VALUES ('P',1,2)")
		requireDirectorySQL(t, err)
		es := httptest.NewServer(snapshotAttempts(t))
		defer es.Close()
		search, err := elasticsearch.NewRegistry(fmt.Sprintf(`[{"scope":"P","source_ref":"es","resource_ref":"attempts","version":"v1","url":%q,"index":"attempts"}]`, es.URL))
		requireDirectorySQL(t, err)
		base := "/v1/projects/P/publications/" + publishSourceCapabilities(t, store)
		h, token := searchFixtureRouter(t, store, pg, schema, search)
		body := map[string]any{"object_id": "R", "start_us": 0, "end_us": 10, "as_of_us": 3, "page_size": 1, "evidence_dataset": "attempts"}
		result := h.call(t, token, "POST", base+"/analysis/requests", body, 200)
		if result["partial"] != false || result["aggregate"].(map[string]any)["count"] != float64(1) {
			t.Fatal(result)
		}
		first := result["evidence"].(map[string]any)["page"].(map[string]any)
		delete(body, "evidence_dataset")
		delete(body, "page_size") // Inherit the frozen batch even though the endpoint defaults differ.
		body["cursor"] = first["next_cursor"]
		path := base + "/observations/attempts"
		second := h.call(t, token, "POST", path, body, 200)["page"].(map[string]any)
		if first["snapshot_ref"] == nil || second["snapshot_ref"] != first["snapshot_ref"] || second["observed_max_available_us"] != float64(2) || second["items"].([]any)[0].(map[string]any)["record_id"] != "b" {
			t.Fatal(first, second)
		}
		h.call(t, token, "POST", path, body, 400)
	})
}

func snapshotAttempts(t *testing.T) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/attempts/_pit":
			_, _ = w.Write([]byte(`{"id":"a"}`))
		case "/_pit":
			w.WriteHeader(200)
		case "/_search":
			data, err := io.ReadAll(r.Body)
			if err != nil {
				t.Error(err)
			}
			row := `{"sort":[1,"%s",%d],"fields":{"project":["P"],"object":["R"],"row":["%s"],"occurred":[1],"available":[2],"revision":[1]}}`
			rows := fmt.Sprintf(row, "b", 2, "b")
			if !strings.Contains(string(data), "search_after") {
				rows = fmt.Sprintf(row, "a", 1, "a") + "," + rows
			}
			_, _ = fmt.Fprintf(w, `{"pit_id":"b","timed_out":false,"_shards":{"failed":0},"aggregations":{"progress":{"value":2}},"hits":{"hits":[%s]}}`, rows)
		default:
			t.Error(r.URL)
		}
	}
}
