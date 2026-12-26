//go:build linux && integration && release_smoke

package integration

import (
	"bytes"
	"database/sql"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/DADAFSAF/water/internal/catalog"
	"github.com/DADAFSAF/water/internal/storage/postgres"
	"github.com/DADAFSAF/water/migrations"
	"github.com/jackc/pgx/v5/pgconn"
)

// TestOfflineHandover only uses newly created clusters and a pinned binary.
func TestOfflineHandover(t *testing.T) {
	pinOfflineRelease(t)
	t.Setenv("LC_ALL", "C")
	source := startReleaseCatalog(t)
	t.Run("restore", source.verifyRestore)
	t.Run("routing", verifyHandoverRouting)
}

type restoredRelease struct {
	schema, role, archive string
	change                catalog.Change
	fixture               analysisServiceFixture
	before                map[string]any
	history               []catalog.Release
}

func (pg releaseCatalog) verifyRestore(t *testing.T) {
	withCatalog(t, func(t *testing.T, pool *sql.DB, store postgres.Store) {
		var r restoredRelease
		requireDirectorySQL(t, store.DB.QueryRowContext(t.Context(), "SELECT current_schema(),current_user").Scan(&r.schema, &r.role))
		r.fixture = newAnalysisFixture(t, store, func(w http.ResponseWriter, req *http.Request) {
			new(publishedAnalysisSource).ServeHTTP(w, req)
		})
		r.before = r.report(t)
		checkPublishedTime(t, r.before, true)
		if r.before["publication_id"] != r.fixture.pub || r.before["binding_digest"] == nil {
			t.Fatal("missing publication or binding before backup")
		}
		first := publishListing(t, store, "listing", "", 1)
		second := publishListing(t, store, "availability", first, 2)
		r.change = catalog.Change{Scope: "demo", Actor: "tester", RequestID: "restore-rollback", ExpectedPublication: second, Revision: 2}
		requireDirectorySQL(t, pool.QueryRowContext(t.Context(), "SELECT definition_id,version_id FROM publications WHERE id=$1", first).Scan(&r.change.Definition, &r.change.RollbackTo))
		history, err := store.ReleaseHistory(t.Context(), "demo", r.change.Definition, "", 5)
		requireDirectorySQL(t, err)
		r.history = history
		r.archive = pg.dump(t, pool)
		// Make the live catalog observably different before starting recovery.
		third := publishListing(t, store, "post_backup", second, 3)
		t.Run("new_cluster", r.verifyTarget)
		current, err := store.ReleaseHistory(t.Context(), "demo", r.change.Definition, "", 5)
		requireDirectorySQL(t, err)
		if len(current) != 3 || !current[0].Active || current[0].Publication != third {
			t.Fatal("restoring or rolling back changed the source catalog")
		}
	})
}

func (r restoredRelease) report(t *testing.T) map[string]any {
	t.Helper()
	var report map[string]any
	f := r.fixture
	f.binary.withServer(t, f.pub, func(s listingServer) {
		report = s.mallCall(t, f.path, f.body, http.StatusOK)
	})
	return report
}

func (pg releaseCatalog) dump(t *testing.T, pool *sql.DB) string {
	t.Helper()
	dir := t.TempDir()
	args := []string{"-h", filepath.Dir(pg.data), "-U", "water_admin", "-d", "water_test", "-Fc"}
	tx, err := pool.BeginTx(t.Context(), nil)
	requireDirectorySQL(t, err)
	defer rollbackListing(t, tx)
	_, err = tx.ExecContext(t.Context(), "LOCK TABLE publications IN ACCESS EXCLUSIVE MODE")
	requireDirectorySQL(t, err)
	out, err := releaseToolResult("pg_dump", append(args, "--lock-wait-timeout=500ms", "-f", filepath.Join(dir, "incomplete.dump"))...)
	if err == nil || !bytes.Contains(out, []byte("publications")) || !bytes.Contains(out, []byte("timeout")) {
		t.Fatalf("expected pg_dump lock timeout: %v %s", err, out)
	}
	requireDirectorySQL(t, tx.Rollback())
	archive := filepath.Join(dir, "catalog.dump")
	runReleaseTool(t, "pg_dump", append(args, "-f", archive)...)
	return archive
}

