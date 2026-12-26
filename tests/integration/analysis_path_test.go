//go:build integration

package integration

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DADAFSAF/water/internal/catalog"
	"github.com/DADAFSAF/water/internal/core/model"
	"github.com/DADAFSAF/water/internal/core/observation"
	"github.com/DADAFSAF/water/internal/core/semantic"
	"github.com/DADAFSAF/water/internal/source/httpobs"
	"github.com/DADAFSAF/water/internal/storage/postgres"
	"github.com/DADAFSAF/water/internal/transport"
	"github.com/DADAFSAF/water/internal/workflow"
)

func publishCompositePath(t *testing.T, store postgres.Store) string {
	t.Helper()
	dir := func(name, kind string) semantic.Direction {
		return semantic.Direction{Namespace: "demo", Name: name, TypeCode: kind, Min: 1}
	}
	first := semantic.Relation{Forward: dir("assigned", "item"), Inverse: dir("items", "module")}
	second := semantic.Relation{Forward: dir("owned", "module"), Inverse: dir("modules", "project")}
	spec := &workflow.Plan{Roles: []string{"finish"}, Path: []workflow.Hop{
		{Relation: first, Via: "assigned", Keys: []string{"id"}},
		{Relation: second, Via: "owned", Keys: []string{"id"}},
	}, Steps: []workflow.Step{{ID: "path", Op: "relations"}, {ID: "people", Op: "distinct", Requires: "path"}}}
	bind := catalog.HTTPBinding{Service: "meter", Path: "/read", Dataset: "population", Contract: "v1", Analysis: spec}
	draft := catalog.BoundDraft{Scope: "demo", HTTP: []catalog.HTTPBinding{bind}}
	data := []byte("namespace: demo\nsubject: item\nidentity: [site,id]\naxis: phase\nstart: open\ntarget: closed")
	id, err := store.SaveBound(t.Context(), "tester", "routes", data, 0, draft)
	requireDirectorySQL(t, err)
	pub, err := store.Switch(t.Context(), catalog.Change{Definition: id, Scope: "demo", Actor: "tester", RequestID: "route", Revision: 1})
	requireDirectorySQL(t, err)
	return pub
}

func pathSource(calls *atomic.Int32) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		q := r.URL.Query()
		var key []model.KeyPart
		if q.Has("object_id") || json.Unmarshal([]byte(q.Get("object_key")), &key) != nil || len(key) != 2 || key[0].Value != "A|B" || key[1].Value != "C" {
			w.WriteHeader(400)
			return
		}
		if n == 2 {
			key[0].Value = "wrong"
		}
		a := model.ObjectRef{Namespace: "demo", TypeCode: "item", Key: key}
		b := model.ObjectRef{Namespace: "demo", TypeCode: "module", Key: []model.KeyPart{{Name: "id", Value: "m"}}}
		c := model.ObjectRef{Namespace: "demo", TypeCode: "project", Key: []model.KeyPart{{Name: "id", Value: "p"}}}
		link := func(name string, from, to model.ObjectRef) observation.Link {
			return observation.Link{Fact: observation.Fact{Name: name, Source: "s", ID: name, Revision: 1, Subject: from, Target: &to, Occurred: time.UnixMicro(1), Available: time.UnixMicro(2), Evidence: "proof"}}
		}
		links := []observation.Link{link("assigned", a, b), link("owned", b, c)}
		var payload any = links
		switch n {
		case 3:
			payload = links[:1]
		case 4:
			payload = []any{struct {
				observation.Fact
				Until *time.Time
			}{Fact: links[0].Fact}, links[1]}
		case 5:
			// Even without the first edge the second edge has to use the published key.
			links[1].Subject.Key[0].Name = "foreign"
			payload = links[1:]
		case 6:
			duplicate := links[0].Clone()
			duplicate.ID = "another"
			payload = append(links, duplicate)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"project_id": "demo", "dataset": "population", "contract": "v1", "binding_digest": q.Get("binding_digest"), "complete": n != 6,
			"request": map[string]any{"object_key": key, "start_us": 0, "end_us": 10, "at_us": 9, "as_of_us": 20, "time_role": "finish"},
			"links":   payload, "rows": []any{map[string]any{"object_key": key, "source": "meter", "record_id": "r", "revision": 1, "available_at_us": 2, "times_us": map[string]int{"finish": 8}, "entity_id": "A"}}})
	}
}

