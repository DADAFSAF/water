//go:build integration

package integration

import (
	"database/sql"
	"net/http"
	"os"
	"strings"
	"testing"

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
