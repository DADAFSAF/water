//go:build linux && integration && release_smoke

package integration

import (
	"context"
	"crypto/rand"
	"database/sql"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/DADAFSAF/water/internal/storage/postgres"
	"github.com/DADAFSAF/water/internal/task"
)

// TestOfflineRelease uses only its own Unix socket and private data directory.
// Never accept a caller's PostgreSQL target for the stop/restart scenario.
func TestOfflineRelease(t *testing.T) {
	pinOfflineRelease(t)
	pg := startReleaseCatalog(t)
	t.Run("readiness", TestReleaseReadiness)
	t.Run("probe_deadline", TestReadinessDeadline)
	t.Run("elapsed", TestElapsedWaterd)
	t.Run("evolution", TestListingWaterd)
	t.Run("period", TestPublishedPeriodConversion)
	t.Run("restart", TestPublishedAnalysisRestart)
	t.Run("failover", TestPublishedAnalysisFailover)
	t.Run("service_stop", verifyServiceStop)
	t.Run("database_outage", pg.verifyRecovery)
	t.Run("outage_restart", pg.verifyOutageRestart)
}

// Freeze the pair for all subtests, even if the supplied files change between
// restarts. The normal release checks still run on each executable copy.
func pinOfflineRelease(t *testing.T) {
	t.Helper()
	if !filepath.IsAbs(*releasePath) || os.Geteuid() == 0 {
		t.Fatal("require a trusted absolute -water.release path and a non-root Linux user")
	}
	input := *releasePath
	pinned := filepath.Join(t.TempDir(), "waterd")
	data, manifest, _ := readRelease(t, input)
	if err := os.WriteFile(pinned, data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pinned+".json", manifest, 0600); err != nil {
		t.Fatal(err)
	}
	*releasePath = pinned
	t.Cleanup(func() { *releasePath = input })
}

type releaseCatalog struct{ data, log string }

func startReleaseCatalog(t *testing.T) releaseCatalog {
	t.Helper()
	// Do not inherit pg_service.conf selection, host lists or authentication.
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		if strings.HasPrefix(key, "PG") {
			t.Setenv(key, "")
			if err := os.Unsetenv(key); err != nil {
				t.Fatal(err)
			}
		}
	}
	root := t.TempDir()
	if !filepath.IsAbs(root) || len(root) > 86 || !regexp.MustCompile("^[a-zA-Z0-9_./-]+$").MatchString(root) {
		t.Fatal("use a short, simple absolute TMPDIR for the private PG socket")
	}
	pg := releaseCatalog{data: filepath.Join(root, "data"), log: filepath.Join(root, "postgres.log")}
	pass := filepath.Join(root, "pw")
	secret := rand.Text()
	if err := os.WriteFile(pass, []byte(secret+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PGPASSWORD", secret)
	runReleaseTool(t, "initdb", "-D", pg.data, "-U", "water_admin", "-E", "UTF8", "--no-locale",
		"--auth=scram-sha-256", "--pwfile="+pass)
	t.Cleanup(func() {
		if _, err := os.Stat(filepath.Join(pg.data, "postmaster.pid")); err == nil {
			pg.control(t, "stop", "-m", "fast")
		}
	})
	pg.control(t, "start")
	runReleaseTool(t, "createdb", "-h", root, "-U", "water_admin", "water_test")
	t.Setenv("WATER_TEST_DSN", "host="+root+" user=water_admin dbname=water_test sslmode=disable")
	return pg
}

func runReleaseTool(t *testing.T, name string, args ...string) {
	t.Helper()
	if out, err := releaseToolResult(name, args...); err != nil {
		t.Fatalf("%s failed: %v: %s", name, err, out)
	}
}

func releaseToolResult(name string, args ...string) ([]byte, error) {
	// Cleanup also runs after the test context has been cancelled.
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.WaitDelay = 2 * time.Second
	return cmd.CombinedOutput()
}

func (pg releaseCatalog) control(t *testing.T, action string, extra ...string) {
	t.Helper()
	args := []string{"-D", pg.data, "-l", pg.log, "-w", "-t", "35", action}
	if action == "start" {
		args = append(args, "-o", "-h '' -k "+filepath.Dir(pg.data))
	}
	runReleaseTool(t, "pg_ctl", append(args, extra...)...)
}

func (pg releaseCatalog) verifyRecovery(t *testing.T) {
	withCatalog(t, func(t *testing.T, _ *sql.DB, store postgres.Store) {
		withListingSource(t, store, func(f listingSource, t *testing.T, store postgres.Store) {
			binary := f.buildWaterd(t, store)
			pub := publishListing(t, store, "listing", "", 1)
			binary.withServer(t, pub, func(s listingServer) {
				original := s.run(t, 45)
				pg.interruptReads(t, f, s, original)
				checkReadiness(t, s, http.StatusOK)
				if !reflect.DeepEqual(s.run(t, 45), original) {
					t.Fatal("same publication and cutoff changed after PG recovery")
				}
				if s.run(t, 50).Final != "unlisted" {
					t.Fatal("late correction unavailable after PG recovery")
				}
			})
		})
	})
}

// Exercise the signal used by systemd while workers are blocked and a third
// job is still queued. Hold the lock until the old process has actually exited.
func verifyServiceStop(t *testing.T) {
	withCatalog(t, func(t *testing.T, _ *sql.DB, store postgres.Store) {
		withListingSource(t, store, func(f listingSource, t *testing.T, store postgres.Store) {
			binary := f.buildWaterd(t, store)
			pub := publishListing(t, store, "listing", "", 1)
			var original task.Result
			var ids []string
			binary.withProcess(t, pub, 200, func(s listingServer, process *os.Process, done <-chan error) {
				original = s.run(t, 45)
				tx, err := f.owner.BeginTx(t.Context(), nil)
				requireDirectorySQL(t, err)
				defer rollbackListing(t, tx)
				_, err = tx.ExecContext(t.Context(), "LOCK TABLE listing_log IN ACCESS EXCLUSIVE MODE")
				requireDirectorySQL(t, err)
				for _, key := range []string{"stop-first", "stop-second", "stop-queued"} {
					ids = append(ids, s.submitRun(t, key, 45, http.StatusAccepted))
				}
				s.waitRun(t, ids[0], task.Running)
				s.waitRun(t, ids[1], task.Running)
				s.waitRun(t, ids[2], task.Queued)
				waitForReaders(t, tx, nil)
				stopReleaseService(t, process, done)
				waitListingLock(t, tx, false)
			})
			binary.withServer(t, pub, func(s listingServer) {
				for _, id := range ids {
					s.readRun(t, id, false, http.StatusNotFound)
				}
				retry := s.submitRun(t, "stop-queued", 45, http.StatusAccepted)
				got := s.waitRun(t, retry, task.Succeeded)
				if retry == ids[2] || !reflect.DeepEqual(got.Result, &original) {
					t.Fatal("restarted process did not independently reproduce the result")
				}
			})
		})
	})
}

func stopReleaseService(t *testing.T, process *os.Process, done <-chan error) {
	t.Helper()
	if err := process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("service stop failed: %v", err)
		}
	case <-time.After(9 * time.Second):
		t.Fatal("service did not stop with work outstanding")
	}
}
