//go:build integration

package integration

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DADAFSAF/water/internal/acceptance"
	"github.com/DADAFSAF/water/internal/storage/postgres"
)

func TestElapsedWaterd(t *testing.T) {
	withCatalog(t, func(t *testing.T, pool *sql.DB, store postgres.Store) {
		binary := buildCatalogWaterd(t, store)
		sample := loadMallObservation(t)
		directory := attachMallEndpoints(t, store, &sample)
		binary.workDir = t.TempDir()
		probe := newElapsedRefreshProbe()
		gate := &mallGate{entered: make(chan struct{}), release: make(chan struct{})}
		source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/receipt" && gate.armed.CompareAndSwap(true, false) {
				close(gate.entered)
				select {
				case <-gate.release:
				case <-r.Context().Done():
					return
				}
			}
			if !probe.serve(w, r, sample) {
				sample.serve(w, r)
			}
		}))
		defer source.Close()
		binary.infraURL = source.URL
		binary.httpSources = mallSourceConfig(t, source.URL)
		var original, current string
		var first map[string]any
		binary.withServer(t, "", func(s listingServer) {
			var definition string
			before := taskTableCounts(t, pool)
			definition, original, current = publishMallElapsed(t, s, sample, gate)
			got := s.mallCall(t, mallRoot+"/definitions/"+definition+"/elapsed", mallElapsedRequest(sample), 200)
			if got["publication_id"] != current || got["elapsed_us"] != nil {
				t.Fatal("current release was not selected", got)
			}
			first = assertMallElapsed(t, s, sample, original, current)
			verifyMallAcceptance(t, s, original, "complete", directory)
			verifyMallAcceptance(t, s, current, "missing", directory)
			afterPublish := taskTableCounts(t, pool)
			if afterPublish != [3]int64{before[0], before[1], before[2] + 2} {
				t.Fatal("publishing or reading produced unexpected records", before, afterPublish)
			}
			probe.verify(t, s, sample, mallRoot+"/definitions/"+definition+"/elapsed", current)
			if after := taskTableCounts(t, pool); after != afterPublish {
				t.Fatal("read persisted records", afterPublish, after)
			}
			assertEmptyArtifacts(t, binary.workDir)

		})
		registered := binary.httpSources
		binary.httpSources = ""
		binary.withServer(t, "", func(s listingServer) {
			base := mallRoot + "/publications/" + original
			if got := s.mallCall(t, base+"/observations/payment", mallElapsedRequest(sample), 503); got["code"] != "source_unconfigured" {
				t.Fatal(got)
			}
			result := s.mallCall(t, base+"/elapsed", mallElapsedRequest(sample), 200)
			for _, name := range []string{"start", "end"} {
				side, ok := result[name].(map[string]any)
				if !ok || side["reason"] != "source_unconfigured" || side["page"] != nil || result["elapsed_us"] != nil {
					t.Fatal("unregistered source supplied evidence", result)
				}
			}
		})
		binary.httpSources = registered
		binary.withServer(t, "", func(s listingServer) {
			if got := assertMallElapsed(t, s, sample, original, current); !reflect.DeepEqual(got, first) {
				t.Fatal("historical evidence changed after restart")
			}
		})
	})
}

const mallRoot = "/v1/projects/demo"

type mallObservation struct {
	Object  string          `json:"object_id"`
	StartUS int64           `json:"start_us"`
	EndUS   int64           `json:"end_us"`
	Cutoff  int64           `json:"as_of_us"`
	Payment json.RawMessage `json:"start"`
	Receipt json.RawMessage `json:"end"`
	Seconds int64           `json:"expected_seconds"`
}

func loadMallObservation(t *testing.T) mallObservation {
	t.Helper()
	data, err := os.ReadFile("../../testdata/httpobs/complete.json")
	requireDirectorySQL(t, err)
	var sample mallObservation
	requireDirectorySQL(t, json.Unmarshal(data, &sample))
	return sample
}

