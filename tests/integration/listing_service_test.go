//go:build integration

package integration

import (
	"bytes"
	"crypto/rand"
	"database/sql"
	"debug/buildinfo"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"runtime/debug"
	"strings"
	"testing"
	"time"

	"github.com/DADAFSAF/water/internal/adapter/yi"
	source "github.com/DADAFSAF/water/internal/source/postgres"
	"github.com/DADAFSAF/water/internal/transport"

	"github.com/DADAFSAF/water/internal/storage/postgres"
	"github.com/DADAFSAF/water/internal/task"
)

func TestListingWaterd(t *testing.T) {
	withCatalog(t, func(t *testing.T, pool *sql.DB, store postgres.Store) {
		withListingSource(t, store, func(f listingSource, t *testing.T, store postgres.Store) {
			f.verifyService(t, store, pool)
		})
	})
}

type waterdFixture struct {
	standalone                                        bool
	stderr                                            io.Writer
	gateway, toolSources                              string
	analytics, emulator                               string
	readerToken                                       string
	binary, algorithm, catalogDSN, sourceDSN, mapping string
	infraURL, httpSources, esSources, workDir         string
}

func (f listingSource) buildWaterd(t *testing.T, store postgres.Store) waterdFixture {
	t.Helper()
	fixture := buildCatalogWaterd(t, store)
	fixture.sourceDSN = os.Getenv("WATER_TEST_DSN") + " search_path=" + f.schema + " role=" + f.role
	fixture.mapping = strings.Replace(strings.Replace(listingMapping, "client: reader", "client: default", 1), "SOURCE_SCHEMA", f.schema, 1)
	return fixture
}

func buildCatalogWaterd(t *testing.T, store postgres.Store) waterdFixture {
	t.Helper()
	var schema, role string
	if err := store.DB.QueryRowContext(t.Context(), "SELECT current_schema(),current_user").Scan(&schema, &role); err != nil {
		t.Fatal(err)
	}
	dsn := os.Getenv("WATER_TEST_DSN")
	binary := filepath.Join(t.TempDir(), "waterd.exe")
	emulator := prepareWaterd(t, binary)
	info, err := buildinfo.ReadFile(binary)
	if err != nil {
		t.Fatal(err)
	}
	for _, dep := range info.Deps {
		if dep.Path == "github.com/DADAFSAF/yi" && dep.Replace == nil && dep.Version != "" && dep.Sum != "" {
			return waterdFixture{binary: binary, readerToken: rand.Text() + rand.Text(), emulator: emulator, algorithm: "water/evolution/v1;yi@" + dep.Version + "#" + dep.Sum,
				catalogDSN: dsn + " search_path=" + schema + " role=" + role}
		}
	}
	t.Fatal("waterd must link a versioned Yi module")
	return waterdFixture{}
}

type listingServer struct {
	client                              *http.Client
	base, token, publication, algorithm string
}

