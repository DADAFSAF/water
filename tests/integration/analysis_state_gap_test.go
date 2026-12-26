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

func TestPublishedStateEvidenceGap(t *testing.T) {
	withCatalog(t, func(t *testing.T, _ *sql.DB, store postgres.Store) {
		var mode atomic.Value
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			serveStatePeriod(w, r, mode.Load().(string))
		}))
		defer server.Close()
		reg, err := httpobs.NewRegistry(`[{"scope":"demo","service":"meter","url":"` + server.URL + `/read","contract":"v1","analysis":true}]`)
		requireDirectorySQL(t, err)
		d := transport.Directory{Bindings: store, ObservationSources: reg}
		store.ValidateSources = d.ValidateSources
		spec := periodPlan(t)
		spec.StateSources = []string{"second"}
		spec.Steps[3].Optional = []string{"status"}
		spec.Steps = append([]workflow.Step{{ID: "status", Op: "state", Property: "status", Kind: "text", Type: "label", Authority: "second"}}, spec.Steps...)
		pub := publishFlow(t, store, &spec)
		h := datasetHTTP{d.Routes(store, nil, []transport.Client{{Token: "query", Scope: "demo", Queries: true}}, nil, nil, nil)}
		path := "/v1/projects/demo/publications/" + pub + "/analysis/population"
		body := map[string]any{"object_id": "G", "start_us": 0, "end_us": 10, "at_us": 9, "as_of_us": 20}
		for _, scenario := range []string{"empty", "primary_missing", "secondary_missing", "timeout", "partial", "foreign", "empty"} {
			mode.Store(scenario)
			if scenario == "foreign" {
				h.call(t, "query", "POST", path, body, 502)
				continue
			}
			out := h.call(t, "query", "POST", path, body, 200)
			checkStatePeriod(t, out, scenario)
		}
	})
}

func serveStatePeriod(w http.ResponseWriter, r *http.Request, mode string) {
	rec := httptest.NewRecorder()
	periodResponse(rec, r)
	var data map[string]any
	if err := json.NewDecoder(rec.Body).Decode(&data); err != nil {
		w.WriteHeader(500)
		return
	}
	dataset := r.URL.Query().Get("dataset")
	data["dataset"] = dataset
	if dataset == "second" {
		if mode == "timeout" {
			<-r.Context().Done()
			return
		}
		data["complete"] = mode != "partial"
		delete(data, "periods")
		delete(data, "rows")
	}
	fact := map[string]any{"id": "evt", "source": "second", "name": "status", "revision": 1, "evidence_ref": "ref", "occurred_at": "1970-01-01T00:00:00Z", "available_at": "1970-01-01T00:00:00Z",
		"subject": map[string]any{"Namespace": "demo", "TypeCode": "group", "Key": []any{map[string]string{"Name": "id", "Value": "G"}}},
		"value":   map[string]string{"TypeCode": "label", "Text": "second"}}
	switch {
	case dataset == "second" && mode != "secondary_missing", mode == "foreign":
		data["facts"] = []any{fact}
	case dataset == "population" && mode != "primary_missing":
		data["facts"] = []any{}
	}
	_ = json.NewEncoder(w).Encode(data)
}

func checkStatePeriod(t *testing.T, out map[string]any, scenario string) {
	t.Helper()
	ref := out["state_sources"].([]any)[0].(map[string]any)
	steps := out["report"].(map[string]any)["steps"].([]any)
	status := steps[0].(map[string]any)
	state := status["state"].(map[string]any)
	change := steps[4].(map[string]any)
	c := change["comparison"].(map[string]any)
	groups := steps[5].(map[string]any)["contributions"].(map[string]any)
	if c["converted"] != "5" || c["delta"] != "2" || groups["west"].(map[string]any)["delta"] != "2" {
		t.Fatal(scenario, change, groups)
	}
	if scenario == "empty" {
		if ref["status"] != "complete" || state["Value"].(map[string]any)["Text"] != "second" || change["missing_optional"] != nil {
			t.Fatal(scenario, status, change)
		}
		return
	}
	if state["Value"] != nil || state["AuthorityUsed"] == "second" || change["missing_optional"].([]any)[0] != "status" {
		t.Fatal(scenario, status, change)
	}
	if status["semantics"].(map[string]any)["coverage"] != "incomplete" || change["semantics"].(map[string]any)["can_derive"] != true {
		t.Fatal(status, change)
	}
	switch scenario {
	case "primary_missing":
		facts := state["Evidence"].([]any)
		if status["reason"] != "missing_evidence" || ref["status"] != "complete" || len(facts) != 1 || facts[0].(map[string]any)["source"] != "second" {
			t.Fatal(status, ref)
		}
	case "timeout", "partial":
		if status["reason"] != "incomplete_state_sources" || ref["status"] != scenario || ref["drift"] != nil {
			t.Fatal(status, ref)
		}
		if scenario == "partial" && len(state["Evidence"].([]any)) != 1 {
			t.Fatal(state)
		}
	default:
		if status["reason"] != "incomplete_state_sources" || ref["status"] != "unavailable" || ref["drift"].(map[string]any)["field"] != "facts" {
			t.Fatal(status, ref)
		}
	}
}