func (m mallObservation) serve(w http.ResponseWriter, r *http.Request) {
	if r.Method != "GET" {
		w.WriteHeader(405)
		return
	}
	if r.URL.Path == "/infra/api/project-registrations/demo" {
		_, _ = fmt.Fprint(w, `{"project_id":"demo"}`)
		return
	}
	q := r.URL.Query()
	if q.Get("object_id") != m.Object || q.Get("start_us") != strconv.FormatInt(m.StartUS, 10) ||
		q.Get("end_us") != strconv.FormatInt(m.EndUS, 10) || q.Get("as_of_us") != strconv.FormatInt(m.Cutoff, 10) || q.Get("limit") != "200" {
		w.WriteHeader(400)
		return
	}
	switch r.URL.Path {
	case "/payment":
		_, _ = w.Write(m.Payment)
	case "/receipt":
		_, _ = w.Write(m.Receipt)
	case "/receipt-v2":
		_ = json.NewEncoder(w).Encode(map[string]any{"object_id": m.Object, "existence": "present", "items": []any{}, "coverage": map[string]bool{"complete": true}})
	default:
		http.NotFound(w, r)
	}
}

func mallSourceConfig(t *testing.T, base string) string {
	t.Helper()
	var entries []map[string]string
	for _, path := range []string{"/payment", "/receipt", "/receipt-v2"} {
		entries = append(entries, map[string]string{"scope": "demo", "service": "mall", "contract": "v1", "url": base + path})
	}
	data, err := json.Marshal(entries)
	requireDirectorySQL(t, err)
	return string(data)
}

func publishMallElapsed(t *testing.T, s listingServer, sample mallObservation, gate *mallGate) (string, string, string) {
	t.Helper()
	const yaml = `namespace: demo
subject: order
identity: [id]
axis: fulfillment
start: paid
target: received`
	const draftPath = mallRoot + "/definitions/delivery/draft"
	binding := []map[string]string{
		{"dataset": "payment", "service": "mall", "contract": "v1", "path": "/payment"},
		{"dataset": "receipt", "service": "mall", "contract": "v1", "path": "/receipt"},
	}
	draft := map[string]any{"yaml": yaml, "revision": 0, "http": binding, "elapsed": map[string]string{"start_dataset": "payment", "end_dataset": "receipt"}}
	id := mallIdentifier(t, s.mallCall(t, draftPath, draft, 200), "definition_id")
	publish := mallRoot + "/definitions/" + id + "/publications"
	current := mallRoot + "/definitions/" + id + "/elapsed"
	s.mallCall(t, current, mallElapsedRequest(sample), 404)
	first := mallIdentifier(t, s.mallCall(t, publish, map[string]any{"revision": 1, "request_id": "mall-v1"}, 201), "publication_id")
	binding[1]["path"] = "/receipt-v2"
	draft["revision"] = 1
	s.mallCall(t, draftPath, draft, 200)
	got := s.mallCall(t, current, mallElapsedRequest(sample), 200)
	if got["publication_id"] != first || got["elapsed_us"] != float64(sample.Seconds*1000000) {
		t.Fatal("draft affected current elapsed", got)
	}
	second := switchWhileReading(t, s, gate, sample, publish, first)
	binding[1]["contract"] = "unregistered"
	draft["revision"] = 2
	s.mallCall(t, draftPath, draft, 200)
	s.mallCall(t, publish, map[string]any{"revision": 3, "expected_publication": second, "request_id": "invalid-contract"}, 422)
	if got := s.mallCall(t, current, mallElapsedRequest(sample), 200); got["publication_id"] != second {
		t.Fatal("incompatible draft replaced current publication")
	}
	return id, first, second
}

type mallGate struct {
	armed            atomic.Bool
	entered, release chan struct{}
}

type mallResponse struct {
	Code int
	Body map[string]any
	Err  error
}

