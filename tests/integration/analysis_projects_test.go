//go:build integration

package integration

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/DADAFSAF/water/internal/catalog"
	"github.com/DADAFSAF/water/internal/source/httpobs"
	"github.com/DADAFSAF/water/internal/source/infra"
	"github.com/DADAFSAF/water/internal/storage/postgres"
	"github.com/DADAFSAF/water/internal/transport"
	"github.com/DADAFSAF/water/internal/workflow"
)

// Identical dataset and object names must resolve only within the selected project.
func TestAnalysisProjectIsolation(t *testing.T) {
	withCatalog(t, func(t *testing.T, _ *sql.DB, store postgres.Store) {
		var reads atomic.Int32
		var registrations []map[string]any
		var clients []transport.Client
		for project, value := range map[string]string{"store": "13", "ads": "29"} {
			server := httptest.NewServer(projectAnalysis(project, value, &reads))
			t.Cleanup(server.Close)
			registrations = append(registrations, map[string]any{"scope": project, "service": "meter", "url": server.URL + "/read", "analysis": true, "contract": "v1"})
			clients = append(clients, transport.Client{Name: project, Scope: project, Queries: true})
		}
		cfg, err := json.Marshal(registrations)
		requireDirectorySQL(t, err)
		registry, err := httpobs.NewRegistry(string(cfg))
		requireDirectorySQL(t, err)
		d := transport.Directory{Bindings: store, ObservationSources: registry}
		store.ValidateSources = d.ValidateSources
		h := datasetHTTP{d.Routes(store, nil, clients, nil, nil, nil)}
		a := publishMeasure(t, store, "store")
		b := publishMeasure(t, store, "ads")
		path := func(project, pub string) string {
			return "/v1/projects/" + project + "/publications/" + pub + "/analysis/volume"
		}
		body := map[string]any{"object_id": "7", "start_us": 0, "end_us": 10, "at_us": 9, "as_of_us": 20}
		h.call(t, "store", "POST", path("ads", b), body, 403)
		h.call(t, "ads", "POST", path("ads", a), body, 404)
		if reads.Load() != 0 {
			t.Fatal("cross-project lookup reached upstream")
		}
		for _, test := range []struct{ project, pub, want string }{{"store", a, "13"}, {"ads", b, "29"}, {"store", a, "13"}} {
			got := h.call(t, test.project, "POST", path(test.project, test.pub), body, 200)
			steps := got["report"].(map[string]any)["steps"].([]any)
			if got["project_id"] != test.project || got["publication_id"] != test.pub || steps[0].(map[string]any)["value"] != test.want {
				t.Fatal(got)
			}
		}
		if reads.Load() != 3 {
			t.Fatal(reads.Load())
		}
		d.ProjectLookup = func(context.Context, string) (infra.Registration, error) {
			return infra.Registration{Exists: true, Classified: true}, nil
		}
		ceiling := transport.Client{Name: "default", Scope: "gateway", Queries: true}
		gateway := d.Gateway(d.Routes(store, nil, []transport.Client{ceiling}, nil, nil, nil), ceiling)
		payload, err := json.Marshal(body)
		requireDirectorySQL(t, err)
		var wg sync.WaitGroup
		for _, tc := range []struct{ project, pub, want string }{{"store", a, "13"}, {"ads", b, "29"}} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				r := httptest.NewRequest("POST", path(tc.project, tc.pub), bytes.NewReader(payload))
				r.Header.Set("Content-Type", "application/json")
				r.Header.Set("X-Water-Project", tc.project)
				r.Header.Set("X-Water-Principal", "alice")
				r.Header.Set("X-Water-Operations", "query")
				w := httptest.NewRecorder()
				gateway.ServeHTTP(w, r)
				var result struct {
					Project     string `json:"project_id"`
					Publication string `json:"publication_id"`
					Report      struct{ Steps []struct{ Value string } }
				}
				if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &result) != nil || result.Project != tc.project || result.Publication != tc.pub || len(result.Report.Steps) != 1 || result.Report.Steps[0].Value != tc.want {
					t.Errorf("%s: %d %s", tc.project, w.Code, w.Body)
				}
			}()
		}
		wg.Wait()
	})
}

func publishMeasure(t *testing.T, store postgres.Store, project string) string {
	t.Helper()
	plan := workflow.Plan{Roles: []string{"finish"}, Default: "finish", Steps: []workflow.Step{{ID: "value", Op: "sum", Property: "quantity", Type: "decimal", Kind: "decimal"}},
		Metrics: workflow.MetricCapabilities{{Property: "quantity", Additive: true, Operations: []string{"sum"}}}}
	draft := catalog.BoundDraft{Scope: project, HTTP: []catalog.HTTPBinding{{Service: "meter", Path: "/read", Dataset: "volume", Contract: "v1", Analysis: &plan}}}
	id, err := store.SaveBound(t.Context(), "tester", "volume", []byte("namespace: "+project+"\nsubject: item\nidentity: [id]"), 0, draft)
	requireDirectorySQL(t, err)
	pub, err := store.Switch(t.Context(), catalog.Change{Definition: id, Scope: project, Actor: "tester", RequestID: "analysis-" + project, Revision: 1})
	requireDirectorySQL(t, err)
	return pub
}

func projectAnalysis(project, value string, reads *atomic.Int32) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		reads.Add(1)
		q := r.URL.Query()
		if q.Get("project_id") != project || q.Get("object_id") != "7" {
			w.WriteHeader(400)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"project_id": project, "dataset": "volume", "contract": "v1", "binding_digest": q.Get("binding_digest"), "complete": true,
			"request": map[string]any{"object_id": "7", "start_us": 0, "end_us": 10, "at_us": 9, "as_of_us": 20, "time_role": "finish"},
			"rows":    []any{map[string]any{"source": "meter", "entity_id": "7", "record_id": "same", "revision": 1, "available_at_us": 9, "times_us": map[string]int{"finish": 8}, "values": map[string]any{"quantity": map[string]string{"TypeCode": "decimal", "Text": value}}}}})
	}
}
