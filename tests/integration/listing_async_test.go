//go:build integration

package integration

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"reflect"
	"testing"
	"time"

	"github.com/DADAFSAF/water/internal/task"
)

func closeListingResponse(t *testing.T, body io.Closer) {
	t.Helper()
	if err := body.Close(); err != nil {
		t.Errorf("close response: %v", err)
	}
}

func rollbackListing(t *testing.T, tx *sql.Tx) {
	t.Helper()
	if err := tx.Rollback(); err != nil && !errors.Is(err, sql.ErrTxDone) {
		t.Errorf("rollback listing transaction: %v", err)
	}
}

func taskTableCounts(t *testing.T, pool *sql.DB) [3]int64 {
	t.Helper()
	var counts [3]int64
	err := pool.QueryRowContext(t.Context(), `SELECT (SELECT count(*) FROM runs),
 (SELECT count(*) FROM evidence_refs),(SELECT count(*) FROM audit_events)`).Scan(&counts[0], &counts[1], &counts[2])
	if err != nil {
		t.Fatal(err)
	}
	return counts
}

type runReply struct {
	ID      string        `json:"run_id"`
	State   task.Status   `json:"state"`
	Result  *task.Result  `json:"result"`
	Problem *task.Problem `json:"problem"`
}

func (s listingServer) exchange(t *testing.T, req *http.Request, want int) runReply {
	t.Helper()

	req.Header.Set("Accept", "application/json")
	// A legacy caller may still send a secret. Never echo it.
	req.Header.Set("Authorization", "Bearer "+s.token)
	resp, err := s.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer closeListingResponse(t, resp.Body)
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil || resp.StatusCode != want || resp.Header.Get("Cache-Control") != "no-store" || bytes.Contains(data, []byte(s.token)) {
		t.Fatalf("HTTP %s: got %d, want %d, err %v", req.Method, resp.StatusCode, want, err)
	}
	var got runReply
	if json.Unmarshal(data, &got) != nil {
		t.Fatal("invalid run response")
	}
	if want >= 400 && (got.ID != "" || got.Result != nil || bytes.Contains(data, []byte("SKU-17"))) {
		t.Fatal("disclosed task data")
	}
	if want == 202 && (got.ID == "" || resp.Header.Get("Location") != "/v1/runs/"+got.ID || resp.Header.Get("Preference-Applied") != "respond-async") {
		t.Fatal("missing receipt")
	}
	return got
}

func (s listingServer) submitRun(t *testing.T, key string, cut int64, status int) string {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), "POST", s.base+"/v1/tasks/evolution", bytes.NewReader(listingBody(t, s.publication, cut)))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Prefer", "respond-async")
	req.Header.Set("Idempotency-Key", key)
	req.Header.Set("Content-Type", "application/json")
	return s.exchange(t, req, status).ID
}

func (s listingServer) readRun(t *testing.T, id string, cancel bool, status int) runReply {
	t.Helper()
	method, path := "GET", s.base+"/v1/runs/"+id
	if cancel {
		method, path = "POST", path+"/cancel"
	}
	req, err := http.NewRequestWithContext(t.Context(), method, path, nil)
	if err != nil {
		t.Fatal(err)
	}
	got := s.exchange(t, req, status)
	if status == 200 && got.ID != id {
		t.Fatal("wrong run returned")
	}
	return got
}

func (s listingServer) waitRun(t *testing.T, id string, want task.Status) runReply {
	t.Helper()
	until := time.Now().Add(5 * time.Second)
	for time.Now().Before(until) {
		got := s.readRun(t, id, false, 200)
		if got.State == want {
			return got
		}
		if got.State != task.Queued && got.State != task.Running {
			t.Fatalf("expected %s, got %s", want, got.State)
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", want)
	return runReply{}
}

func (f listingSource) checkAsync(t *testing.T, s listingServer, expected task.Result) string {
	t.Helper()
	id := s.submitRun(t, "original", 45, 202)
	if s.submitRun(t, "original", 45, 202) != id {
		t.Fatal("duplicate accepted")
	}
	s.submitRun(t, "original", 50, 409)
	got := s.waitRun(t, id, task.Succeeded)
	if !reflect.DeepEqual(got.Result, &expected) {
		t.Fatal("sync and async differ")
	}
	refreshed := s.waitRun(t, s.submitRun(t, "refresh", 50, 202), task.Succeeded)
	if refreshed.Result == nil || refreshed.Result.Final != "unlisted" {
		t.Fatal("missing correction")
	}
	failed := s.waitRun(t, s.submitRun(t, "empty", 10, 202), task.Failed)
	if failed.Result != nil || failed.Problem == nil || failed.Problem.Code != "missing_source_evidence" {
		t.Fatal("unexpected empty source result")
	}
	if _, err := f.owner.ExecContext(t.Context(), "REVOKE SELECT ON listing_log FROM "+f.role); err != nil {
		t.Fatal(err)
	}
	s.readRun(t, id, false, 404)
	s.readRun(t, id, true, 404)
	s.submitRun(t, "revoked", 45, 403)
	if _, err := f.owner.ExecContext(t.Context(), "GRANT SELECT ON listing_log TO "+f.role); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(s.readRun(t, id, false, 200), got) {
		t.Fatal("access restoration changed cached result")
	}
	f.cancelBlockedSource(t, s)
	t.Log("async HTTP: 202, same-key reuse, conflict, refresh, failure, revoke/restore and cancellation passed")
	return id
}

func (f listingSource) cancelBlockedSource(t *testing.T, s listingServer) {
	t.Helper()
	tx, err := f.owner.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer rollbackListing(t, tx)
	if _, err := tx.ExecContext(t.Context(), "LOCK TABLE listing_log IN ACCESS EXCLUSIVE MODE"); err != nil {
		t.Fatal(err)
	}
	id := s.submitRun(t, "blocked", 45, 202)
	s.waitRun(t, id, task.Running)
	// Wait for actual SQL contention before cancelling and verify that the
	// blocked read leaves the server while the exclusive lock is still held.
	waitListingLock(t, tx, true)
	for range 2 {
		got := s.readRun(t, id, true, 200)
		if got.State != task.Cancelled || got.Result != nil {
			t.Fatal("cancellation failed")
		}
	}
	waitListingLock(t, tx, false)
}

func waitListingLock(t *testing.T, tx *sql.Tx, want bool) {
	t.Helper()
	until := time.Now().Add(4 * time.Second)
	for time.Now().Before(until) {
		var blocked bool
		err := tx.QueryRowContext(t.Context(), `select exists(select 1 from pg_locks where relation='listing_log'::regclass and not granted)`).Scan(&blocked)
		if err != nil {
			t.Fatal(err)
		}
		if blocked == want {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("unexpected lock waiter, want blocked=%v", want)
}
