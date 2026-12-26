//go:build integration

package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"sync/atomic"
	"testing"
	"time"
)

// The receipt becomes readable later without changing the publication or query body.
type elapsedRefreshProbe struct {
	mode               atomic.Int32
	entered, cancelled chan struct{}
}

const (
	receiptOriginal int32 = iota
	receiptAvailable
	receiptFailed
	receiptNullCoverage
	receiptBlocked
)

func newElapsedRefreshProbe() *elapsedRefreshProbe {
	return &elapsedRefreshProbe{entered: make(chan struct{}), cancelled: make(chan struct{})}
}

func (p *elapsedRefreshProbe) serve(w http.ResponseWriter, r *http.Request, sample mallObservation) bool {
	if r.URL.Path != "/receipt-v2" {
		return false
	}
	switch p.mode.Load() {
	case receiptAvailable:
		sample.serve(w, withReceiptPath(r))
	case receiptFailed:
		http.Error(w, "source unavailable", http.StatusServiceUnavailable)
	case receiptNullCoverage:
		var page map[string]any
		if json.Unmarshal(sample.Receipt, &page) != nil {
			return false
		}
		page["coverage"] = map[string]any{"complete": true, "missing_partitions": nil}
		_ = json.NewEncoder(w).Encode(page)
	case receiptBlocked:
		close(p.entered)
		<-r.Context().Done()
		close(p.cancelled)
	default:
		return false
	}
	return true
}

func withReceiptPath(r *http.Request) *http.Request {
	mirrored := r.Clone(r.Context())
	mirrored.URL.Path = "/receipt"
	return mirrored
}

func (p *elapsedRefreshProbe) verify(t *testing.T, s listingServer, sample mallObservation, path, pub string) {
	t.Helper()
	query := mallElapsedRequest(sample)
	for _, mode := range []int32{receiptAvailable, receiptFailed, receiptNullCoverage, receiptAvailable} {
		p.mode.Store(mode)
		got := s.mallCall(t, path, query, 200)
		if got["publication_id"] != pub {
			t.Fatal("publication changed during refresh", got)
		}
		if mode == receiptAvailable && got["elapsed_us"] != float64(sample.Seconds*1000000) {
			t.Fatal("refresh failed to read receipt", got)
		}
		if mode != receiptAvailable && (got["elapsed_us"] != nil || got["reason"] != "incomplete_evidence") {
			t.Fatal("failure reused the previous value", got)
		}
	}
	p.mode.Store(receiptNullCoverage)
	direct := mallElapsedRequest(sample)
	direct["limit"] = 200
	bad := s.mallCall(t, mallRoot+"/publications/"+pub+"/observations/receipt", direct, 502)
	if bad["code"] != "field_drift" || bad["page"] != nil {
		t.Fatal("invalid coverage yielded a page", bad)
	}
	p.mode.Store(receiptBlocked)
	p.cancelRead(t, s, path, query)
	p.mode.Store(receiptAvailable)
	if got := s.mallCall(t, path, query, 200); got["elapsed_us"] != float64(sample.Seconds*1000000) {
		t.Fatal("retry did not read the source", got)
	}
	p.mode.Store(receiptOriginal)
}

func (p *elapsedRefreshProbe) cancelRead(t *testing.T, s listingServer, path string, query map[string]any) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	body, err := json.Marshal(query)
	requireDirectorySQL(t, err)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.base+path, bytes.NewReader(body))
	requireDirectorySQL(t, err)
	req.Header.Set("Authorization", "Bearer "+s.token)
	requestDone := make(chan mallResponse, 1)
	go func() { requestDone <- readMallResponse(req) }()
	select {
	case <-p.entered:
	case <-time.After(4 * time.Second):
		t.Fatal("query did not reach the source")
	}
	cancel()
	select {
	case <-p.cancelled:
	case <-time.After(4 * time.Second):
		t.Fatal("source did not observe cancellation")
	}
	select {
	case result := <-requestDone:
		if !errors.Is(result.Err, context.Canceled) {
			t.Fatal("expected client cancellation", result.Err)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("client did not return after cancellation")
	}
}

func assertEmptyArtifacts(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	requireDirectorySQL(t, err)
	if len(entries) != 0 {
		t.Fatal("unexpected artifact in service working directory", entries)
	}
}
