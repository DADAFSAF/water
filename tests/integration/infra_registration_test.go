//go:build integration

package integration

import (
	"database/sql"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DADAFSAF/water/internal/source/infra"
	"github.com/DADAFSAF/water/internal/storage/postgres"
	"github.com/DADAFSAF/water/internal/transport"
)

// TestInfraRegistration only reads the configured Infra. All writes go to
// Water's disposable catalog, never the project registration itself.
func TestInfraRegistration(t *testing.T) {
	origin, id := os.Getenv("WATER_TEST_INFRA_URL"), os.Getenv("WATER_TEST_INFRA_PROJECT")
	if origin == "" && id == "" {
		t.Skip("set WATER_TEST_INFRA_URL and WATER_TEST_INFRA_PROJECT for Infra integration")
	}
	verifyRegistration(t, origin, id)
}

// Exercise the same entry as the optional site check without claiming a
// remote registration. A lookup must precede both the write and the read.
func TestInfraRegistrationOffline(t *testing.T) {
	var reads atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.RequestURI() != "/infra/api/project-registrations/water-lab" {
			t.Errorf("unexpected registration request: %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		reads.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"project_id":"water-lab","enabled":true,"middleware_bindings":[]}`)
	}))
	defer server.Close()
	verifyRegistration(t, server.URL, "water-lab")
	if count := reads.Load(); count != 3 {
		t.Fatalf("expected preflight, creation and readback checks, got %d", count)
	}
}

func verifyRegistration(t *testing.T, origin, id string) {
	t.Helper()
	projects, err := infra.NewProjects(origin)
	requireDirectorySQL(t, err)
	ok, err := projects.Exists(t.Context(), id)
	if err != nil || !ok {
		t.Fatalf("Infra registration unavailable: %v", err)
	}
	withCatalog(t, func(t *testing.T, _ *sql.DB, store postgres.Store) {
		d := transport.Directory{Store: store, Bindings: store, ProjectExists: projects.Exists}
		client := transport.Client{Name: "probe", Token: strings.Repeat("r", 32), Scope: id, Directory: true}
		h := d.Routes(store, nil, []transport.Client{client}, nil, nil, nil)
		path := "/v1/projects/" + id + "/modules"
		api := datasetHTTP{h}
		created := api.call(t, client.Token, http.MethodPost, path, map[string]any{"name": "water-probe", "active_from_us": 0}, 201)
		got := api.call(t, client.Token, http.MethodGet, path+"/"+recordID(t, created), nil, 200)
		if got["name"] != "water-probe" || got["id"] != created["id"] {
			t.Fatal("module readback mismatch")
		}
	})
}

func TestInfraRegistrationContractRecovery(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/infra/api/project-registrations/P" {
			http.NotFound(w, r)
			return
		}
		switch calls.Add(1) {
		case 1:
			_, _ = io.WriteString(w, `{"project_id":"other","project_id":"P"}`)
		case 2:
			w.WriteHeader(503)
		case 3:
			w.WriteHeader(404)
		case 4:
			// Even a parseable prefix must not be accepted after a disconnect.
			w.Header().Set("Content-Length", "100")
			_, _ = io.WriteString(w, `{"project_id":"P"}`)
		case 5:
			select {
			case <-r.Context().Done():
			case <-time.After(8 * time.Second):
				t.Error("registration request was not cancelled at the client deadline")
			}
		default:
			_, _ = io.WriteString(w, `{"project_id":"P","enabled":false}`)
		}
	}))
	defer server.Close()
	projects, err := infra.NewProjects(server.URL)
	requireDirectorySQL(t, err)
	withCatalog(t, func(t *testing.T, db *sql.DB, store postgres.Store) {
		d := transport.Directory{Store: store, Bindings: store, ProjectExists: projects.Exists}
		client := transport.Client{Name: "probe", Token: strings.Repeat("r", 32), Scope: "P", Directory: true}
		api := datasetHTTP{d.Routes(store, nil, []transport.Client{client}, nil, nil, nil)}
		path := "/v1/projects/P/modules"
		body := map[string]any{"name": "water-probe", "active_from_us": 0}
		for i, status := range []int{503, 503, 404, 503, 503} {
			got := api.call(t, client.Token, "POST", path, body, status)
			want := []string{"project_identity_mismatch", "project_unavailable", "project_not_found", "project_unavailable", "project_lookup_timeout"}
			if got["code"] != want[i] {
				t.Fatal(i, got)
			}
			var count int
			requireDirectorySQL(t, db.QueryRowContext(t.Context(), "SELECT count(*) FROM modules WHERE project_id='P'").Scan(&count))
			if count != 0 {
				t.Fatal("wrote a module without confirming project identity")
			}
		}
		created := api.call(t, client.Token, "POST", path, body, 201)
		got := api.call(t, client.Token, "GET", path+"/"+recordID(t, created), nil, 200)
		if calls.Load() != 7 {
			t.Fatalf("unexpected implicit retry or cached decision: %d registration reads", calls.Load())
		}
		if got["id"] != created["id"] || got["name"] != "water-probe" {
			t.Fatal("module readback mismatch")
		}
	})
}
