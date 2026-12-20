//go:build integration

package integration

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/DADAFSAF/water/internal/catalog"
	"github.com/DADAFSAF/water/internal/storage/postgres"
)

const currentStartUS = int64(86400000000)

func TestCurrentSourceQueriesPinPerRequest(t *testing.T) {
	withCatalog(t, func(t *testing.T, pool *sql.DB, store postgres.Store) {
		pg := attributionDB(t)
		var schema string
		requireDirectorySQL(t, pool.QueryRowContext(t.Context(), "SELECT current_schema()").Scan(&schema))
		_, err := pool.ExecContext(t.Context(), "INSERT INTO modules(id,project_id,name,active_from) OVERRIDING SYSTEM VALUE VALUES (11,'P','test',now()); CREATE TABLE "+schema+".test_requests(project text,occurred bigint,available bigint,module bigint)")
		requireDirectorySQL(t, err)
		_, err = pool.ExecContext(t.Context(), "INSERT INTO "+schema+".test_requests VALUES ('P',$1,$1,11),('P',$1,$1,12)", currentStartUS)
		requireDirectorySQL(t, err)
		var late atomic.Bool
		es := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { currentLog(t, w, r, late.Load()) }))
		defer es.Close()
		v1 := publishSourceCapabilities(t, store)
		var definition string
		requireDirectorySQL(t, pool.QueryRowContext(t.Context(), "SELECT definition_id FROM publications WHERE id=$1", v1).Scan(&definition))
		h, token := capabilityRouter(t, store, pg, schema, es.URL)
		base := "/v1/projects/P/definitions/" + definition
		date := map[string]any{"day": "1970-01-02", "time_zone": "UTC"}
		first := h.call(t, token, "POST", base+"/counts/requests", date, 200)
		if first["publication_id"] != v1 || first["count"] != float64(2) {
			t.Fatal(first)
		}
		v2 := publishCurrentRevision(t, store, definition, v1)
		late.Store(true)
		assertCurrentReads(t, h, token, base, v2)
	})
}

func publishCurrentRevision(t *testing.T, store postgres.Store, id, current string) string {
	t.Helper()
	draft := []byte("namespace: P\nsubject: request\nidentity: [id]\naxis: state\nstart: pending\ntarget: done")
	_, err := store.Save(t.Context(), "writer", "capabilities", draft, 1)
	requireDirectorySQL(t, err)
	pub, err := store.SwitchProjectDraft(t.Context(), catalog.Change{Definition: id, Scope: "P", Actor: "writer", Revision: 2, ExpectedPublication: current, RequestID: "capabilities-next"})
	requireDirectorySQL(t, err)
	return pub
}

func assertCurrentReads(t *testing.T, h datasetHTTP, token, base, pub string) {
	t.Helper()
	date := map[string]any{"day": "1970-01-02", "time_zone": "UTC", "module_id": "11"}
	count := h.call(t, token, "POST", base+"/counts/requests", date, 200)
	if count["publication_id"] != pub || count["count"] != float64(1) || count["as_of_us"] != count["queried_at_us"] {
		t.Fatal(count)
	}
	observations := map[string]any{"day": "1970-01-02", "time_zone": "UTC", "object_id": "R"}
	current := h.call(t, token, "POST", base+"/observations/attempts", observations, 200)
	prior := currentStartUS + 1
	observations["as_of_us"] = prior
	priorView := h.call(t, token, "POST", base+"/observations/attempts", observations, 200)
	for _, tc := range []struct {
		got  map[string]any
		want int
	}{{current, 2}, {priorView, 1}} {
		page := tc.got["page"].(map[string]any)
		if tc.got["publication_id"] != pub || len(page["items"].([]any)) != tc.want {
			t.Fatal(tc.got)
		}
	}
}

func currentLog(t *testing.T, w http.ResponseWriter, r *http.Request, late bool) {
	var q struct {
		Query struct {
			Bool struct {
				Filter []struct {
					Range map[string]map[string]int64 `json:"range"`
				} `json:"filter"`
			} `json:"bool"`
		} `json:"query"`
	}
	if err := json.NewDecoder(r.Body).Decode(&q); err != nil {
		t.Error(err)
		w.WriteHeader(400)
		return
	}
	var cutoff int64
	for _, f := range q.Query.Bool.Filter {
		if bounds, ok := f.Range["available"]; ok {
			cutoff = bounds["lte"]
		}
	}
	var records []map[string]any
	for i, id := range []string{"a", "b"} {
		available := currentStartUS + int64(i*2)
		if available > cutoff || (i == 1 && !late) {
			continue
		}
		records = append(records, map[string]any{"sort": []any{currentStartUS, id}, "fields": map[string]any{"project": []string{"P"}, "object": []string{"R"},
			"row": []string{id}, "occurred": []int64{currentStartUS}, "available": []int64{available}, "revision": []int{1}}})
	}
	if err := json.NewEncoder(w).Encode(map[string]any{"timed_out": false, "_shards": map[string]int{"failed": 0}, "hits": map[string]any{"hits": records}}); err != nil {
		t.Error(err)
	}
}

// The ordinary route picks the current release on each request. A supplied
// visibility cutoff is a filter and must not be discarded from the ES cursor.
func TestCurrentObservationClocks(t *testing.T) {
	withCatalog(t, func(t *testing.T, db *sql.DB, store postgres.Store) {
		pg := attributionDB(t)
		var schema string
		requireDirectorySQL(t, db.QueryRowContext(t.Context(), "SELECT current_schema()").Scan(&schema))
		var calls atomic.Int32
		es := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			pagedHits(t, w, r, 42)
		}))
		defer es.Close()
		pub := publishSourceCapabilities(t, store)
		var id string
		requireDirectorySQL(t, db.QueryRowContext(t.Context(), "SELECT definition_id FROM publications WHERE id=$1", pub).Scan(&id))
		h, token := capabilityRouter(t, store, pg, schema, es.URL)
		path := "/v1/projects/P/definitions/" + id + "/observations/attempts"
		q := map[string]any{"day": "1970-01-01", "time_zone": "UTC", "object_id": "R"}
		read := func(wantPub string, first string) map[string]any {
			t.Helper()
			got := h.call(t, token, "POST", path, q, 200)
			page := got["page"].(map[string]any)
			rows := page["items"].([]any)
			if got["publication_id"] != wantPub || got["start_us"] != float64(0) || got["end_us"] != float64(currentStartUS) || len(rows) != 20 || rows[0].(map[string]any)["record_id"] != first {
				t.Fatal(got)
			}
			cutoff := got["queried_at_us"]
			if q["as_of_us"] != nil {
				cutoff = q["as_of_us"]
			}
			if got["as_of_us"] != cutoff || cutoff == nil {
				t.Fatal(got)
			}
			q["cursor"] = page["next_cursor"].(string)
			return got
		}
		first := read(pub, "1")
		next := publishCurrentRevision(t, store, id, pub)
		second := read(next, "21")
		if first["queried_at_us"].(float64) >= second["queried_at_us"].(float64) {
			t.Fatal("visibility was not refreshed")
		}
		q["as_of_us"] = float64(1000)
		h.call(t, token, "POST", path, q, 400)
		delete(q, "cursor")
		read(next, "1")
		q["as_of_us"] = float64(1001)
		h.call(t, token, "POST", path, q, 400)
		q["as_of_us"] = float64(1000)
		read(next, "21")
		if calls.Load() != 4 {
			t.Fatalf("expected 4 valid searches, got %d", calls.Load())
		}
	})
}