func (f waterdFixture) clientConfig(t *testing.T) string {
	t.Helper()
	raw, err := json.Marshal(map[string]bool{"evolution": true, "queries": f.infraURL != "", "directory": f.infraURL != ""})
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// Each process stays alive throughout its callback, including nested peer checks.
func (f waterdFixture) withServer(t *testing.T, pub string, verify func(listingServer)) {
	t.Helper()
	f.withProbeStatus(t, pub, http.StatusOK, verify)
}

func (f waterdFixture) withProbeStatus(t *testing.T, pub string, want int, verify func(listingServer)) {
	t.Helper()
	f.withProcess(t, pub, want, func(s listingServer, _ *os.Process, _ <-chan error) { verify(s) })
}

func (f waterdFixture) withProcess(t *testing.T, pub string, want int, verify func(listingServer, *os.Process, <-chan error)) {
	t.Helper()
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := listener.Addr().String()
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Timeout: 7 * time.Second, Transport: &http.Transport{}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	defer client.CloseIdleConnections()
	s := listingServer{client: client, base: "http://" + addr, token: f.readerToken, publication: pub, algorithm: f.algorithm}
	cmd := f.command(t)
	cmd.Dir = f.workDir
	cmd.Stderr = f.stderr
	for _, entry := range os.Environ() {
		if !strings.HasPrefix(strings.ToUpper(entry), "WATER_") {
			cmd.Env = append(cmd.Env, entry)
		}
	}
	cmd.Env = append(cmd.Env, "WATER_LISTEN="+addr, "WATER_DSN="+f.catalogDSN, "WATER_PERMISSIONS="+f.clientConfig(t))
	if !f.standalone {
		cmd.Env = append(cmd.Env, "WATER_SCOPE=demo")
	}
	if f.analytics != "" {
		cmd.Env = append(cmd.Env, "WATER_ANALYTICS_DSN="+f.sourceDSN, "WATER_PG_SOURCES="+f.analytics)
	}
	if f.mapping != "" {
		cmd.Env = append(cmd.Env, "WATER_EVOLUTION_DSN="+f.sourceDSN, "WATER_EVOLUTION_SOURCE="+strings.Replace(f.mapping, "PUBLICATION_ID", pub, 1))
	}
	if f.infraURL != "" {
		cmd.Env = append(cmd.Env, "WATER_INFRA_URL="+f.infraURL, "WATER_HTTP_SOURCES="+f.httpSources)
	}
	if f.toolSources != "" {
		cmd.Env = append(cmd.Env, "WATER_MCP_GATEWAY="+f.gateway, "WATER_MCP_SOURCES="+f.toolSources, "WATER_MCP_READ_TOKEN=local-reader")
	}
	if f.esSources != "" {
		cmd.Env = append(cmd.Env, "WATER_ES_SOURCES="+f.esSources)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait(); close(done) }()
	defer func() { _ = cmd.Process.Kill(); <-done }()
	s.waitProbeStatus(t, done, want)
	s.checkReleaseContract(t)
	verify(s, cmd.Process, done)
}

func (s listingServer) waitProbeStatus(t *testing.T, done <-chan error, want int) {
	t.Helper()
	timeout := time.NewTimer(12 * time.Second)
	defer timeout.Stop()
	for {
		select {
		case err := <-done:
			t.Fatalf("waterd exited before ready: %v", err)
		case <-timeout.C:
			t.Fatalf("waterd readiness timeout waiting for HTTP %d", want)
		case <-time.After(75 * time.Millisecond):
			resp, err := s.client.Get(s.base + "/readyz")
			if err == nil {
				if err := resp.Body.Close(); err != nil {
					t.Fatal(err)
				}
				if resp.StatusCode == want {
					return
				}
			}
		}
	}
}

func (s listingServer) post(t *testing.T, pub string, cut int64, status int) []byte {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, s.base+"/v1/tasks/evolution", bytes.NewReader(listingBody(t, pub, cut)))
	if err != nil {
		t.Fatal(err)
	}

	req.Header.Set("Content-Type", "application/json")
	// A legacy caller may still send a secret. Never echo it.
	req.Header.Set("Authorization", "Bearer "+s.token)
	resp, err := s.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer closeListingResponse(t, resp.Body)
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil || resp.StatusCode != status || resp.Header.Get("Cache-Control") != "no-store" || bytes.Contains(data, []byte(s.token)) {
		t.Fatalf("cut %d: status %d, expected %d, read error %v", cut, resp.StatusCode, status, err)
	}
	return data
}

func (s listingServer) run(t *testing.T, cut int64) task.Result {
	t.Helper()
	var result task.Result
	data := s.post(t, s.publication, cut, http.StatusOK)
	if json.Unmarshal(data, &result) != nil || result.Cutoff != cut || result.Provenance == nil ||
		result.Provenance.AlgorithmVersion != s.algorithm || result.Provenance.InputDigest == "" || result.Provenance.ResultDigest == "" {
		t.Fatalf("cut %d: missing evidence or incorrect linked algorithm", cut)
	}
	return result
}

