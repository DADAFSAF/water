//go:build integration && console_smoke

package integration

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/DADAFSAF/water/internal/storage/postgres"
	"github.com/DADAFSAF/water/internal/task"
)

// TestConsoleGatewaySmoke routes one synthetic Console session to two actual
// processes sharing the catalog and the same Water credential.
func TestConsoleGatewaySmoke(t *testing.T) {
	withCatalog(t, func(t *testing.T, _ *sql.DB, store postgres.Store) {
		withListingSource(t, store, listingSource.verifyGateway)
	})
}

func (f listingSource) verifyGateway(t *testing.T, store postgres.Store) {
	t.Helper()
	binary := f.buildWaterd(t, store)
	publication := publishListing(t, store, "listing", "", 1)
	const key = "gateway-retry"
	var id string
	binary.withServer(t, publication, func(primary listingServer) {
		// Simulate a lost receipt. The retry must resolve to this exact ID.
		id = primary.submitRun(t, key, 45, http.StatusAccepted)
		binary.withServer(t, publication, func(peer listingServer) {
			checkGateway(t, primary, peer, key, id)
		})
		if primary.submitRun(t, key, 45, http.StatusAccepted) != id {
			t.Fatal("gateway retry lost the original task")
		}
	})
	binary.withServer(t, publication, func(replacement listingServer) {
		replacement.readRun(t, id, false, http.StatusNotFound)
		fresh := replacement.submitRun(t, key, 45, http.StatusAccepted)
		got := replacement.waitRun(t, fresh, task.Succeeded)
		if fresh == id || got.Result == nil || got.Result.Final != "listed" || got.Result.Cutoff != 45 {
			t.Fatal("explicit resubmission changed the history")
		}
	})
}

func checkGateway(t *testing.T, primary, peer listingServer, key, id string) {
	t.Helper()
	console := os.Getenv("WATER_SMOKE_CONSOLE_ROOT")
	if console == "" {
		t.Fatal("set WATER_SMOKE_CONSOLE_ROOT to the Console frontend directory")
	}
	input, err := json.Marshal(map[string]any{
		"upstreams": []string{primary.base, peer.base}, "token": primary.token,
		"key": key, "id": id, "body": json.RawMessage(listingBody(t, primary.publication, 45)),
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "node", "../../scripts/console-gateway.mjs", console)
	cmd.Env = consoleTestEnv(os.Environ())
	cmd.Stdin = bytes.NewReader(input)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("Console gateway: %v %s", err, output)
	}
}

// Console and CLI subprocesses only need their explicit fixture credentials.
// Do not inherit a host target, database credentials or a TLS override.
func consoleTestEnv(parent []string) []string {
	env := make([]string, 0, len(parent))
	for _, item := range parent {
		key, _, _ := strings.Cut(item, "=")
		name := strings.ToUpper(key)
		if strings.HasPrefix(name, "WATER_") || strings.HasPrefix(name, "PG") ||
			name == "NODE_EXTRA_CA_CERTS" || name == "NODE_TLS_REJECT_UNAUTHORIZED" {
			continue
		}
		env = append(env, item)
	}
	return env
}

func TestConsoleEnvironmentSmoke(t *testing.T) {
	input := []string{"Path=tools", "water_BASE_URL=unused", "WATER_TOKEN=test",
		"PGPASSWORD=sample", "PgPassFile=unused", "NODE_EXTRA_CA_CERTS=unused",
		"NODE_TLS_REJECT_UNAUTHORIZED=0", "TEMP=local"}
	if !slices.Equal(consoleTestEnv(input), []string{"Path=tools", "TEMP=local"}) {
		t.Fatal("leaked ambient client configuration or lost local tool paths")
	}
}
