//go:build integration

package integration

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/DADAFSAF/water/internal/source/httpobs"
	"github.com/DADAFSAF/water/internal/storage/postgres"
	"github.com/DADAFSAF/water/internal/transport"
	"github.com/DADAFSAF/water/internal/workflow"
)

func TestPublishedBranchEvidence(t *testing.T) {
	withCatalog(t, func(t *testing.T, _ *sql.DB, store postgres.Store) {
		var reads atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			n := reads.Add(1)
			reply := map[string]any{
				"project_id": "demo", "dataset": "population", "contract": "v1", "binding_digest": r.URL.Query().Get("binding_digest"),
				"request":  map[string]any{"object_id": "G", "start_us": 0, "end_us": 10, "at_us": 9, "as_of_us": 20, "time_role": "finish"},
				"complete": true, "rows": []any{},
			}
			if n == 2 || n == 3 {
				reply["rows"] = []any{map[string]any{"source": "s", "record_id": "a", "revision": 1, "available_at_us": 1, "times_us": map[string]int{"finish": 0}, "entity_id": "a"}}
			}
			switch n {
			case 3:
				reply["events"] = []any{}
			case 5:
				reply["events"] = []any{map[string]any{"Object": "G", "Sequence": nil, "available_at": "1970-01-01T00:00:00Z"}}
			case 6:
				reply["events"] = []any{map[string]string{"Object": "G"}}
			case 7:
				reply["facts"] = []any{map[string]string{"source": "population"}}
			}
			_ = json.NewEncoder(w).Encode(reply)
		}))
		defer server.Close()
		reg, err := httpobs.NewRegistry(`[{"scope":"demo","service":"meter","url":"` + server.URL + `/read","contract":"v1","analysis":true}]`)
		requireDirectorySQL(t, err)
		d := transport.Directory{Bindings: store, ObservationSources: reg}
		store.ValidateSources = d.ValidateSources
		spec := &workflow.Plan{Roles: []string{"finish"}, Steps: []workflow.Step{
			{ID: "n", Op: "distinct"},
			{ID: "history", Op: "timeline", When: &workflow.Condition{Ref: "n", Test: "positive"}, Stop: true},
			{ID: "fallback", Op: "distinct", When: &workflow.Condition{Ref: "history", Test: "missing"}},
		}}
		pub := publishFlow(t, store, spec)
		clients := []transport.Client{{Token: "q", Scope: "demo", Queries: true, Timeline: true}, {Token: "limited", Scope: "demo", Queries: true}}
		h := datasetHTTP{d.Routes(store, nil, clients, nil, nil, nil)}
		path := "/v1/projects/demo/publications/" + pub + "/analysis/population"
		body := map[string]any{"object_id": "G", "start_us": 0, "end_us": 10, "at_us": 9, "as_of_us": 20}
		h.call(t, "limited", "POST", path, body, 403)
		for n, reason := range []string{"condition_false", "missing_evidence", "no_visible_events", "condition_false"} {
			out := h.call(t, "q", "POST", path, body, 200)
			report := out["report"].(map[string]any)
			steps := report["steps"].([]any)
			event := steps[1].(map[string]any)
			fallback := steps[2].(map[string]any)
			if reads.Load() != int32(n+1) || event["reason"] != reason || report["complete"] != (n == 2) {
				t.Fatal(n, out)
			}
			if reason == "condition_false" {
				if fallback["value"] != "0" || fallback["skipped"] != nil {
					t.Fatal(fallback)
				}
			} else if fallback["reason"] != "stopped" || fallback["value"] != nil {
				t.Fatal(fallback)
			}
		}
		for _, field := range []string{"sequence", "events.available_at", "facts.available_at"} {
			bad := h.call(t, "q", "POST", path, body, 502)
			if bad["code"] != "field_drift" || bad["report"] != nil || bad["drift"].(map[string]any)["field"] != field {
				t.Fatal(field, bad)
			}
		}
		if got := h.call(t, "q", "POST", path, body, 200)["report"].(map[string]any); got["steps"].([]any)[1].(map[string]any)["reason"] != "condition_false" || reads.Load() != 8 {
			t.Fatal(got)
		}
	})
}
