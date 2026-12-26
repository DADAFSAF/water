//go:build linux && integration && release_smoke

package integration

import (
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DADAFSAF/water/internal/storage/postgres"
	"github.com/DADAFSAF/water/internal/task"
)

// Model one session at a stable URL. Routing is external to waterd. Never
// replay a submission on the peer when the owner is unreachable.
type handoverRoute struct {
	peer      atomic.Bool
	peerCalls atomic.Int32
	lost      chan string
}

var errLostReceipt = errors.New("test gateway timed out after admission")

func (r *handoverRoute) gateway(t *testing.T, owner, peer listingServer) listingServer {
	t.Helper()
	r.lost = make(chan string, 1)
	var drop atomic.Bool
	drop.Store(true)
	upstream := func(s listingServer) *httputil.ReverseProxy {
		target, err := url.Parse(s.base)
		if err != nil {
			t.Fatal(err)
		}
		proxy := httputil.NewSingleHostReverseProxy(target)
		proxy.Transport = s.client.Transport
		proxy.ErrorHandler = func(w http.ResponseWriter, _ *http.Request, err error) {
			status := http.StatusBadGateway
			if errors.Is(err, errLostReceipt) {
				status = http.StatusGatewayTimeout
			}
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_, _ = w.Write([]byte(`{"message":"upstream unavailable"}`))
		}
		return proxy
	}
	a, b := upstream(owner), upstream(peer)
	a.ModifyResponse = func(resp *http.Response) error {
		if resp.StatusCode != http.StatusAccepted || !drop.CompareAndSwap(true, false) {
			return nil
		}
		var receipt runReply
		if err := json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&receipt); err != nil {
			return err
		}
		r.lost <- receipt.ID
		return errLostReceipt
	}
	front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if r.peer.Load() {
			r.peerCalls.Add(1)
			b.ServeHTTP(w, req)
			return
		}
		a.ServeHTTP(w, req)
	}))
	t.Cleanup(front.Close)
	owner.base = front.URL
	return owner
}

func verifyHandoverRouting(t *testing.T) {
	withCatalog(t, func(t *testing.T, pool *sql.DB, store postgres.Store) {
		withListingSource(t, store, func(f listingSource, t *testing.T, store postgres.Store) {
			binary := f.buildWaterd(t, store)
			pub := publishListing(t, store, "listing", "", 1)
			binary.withServer(t, pub, func(peer listingServer) {
				binary.withProcess(t, pub, 200, func(owner listingServer, process *os.Process, done <-chan error) {
					var route handoverRoute
					s := route.gateway(t, owner, peer)
					before := s.run(t, 45)
					id := route.checkLostReceipt(t, s)
					receipt := s.waitRun(t, id, task.Succeeded)
					if !reflect.DeepEqual(receipt.Result, &before) {
						t.Fatal("retry result changed")
					}
					checkAccessTimeout(t, s, pool, receipt, false)
					route.checkRoutedCancel(t, s, f, pool)
					calls := route.peerCalls.Load()
					stopReleaseService(t, process, done)
					s.readRun(t, id, false, 502)
					s.submitRun(t, "handover", 45, 502)
					if route.peerCalls.Load() != calls {
						t.Fatal("gateway silently retried on another process")
					}
					route.peer.Store(true)
					checkReadiness(t, s, 200)
					s.readRun(t, id, false, 404)
					fresh := s.submitRun(t, "handover", 45, 202)
					if fresh == id || !reflect.DeepEqual(s.waitRun(t, fresh, task.Succeeded).Result, &before) {
						t.Fatal("explicit submission after failover did not reproduce the result")
					}
				})
			})
		})
	})
}

func (r *handoverRoute) checkLostReceipt(t *testing.T, s listingServer) string {
	t.Helper()
	const key = "handover"
	s.submitRun(t, key, 45, 504)
	var original string
	select {
	case original = <-r.lost:
	default:
		t.Fatal("expected real upstream admission before losing the reply")
	}
	keys := make([]string, 8)
	for i := range keys {
		keys[i] = key
	}
	for _, got := range s.burst(t, keys) {
		if got.status != 202 || original == "" || got.id != original {
			t.Fatal("concurrent retry did not reuse the original receipt")
		}
	}
	s.submitRun(t, key, 50, 409)
	if r.peerCalls.Load() != 0 {
		t.Fatal("receipt retries reached the wrong instance")
	}
	return original
}

func checkAccessTimeout(t *testing.T, s listingServer, pool *sql.DB, want runReply, cancel bool) {
	t.Helper()
	tx, err := pool.BeginTx(t.Context(), nil)
	requireDirectorySQL(t, err)
	defer rollbackListing(t, tx)
	_, err = tx.ExecContext(t.Context(), "LOCK TABLE publications IN ACCESS EXCLUSIVE MODE")
	requireDirectorySQL(t, err)
	start := time.Now()
	s.readRun(t, want.ID, cancel, 504)
	if time.Since(start) < 4*time.Second {
		t.Fatal("lookup did not exercise the service access deadline")
	}
	requireDirectorySQL(t, tx.Rollback())
	if got := s.readRun(t, want.ID, false, 200); !reflect.DeepEqual(got, want) {
		t.Fatalf("access timeout changed the original %s receipt or result", want.State)
	}
}

func (r *handoverRoute) checkRoutedCancel(t *testing.T, s listingServer, f listingSource, pool *sql.DB) {
	t.Helper()
	tx, err := f.owner.BeginTx(t.Context(), nil)
	requireDirectorySQL(t, err)
	defer rollbackListing(t, tx)
	_, err = tx.ExecContext(t.Context(), "LOCK TABLE listing_log IN ACCESS EXCLUSIVE MODE")
	requireDirectorySQL(t, err)
	id := s.submitRun(t, "handover-cancel", 45, 202)
	waitListingLock(t, tx, true)
	r.peer.Store(true)
	s.readRun(t, id, false, 404)
	s.readRun(t, id, true, 404)
	r.peer.Store(false)
	receipt := s.readRun(t, id, false, 200)
	if receipt.State != task.Running {
		t.Fatal("peer cancelled an operation owned by another process")
	}
	checkAccessTimeout(t, s, pool, receipt, true)
	waitListingLock(t, tx, true)
	if got := s.readRun(t, id, true, 200); got.State != task.Cancelled || got.Result != nil {
		t.Fatal("owner did not cancel the operation")
	}
	waitListingLock(t, tx, false)
}
