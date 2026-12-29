//go:build integration

package integration

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DADAFSAF/water/internal/source/httpobs"
	"github.com/DADAFSAF/water/internal/storage/postgres"
	"github.com/DADAFSAF/water/internal/transport"
)

// TestPublishedAnalysisRestart verifies a fresh process resolves the original
// publication and rereads evidence even when its first source call fails.
func TestPublishedAnalysisRestart(t *testing.T) {
	withCatalog(t, func(t *testing.T, _ *sql.DB, store postgres.Store) {
		var reads atomic.Int32
		fixture := newAnalysisFixture(t, store, func(w http.ResponseWriter, r *http.Request) {
			if reads.Add(1) == 2 {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			// Each healthy read returns the same first revision of the contract fixture.
			new(publishedAnalysisSource).ServeHTTP(w, r)
		})
		binary, pub, path, body := fixture.binary, fixture.pub, fixture.path, fixture.body
		var before map[string]any
		binary.withServer(t, pub, func(first listingServer) {
			before = first.mallCall(t, path, body, http.StatusOK)
			checkPublishedTime(t, before, true)
			if before["publication_id"] != pub || before["binding_digest"] == nil || before["binding_id"] == nil {
				t.Fatal("missing publication or binding identity")
			}
		})
		binary.withServer(t, pub, func(restarted listingServer) {
			failed := restarted.mallCall(t, path, body, http.StatusBadGateway)
			if failed["report"] != nil {
				t.Fatal("failed read returned a previous report")
			}
			after := restarted.mallCall(t, path, body, http.StatusOK)
			checkPublishedTime(t, after, true)
			if reads.Load() != 3 || !reflect.DeepEqual(before, after) {
				t.Fatal("publication, binding or evidence changed across restart, or unexpected read count", reads.Load())
			}
		})
	})
}

type analysisServiceFixture struct {
	binary    waterdFixture
	pub, path string
	body      map[string]any
}

func newAnalysisFixture(t *testing.T, store postgres.Store, read http.HandlerFunc) analysisServiceFixture {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /infra/api/project-registrations/demo", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"project_id":"demo","category_codes":[]}`))
	})
	mux.HandleFunc("GET /read", read)
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	binary := buildCatalogWaterd(t, store)
	binary.workDir = t.TempDir()
	binary.infraURL = server.URL
	binary.httpSources = `[{"scope":"demo","service":"meter","url":"` + server.URL + `/read","contract":"v1","analysis":true}]`
	registry, err := httpobs.NewRegistry(binary.httpSources)
	requireDirectorySQL(t, err)
	directory := transport.Directory{Bindings: store, ObservationSources: registry}
	store.ValidateSources = directory.ValidateSources
	pub := publishAnalysis(t, store)
	path := "/v1/projects/demo/publications/" + pub + "/analysis/population"
	body := map[string]any{"object_id": "G", "start_us": 0, "end_us": 10, "at_us": 9, "as_of_us": 20, "time_role": "finish"}

	return analysisServiceFixture{binary: binary, pub: pub, path: path, body: body}
}

// TestPublishedAnalysisFailover keeps one reader alive while the other loses
// an in-flight source connection. A retry must reread the pinned publication.
func TestPublishedAnalysisFailover(t *testing.T) {
	withCatalog(t, func(t *testing.T, _ *sql.DB, store postgres.Store) {
		var reads atomic.Int32
		started, closed := make(chan struct{}), make(chan struct{})
		f := newAnalysisFixture(t, store, func(w http.ResponseWriter, r *http.Request) {
			if reads.Add(1) == 1 {
				close(started)
				select {
				case <-r.Context().Done():
					close(closed)
				case <-time.After(15 * time.Second):
					w.WriteHeader(http.StatusGatewayTimeout)
				}
				return
			}
			new(publishedAnalysisSource).ServeHTTP(w, r)
		})
		f.binary.withServer(t, f.pub, func(peer listingServer) {
			var live map[string]any
			var pending <-chan error
			f.binary.withServer(t, f.pub, func(primary listingServer) {
				pending = f.beginRead(t, primary)
				select {
				case <-started:
				case err := <-pending:
					t.Fatal("read ended before reaching the source", err)
				case <-time.After(5 * time.Second):
					t.Fatal("source did not start")
				}
				live = peer.mallCall(t, f.path, f.body, http.StatusOK)
				checkPublishedTime(t, live, true)
				select {
				case err := <-pending:
					t.Fatal("primary did not stay in flight", err)
				default:
				}
			})
			if err := <-pending; err == nil {
				t.Fatal("stopped primary returned a response")
			}
			select {
			case <-closed:
			case <-time.After(5 * time.Second):
				t.Fatal("source did not see disconnect")
			}
			retry := peer.mallCall(t, f.path, f.body, http.StatusOK)
			if reads.Load() != 3 || retry["publication_id"] != f.pub || !reflect.DeepEqual(live, retry) {
				t.Fatal("reader did not recover the original evidence on an explicit retry")
			}
		})
	})
}

func (f analysisServiceFixture) beginRead(t *testing.T, s listingServer) <-chan error {
	t.Helper()
	body, err := json.Marshal(f.body)
	requireDirectorySQL(t, err)
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, s.base+f.path, bytes.NewReader(body))
	requireDirectorySQL(t, err)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+s.token)
	done := make(chan error, 1)
	go func() {
		resp, err := s.client.Do(req)
		if err == nil {
			_ = resp.Body.Close()
		}
		done <- err
	}()
	return done
}