func (f listingSource) verifyService(t *testing.T, store postgres.Store, pool *sql.DB) {
	t.Helper()
	binary := f.buildWaterd(t, store)
	first := publishListing(t, store, "listing", "", 1)
	standalone := binary
	standalone.standalone = true
	standalone.withServer(t, first, func(s listingServer) {
		result := s.run(t, 45)
		if result.Final != "listed" {
			t.Fatal("default endpoint lost the configured history binding")
		}
		f.checkAsync(t, s, result)
	})
	var second, runID string
	var original task.Result
	binary.withServer(t, first, func(s listingServer) {
		original = s.run(t, 45)
		corrected := s.run(t, 50)
		if original.Axis != "listing" || original.Final != "listed" || len(original.Applied) != 2 ||
			original.Applied[0].ID != "unlist" || original.Applied[1].ID != "relist" ||
			corrected.Final != "unlisted" || len(corrected.Excluded) != 1 ||
			corrected.Excluded[0] != (task.Exclusion{ID: "relist", Revision: 2, Reason: "outside_window"}) {
			t.Fatal("unexpected listing history")
		}
		before := taskTableCounts(t, pool)
		runID = f.checkAsync(t, s, original)
		binary.checkPeerIsolation(t, s, original, f.owner)
		if taskTableCounts(t, pool) != before {
			t.Fatal("async calls wrote catalog rows")
		}
		second = publishListing(t, store, "availability", first, 2)
		s.post(t, second, 45, http.StatusForbidden)
		if !reflect.DeepEqual(original, s.run(t, 45)) {
			t.Fatal("active switch changed first publication")
		}
	})
	binary.withServer(t, second, func(s listingServer) {
		s.post(t, first, 45, http.StatusForbidden)
		current := s.run(t, 45)
		if current.Axis != "availability" || current.Provenance.RuleVersion == original.Provenance.RuleVersion ||
			!reflect.DeepEqual(current.Applied, original.Applied) || current.Final != original.Final {
			t.Fatal("unexpected switched result")
		}
		before := taskTableCounts(t, pool)
		f.checkLoad(t, s, current)
		if taskTableCounts(t, pool) != before {
			t.Fatal("load test wrote catalog rows")
		}
	})

	binary.withServer(t, first, func(s listingServer) {
		if !reflect.DeepEqual(s.run(t, 45), original) {
			t.Fatal("restart changed original result")
		}
		s.readRun(t, runID, false, http.StatusNotFound)
		f.checkServiceAccess(t, s, original)
		s, peer := f.quotaServers(t, store, first, binary.algorithm)
		// The go test executable can omit module metadata. Only its algorithm
		// label changes. All digests and the production binary remain checked.
		expected := original
		proof := *original.Provenance
		proof.AlgorithmVersion = s.algorithm
		expected.Provenance = &proof
		// Reserving all 16 slots requires the full 32 MiB before retaining any results.
		before := taskTableCounts(t, pool)
		f.checkQuotas(t, s, peer, expected)
		if taskTableCounts(t, pool) != before {
			t.Fatal("mixed submissions changed catalog row counts")
		}
		checkSlowUploads(t, s, peer, expected)
	})
	t.Logf("five waterd processes: publication switch, restart and access recovery passed with %s", binary.algorithm)
}

func (f listingSource) checkServiceAccess(t *testing.T, s listingServer, original task.Result) {
	t.Helper()
	if _, err := f.owner.ExecContext(t.Context(), "REVOKE SELECT ON listing_log FROM "+f.role); err != nil {
		t.Fatal(err)
	}
	if data := s.post(t, s.publication, 45, http.StatusServiceUnavailable); strings.TrimSpace(string(data)) != "source unavailable" {
		t.Fatal("unexpected failure response")
	}
	if _, err := f.owner.ExecContext(t.Context(), "GRANT SELECT ON listing_log TO "+f.role); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(s.run(t, 45), original) {
		t.Fatal("restoring SELECT changed history")
	}
}

