//go:build integration && elastic_smoke

package integration

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/DADAFSAF/water/internal/catalog"
	"github.com/DADAFSAF/water/internal/source"
	"github.com/DADAFSAF/water/internal/storage/postgres"
)

// TestLiveElasticsearch only searches the preloaded disposable fixture.
// The key must be restricted to reading the attempts index.
func TestLiveElasticsearch(t *testing.T) {
	origin := os.Getenv("WATER_TEST_ES_URL")
	const key = "WATER_TEST_ES_KEY"
	if origin == "" || os.Getenv(key) == "" {
		t.Fatal("provide WATER_TEST_ES_URL and WATER_TEST_ES_KEY for the isolated attempts fixture")
	}
	for _, cause := range []error{context.Canceled, context.DeadlineExceeded} {
		t.Run(cause.Error(), func(t *testing.T) { verifyInterruptedSearch(t, origin, key, cause) })
	}
	withCatalog(t, func(t *testing.T, pool *sql.DB, store postgres.Store) {
		var schema string
		requireDirectorySQL(t, pool.QueryRowContext(t.Context(), "select current_schema()").Scan(&schema))
		_, err := pool.ExecContext(t.Context(), "CREATE TABLE test_requests(project text, occurred bigint, available bigint); INSERT INTO test_requests VALUES ('P',1,2),('Q',1,2)")
		requireDirectorySQL(t, err)
		pg, err := sql.Open("pgx", os.Getenv("WATER_TEST_DSN")+" default_transaction_read_only=on")
		requireDirectorySQL(t, err)
		t.Cleanup(func() { closeDB(t, pg) })
		base := "/v1/projects/P/publications/" + publishSourceCapabilities(t, store)
		h, token := searchFixtureRouter(t, store, pg, schema, searchFixture(t, origin, "attempts", key))
		assertAttemptPages(t, h, token, base)

		denied, reader := searchFixtureRouter(t, store, pg, schema, searchFixture(t, origin, "water-denied", key))
		detail := denied.call(t, reader, "POST", base+"/observations/attempts", attemptPageRequest(), 502)
		if _, ok := detail["page"]; ok {
			t.Fatal("denied search returned a page")
		}
		window := map[string]any{"start_us": 0, "end_us": 10, "as_of_us": 3}
		got := denied.call(t, reader, "POST", base+"/counts/requests", window, 200)
		if got["count"] != float64(1) {
			t.Fatal(got)
		}
		_, err = pool.ExecContext(t.Context(), "INSERT INTO test_requests VALUES ('P',2,2),('P',3,3)")
		requireDirectorySQL(t, err)
		if updated := h.call(t, token, "POST", base+"/counts/requests", window, 200); updated["count"] != float64(3) {
			t.Fatal(updated)
		}
		assertAttemptPages(t, h, token, base)
		closeDB(t, pg)
		failed := h.call(t, token, "POST", base+"/counts/requests", window, 502)
		if _, ok := failed["count"]; ok {
			t.Fatal("failed database returned a count")
		}
		assertAttemptPages(t, h, token, base)
	})
}

// Hold the real upstream response at the transport boundary. This tests client
// interruption without assuming anything about Elasticsearch task scheduling.
func verifyInterruptedSearch(t *testing.T, origin, key string, cause error) {
	t.Helper()
	target, err := url.Parse(origin)
	requireDirectorySQL(t, err)
	ctx, stop := context.WithTimeout(t.Context(), 2*time.Second)
	defer stop()
	arrived := make(chan int, 1)
	proxy := httputil.NewSingleHostReverseProxy(target)
	proxy.ModifyResponse = func(resp *http.Response) error {
		arrived <- resp.StatusCode
		if errors.Is(cause, context.Canceled) {
			stop()
		}
		<-ctx.Done()
		return nil
	}
	server := httptest.NewServer(proxy)
	defer server.Close()
	registry := searchFixture(t, server.URL, "attempts", key)
	bad := attemptDataset()
	bad.Fields["record_id"] = "object"
	if _, err := registry.Resolve("P", bad); !errors.Is(err, catalog.ErrInvalidBinding) {
		t.Fatalf("aliased identity fields: %v", err)
	}
	reader, err := registry.Resolve("P", attemptDataset())
	requireDirectorySQL(t, err)
	page, err := reader.Read(ctx, source.Query{ObjectID: "R", EndUS: 10, AsOfUS: 3, Limit: 2})
	if !errors.Is(err, cause) || len(page.Items) != 0 || page.Next != "" {
		t.Fatalf("unexpected interrupted read: %v", err)
	}
	select {
	case status := <-arrived:
		if status != http.StatusOK {
			t.Fatal(status)
		}
	default:
		t.Fatal("upstream search did not succeed before interruption")
	}
}
