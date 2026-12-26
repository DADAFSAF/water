//go:build linux && integration && release_smoke

package integration

import (
	"database/sql"
	"net/http"
	"os"
	"reflect"
	"testing"

	"github.com/DADAFSAF/water/internal/storage/postgres"
	"github.com/DADAFSAF/water/internal/task"
)

// Stop PG after both reads reach the database. A cached result must be hidden
// while its access cannot be checked, and must not replace failed reads.
func (pg releaseCatalog) interruptReads(t *testing.T, f listingSource, s listingServer, original task.Result) {
	t.Helper()
	saved := s.submitRun(t, "completed", 45, 202)
	before := s.waitRun(t, saved, task.Succeeded)
	if !reflect.DeepEqual(before.Result, &original) {
		t.Fatal("unexpected result before outage")
	}
	tx, err := f.owner.BeginTx(t.Context(), nil)
	requireDirectorySQL(t, err)
	defer rollbackListing(t, tx)
	_, err = tx.ExecContext(t.Context(), "LOCK TABLE listing_log IN ACCESS EXCLUSIVE MODE")
	requireDirectorySQL(t, err)
	pending := map[string]string{
		"blocked-one": s.submitRun(t, "blocked-one", 45, 202),
		"blocked-two": s.submitRun(t, "blocked-two", 45, 202),
	}
	waitForReaders(t, tx, nil)
	pg.control(t, "stop", "-m", "immediate")
	func() {
		defer pg.control(t, "start")
		// The pre-crash transaction cannot be reused or committed.
		if tx.Rollback() == nil {
			t.Error("transaction unexpectedly survived the database crash")
		}
		checkReadiness(t, s, http.StatusServiceUnavailable)
		s.post(t, s.publication, 45, 503)
		s.submitRun(t, "during-outage", 45, 503)
		s.readRun(t, saved, false, 404)
		s.readRun(t, saved, true, 404)
		s.checkReleaseContract(t)
	}()
	checkReadiness(t, s, 200)
	if !reflect.DeepEqual(s.readRun(t, saved, false, 200), before) {
		t.Fatal("receipt changed while catalog was unavailable")
	}
	for key, id := range pending {
		failed := s.waitRun(t, id, task.Failed)
		if failed.Result != nil || failed.Problem == nil || failed.Problem.Code != "source_unavailable" {
			t.Fatalf("unexpected interrupted read: %+v", failed.Problem)
		}
		if s.submitRun(t, key, 45, 202) != id {
			t.Fatal("replayed a failed read under the same key")
		}
	}
	retry := s.submitRun(t, "during-outage", 45, 202)
	if !reflect.DeepEqual(s.waitRun(t, retry, task.Succeeded).Result, &original) {
		t.Fatal("fresh read after recovery changed the evidence")
	}
}

// Restart waterd before the catalog returns. A cold instance must not require
// another restart and cannot claim a receipt from the terminated instance.
func (pg releaseCatalog) verifyOutageRestart(t *testing.T) {
	withCatalog(t, func(t *testing.T, _ *sql.DB, store postgres.Store) {
		withListingSource(t, store, func(f listingSource, t *testing.T, store postgres.Store) {
			binary := f.buildWaterd(t, store)
			pub := publishListing(t, store, "listing", "", 1)
			var original runReply
			down := false
			defer func() {
				if down {
					pg.control(t, "start")
				}
			}()
			binary.withProcess(t, pub, 200, func(s listingServer, process *os.Process, done <-chan error) {
				id := s.submitRun(t, "restart", 45, 202)
				original = s.waitRun(t, id, task.Succeeded)
				pg.control(t, "stop", "-m", "immediate")
				down = true
				checkReadiness(t, s, 503)
				stopReleaseService(t, process, done)
			})
			binary.withProbeStatus(t, pub, 503, func(s listingServer) {
				s.submitRun(t, "restart", 45, 503)
				checkReadiness(t, s, 503)
				pg.control(t, "start")
				down = false
				checkReadiness(t, s, 200)
				s.readRun(t, original.ID, false, 404)
				id := s.submitRun(t, "restart", 45, 202)
				got := s.waitRun(t, id, task.Succeeded)
				if id == original.ID || !reflect.DeepEqual(got.Result, original.Result) {
					t.Fatal("new process failed to reproduce the original result")
				}
			})
		})
	})
}
