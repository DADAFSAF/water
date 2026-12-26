//go:build integration

package integration

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/DADAFSAF/water/internal/core/analysis"
	"github.com/DADAFSAF/water/internal/source/httpobs"
	"github.com/DADAFSAF/water/internal/storage/postgres"
	"github.com/DADAFSAF/water/internal/transport"
	"github.com/DADAFSAF/water/internal/workflow"
)

func TestPublishedPeriodConversion(t *testing.T) {
	withCatalog(t, func(t *testing.T, _ *sql.DB, store postgres.Store) {
		server := httptest.NewServer(http.HandlerFunc(periodResponse))
		defer server.Close()
		reg, err := httpobs.NewRegistry(`[{"scope":"demo","service":"meter","url":"` + server.URL + `/read","contract":"v1","analysis":true}]`)
		requireDirectorySQL(t, err)
		d := transport.Directory{Bindings: store, ObservationSources: reg}
		store.ValidateSources = d.ValidateSources
		spec := periodPlan(t)
		pub := publishFlow(t, store, &spec)
		h := datasetHTTP{d.Routes(store, nil, []transport.Client{{Token: "query", Scope: "demo", Queries: true}}, nil, nil, nil)}
		path := "/v1/projects/demo/publications/" + pub + "/analysis/population"
		body := map[string]any{"object_id": "G", "start_us": 0, "end_us": 10, "at_us": 9, "as_of_us": 20}
		result := h.call(t, "query", "POST", path, body, 200)
		steps := result["report"].(map[string]any)["steps"].([]any)
		checkPublishedSemantics(t, result, steps)
		checkPeriodEvidence(t, result)
		verifyPeriodRestart(t, store, path, body, result)
		c := steps[3].(map[string]any)["comparison"].(map[string]any)
		if c["previous"] != "500" || c["converted"] != "5" || c["delta"] != "2" || steps[4].(map[string]any)["contributions"] == nil {
			t.Fatal(result)
		}
		if steps[1].(map[string]any)["end_us"] != float64(3) || steps[2].(map[string]any)["end_us"] != float64(8) || result["report"].(map[string]any)["complete"] != false {
			t.Fatal(result)
		}
		body["require_complete"] = true
		strict := h.call(t, "query", "POST", path, body, 200)["report"].(map[string]any)["steps"].([]any)
		if strict[3].(map[string]any)["skipped"] != true || strict[4].(map[string]any)["contributions"] != nil {
			t.Fatal(strict)
		}
		body["conversion"] = spec.Steps[3].Rule
		h.call(t, "query", "POST", path, body, 400)
	})
}

func periodResponse(w http.ResponseWriter, r *http.Request) {
	basis := analysis.Period{Metric: "price", Version: "v1", Unit: "cent", Grain: "item", Members: "all", Identity: "id", Dedup: "latest_revision", Dimension: "region", Anchor: "finish", Zone: "Asia/Shanghai", Maturity: "final", Complete: true, Additive: true}
	current := basis
	end := int64(8)
	current.Complete = false
	current.CoveredUntil = &end
	current.Version, current.Unit = "v2", "USD"
	item := func(id, value, unit string, at int) any {
		return map[string]any{"source": "meter", "record_id": id, "revision": 1, "available_at_us": 10, "times_us": map[string]int{"finish": at}, "entity_id": "A", "group": "west", "values": map[string]any{"price": map[string]string{"TypeCode": "money", "Text": value, "Unit": unit}}}
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"project_id": "demo", "dataset": "population", "contract": "v1", "binding_digest": r.URL.Query().Get("binding_digest"), "complete": true,
		"request": map[string]any{"object_id": "G", "start_us": 0, "end_us": 10, "at_us": 9, "as_of_us": 20, "time_role": "finish"},
		"rows":    []any{item("1", "500", "cent", 2), item("2", "7", "USD", 7), item("3", "300", "cent", 3), item("4", "12", "USD", 8)}, "periods": map[string]analysis.Period{"previous": basis, "current": current}})
}

func checkPublishedSemantics(t *testing.T, result map[string]any, steps []any) {
	t.Helper()
	report := result["report"].(map[string]any)
	subject := report["subject"].(map[string]any)
	if subject["Namespace"] != "demo" || subject["Key"].([]any)[0].(map[string]any)["Value"] != "G" {
		t.Fatal(subject)
	}
	current := steps[2].(map[string]any)["semantics"].(map[string]any)
	basis := current["basis"].(map[string]any)
	if current["coverage"] != "complete" || basis["complete"] != false || basis["version"] != "v2" || len(current["record_refs"].([]any)) != 1 {
		t.Fatal(current)
	}
	delta := steps[3].(map[string]any)["semantics"].(map[string]any)
	windows := delta["windows"].([]any)
	if delta["unit"] != "USD" || delta["time_zone"] != "Asia/Shanghai" || delta["can_derive"] != true || windows[0].(map[string]any)["end_us"] != float64(3) || windows[1].(map[string]any)["end_us"] != float64(8) {
		t.Fatal(delta)
	}
}

func periodPlan(t *testing.T) workflow.Plan {
	t.Helper()
	var spec workflow.Plan
	err := json.Unmarshal([]byte(`{"time_roles":["finish"],"default_role":"finish","time_zone":"Asia/Shanghai",
 "metric_capabilities":[{"property":"price","operations":["sum","compare","decompose"],"additive":true}],"steps":[
 {"id":"covered","op":"coverage"},
 {"id":"a","op":"sum","property":"price","kind":"decimal","type":"money","unit":"cent","period":"previous"},
 {"id":"b","op":"sum","property":"price","kind":"decimal","type":"money","unit":"USD","period":"current"},
 {"id":"change","op":"compare","required_evidence":["covered"],"inputs":["a","b"],"conversion":{"version":"v3","metric":"price","from_version":"v1","to_version":"v2","grain":"item","numerator":1,"denominator":100}},
 {"id":"groups","op":"decompose","when":{"ref":"change","test":"positive"},"inputs":["change"]}]}`), &spec)
	requireDirectorySQL(t, err)
	return spec
}
