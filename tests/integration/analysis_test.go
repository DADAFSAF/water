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
	"github.com/DADAFSAF/water/internal/source/httpobs"
	"github.com/DADAFSAF/water/internal/storage/postgres"
	"github.com/DADAFSAF/water/internal/transport"
	"github.com/DADAFSAF/water/internal/workflow"
)

type analysisFieldFault struct {
	key   string
	value any
	want  string
}

type publishedAnalysisSource struct {
	calls atomic.Int32
	fault atomic.Pointer[analysisFieldFault]
}

func (src *publishedAnalysisSource) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	call := src.calls.Add(1)
	q := r.URL.Query()
	if q.Get("view") != "analysis" || q.Get("project_id") != "demo" || q.Get("object_id") != "G" || q.Get("time_role") != "finish" || q.Get("as_of_us") != "20" || q.Get("binding_digest") == "" {
		w.WriteHeader(400)
		return
	}
	body := map[string]any{"project_id": "demo", "dataset": "population", "contract": "v1", "binding_digest": q.Get("binding_digest"), "complete": true,
		"request": map[string]any{"object_id": "G", "start_us": 0, "end_us": 10, "at_us": 9, "as_of_us": 20, "time_role": "finish"},
		"rows":    []any{map[string]any{"source": "meter", "record_id": "a", "revision": 1, "available_at_us": 20, "times_us": map[string]int{"finish": 9}, "entity_id": "A", "values": map[string]any{"price": map[string]string{"TypeCode": "money", "Text": "2.5", "Unit": "USD"}}}}}
	switch call {
	case 2:
		body["project_id"] = "foreign"
	case 5:
		body["rows"].([]any)[0].(map[string]any)["entity_id"] = " A"
	case 6:
		body["request"].(map[string]any)["object_key"] = []any{}
	case 3, 4:
		times := map[string]any{"finish": nil}
		if call == 4 {
			times["finish"] = 0
		}
		body["rows"].([]any)[0].(map[string]any)["times_us"] = times
	}
	if field := src.fault.Load(); field != nil {
		row := body["rows"].([]any)[0].(map[string]any)
		if field.key == "available_at_us" {
			delete(row, field.key)
		} else {
			row[field.key] = field.value
		}
	}
	_ = json.NewEncoder(w).Encode(body)
}

func TestPublishedAnalysis(t *testing.T) {
	withCatalog(t, func(t *testing.T, _ *sql.DB, store postgres.Store) {
		src := &publishedAnalysisSource{}
		server := httptest.NewServer(src)
		defer server.Close()
		reg, err := httpobs.NewRegistry(`[{"scope":"demo","service":"meter","url":"` + server.URL + `/read","contract":"v1","analysis":true}]`)
		requireDirectorySQL(t, err)
		d := transport.Directory{Bindings: store, ObservationSources: reg}
		store.ValidateSources = d.ValidateSources
		pub := publishAnalysis(t, store)
		clients := []transport.Client{{Token: "query", Scope: "demo", Queries: true}, {Token: "other", Scope: "other", Queries: true}}
		h := datasetHTTP{d.Routes(store, nil, clients, nil, nil, nil)}
		path := "/v1/projects/demo/publications/" + pub + "/analysis/population"
		body := map[string]any{"object_id": "G", "start_us": 0, "end_us": 10, "at_us": 9, "as_of_us": 20}
		h.call(t, "other", "POST", path, body, 403)
		h.call(t, "query", "POST", path, body, 409)
		body["time_role"] = "fake"
		h.call(t, "query", "POST", path, body, 422)
		if src.calls.Load() != 0 {
			t.Fatal("invalid request reached source")
		}
		body["time_role"] = "finish"
		out := h.call(t, "query", "POST", path, body, 200)
		steps := out["report"].(map[string]any)["steps"].([]any)
		if steps[0].(map[string]any)["value"] != "5/2" || steps[1].(map[string]any)["value"] != "1" || out["publication_id"] != pub || src.calls.Load() != 1 {
			t.Fatal(out)
		}
		h.call(t, "query", "POST", path, body, 502)
		body["require_complete"] = true
		checkPublishedTime(t, h.call(t, "query", "POST", path, body, 200), false)
		checkPublishedTime(t, h.call(t, "query", "POST", path, body, 200), true)
		h.call(t, "query", "POST", path, body, 502)
		h.call(t, "query", "POST", path, body, 502)
		checkPublishedTime(t, h.call(t, "query", "POST", path, body, 200), true)
		for _, field := range []analysisFieldFault{
			{"available_at_us", nil, "rows.available_at_us"},
			{"total_for", nil, "total_for"},
			{"total_for", "", "total_for"},
			{"total_for", " G", "total_for"},
			{"record_id", "a ", "rows.record_id"},
			{"times_us", map[string]any{"finish": "broken"}, "rows.times_us"},
			{"source", " ", "rows.source"},
		} {
			src.fault.Store(&field)
			bad := h.call(t, "query", "POST", path, body, 502)
			if bad["code"] != "field_drift" || bad["report"] != nil || bad["drift"].(map[string]any)["field"] != field.want {
				t.Fatal(field, bad)
			}
			src.fault.Store(nil)
			checkPublishedTime(t, h.call(t, "query", "POST", path, body, 200), true)
		}
	})
}

