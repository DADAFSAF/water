//go:build integration

package integration

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/DADAFSAF/water/internal/adapter/yi"
	"github.com/DADAFSAF/water/internal/storage/postgres"
	"github.com/DADAFSAF/water/internal/task"
	"github.com/DADAFSAF/water/internal/transport"
)

func TestStandaloneOperationConfig(t *testing.T) {
	withCatalog(t, func(t *testing.T, _ *sql.DB, store postgres.Store) {
		clients, err := transport.LocalClients(`{"queries":true,"timeline":true,"directory":true,"evolution":true}`)
		requireDirectorySQL(t, err)
		runs, err := task.NewRunner(task.Limits{Workers: 1, Entries: 4, PayloadBytes: 1 << 16, Retention: time.Minute}, transport.RunAccess(store, clients, nil), yi.ApplyContext)
		requireDirectorySQL(t, err)
		defer runs.Close()
		routes := func() http.Handler {
			return (transport.Directory{}).Routes(store, nil, clients, yi.ApplyContext, nil, runs)
		}
		call := func(h http.Handler, method, url string, body []byte, status int) []byte {
			t.Helper()
			r := httptest.NewRequest(method, url, bytes.NewReader(body))
			r.Header.Set("Accept", "application/json")
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != status {
				t.Fatalf("%s %s: got %d want %d: %s", method, url, w.Code, status, w.Body.String())
			}
			return w.Body.Bytes()
		}
		for _, tc := range []struct{ operation, fixture, route string }{
			{"query", "facts-request.json", "/v1/queries"},
			{"timeline", "request.json", "/v1/timeline"},
			{"evolution", "evolution.json", "/v1/tasks/evolution"},
		} {
			t.Run(tc.operation, func(t *testing.T) {
				payload, err := os.ReadFile("../../testdata/lifecycle/" + tc.fixture)
				requireDirectorySQL(t, err)
				path := "/v1/operation-configurations/" + tc.operation + "/fixture"
				h := routes()
				call(h, "GET", path, nil, 404)
				call(h, "POST", path, payload, 204)
				call(routes(), "GET", path, nil, 200)
				direct := call(h, "POST", tc.route, payload, 200)
				saved := call(routes(), "POST", path+"/execute", nil, 200)
				var d, s any
				requireDirectorySQL(t, json.Unmarshal(direct, &d))
				requireDirectorySQL(t, json.Unmarshal(saved, &s))
				a, _ := json.Marshal(d)
				b, _ := json.Marshal(s)
				if !bytes.Equal(a, b) {
					t.Fatalf("saved run diverged: direct=%s saved=%s", a, b)
				}
			})
		}
		h := routes()
		path := "/v1/operation-configurations/evolution/fixture/execute"
		submit := func() string {
			req := httptest.NewRequest("POST", path, nil)
			req.Header.Set("Prefer", "respond-async")
			req.Header.Set("Idempotency-Key", "saved-evolution-retry")
			w := httptest.NewRecorder()
			h.ServeHTTP(w, req)
			var receipt struct {
				ID string `json:"run_id"`
			}
			if w.Code != 202 || json.Unmarshal(w.Body.Bytes(), &receipt) != nil || receipt.ID == "" {
				t.Fatalf("missing saved evolution receipt: %d %s", w.Code, w.Body.String())
			}
			return receipt.ID
		}
		id := submit()
		if submit() != id {
			t.Fatal("saved evolution did not reuse receipt")
		}
		call(h, "GET", "/v1/runs/"+id, nil, 200)
		call(h, "POST", "/v1/runs/"+id+"/cancel", nil, 200)

	})
}
