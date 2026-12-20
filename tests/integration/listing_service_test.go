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
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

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
	analytics                                         string
	secondToken, directoryToken                       string
	binary, algorithm, catalogDSN, sourceDSN, mapping string
	infraURL, httpSources, workDir                    string
}

func (f listingSource) buildWaterd(t *testing.T, store postgres.Store) waterdFixture {
	t.Helper()
	fixture := buildCatalogWaterd(t, store)
	fixture.sourceDSN = os.Getenv("WATER_TEST_DSN") + " search_path=" + f.schema + " role=" + f.role
	fixture.mapping = strings.Replace(listingMapping, "SOURCE_SCHEMA", f.schema, 1)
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
	cmd := exec.CommandContext(t.Context(), "go", "build", "-mod=readonly", "-o", binary, "../../cmd/waterd")
	cmd.Env = append(os.Environ(), "GOWORK=off")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build waterd: %v %s", err, out)
	}
	info, err := buildinfo.ReadFile(binary)
	if err != nil {
		t.Fatal(err)
	}
	for _, dep := range info.Deps {
		if dep.Path == "github.com/DADAFSAF/yi" && dep.Replace == nil && dep.Version != "" && dep.Sum != "" {
			return waterdFixture{binary: binary, algorithm: "water/evolution/v1;yi@" + dep.Version + "#" + dep.Sum,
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

// The callback finishes before the next process starts and before PostgreSQL cleanup.
func (f waterdFixture) withServer(t *testing.T, pub string, verify func(listingServer)) {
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
	s := listingServer{client: client, base: "http://" + addr, token: rand.Text() + rand.Text(), publication: pub, algorithm: f.algorithm}
	cmd := exec.CommandContext(t.Context(), f.binary)
	cmd.Dir = f.workDir
	for _, entry := range os.Environ() {
		if !strings.HasPrefix(strings.ToUpper(entry), "WATER_") {
			cmd.Env = append(cmd.Env, entry)
		}
	}
	permissions := `"evolution":true`
	if f.infraURL != "" {
		permissions += `,"queries":true`
		if f.directoryToken == "" {
			permissions += `,"directory":true`
		}
	}
	clients := `[{"name":"reader","scope":"demo","token":"` + s.token + `",` + permissions + `}`
	if f.directoryToken != "" {
		clients += `,{"name":"directory","scope":"demo","token":"` + f.directoryToken + `","directory":true,"queries":true}`
	}
	if f.secondToken != "" {
		clients += `,{"name":"peer","scope":"demo","token":"` + f.secondToken + `","evolution":true}`
	}
	cmd.Env = append(cmd.Env, "WATER_LISTEN="+addr, "WATER_DSN="+f.catalogDSN, "WATER_CLIENTS="+clients+"]")
	if f.analytics != "" {
		cmd.Env = append(cmd.Env, "WATER_ANALYTICS_DSN="+f.sourceDSN, "WATER_PG_SOURCES="+f.analytics)
	}
	if f.sourceDSN != "" {
		cmd.Env = append(cmd.Env, "WATER_EVOLUTION_DSN="+f.sourceDSN, "WATER_EVOLUTION_SOURCE="+strings.Replace(f.mapping, "PUBLICATION_ID", pub, 1))
	}
	if f.infraURL != "" {
		cmd.Env = append(cmd.Env, "WATER_INFRA_URL="+f.infraURL, "WATER_HTTP_SOURCES="+f.httpSources)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait(); close(done) }()
	defer func() { _ = cmd.Process.Kill(); <-done }()
	s.ready(t, done)
	verify(s)
}

func (s listingServer) ready(t *testing.T, done <-chan error) {
	t.Helper()
	timeout := time.NewTimer(12 * time.Second)
	defer timeout.Stop()
	for {
		select {
		case err := <-done:
			t.Fatalf("waterd exited before ready: %v", err)
		case <-timeout.C:
			t.Fatal("waterd readiness timeout")
		case <-time.After(75 * time.Millisecond):
			resp, err := s.client.Get(s.base + "/readyz")
			if err == nil {
				if err := resp.Body.Close(); err != nil {
					t.Fatal(err)
				}
				if resp.StatusCode == http.StatusOK {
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
	req.Header.Set("Authorization", "Bearer "+s.token)
	req.Header.Set("Content-Type", "application/json")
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
	binary.secondToken = rand.Text() + rand.Text()
	binary.withServer(t, first, func(s listingServer) {
		if !reflect.DeepEqual(s.run(t, 45), original) {
			t.Fatal("restart changed original result")
		}
		s.readRun(t, runID, false, http.StatusNotFound)
		f.checkServiceAccess(t, s, original)
		peer := s
		peer.token = binary.secondToken
		// Reserving all 16 slots requires the full 32 MiB before retaining any results.
		before := taskTableCounts(t, pool)
		f.checkQuotas(t, s, peer, original)
		if taskTableCounts(t, pool) != before {
			t.Fatal("mixed submissions changed catalog row counts")
		}
		checkSlowUploads(t, s, peer, original)
	})
	t.Logf("three waterd processes: publication switch, restart and access recovery passed with %s", binary.algorithm)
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
