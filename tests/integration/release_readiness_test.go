//go:build integration

package integration

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DADAFSAF/water/internal/storage/postgres"
)

// TestReleaseReadiness exercises the probe Infra actually uses, including a
// restart before the catalog is repaired. All DDL is in a disposable schema.
func TestReleaseReadiness(t *testing.T) {
	withCatalog(t, func(t *testing.T, db *sql.DB, store postgres.Store) {
		binary := buildCatalogWaterd(t, store)
		var upstreamCalls atomic.Int32
		infra := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			upstreamCalls.Add(1)
			w.WriteHeader(http.StatusServiceUnavailable)
		}))
		defer infra.Close()
		binary.infraURL = infra.URL
		var role string
		requireDirectorySQL(t, store.DB.QueryRowContext(t.Context(), "SELECT current_user").Scan(&role))
		binary.withServer(t, "", func(s listingServer) {
			checkReadiness(t, s, 200)
			changeCatalog(t, db, "ALTER TABLE endpoints RENAME COLUMN attributes TO missing_attributes")
			checkReadiness(t, s, 503)
		})
		binary.withProbeStatus(t, "", 503, func(s listingServer) {
			checkReadiness(t, s, 503)
			changeCatalog(t, db, "ALTER TABLE endpoints RENAME COLUMN missing_attributes TO attributes")
			checkReadiness(t, s, 200)
			for _, relation := range []string{"modules", "endpoints", "definitions", "definition_versions", "bindings", "publications"} {
				changeCatalog(t, db, "REVOKE SELECT ON "+relation+" FROM "+role)
				checkReadiness(t, s, 503)
				changeCatalog(t, db, "GRANT SELECT ON "+relation+" TO "+role)
				checkReadiness(t, s, 200)
			}
			checkProbeInterruption(t, db, s)
		})
		if upstreamCalls.Load() != 0 {
			t.Fatal("readiness reached the external registry")
		}

		// A publication-only deployment does not require directory grants.
		binary.infraURL = ""
		changeCatalog(t, db, "REVOKE SELECT ON modules,endpoints,definitions,bindings FROM "+role)
		binary.withServer(t, "", func(s listingServer) {
			checkReadiness(t, s, 200)
			changeCatalog(t, db, "REVOKE SELECT ON publications FROM "+role)
			checkReadiness(t, s, 503)
			changeCatalog(t, db, "GRANT SELECT ON publications TO "+role)
			checkReadiness(t, s, 200)
		})
	})
}

func changeCatalog(t *testing.T, db *sql.DB, statement string) {
	t.Helper()
	_, err := db.ExecContext(t.Context(), statement)
	requireDirectorySQL(t, err)
}

func checkReadiness(t *testing.T, s listingServer, want int) {
	t.Helper()
	if err := requestReadiness(t.Context(), s, want); err != nil {
		t.Fatal(err)
	}
}

func requestReadiness(ctx context.Context, s listingServer, want int) error {
	req, err := http.NewRequestWithContext(ctx, "GET", s.base+"/readyz", nil)
	if err != nil {
		return err
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 256))
	if err != nil {
		return err
	}
	body := ""
	if want == 503 {
		body = "unavailable\n"
	}
	if resp.StatusCode != want || string(raw) != body || resp.Header.Get("X-Request-ID") == "" || resp.Header.Get("Cache-Control") != "no-store" {
		return fmt.Errorf("readiness status %d, want %d with generic response and request ID", resp.StatusCode, want)
	}
	return nil
}

func checkProbeInterruption(t *testing.T, db *sql.DB, s listingServer) {
	t.Helper()
	tx, err := db.BeginTx(t.Context(), nil)
	requireDirectorySQL(t, err)
	defer rollbackListing(t, tx)
	_, err = tx.ExecContext(t.Context(), "LOCK TABLE endpoints IN ACCESS EXCLUSIVE MODE")
	requireDirectorySQL(t, err)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	interrupted := make(chan error, 1)
	go func() { interrupted <- requestReadiness(ctx, s, 503) }()
	waitProbeReaders(t, tx, 1)
	cancel()
	if err := <-interrupted; !errors.Is(err, context.Canceled) {
		t.Fatalf("client interruption: %v", err)
	}
	waitProbeReaders(t, tx, 0)

	start := time.Now()
	results := make(chan error, 3)
	for range cap(results) {
		go func() { results <- requestReadiness(t.Context(), s, 503) }()
	}
	waitProbeReaders(t, tx, 3)
	for range cap(results) {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	if elapsed := time.Since(start); elapsed < 1500*time.Millisecond || elapsed > 5*time.Second {
		t.Fatalf("unexpected probe timeout %v", elapsed)
	}
	waitProbeReaders(t, tx, 0)
	requireDirectorySQL(t, tx.Rollback())
	checkReadiness(t, s, 200)
}

func waitProbeReaders(t *testing.T, tx *sql.Tx, want int) {
	t.Helper()
	deadline := time.Now().Add(1500 * time.Millisecond)
	for {
		var count int
		err := tx.QueryRowContext(t.Context(), "SELECT count(*) FROM pg_locks WHERE relation='endpoints'::regclass AND NOT granted").Scan(&count)
		requireDirectorySQL(t, err)
		if count == want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("blocked readiness readers: got %d, want %d", count, want)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
