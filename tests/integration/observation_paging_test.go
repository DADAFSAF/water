//go:build integration

package integration

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync/atomic"
	"testing"

	"github.com/DADAFSAF/water/internal/storage/postgres"
)

func TestObservationPaging125(t *testing.T) {
	withCatalog(t, func(t *testing.T, pool *sql.DB, store postgres.Store) {
		db := attributionDB(t)
		var schema string
		requireDirectorySQL(t, pool.QueryRowContext(t.Context(), "SELECT current_schema()").Scan(&schema))
		table := schema + ".test_requests"
		_, err := pool.ExecContext(t.Context(), "CREATE TABLE "+table+"(project text,occurred bigint,available bigint); INSERT INTO "+table+" SELECT 'P',n,n FROM generate_series(1,125) AS n")
		requireDirectorySQL(t, err)
		var total atomic.Int32
		total.Store(125)
		es := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { pagedHits(t, w, r, int(total.Load())) }))
		defer es.Close()
		pub := publishSourceCapabilities(t, store)
		h, token := capabilityRouter(t, store, db, schema, es.URL)
		base := "/v1/projects/P/publications/" + pub
		walkObservationPages(t, h, token, base)
		total.Store(126)
		_, err = pool.ExecContext(t.Context(), "INSERT INTO "+table+" VALUES ('P',126,126)")
		requireDirectorySQL(t, err)
		query := map[string]any{"start_us": 0, "end_us": 1000, "as_of_us": 1000}
		if got := h.call(t, token, "POST", base+"/counts/requests", query, 200); got["count"] != float64(126) {
			t.Fatal(got)
		}
		query["object_id"], query["page_size"] = "R", 100
		if page := h.call(t, token, "POST", base+"/observations/attempts", query, 200)["page"].(map[string]any); len(page["items"].([]any)) != 100 || page["next_cursor"] == nil {
			t.Fatal(page)
		}
		query["page_size"] = 200
		fresh := h.call(t, token, "POST", base+"/observations/attempts", query, 200)["page"].(map[string]any)
		items := fresh["items"].([]any)
		if len(items) != 126 || items[125].(map[string]any)["record_id"] != "126" {
			t.Fatal("new record missing after refresh")
		}

	})
}

func walkObservationPages(t *testing.T, h datasetHTTP, token, base string) {
	t.Helper()
	window := map[string]any{"start_us": 0, "end_us": 1000, "as_of_us": 1000}
	q := map[string]any{"start_us": 0, "end_us": 1000, "as_of_us": 1000, "object_id": "R", "page_size": 50}
	for _, want := range []int{50, 50, 25} {
		page := h.call(t, token, "POST", base+"/observations/attempts", q, 200)["page"].(map[string]any)
		if len(page["items"].([]any)) != want {
			t.Fatal("wrong page size", page)
		}
		if count := h.call(t, token, "POST", base+"/counts/requests", window, 200); count["count"] != float64(125) {
			t.Fatal(count)
		}
		if cursor, ok := page["next_cursor"].(string); ok {
			q["cursor"] = cursor
		} else if want == 50 {
			t.Fatal("missing cursor")
		}
	}
	q["page_size"] = 100
	h.call(t, token, "POST", base+"/observations/attempts", q, 400)
	delete(q, "cursor")
	page := h.call(t, token, "POST", base+"/observations/attempts", q, 200)["page"].(map[string]any)
	if len(page["items"].([]any)) != 100 {
		t.Fatal(page)
	}
}

func pagedHits(t *testing.T, w http.ResponseWriter, r *http.Request, total int) {
	var input struct {
		Size  int
		After []json.RawMessage `json:"search_after"`
	}
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
		t.Error(err)
		w.WriteHeader(400)
		return
	}
	start := 0
	if len(input.After) > 0 && json.Unmarshal(input.After[0], &start) != nil {
		t.Error("bad search cursor")
	}
	rows := make([]map[string]any, 0, input.Size)
	for n := start + 1; n <= total && n <= start+input.Size; n++ {
		id := strconv.Itoa(n)
		rows = append(rows, map[string]any{"sort": []any{n, id}, "fields": map[string]any{
			"project": []string{"P"}, "object": []string{"R"}, "row": []string{id},
			"occurred": []int{n}, "available": []int{n}, "revision": []int{1},
		}})
	}
	if err := json.NewEncoder(w).Encode(map[string]any{"timed_out": false, "_shards": map[string]int{"failed": 0}, "hits": map[string]any{"hits": rows}}); err != nil {
		t.Error(err)
	}
}