func (r restoredRelease) verifyTarget(t *testing.T) {
	target := startReleaseCatalog(t)
	admin := attributionDB(t)
	args := []string{"-h", filepath.Dir(target.data), "-U", "water_admin", "-d", "water_test", "--single-transaction", "--exit-on-error", r.archive}
	// pg_dump does not include cluster roles. Retry only after proving the
	// failed transaction left no partial catalog in the new database.
	r.rejectRestore(t, admin, args, r.role)
	changeCatalog(t, admin, "CREATE ROLE "+r.role+" NOLOGIN")
	data, err := os.ReadFile(r.archive)
	requireDirectorySQL(t, err)
	short := filepath.Join(t.TempDir(), "truncated.dump")
	requireDirectorySQL(t, os.WriteFile(short, data[:len(data)/2], 0600))
	broken := append([]string(nil), args...)
	broken[len(broken)-1] = short
	r.rejectRestore(t, admin, broken, "could not read")
	r.interruptRestore(t, admin, args)
	runReleaseTool(t, "pg_restore", args...)
	// Verify durable state with fresh connections, before the first Water read.
	requireDirectorySQL(t, admin.Close())
	target.control(t, "stop", "-m", "fast")
	target.control(t, "start")
	dsn := os.Getenv("WATER_TEST_DSN") + " search_path=" + r.schema
	owner, err := sql.Open("pgx", dsn)
	requireDirectorySQL(t, err)
	defer closeDB(t, owner)
	requireDirectorySQL(t, migrations.Apply(t.Context(), owner))
	r.fixture.binary.catalogDSN = dsn + " role=" + r.role
	runtimeDB, err := sql.Open("pgx", r.fixture.binary.catalogDSN)
	requireDirectorySQL(t, err)
	defer closeDB(t, runtimeDB)
	store := postgres.Store{DB: runtimeDB}
	_, err = runtimeDB.ExecContext(t.Context(), "UPDATE definition_versions SET body='{}' WHERE false")
	var denied *pgconn.PgError
	if !errors.As(err, &denied) || denied.Code != "42501" {
		t.Fatalf("expected insufficient privilege on frozen versions: %v", err)
	}
	if !reflect.DeepEqual(r.before, r.report(t)) {
		t.Fatal("restored report, binding or evidence changed")
	}
	history, err := store.ReleaseHistory(t.Context(), "demo", r.change.Definition, "", 5)
	requireDirectorySQL(t, err)
	if len(history) != 2 || !reflect.DeepEqual(history, r.history) {
		t.Fatal("restored release history differs from backup")
	}
	winner := publishConcurrently(t, store, r.change)
	history, err = store.ReleaseHistory(t.Context(), "demo", r.change.Definition, "", 5)
	requireDirectorySQL(t, err)
	if len(history) != 3 || !history[0].Active || history[0].Publication != winner || history[0].Version != r.change.RollbackTo ||
		history[1].Publication != r.change.ExpectedPublication || history[1].Active || history[2].Active {
		t.Fatal("restored publication history or rollback differs")
	}
	var count, matched int
	const audits = `SELECT count(*),count(*) FILTER (WHERE target_ref=$2 AND action='rollback' AND outcome='ok'
        AND detail->>'version'=$3) FROM audit_events WHERE request_id=$1`
	requireDirectorySQL(t, owner.QueryRowContext(t.Context(), audits, r.change.RequestID, winner, r.change.RollbackTo).Scan(&count, &matched))
	if count != 1 || matched != 1 {
		t.Fatal("expected exactly one successful rollback audit")
	}
}

func (r restoredRelease) rejectRestore(t *testing.T, admin *sql.DB, args []string, reason string) {
	t.Helper()
	out, err := releaseToolResult("pg_restore", args...)
	if err == nil || !bytes.Contains(out, []byte(reason)) {
		t.Fatalf("unexpected restore result: %v %s", err, out)
	}
	r.assertEmpty(t, admin)
}

func (r restoredRelease) assertEmpty(t *testing.T, admin *sql.DB) {
	t.Helper()
	var exists bool
	requireDirectorySQL(t, admin.QueryRowContext(t.Context(), "SELECT to_regnamespace($1) IS NOT NULL", r.schema).Scan(&exists))
	if exists {
		t.Fatal("partial catalog survived restore failure")
	}
}

// Block CREATE SCHEMA in the private target. Only cancel the restore session
// waiting on this transaction, then check the target after releasing the lock.
func (r restoredRelease) interruptRestore(t *testing.T, admin *sql.DB, args []string) {
	t.Helper()
	tx, err := admin.BeginTx(t.Context(), nil)
	requireDirectorySQL(t, err)
	var blocker int
	defer rollbackListing(t, tx)
	requireDirectorySQL(t, tx.QueryRowContext(t.Context(), "SELECT pg_backend_pid()").Scan(&blocker))
	_, err = tx.ExecContext(t.Context(), "CREATE SCHEMA "+r.schema)
	requireDirectorySQL(t, err)
	done := make(chan struct{})
	var out []byte
	var failure error
	go func() {
		defer close(done)
		out, failure = releaseToolResult("pg_restore", args...)
	}()
	t.Cleanup(func() { <-done })
	const interrupt = `SELECT pg_cancel_backend(pid) FROM pg_stat_activity
        WHERE datname=current_database() AND application_name='pg_restore'
          AND usename=current_user AND $1=ANY(pg_blocking_pids(pid))`
	deadline := time.Now().Add(10 * time.Second)
	var cancelled bool
	for time.Now().Before(deadline) {
		err = admin.QueryRowContext(t.Context(), interrupt, blocker).Scan(&cancelled)
		if !errors.Is(err, sql.ErrNoRows) {
			requireDirectorySQL(t, err)
			break
		}
		select {
		case <-done:
			t.Fatalf("restore exited before interruption: %v %s", failure, out)
		case <-time.After(20 * time.Millisecond):
		}
	}
	if !cancelled {
		t.Fatal("restore never blocked on the private schema")
	}
	<-done
	if failure == nil || !bytes.Contains(out, []byte("canceling statement due to user request")) {
		t.Fatalf("expected interrupted restore: %v %s", failure, out)
	}
	requireDirectorySQL(t, tx.Rollback())
	r.assertEmpty(t, admin)
}
