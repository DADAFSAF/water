//go:build integration

package integration

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/DADAFSAF/water/internal/storage/postgres"
	"github.com/DADAFSAF/water/internal/workflow"
)

type primaryProbe struct {
	mode   atomic.Value
	extras atomic.Int32
}

func (p *primaryProbe) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Get("dataset") != "population" {
		p.extras.Add(1)
		serveStatePeriod(w, r, "empty")
		return
	}
	rec := httptest.NewRecorder()
	periodResponse(rec, r)
	var data map[string]any
	if json.NewDecoder(rec.Body).Decode(&data) != nil {
		w.WriteHeader(500)
		return
	}
	status := stateAssertion("population", "status")
	data["facts"] = []any{status}
	current := data["periods"].(map[string]any)["current"].(map[string]any)
	mode, _ := p.mode.Load().(string)
	alterPrimary(mode, status, current, data)
	_ = json.NewEncoder(w).Encode(data)
}

func alterPrimary(mode string, status, current, data map[string]any) {
	switch mode {
	case "wrong_subject":
		status["subject"].(map[string]any)["TypeCode"] = "unknown"
	case "revision_conflict":
		other := stateAssertion("population", "status")
		other["value"].(map[string]any)["Text"] = "unknown"
		data["facts"] = []any{status, other}
	case "wrong_type":
		status["value"].(map[string]any)["TypeCode"] = "amount"
	case "missing_text":
		delete(status["value"].(map[string]any), "Text")
	case "no_value":
		delete(status, "value")
	case "invalid_available":
		status["available_at"] = "unknown"
	case "missing_available":
		delete(status, "available_at")
	case "invalid_watermark":
		current["covered_until_us"] = 11
	case "contradiction":
		current["complete"] = true
	case "wrong_row":
		data["rows"].([]any)[0].(map[string]any)["record_id"] = " "
	case "future":
		status["available_at"] = "1970-01-01T00:00:00.000021Z"
		status["value"].(map[string]any)["Text"] = 42
		status["value"].(map[string]any)["TypeCode"] = "amount"
	}
}

func TestPublishedPrimaryValidation(t *testing.T) {
	withCatalog(t, func(t *testing.T, _ *sql.DB, store postgres.Store) {
		probe := &primaryProbe{}
		srv := httptest.NewServer(probe)
		defer srv.Close()
		plan := periodPlan(t)
		plan.StateSources = []string{"second"}
		plan.Steps = append(plan.Steps, workflow.Step{ID: "status", Op: "state", Property: "status", Kind: "text", Type: "label", Authority: "second"})
		h, path, body := publishedFlowClient(t, store, &plan, srv.URL)
		for _, tc := range []struct{ mode, field string }{
			{"invalid_watermark", "periods.current.covered_until_us"},
			{"contradiction", "periods.current.complete"},
			{"wrong_subject", "facts.subject"},
			{"wrong_row", "rows.record_id"},
			{"revision_conflict", "facts.revision"},
			{"wrong_type", "facts.value"},
			{"no_value", "facts.value"},
			{"missing_text", "facts.value"},
			{"missing_available", "facts.available_at"},
			{"invalid_available", "facts.available_at"},
		} {
			t.Run(tc.mode, func(t *testing.T) {
				probe.mode.Store(tc.mode)
				before := probe.extras.Load()
				out := h.call(t, "query", "POST", path, body, 502)
				if out["report"] != nil || probe.extras.Load() != before {
					t.Errorf("invalid primary reached supplemental source: %v", out)
				}
				if tc.field != "" {
					drift, ok := out["drift"].(map[string]any)
					if !ok || out["code"] != "field_drift" || drift["field"] != tc.field {
						t.Errorf("want drift %s: %v", tc.field, out)
					}
				}
				probe.mode.Store("future")
				before = probe.extras.Load()
				good := h.call(t, "query", "POST", path, body, 200)
				steps := good["report"].(map[string]any)["steps"].([]any)
				state := steps[5].(map[string]any)["state"].(map[string]any)
				if probe.extras.Load() != before+1 || steps[3].(map[string]any)["value"] != "2" || state["Value"].(map[string]any)["Text"] != "second" || len(state["Evidence"].([]any)) != 1 {
					t.Fatal(good)
				}
			})
		}
	})
}