func checkPublishedTime(t *testing.T, out map[string]any, known bool) {
	t.Helper()
	report := out["report"].(map[string]any)
	missing, coverage := float64(1), "incomplete"
	want := []any{nil, nil}
	if known {
		missing, coverage = 0, "complete"
		want = []any{"5/2", "1"}
	}
	steps := report["steps"].([]any)
	if report["complete"] != known || report["missing_role_time"] != missing || len(steps) != len(want) {
		t.Fatal(report)
	}
	for i, item := range steps {
		step := item.(map[string]any)
		m := step["semantics"].(map[string]any)
		if step["value"] != want[i] || m["coverage"] != coverage || m["can_derive"] != known || m["available"] != known {
			t.Fatal(step)
		}
		refs, _ := m["record_refs"].([]any)
		if known && (len(refs) != 1 || refs[0] != float64(0)) || !known && len(refs) != 0 {
			t.Fatal(m)
		}
	}
}

func TestPublishedDurationUnits(t *testing.T) {
	withCatalog(t, func(t *testing.T, _ *sql.DB, store postgres.Store) {
		var nullUnit atomic.Bool
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			q := r.URL.Query()
			rows := []any{}
			for i, v := range []any{
				map[string]any{"TypeCode": "duration", "Text": "0", "Unit": "ms"},
				map[string]any{"TypeCode": "duration", "Text": "0.2"},
				map[string]any{"TypeCode": "duration", "Null": true}, nil} {
				values := map[string]any{}
				if v != nil {
					if i == 1 && nullUnit.Load() {
						v.(map[string]any)["Unit"] = nil
					}
					values["elapsed"] = v
				}
				rows = append(rows, map[string]any{"source": "meter", "record_id": string(rune('A' + i)), "revision": 1, "entity_id": "A", "available_at_us": 20, "times_us": map[string]int{"finish": i}, "values": values})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"project_id": "demo", "dataset": "population", "contract": "v1", "binding_digest": q.Get("binding_digest"), "complete": true,
				"request": map[string]any{"object_id": "G", "start_us": 0, "end_us": 10, "at_us": 9, "as_of_us": 20, "time_role": "finish"}, "rows": rows})
		}))
		defer server.Close()
		reg, err := httpobs.NewRegistry(`[{"scope":"demo","service":"meter","url":"` + server.URL + `/read","contract":"v1","analysis":true}]`)
		requireDirectorySQL(t, err)
		d := transport.Directory{Bindings: store, ObservationSources: reg}
		store.ValidateSources = d.ValidateSources
		var plan workflow.Plan
		requireDirectorySQL(t, json.Unmarshal([]byte(`{"time_roles":["finish"],"steps":[{"id":"mean","op":"average","property":"elapsed","type":"duration","kind":"duration","unit":"ms","bound_unit":"s"}]}`), &plan))
		pub := publishFlow(t, store, &plan)
		h := datasetHTTP{d.Routes(store, nil, []transport.Client{{Token: "q", Scope: "demo", Queries: true}}, nil, nil, nil)}
		nullUnit.Store(true)
		drift := h.call(t, "q", "POST", "/v1/projects/demo/publications/"+pub+"/analysis/population", map[string]any{"object_id": "G", "start_us": 0, "end_us": 10, "at_us": 9, "as_of_us": 20}, 502)
		if drift["code"] != "field_drift" || drift["drift"].(map[string]any)["actual"] != "null" || drift["report"] != nil {
			t.Fatal(drift)
		}
		nullUnit.Store(false)
		for _, strict := range []bool{false, true} {
			result := h.call(t, "q", "POST", "/v1/projects/demo/publications/"+pub+"/analysis/population", map[string]any{"object_id": "G", "start_us": 0, "end_us": 10, "at_us": 9, "as_of_us": 20, "require_complete": strict}, 200)
			step := result["report"].(map[string]any)["steps"].([]any)[0].(map[string]any)
			m := step["measure"].(map[string]any)
			gaps := m["Gaps"].(map[string]any)
			if m["Valid"] != float64(2) || m["Expected"] != float64(4) || gaps["missing_property"] != float64(1) || gaps["null"] != float64(1) || step["semantics"].(map[string]any)["can_derive"] != false {
				t.Fatal(step)
			}
			if strict && step["value"] != nil || !strict && step["value"] != "100" {
				t.Fatal(step)
			}
		}
	})
}

