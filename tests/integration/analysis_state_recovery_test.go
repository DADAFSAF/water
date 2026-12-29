//go:build integration

package integration

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DADAFSAF/water/internal/storage/postgres"
)

func TestPublishedStateRecovery(t *testing.T) {
	withCatalog(t, func(t *testing.T, _ *sql.DB, store postgres.Store) {
		src := &stateFixture{}
		probe := newAnalysisProbe()
		blocked := probe.wrap(src.ServeHTTP)
		var offline atomic.Bool
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/infra/api/project-registrations/demo":
				_, _ = w.Write([]byte(`{"project_id":"demo","category_codes":[]}`))
			case "/read":
				if r.URL.Query().Get("dataset") != "second" {
					src.ServeHTTP(w, r)
					return
				}
				if offline.Load() {
					w.WriteHeader(503)
					return
				}
				blocked(w, r)
			default:
				http.NotFound(w, r)
			}
		}))
		defer server.Close()
		h, path, body := publishedFlowClient(t, store, stateIsolationPlan(), server.URL)
		want := h.call(t, "query", "POST", path, body, 200)
		checkIsolatedState(t, want, "normal", false)
		binary := buildCatalogWaterd(t, store)
		binary.workDir = t.TempDir()
		binary.infraURL = server.URL
		binary.httpSources = `[{"scope":"demo","service":"meter","url":"` + server.URL + `/read","contract":"v1","analysis":true}]`
		binary.withServer(t, "", func(s listingServer) {
			checkStateCancellation(t, s, path, body, probe, src)
			if got := s.mallCall(t, path, body, 200); !reflect.DeepEqual(got, want) {
				t.Fatal("different evidence after cancellation", got)
			}
		})
		offline.Store(true)
		binary.withServer(t, "", func(s listingServer) {
			got := s.mallCall(t, path, body, 200)
			checkIsolatedState(t, got, "offline", true)
			refs := got["state_sources"].([]any)
			if refs[0].(map[string]any)["status"] != "unavailable" || refs[1].(map[string]any)["status"] != "complete" {
				t.Fatal(refs)
			}
		})
		offline.Store(false)
		binary.withServer(t, "", func(s listingServer) {
			if got := s.mallCall(t, path, body, 200); !reflect.DeepEqual(got, want) {
				t.Fatal("different evidence after restart", got)
			}
		})
	})
}

func checkStateCancellation(t *testing.T, s listingServer, path string, body map[string]any, probe *analysisProbe, src *stateFixture) {
	t.Helper()
	raw, err := json.Marshal(body)
	requireDirectorySQL(t, err)
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "POST", s.base+path, bytes.NewReader(raw))
	requireDirectorySQL(t, err)
	req.Header.Set("Authorization", "Bearer "+s.token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	probe.block.Store(true)
	done := make(chan error, 1)
	go func() {
		resp, err := s.client.Do(req)
		if resp != nil {
			_ = resp.Body.Close()
		}
		done <- err
	}()
	select {
	case <-probe.started:
	case <-ctx.Done():
		t.Fatal("state source did not start")
	}
	before := src.reads[2].Load()
	checkIsolatedState(t, s.mallCall(t, path, body, 200), "normal", false)
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("client cancellation: %v", err)
	}
	select {
	case <-probe.finished:
	case <-time.After(3 * time.Second):
		t.Fatal("cancellation did not reach second source")
	}
	if src.reads[2].Load() != before+1 {
		t.Fatal("only the concurrent request may reach third source")
	}
}