func TestPublishedCompositePath(t *testing.T) {
	withCatalog(t, func(t *testing.T, _ *sql.DB, store postgres.Store) {
		var calls atomic.Int32
		server := httptest.NewServer(pathSource(&calls))
		defer server.Close()
		reg, err := httpobs.NewRegistry(`[{"scope":"demo","service":"meter","url":"` + server.URL + `/read","contract":"v1","analysis":true}]`)
		requireDirectorySQL(t, err)
		d := transport.Directory{Bindings: store, ObservationSources: reg}
		store.ValidateSources = d.ValidateSources
		pub := publishCompositePath(t, store)
		h := datasetHTTP{d.Routes(store, nil, []transport.Client{{Token: "query", Scope: "demo", Queries: true}}, nil, nil, nil)}
		path := "/v1/projects/demo/publications/" + pub + "/analysis/population"
		body := map[string]any{"start_us": 0, "end_us": 10, "at_us": 9, "as_of_us": 20, "object_id": "C"}
		h.call(t, "query", "POST", path, body, 422)
		delete(body, "object_id")
		a, b := model.KeyPart{Name: "site", Value: "A|B"}, model.KeyPart{Name: "id", Value: "C"}
		for _, bad := range [][]model.KeyPart{{b, a}, {a, a}, {a, b, b}} {
			body["object_key"] = bad
			h.call(t, "query", "POST", path, body, 422)
		}
		if calls.Load() != 0 {
			t.Fatal("invalid identity reached source")
		}
		body["object_key"] = []model.KeyPart{a, b}
		report := h.call(t, "query", "POST", path, body, 200)["report"].(map[string]any)
		hops := report["relation_path"].([]any)
		if len(hops) != 2 || hops[1].(map[string]any)["to"].(map[string]any)["TypeCode"] != "project" || report["steps"].([]any)[1].(map[string]any)["value"] != "1" {
			t.Fatal(report)
		}
		h.call(t, "query", "POST", path, body, 502)
		report = h.call(t, "query", "POST", path, body, 200)["report"].(map[string]any)
		if calls.Load() != 3 || report["relation_path"].([]any)[1].(map[string]any)["gap"] != "missing_link" || report["steps"].([]any)[1].(map[string]any)["skipped"] != true {
			t.Fatal(report)
		}
		checkPathRecovery(t, h, path, body)
	})
}

func checkPathRecovery(t *testing.T, h datasetHTTP, path string, body map[string]any) {
	t.Helper()
	bad := h.call(t, "query", "POST", path, body, 502)
	if bad["code"] != "field_drift" || bad["drift"].(map[string]any)["field"] != "until" || bad["report"] != nil {
		t.Fatal(bad)
	}
	if bad = h.call(t, "query", "POST", path, body, 502); bad["report"] != nil {
		t.Fatal(bad)
	}
	report := h.call(t, "query", "POST", path, body, 200)["report"].(map[string]any)
	steps := report["steps"].([]any)
	links, count := steps[0].(map[string]any), steps[1].(map[string]any)
	if report["complete"] != false || len(report["relation_path"].([]any)) != 1 || links["reason"] != "multiple_links" || links["semantics"].(map[string]any)["coverage"] != "incomplete" || count["reason"] != "prerequisite_unavailable" || count["value"] != nil || count["semantics"].(map[string]any)["coverage"] != "unknown" {
		t.Fatal(report)
	}
	recovered := h.call(t, "query", "POST", path, body, 200)["report"].(map[string]any)
	if recovered["complete"] != true || len(recovered["relation_path"].([]any)) != 2 || recovered["steps"].([]any)[1].(map[string]any)["value"] != "1" {
		t.Fatal(recovered)
	}
}