// Both processes read the same publication. Task receipts and retry keys
// belong to one process even when the client identity and the PG data match.
func (f waterdFixture) checkPeerIsolation(t *testing.T, primary listingServer, want task.Result, owner *sql.DB) {
	t.Helper()
	const key = "same-request-on-two-instances"
	id := primary.submitRun(t, key, 45, http.StatusAccepted)
	var peerID, interrupted string
	var tx *sql.Tx
	defer func() {
		if tx != nil {
			rollbackListing(t, tx)
		}
	}()
	f.withServer(t, primary.publication, func(peer listingServer) {
		peer.readRun(t, id, false, http.StatusNotFound)
		peer.readRun(t, id, true, http.StatusNotFound)
		peerID = peer.submitRun(t, key, 45, http.StatusAccepted)
		if peerID == id || peer.submitRun(t, key, 45, http.StatusAccepted) != peerID {
			t.Fatal("unexpected peer retry identity")
		}
		primary.readRun(t, peerID, false, http.StatusNotFound)
		got := peer.waitRun(t, peerID, task.Succeeded)
		if !reflect.DeepEqual(got.Result, &want) {
			t.Fatal("peer changed published result")
		}
		// Exit the peer while a real source read is blocked, not merely queued.
		var err error
		tx, err = owner.BeginTx(t.Context(), nil)
		requireDirectorySQL(t, err)

		_, err = tx.ExecContext(t.Context(), "LOCK TABLE listing_log IN ACCESS EXCLUSIVE MODE")
		requireDirectorySQL(t, err)
		interrupted = peer.submitRun(t, "interrupted", 45, http.StatusAccepted)
		peer.waitRun(t, interrupted, task.Running)
		waitListingLock(t, tx, true)
	})
	rollbackListing(t, tx)
	primary.readRun(t, interrupted, false, http.StatusNotFound)
	f.withServer(t, primary.publication, func(restarted listingServer) {
		restarted.readRun(t, interrupted, false, http.StatusNotFound)
		retry := restarted.submitRun(t, "interrupted", 45, http.StatusAccepted)
		if retry == interrupted || !reflect.DeepEqual(restarted.waitRun(t, retry, task.Succeeded).Result, &want) {
			t.Fatal("explicit retry after peer restart did not recompute expected history")
		}
	})
	if primary.submitRun(t, key, 45, http.StatusAccepted) != id {
		t.Fatal("peer shutdown invalidated primary key")
	}
	got := primary.waitRun(t, id, task.Succeeded)
	if !reflect.DeepEqual(got.Result, &want) {
		t.Fatal("primary result changed after peer shutdown")
	}
}

// Exercise per-client fairness with two trusted in-process callers sharing
// one handler and runner. A standalone waterd has one fixed identity.
func (f listingSource) quotaServers(t *testing.T, store postgres.Store, pub, algorithm string) (listingServer, listingServer) {
	t.Helper()
	clients := []transport.Client{{Name: "default", Scope: "demo", Evolution: true}, {Name: "peer", Scope: "demo", Evolution: true}}
	mapping := strings.NewReplacer("SOURCE_SCHEMA", f.schema, "PUBLICATION_ID", pub, "client: reader", "client: default").Replace(listingMapping)
	history, err := source.NewHistory(f.reader, mapping)
	if err != nil {
		t.Fatal(err)
	}
	limits := task.Limits{Workers: 2, Pending: 32, Entries: 128, PayloadBytes: 2 << 20, Retention: 5 * time.Minute, Clients: 2}
	runs, err := task.NewRunner(limits, transport.RunAccess(store, clients, history), yi.ApplyContext)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(runs.Close)
	handler := transport.RunRoutes(store, nil, clients, yi.ApplyContext, history, runs)
	info, ok := debug.ReadBuildInfo()
	if !ok || len(info.Deps) == 0 {
		algorithm = "water/evolution/v1;yi@unknown"
	}
	bind := func(name string) listingServer {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { handler.ServeHTTP(w, transport.WithClient(r, name)) }))
		t.Cleanup(srv.Close)
		return listingServer{client: srv.Client(), base: srv.URL, publication: pub, algorithm: algorithm, token: rand.Text()}
	}
	return bind("default"), bind("peer")
}