func publishAnalysis(t *testing.T, store postgres.Store) string {
	t.Helper()
	spec := &workflow.Plan{Roles: []string{"start", "finish"}, Steps: []workflow.Step{{ID: "total", Op: "sum", Property: "price", Type: "money", Kind: "decimal", Unit: "USD"}, {ID: "people", Op: "distinct"}}}
	return publishFlow(t, store, spec)
}
func publishFlow(t *testing.T, store postgres.Store, spec *workflow.Plan) string {
	t.Helper()
	bind := catalog.HTTPBinding{Service: "meter", Path: "/read", Dataset: "population", Contract: "v1", Analysis: spec}
	draft := catalog.BoundDraft{Scope: "demo", HTTP: []catalog.HTTPBinding{bind}}
	for _, name := range spec.StateSources {
		extra := bind
		extra.Dataset, extra.Analysis = name, nil
		draft.HTTP = append(draft.HTTP, extra)
	}
	data := []byte("namespace: demo\nsubject: group\nidentity: [id]\naxis: membership\nstart: open\ntarget: closed")
	id, err := store.SaveBound(t.Context(), "tester", "quantity", data, 0, draft)
	requireDirectorySQL(t, err)
	pub, err := store.Switch(t.Context(), catalog.Change{Definition: id, Scope: "demo", Actor: "tester", RequestID: "analysis", Revision: 1})
	requireDirectorySQL(t, err)
	return pub
}

func stateServer(secondary *atomic.Int32) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		dataset := q.Get("dataset")
		if dataset == "second" && secondary.Add(1) == 3 {
			_ = json.NewEncoder(w).Encode(map[string]any{"complete": "wrong"})
			return
		}
		if dataset == "second" && secondary.Load() == 2 {
			w.WriteHeader(503)
			return
		}
		f := map[string]any{"id": "a", "source": dataset, "name": "status", "revision": 1, "evidence_ref": "ref", "occurred_at": "1970-01-01T00:00:00Z", "available_at": "1970-01-01T00:00:00Z",
			"subject": map[string]any{"Namespace": "demo", "TypeCode": "group", "Key": []any{map[string]string{"Name": "id", "Value": "G"}}},
			"value":   map[string]string{"TypeCode": "label", "Text": dataset}}
		facts := []any{f, map[string]any{"source": "other", "available_at": "1970-01-01T00:00:00.000021Z"}}
		if dataset == "second" {
			switch secondary.Load() {
			case 4:
				f["subject"].(map[string]any)["TypeCode"] = "foreign"
			case 5:
				f["value"].(map[string]string)["TypeCode"] = "wrong"
			case 6:
				facts = append(facts, map[string]any{"source": dataset})
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"project_id": "demo", "dataset": dataset, "contract": "v1", "binding_digest": q.Get("binding_digest"), "complete": true,
			"request": map[string]any{"object_id": "G", "start_us": 0, "end_us": 10, "at_us": 9, "as_of_us": 20, "time_role": "finish"},
			"facts":   facts, "rows": []any{}})
	}))
}

