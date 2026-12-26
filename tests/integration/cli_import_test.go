//go:build integration

package integration

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/DADAFSAF/water/internal/catalog"
	"github.com/DADAFSAF/water/internal/storage/postgres"
	"github.com/DADAFSAF/water/internal/transport"
)

func buildConsoleCLI(t *testing.T) string {
	t.Helper()
	cli := filepath.Join(t.TempDir(), "water.exe")
	if out, err := exec.CommandContext(t.Context(), "go", "build", "-mod=readonly", "-o", cli, "../../cmd/water").CombinedOutput(); err != nil {
		t.Fatalf("build CLI: %v %s", err, out)
	}
	return cli
}

type importResult struct {
	Applied          bool
	Items            []catalog.EndpointDecision
	failed, conflict bool
	diagnostic       string
}

func (r importResult) check(t *testing.T, apply bool, first, second string) {
	t.Helper()
	if r.failed || r.Applied != apply || len(r.Items) != 2 || r.Items[0].Status != first || r.Items[1].Status != second {
		t.Fatalf("unexpected import: %+v", r)
	}
	for _, item := range r.Items {
		if (item.Status == "new") != (item.ID == "") {
			t.Fatalf("unexpected ID: %+v", item)
		}
	}
}

func TestCLIImportRecovery(t *testing.T) {
	withCatalog(t, func(t *testing.T, _ *sql.DB, store postgres.Store) {
		cli := buildConsoleCLI(t)
		id, err := store.CreateModule(t.Context(), catalog.Module{ProjectID: "P", Name: "cli", Period: catalog.Period{From: time.Unix(0, 0)}})
		requireDirectorySQL(t, err)
		token := strings.Repeat("a", 32)
		start := func() *httptest.Server {
			d := transport.Directory{Store: store, ProjectExists: func(_ context.Context, p string) (bool, error) { return p == "P", nil }}
			clients := []transport.Client{{Name: "writer", Scope: "P", Token: token, Directory: true}}
			server := httptest.NewServer(d.Routes(store, nil, clients, nil, nil, nil))
			t.Cleanup(server.Close)
			return server
		}
		server := start()
		call := func(action, paths string) importResult {
			cmd := exec.CommandContext(t.Context(), cli, "endpoints", action, "P", strconv.FormatInt(id, 10), "0")
			cmd.Env = append(cmd.Environ(), "WATER_BASE_URL="+server.URL, "WATER_TOKEN="+token)
			cmd.Stdin = strings.NewReader("openapi: 3.1.0\npaths: " + paths)
			var diag bytes.Buffer
			cmd.Stderr = &diag
			out, err := cmd.Output()
			var result importResult
			result.failed = err != nil || json.Unmarshal(out, &result) != nil
			result.diagnostic = diag.String()
			result.conflict = err != nil && len(out) == 0 && strings.Contains(result.diagnostic, "HTTP 409")
			return result
		}
		const paths = "{/a: {get: {}}, /b: {delete: {}}}"
		call("preview", paths).check(t, false, "new", "new")
		results := make(chan importResult, 2)
		for range 2 {
			go func() { results <- call("import", paths) }()
		}
		created, conflict := <-results, <-results
		if created.failed {
			created, conflict = conflict, created
		}
		created.check(t, true, "created", "created")
		if !conflict.conflict {
			t.Fatalf("expected conflict: %+v", conflict)
		}
		server.Close()
		server = start()
		recovered := call("preview", paths)
		recovered.check(t, false, "conflict", "conflict")
		for i, item := range recovered.Items {
			if item.ID != created.Items[i].ID {
				t.Fatalf("lost endpoint ID: %+v", item)
			}
		}
		const mixed = "{/a: {get: {}}, /c: {post: {}}}"
		if result := call("import", mixed); !result.conflict {
			t.Fatalf("mixed batch: %+v", result)
		}
		call("preview", mixed).check(t, false, "conflict", "new")
	})
}
