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

func publishedFlowClient(t *testing.T, store postgres.Store, spec *workflow.Plan, url string) (datasetHTTP, string, map[string]any) {
	t.Helper()
	reg, err := httpobs.NewRegistry(`[{"scope":"demo","service":"meter","url":"` + url + `/read","contract":"v1","analysis":true}]`)
	requireDirectorySQL(t, err)
	d := transport.Directory{Bindings: store, ObservationSources: reg}
	store.ValidateSources = d.ValidateSources
	pub := publishFlow(t, store, spec)
	h := datasetHTTP{d.Routes(store, nil, []transport.Client{{Token: "query", Scope: "demo", Queries: true}}, nil, nil, nil)}
	body := map[string]any{"object_id": "G", "start_us": 0, "end_us": 10, "at_us": 9, "as_of_us": 20}
	return h, "/v1/projects/demo/publications/" + pub + "/analysis/population", body
}

type periodFault struct {
	name         string
	until        any
	omitComplete bool
}

func periodSource(mode *atomic.Pointer[periodFault]) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		rec := httptest.NewRecorder()
		periodResponse(rec, r)
		var data map[string]any
		if json.NewDecoder(rec.Body).Decode(&data) != nil {
			w.WriteHeader(500)
			return
		}
		periods := data["periods"].(map[string]any)
		current := periods["current"].(map[string]any)
		current["complete"] = true
		current["covered_until_us"] = 10
		if f := mode.Load(); f != nil {
			basis := periods[f.name].(map[string]any)
			basis["covered_until_us"] = f.until
			if f.omitComplete {
				delete(basis, "complete")
			}
		}
		_ = json.NewEncoder(w).Encode(data)
	}
}

func TestPublishedPeriodScope(t *testing.T) {
	for _, tc := range []struct {
		scope, unused, want string
		index               int
	}{
		{"current", "previous", "19", 2}, {"previous", "current", "800", 1}, {"both", "", "11", 3},
	} {
		t.Run(tc.scope, func(t *testing.T) {
			withCatalog(t, func(t *testing.T, _ *sql.DB, store postgres.Store) {
				var fault atomic.Pointer[periodFault]
				server := httptest.NewServer(periodSource(&fault))
				defer server.Close()
				spec := periodPlan(t)
				step := tc.index
				if tc.unused != "" {
					spec.Steps = []workflow.Step{spec.Steps[step]}
					step = 0
				}
				h, path, body := publishedFlowClient(t, store, &spec, server.URL)
				verify := func(t *testing.T) {
					t.Helper()
					out := h.call(t, "query", "POST", path, body, 200)
					report := out["report"].(map[string]any)
					result := report["steps"].([]any)[step].(map[string]any)
					if report["complete"] != true || result["value"] != tc.want || result["semantics"].(map[string]any)["can_derive"] != true {
						t.Fatal(result)
					}
				}
				verify(t)
				for _, period := range []string{"previous", "current"} {
					partial := 3
					if period == "current" {
						partial = 8
					}
					for _, bad := range []struct {
						until any
						field string
						omit  bool
					}{
						{11, "covered_until_us", false}, {partial, "complete", false}, {nil, "covered_until_us", false}, {"10", "covered_until_us", false}, {partial, "complete", true},
					} {
						fault.Store(&periodFault{name: period, until: bad.until, omitComplete: bad.omit})
						if period == tc.unused {
							verify(t)
							continue
						}
						out := h.call(t, "query", "POST", path, body, 502)
						if out["report"] != nil {
							t.Fatal(out)
						}
						if out["code"] != "field_drift" || out["drift"].(map[string]any)["field"] != "periods."+period+"."+bad.field {
							t.Fatal(out)
						}
						fault.Store(nil)
						verify(t)
					}
				}
			})
		})
	}
}