func TestAnalysisStateSources(t *testing.T) {
	withCatalog(t, func(t *testing.T, _ *sql.DB, store postgres.Store) {
		var secondary atomic.Int32
		server := stateServer(&secondary)
		defer server.Close()
		reg, err := httpobs.NewRegistry(`[{"scope":"demo","service":"meter","url":"` + server.URL + `/read","contract":"v1","analysis":true}]`)
		requireDirectorySQL(t, err)
		d := transport.Directory{Bindings: store, ObservationSources: reg}
		store.ValidateSources = d.ValidateSources
		spec := &workflow.Plan{Roles: []string{"finish"}, StateSources: []string{"second"}, Steps: []workflow.Step{{ID: "s", Op: "state", Property: "status", Kind: "text", Type: "label", Authority: "second"}, {ID: "users", Op: "distinct"}}}
		first := catalog.HTTPBinding{Service: "meter", Path: "/read", Dataset: "first", Contract: "v1", Analysis: spec}
		second := first
		second.Dataset = "second"
		second.Analysis = nil
		draft := catalog.BoundDraft{Scope: "demo", HTTP: []catalog.HTTPBinding{first, second}}
		src := []byte("namespace: demo\nsubject: group\nidentity: [id]\naxis: phase\nstart: open\ntarget: closed")
		id, err := store.SaveBound(t.Context(), "tester", "states", src, 0, draft)
		requireDirectorySQL(t, err)
		pub, err := store.Switch(t.Context(), catalog.Change{Definition: id, Scope: "demo", Actor: "tester", RequestID: "state", Revision: 1})
		requireDirectorySQL(t, err)
		h := datasetHTTP{d.Routes(store, nil, []transport.Client{{Token: "q", Scope: "demo", Queries: true}}, nil, nil, nil)}
		path := "/v1/projects/demo/publications/" + pub + "/analysis/first"
		for i, available := range []bool{true, false, false, false, false, false} {
			out := h.call(t, "q", "POST", path, map[string]any{"object_id": "G", "start_us": 0, "end_us": 10, "at_us": 9, "as_of_us": 20}, 200)
			report := out["report"].(map[string]any)
			steps := report["steps"].([]any)
			state := steps[0].(map[string]any)["state"].(map[string]any)
			if i == 2 {
				ref := out["state_sources"].([]any)[0].(map[string]any)
				drift := ref["drift"].(map[string]any)
				if drift["field"] != "complete" || drift["metric"] != "state" || drift["dataset"] != "second" || report["declared_state_sources"].([]any)[0] != "second" {
					t.Fatal(out)
				}
			}
			if i == 4 {
				drift := out["state_sources"].([]any)[0].(map[string]any)["drift"].(map[string]any)
				if drift["field"] != "facts.value" || drift["dataset"] != "second" {
					t.Fatal(out)
				}
			}
			if secondary.Load() != int32(i+1) {
				t.Fatal("unexpected secondary read count", secondary.Load())
			}
			if report["complete"] != available || steps[1].(map[string]any)["value"] != "0" {
				t.Fatal(out)
			}
			if available && (state["Conflict"] != true || state["Value"].(map[string]any)["Text"] != "second") {
				t.Fatal(out)
			}
			if !available && out["state_sources"].([]any)[0].(map[string]any)["status"] != "unavailable" {
				t.Fatal(out)
			}
			if !available && (state["Value"] != nil || len(state["Evidence"].([]any)) != 1) {
				t.Fatal(out)
			}
		}
	})
}
