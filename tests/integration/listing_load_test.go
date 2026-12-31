//go:build integration

package integration

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DADAFSAF/water/internal/task"
)

type submission struct {
	key, id, reason string
	status          int
	elapsed         time.Duration
	err             error
}

// Never call t.Fatal from a client goroutine. Collect every response before
// checking the distribution; any transport failure invalidates the sample.
func (s listingServer) send(ctx context.Context, body []byte, key string) (out submission) {
	out.key = key
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.base+"/v1/tasks/evolution", bytes.NewReader(body))
	if err != nil {
		out.err = err
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	req.Header.Set("Prefer", "respond-async")
	req.Header.Set("Idempotency-Key", key)
	start := time.Now()
	// A legacy caller may still send a secret. Never echo it.
	req.Header.Set("Authorization", "Bearer "+s.token)
	resp, err := s.client.Do(req)
	if err != nil {
		out.err = err
		return
	}
	defer func() {
		if err := resp.Body.Close(); err != nil && out.err == nil {
			out.err = err
		}
	}()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 4096))
	out.status, out.elapsed = resp.StatusCode, time.Since(start)
	var reply struct {
		runReply
		Message string `json:"message"`
	}
	if err != nil || json.Unmarshal(data, &reply) != nil || resp.Header.Get("Cache-Control") != "no-store" ||
		bytes.Contains(data, []byte(s.token)) || reply.Result != nil {
		out.err = fmt.Errorf("invalid receipt for %s", key)
	}
	out.id, out.reason = reply.ID, reply.Message
	return
}

type loadClient struct {
	server listingServer
	body   []byte
}

// Start all clients on one barrier. Each goroutine owns one response slot.
func submitTogether(t *testing.T, keys []string, clients ...loadClient) [][]submission {
	t.Helper()
	ctx := t.Context()
	responses := make([][]submission, len(clients))
	start := make(chan struct{})
	var ready, done sync.WaitGroup
	ready.Add(len(keys) * len(clients))
	for i, c := range clients {
		responses[i] = make([]submission, len(keys))
		for j, key := range keys {
			done.Go(func() {
				ready.Done()
				<-start
				responses[i][j] = c.server.send(ctx, c.body, key)
			})
		}
	}
	ready.Wait()
	close(start)
	done.Wait()
	for _, batch := range responses {
		for _, r := range batch {
			if r.err != nil {
				t.Fatal(r.err)
			}
		}
	}
	return responses
}

func (s listingServer) burst(t *testing.T, keys []string) []submission {
	t.Helper()
	return submitTogether(t, keys, loadClient{s, listingBody(t, s.publication, 45)})[0]
}

func (s listingServer) fill(t *testing.T) []string {
	t.Helper()
	keys := make([]string, 64)
	for i := range keys {
		keys[i] = fmt.Sprintf("load-%d", i)
	}
	accepted := make(map[string]string)
	var ids []string
	var elapsed []time.Duration
	for _, r := range s.burst(t, keys) {
		elapsed = append(elapsed, r.elapsed)
		switch r.status {
		case http.StatusAccepted:
			if r.id == "" || accepted[r.id] != "" {
				t.Fatal("missing or reused run ID")
			}
			accepted[r.id] = r.key
			ids = append(ids, r.id)
		case http.StatusTooManyRequests:
			if r.id != "" {
				t.Fatal("rejected request received an ID")
			}
		default:
			t.Fatalf("unexpected HTTP %d for %s", r.status, r.key)
		}
	}
	if len(ids) != 32 {
		t.Fatalf("accepted %d of 64, expected 32", len(ids))
	}
	slices.Sort(elapsed)
	t.Logf("load: 64 submissions, 32 accepted, 32 rejected; all responses p50=%v p95=%v max=%v", elapsed[31], elapsed[60], elapsed[63])
	retries := make([]string, 16)
	for i := range retries {
		retries[i] = accepted[ids[0]]
	}
	for _, r := range s.burst(t, retries) {
		if r.status != 202 || r.id != ids[0] {
			t.Fatalf("retry failed at capacity: %d", r.status)
		}
	}
	return ids
}

