//go:build integration

package integration

import (
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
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

// The source has fixed raw revisions. It never reads the hand-checked manifest.
func TestOrderExportContract(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(serveSyntheticOrderExport))
	defer srv.Close()
	verifyOrderExport(t, srv.URL, "")
}

func serveSyntheticOrderExport(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	cutoff, err := strconv.Atoi(q.Get("as_of_us"))
	end, endErr := strconv.Atoi(q.Get("end_us"))
	if r.Method != "GET" || err != nil || endErr != nil || q.Get("object_id") != "demo" || q.Get("start_us") != "0" || q.Get("limit") != "200" {
		w.WriteHeader(400)
		return
	}
	id, module, endpoint, revision, at, visible := "pay", "1", "2", 1, 10, 11
	switch r.URL.Path {
	case "/payment":
	case "/buyer-confirmed":
		id, module, endpoint, at, visible = "receipt", "2", "3", 20, 30
		if cutoff >= 60 {
			revision, at, visible = 2, 50, 60
		}
	default:
		http.NotFound(w, r)
		return
	}
	items := []any{}
	if visible <= cutoff && at < end {
		items = append(items, map[string]any{"object_id": "demo", "record_id": id, "module_id": module, "endpoint_id": endpoint, "revision": revision, "occurred_at_us": at, "available_at_us": visible, "retracted": false})
	}
	coverage := map[string]any{"complete": cutoff <= 90}
	if cutoff > 90 {
		coverage["reason"] = "outside_audit"
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"object_id": "demo", "existence": "present", "coverage": coverage, "items": items})
}

func verifyOrderExport(t *testing.T, origin, seconds string) {
	t.Helper()
	withCatalog(t, func(t *testing.T, _ *sql.DB, store postgres.Store) {
		registry, err := httpobs.NewRegistry(fmt.Sprintf(`[
 {"scope":"demo","service":"orders","contract":"v1","url":"%[1]s/payment"},
 {"scope":"demo","service":"orders","contract":"v1","url":"%[1]s/buyer-confirmed"}]`, origin))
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
		defer func() {
			if err := file.Close(); err != nil {
				t.Error(err)
			}
		}()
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
		if seconds != "" {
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
