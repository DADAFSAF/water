//go:build integration && order_export

package integration

import (
	"crypto/rand"
	"database/sql"
	"fmt"
	"net/http/httptest"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/DADAFSAF/water/internal/acceptance"
	"github.com/DADAFSAF/water/internal/catalog"
	"github.com/DADAFSAF/water/internal/source/httpobs"
	"github.com/DADAFSAF/water/internal/storage/postgres"
	"github.com/DADAFSAF/water/internal/transport"
)

// TestOrderExport exercises the independently started Java bridge with its synthetic export.
func TestOrderExport(t *testing.T) {
	port, err := strconv.ParseUint(os.Getenv("WATER_TEST_ORDER_PORT"), 10, 16)
	if err != nil || port == 0 {
		t.Fatal("WATER_TEST_ORDER_PORT required")
	}
	withCatalog(t, func(t *testing.T, _ *sql.DB, store postgres.Store) {
		registry, err := httpobs.NewRegistry(fmt.Sprintf(`[
 {"scope":"demo","service":"orders","contract":"v1","url":"http://127.0.0.1:%[1]d/payment"},
 {"scope":"demo","service":"orders","contract":"v1","url":"http://127.0.0.1:%[1]d/buyer-confirmed"}]`, port))
		requireDirectorySQL(t, err)
		d := transport.Directory{Bindings: store, ObservationSources: registry}
		store.ValidateSources = d.ValidateSources
		bound := catalog.BoundDraft{Scope: "demo", Elapsed: &catalog.ElapsedSpec{Start: "paid", End: "receipt"}, HTTP: []catalog.HTTPBinding{
			{Dataset: "paid", Service: "orders", Contract: "v1", Path: "/payment"},
			{Dataset: "receipt", Service: "orders", Contract: "v1", Path: "/buyer-confirmed"},
		}}
		raw := []byte("namespace: demo\nsubject: order\nidentity: [id]\naxis: lifecycle\nstart: paid\ntarget: received")
		id, err := store.SaveBound(t.Context(), "tester", "elapsed", raw, 0, bound)
		requireDirectorySQL(t, err)
		pub, err := store.Switch(t.Context(), catalog.Change{Definition: id, Scope: "demo", Actor: "tester", RequestID: "test", Revision: 1})
		requireDirectorySQL(t, err)
		token := rand.Text() + rand.Text()
		server := httptest.NewServer(d.Routes(store, nil, []transport.Client{{Token: token, Scope: "demo", Queries: true}}, nil, nil, nil))
		defer server.Close()
		verifier, err := acceptance.NewElapsedVerifier(server.URL, "demo", pub, token)
		requireDirectorySQL(t, err)
		file, err := os.Open("../../testdata/httpobs/order-export-acceptance.json")
		requireDirectorySQL(t, err)
		defer file.Close()
		plan, err := acceptance.ReadElapsedPlan(file)
		requireDirectorySQL(t, err)
		if len(plan.Cases) != 5 {
			t.Fatalf("expected five order samples, got %d", len(plan.Cases))
		}
		check := func(t *testing.T, index int) {
			t.Helper()
			sample := plan.Cases[index%len(plan.Cases)]
			if err := verifier.Verify(t.Context(), sample); err != nil {
				t.Fatalf("%s: %v", sample.Name, err)
			}
		}
		for i := range plan.Cases {
			check(t, i)
		}
		if seconds := os.Getenv("WATER_TEST_ORDER_SECONDS"); seconds != "" {
			runOrderLoad(t, seconds, check)
		}
	})
}

// Keep the five hand-checked cases in rotation with at most four outstanding
// queries and 40 scheduled reads per second. The fixture is loopback-only.
func runOrderLoad(t *testing.T, seconds string, check func(*testing.T, int)) {
	t.Helper()
	duration, err := strconv.Atoi(seconds)
	if err != nil || duration < 1 || duration > 3600 {
		t.Fatal("WATER_TEST_ORDER_SECONDS must be 1..3600")
	}
	t.Run("sustained", func(t *testing.T) {
		for i := 0; i < 4; i++ {
			t.Run(fmt.Sprintf("client-%d", i), func(t *testing.T) {
				t.Parallel()
				ticker := time.NewTicker(100 * time.Millisecond)
				defer ticker.Stop()
				deadline := time.Now().Add(time.Duration(duration) * time.Second)
				completed := 0
				var slowest time.Duration
				for time.Now().Before(deadline) {
					start := time.Now()
					check(t, i+completed)
					slowest = max(slowest, time.Since(start))
					completed++
					<-ticker.C
				}
				t.Logf("verified %d queries, slowest %v", completed, slowest)
			})
		}
	})
}