// A new transaction may reuse the same backend PID. Compare virtual
// transactions to distinguish a replacement from the cancelled read.
func waitForReaders(t *testing.T, tx *sql.Tx, prior []string) []string {
	t.Helper()
	until := time.Now().Add(5 * time.Second)
	for time.Now().Before(until) {
		var raw []byte
		err := tx.QueryRowContext(t.Context(), `SELECT coalesce(json_agg(virtualtransaction ORDER BY virtualtransaction),'[]')
 FROM pg_locks WHERE relation='listing_log'::regclass AND NOT granted AND mode='AccessShareLock'`).Scan(&raw)
		if err != nil {
			t.Fatal(err)
		}
		var readers []string
		if err := json.Unmarshal(raw, &readers); err != nil {
			t.Fatal(err)
		}
		if len(readers) > 2 {
			t.Fatalf("too many concurrent readers: before %v, now %v", prior, readers)
		}
		if len(readers) == 2 && !slices.Equal(readers, prior) {
			if prior != nil && slices.Contains(prior, readers[0]) == slices.Contains(prior, readers[1]) {
				t.Fatal("expected exactly one replacement")
			}
			return readers
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("did not observe the expected two source readers")
	return nil
}

func (s listingServer) checkQueue(t *testing.T, ids []string, cancelled int) (string, string) {
	t.Helper()
	var running, queued []string
	stopped := 0
	for _, id := range ids {
		switch state := s.readRun(t, id, false, 200).State; state {
		case task.Running:
			running = append(running, id)
		case task.Queued:
			queued = append(queued, id)
		case task.Cancelled:
			stopped++
		default:
			t.Fatalf("unexpected state while locked: %s", state)
		}
	}
	if len(running) != 2 || len(queued) != 30-cancelled || stopped != cancelled {
		t.Fatalf("running=%d queued=%d cancelled=%d", len(running), len(queued), stopped)
	}
	return running[0], queued[0]
}

func (f listingSource) checkLoad(t *testing.T, s listingServer, want task.Result) {
	t.Helper()
	tx, err := f.owner.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer rollbackListing(t, tx)
	if _, err = tx.ExecContext(t.Context(), "LOCK TABLE listing_log IN ACCESS EXCLUSIVE MODE"); err != nil {
		t.Fatal(err)
	}
	ids := s.fill(t)
	readers := waitForReaders(t, tx, nil)
	running, queued := s.checkQueue(t, ids, 0)
	for _, id := range []string{queued, running} {
		if s.readRun(t, id, true, 200).State != task.Cancelled {
			t.Fatal("cancellation at capacity failed")
		}
	}
	waitForReaders(t, tx, readers)
	s.checkQueue(t, ids, 2)
	start := time.Now()
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	var completed string
	for _, id := range ids {
		if id == running || id == queued {
			continue
		}
		completed = id
		got := s.waitRun(t, id, task.Succeeded)
		if !reflect.DeepEqual(got.Result, &want) {
			t.Fatalf("different result for %s", id)
		}
	}
	elapsed := time.Since(start)
	for _, id := range []string{queued, running} {
		if got := s.readRun(t, id, false, 200); got.State != task.Cancelled || got.Result != nil {
			t.Fatal("late completion after cancellation")
		}
	}
	prior := s.readRun(t, completed, false, 200)
	fresh := s.submitRun(t, "after-drain", 45, 202)
	if !reflect.DeepEqual(s.waitRun(t, fresh, task.Succeeded).Result, &want) {
		t.Fatal("new work after drain diverged")
	}
	if !reflect.DeepEqual(s.readRun(t, completed, false, 200), prior) {
		t.Fatal("new work evicted an old receipt")
	}
	t.Logf("load: 16 retries reused ID, 2 readers, 30 queued; 2 cancelled, 30 verified after unlock in %v; fresh work accepted with prior receipts intact", elapsed)
}

// The reader uses its source binding. The peer may only submit inline
// evidence. A blocked reader must not monopolize either worker or admission.
func (f listingSource) checkQuotas(t *testing.T, reader, peer listingServer, want task.Result) {
	t.Helper()
	tx, err := f.owner.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer rollbackListing(t, tx)
	if _, err = tx.ExecContext(t.Context(), "LOCK TABLE listing_log IN ACCESS EXCLUSIVE MODE"); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile("../../testdata/lifecycle/evolution.json")
	if err != nil {
		t.Fatal(err)
	}
	keys := make([]string, 32)
	for i := range keys {
		keys[i] = fmt.Sprintf("quota-%d", i)
	}
	source := loadClient{reader, listingBody(t, reader.publication, 45)}
	local := loadClient{peer, data}
	batches := submitTogether(t, keys, source, local)
	seen := make(map[string]bool)
	accepted, rejected := splitReceipts(t, batches[0], seen)
	inline, retry := splitReceipts(t, batches[1], seen)
	if len(accepted) != 16 || len(inline) < 16 {
		t.Fatalf("initial admissions: database %d, inline %d", len(accepted), len(inline))
	}
	checkBlockedReader(t, reader, peer, accepted)
	peerIDs := local.finish(t, inline, retry, seen, func(id string) { verifyInline(t, peer, id) })
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	readerIDs := source.finish(t, accepted, rejected, seen, func(id string) {
		if !reflect.DeepEqual(reader.waitRun(t, id, task.Succeeded).Result, &want) {
			t.Fatal("database result diverged")
		}
	})
	receipts := []map[string]string{readerIDs, peerIDs}
	for i, batch := range submitTogether(t, keys, source, local) {
		for _, r := range batch {
			if r.status != 202 || r.id == "" || r.id != receipts[i][r.key] {
				t.Fatalf("client %d lost original receipt for %s", i, r.key)
			}
		}
	}
	t.Logf("mixed: 32+32 simultaneous submissions; database 16 accepted/16 rejected; inline %d accepted/%d rejected; 32 inline verified before unlock, 32 database verified after unlock; all 64 retries matched", len(inline), len(retry))
}

func splitReceipts(t *testing.T, batch []submission, seen map[string]bool) (accepted, rejected []submission) {
	t.Helper()
	for _, r := range batch {
		switch {
		case r.status == 202 && r.id != "" && !seen[r.id]:
			seen[r.id] = true
			accepted = append(accepted, r)
		case r.status == 429 && r.reason == "run capacity reached" && r.id == "":
			rejected = append(rejected, r)
		default:
			t.Fatalf("unexpected receipt for %s, status %d", r.key, r.status)
		}
	}
	return accepted, rejected
}

func checkBlockedReader(t *testing.T, reader, peer listingServer, accepted []submission) {
	t.Helper()
	running, queued := 0, 0
	for _, r := range accepted {
		switch reader.readRun(t, r.id, false, 200).State {
		case task.Running:
			running++
		case task.Queued:
			queued++
		}
		peer.readRun(t, r.id, false, 404)
	}
	if running != 1 || queued != 15 {
		t.Fatalf("blocked reader: %d active, %d queued", running, queued)
	}
	if reader.submitRun(t, accepted[0].key, 45, 202) != accepted[0].id {
		t.Fatal("lost receipt at quota")
	}
	peer.submitRun(t, "source", 45, 403)
}

// Verify all previously accepted tasks before retrying rejected keys. Each
// retry is checked to completion before reserving capacity for the next.
func (c loadClient) finish(t *testing.T, accepted, rejected []submission, seen map[string]bool, verify func(string)) map[string]string {
	t.Helper()
	ids := make(map[string]string)
	for _, r := range accepted {
		verify(r.id)
		ids[r.key] = r.id
	}
	for _, r := range rejected {
		got := c.server.send(t.Context(), c.body, r.key)
		if got.err != nil || got.status != 202 || got.id == "" || seen[got.id] {
			t.Fatalf("retry failed for %s: %d %v", r.key, got.status, got.err)
		}
		seen[got.id] = true
		verify(got.id)
		ids[r.key] = got.id
	}
	return ids
}

func checkPeer(t *testing.T, peer listingServer, key string) {
	t.Helper()
	data, err := os.ReadFile("../../testdata/lifecycle/evolution.json")
	if err != nil {
		t.Fatal(err)
	}
	resp := peer.send(t.Context(), data, key)
	if resp.err != nil || resp.status != 202 || resp.id == "" {
		t.Fatalf("peer admission: %d %v", resp.status, resp.err)
	}
	verifyInline(t, peer, resp.id)
}

func verifyInline(t *testing.T, peer listingServer, id string) {
	t.Helper()
	got := peer.waitRun(t, id, task.Succeeded)
	if got.Result == nil || got.Result.Final != "A" || len(got.Result.Applied) != 2 ||
		got.Result.Applied[0].ID != "enter" || got.Result.Applied[1].ID != "return" {
		t.Fatal("peer did not complete its own track")
	}
}

// A 100 Continue response confirms that waterd started reading this body.
// Keep the connection open without uploading until the peer completes.
func (s listingServer) holdUpload(t *testing.T, body []byte) (func() task.Result, func()) {
	t.Helper()
	addr := strings.TrimPrefix(s.base, "http://")
	conn, err := net.DialTimeout("tcp4", addr, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	ready := false
	defer func() {
		if !ready {
			_ = conn.Close()
		}
	}()
	if err = conn.SetDeadline(time.Now().Add(9 * time.Second)); err != nil {
		t.Fatal(err)
	}
	_, err = fmt.Fprintf(conn, "POST /v1/tasks/evolution HTTP/1.1\r\nHost: %s\r\nContent-Type: application/json\r\nContent-Length: %d\r\nExpect: 100-continue\r\n\r\n", addr, len(body))
	if err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(conn)
	response, err := http.ReadResponse(reader, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := response.Body.Close(); err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusContinue {
		t.Fatalf("upload handshake: %d", response.StatusCode)
	}
	ready = true
	return func() task.Result {
		t.Helper()
		if _, err := conn.Write(body); err != nil {
			t.Fatal(err)
		}
		resp, err := http.ReadResponse(reader, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer closeListingResponse(t, resp.Body)
		var result task.Result
		if resp.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&result) != nil {
			t.Fatalf("resumed upload failed: %d", resp.StatusCode)
		}
		return result
	}, func() { _ = conn.Close() }
}

func checkSlowUploads(t *testing.T, reader, peer listingServer, want task.Result) {
	t.Helper()
	body := listingBody(t, reader.publication, 45)
	first, closeFirst := reader.holdUpload(t, body)
	defer closeFirst()
	second, closeSecond := reader.holdUpload(t, body)
	defer closeSecond()
	checkPeer(t, peer, "slow-upload")
	blocked := reader.send(t.Context(), body, "upload-retry")
	if blocked.err != nil || blocked.status != http.StatusTooManyRequests || blocked.reason != "evolution intake busy" || blocked.id != "" || blocked.elapsed < 2*time.Second {
		t.Fatalf("expected intake timeout, got %d after %v: %v", blocked.status, blocked.elapsed, blocked.err)
	}
	if !reflect.DeepEqual(first(), want) || !reflect.DeepEqual(second(), want) {
		t.Fatal("resumed uploads changed listing history")
	}
	id := reader.submitRun(t, "upload-retry", 45, http.StatusAccepted)
	if !reflect.DeepEqual(reader.waitRun(t, id, task.Succeeded).Result, &want) {
		t.Fatal("retry after intake timeout diverged")
	}
	t.Logf("intake: peer finished during two stalled uploads; 429 after %v; both uploads and retry verified", blocked.elapsed)
}