func switchWhileReading(t *testing.T, s listingServer, gate *mallGate, sample mallObservation, publish, first string) string {
	current := strings.TrimSuffix(publish, "/publications") + "/elapsed"
	t.Helper()
	reqBody, err := json.Marshal(mallElapsedRequest(sample))
	requireDirectorySQL(t, err)
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, s.base+current, bytes.NewReader(reqBody))
	requireDirectorySQL(t, err)
	req.Header.Set("Authorization", "Bearer "+s.token)
	req.Header.Set("Content-Type", "application/json")
	finished := make(chan mallResponse, 1)
	gate.armed.Store(true)
	released := false
	defer func() {
		if !released {
			close(gate.release)
		}
	}()
	go func() { finished <- readMallResponse(req) }()
	select {
	case <-gate.entered:
	case got := <-finished:
		t.Fatalf("elapsed returned before the release: %+v", got)
	case <-time.After(4 * time.Second):
		t.Fatal("elapsed did not reach the source")
	}
	second := mallIdentifier(t, s.mallCall(t, publish, map[string]any{
		"revision": 2, "request_id": "mall-v2", "expected_publication": first,
	}, 201), "publication_id")
	close(gate.release)
	released = true
	select {
	case got := <-finished:
		if got.Err != nil || got.Code != 200 || got.Body["publication_id"] != first || got.Body["elapsed_us"] != float64(sample.Seconds*1000000) {
			t.Fatalf("in-flight elapsed switched release: %+v", got)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("elapsed did not finish")
	}
	return second
}

func readMallResponse(req *http.Request) (result mallResponse) {
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return mallResponse{Err: err}
	}
	defer func() { result.Err = errors.Join(result.Err, resp.Body.Close()) }()
	result.Code = resp.StatusCode
	result.Err = json.NewDecoder(resp.Body).Decode(&result.Body)
	return result
}

func mallElapsedRequest(sample mallObservation) map[string]any {
	return map[string]any{"object_id": sample.Object, "start_us": sample.StartUS, "end_us": sample.EndUS, "as_of_us": sample.Cutoff}
}

func assertMallElapsed(t *testing.T, s listingServer, sample mallObservation, original, current string) map[string]any {
	t.Helper()
	request := mallElapsedRequest(sample)
	first := s.mallCall(t, mallRoot+"/publications/"+original+"/elapsed", request, 200)
	if first["elapsed_us"] != float64(sample.Seconds*1000000) {
		t.Fatalf("incorrect elapsed result: %v", first)
	}
	second := s.mallCall(t, mallRoot+"/publications/"+current+"/elapsed", request, 200)
	start, ok := second["start"].(map[string]any)
	end, endOK := second["end"].(map[string]any)
	elapsed, present := second["elapsed_us"]
	if !ok || !endOK || !present || elapsed != nil || start["page"] == nil || end["reason"] != "missing_observation" {
		t.Fatalf("incorrect missing-receipt result: %v", second)
	}
	return first
}

func (s listingServer) mallCall(t *testing.T, path string, body map[string]any, want int) map[string]any {
	t.Helper()
	data, err := json.Marshal(body)
	requireDirectorySQL(t, err)
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, s.base+path, bytes.NewReader(data))
	requireDirectorySQL(t, err)
	req.Header.Set("Authorization", "Bearer "+s.token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	resp, err := s.client.Do(req)
	requireDirectorySQL(t, err)
	defer closeListingResponse(t, resp.Body)
	var result map[string]any
	requireDirectorySQL(t, json.NewDecoder(resp.Body).Decode(&result))
	if resp.StatusCode != want {
		t.Fatalf("%s: got HTTP %d, want %d: %v", path, resp.StatusCode, want, result)
	}
	return result
}

func mallIdentifier(t *testing.T, row map[string]any, field string) string {
	t.Helper()
	id, ok := row[field].(string)
	if !ok || id == "" {
		t.Fatalf("missing %s in %v", field, row)
	}
	return id
}

func verifyMallAcceptance(t *testing.T, s listingServer, publication, fixture string, directory mallEndpoints) {
	t.Helper()
	input, err := os.Open("../../testdata/httpobs/elapsed-acceptance-" + fixture + ".json")
	requireDirectorySQL(t, err)
	defer func() { _ = input.Close() }()
	plan, err := acceptance.ReadElapsedPlan(input)
	requireDirectorySQL(t, err)
	verify, err := acceptance.NewElapsedVerifier(s.base, "demo", publication, s.token)
	requireDirectorySQL(t, err)
	for _, c := range plan.Cases {
		pinMallSide(t, s, publication, &c.Start, directory)
		pinMallSide(t, s, publication, &c.End, directory)
		if err := verify.Verify(t.Context(), c); err != nil {
			t.Errorf("%s: %v", c.Name, err)
		}
	}
}
