//go:build integration

package integration

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/DADAFSAF/water/internal/catalog"
	"github.com/DADAFSAF/water/internal/storage/postgres"
)

const sourceDraftPath = mallRoot + "/definitions/events/draft"

type sourceRestartProbe struct {
	east, search, wrong atomic.Int32
	status              atomic.Int32
}

func (p *sourceRestartProbe) serve(t *testing.T) string {
	t.Helper()
	hits := searchAttemptLog(t, new(atomic.Bool))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/infra/api/project-registrations/demo":
			_, _ = fmt.Fprint(w, `{"project_id":"demo","category_codes":[]}`)
			return
		case "/events":
			p.east.Add(1)
		case "/attempts/_search":
			p.search.Add(1)
		default:
			p.wrong.Add(1)
			w.WriteHeader(500)
			return
		}
		if status := p.status.Load(); status != 0 {
			http.Error(w, "private response", int(status))
			return
		}
		if r.URL.Path == "/events" {
			_, _ = fmt.Fprint(w, `{"object_id":"R","existence":"present","items":[],"coverage":{"complete":true}}`)
			return
		}
		hits(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func (p *sourceRestartProbe) counts(t *testing.T, east, search int32) {
	t.Helper()
	if p.east.Load() != east || p.search.Load() != search || p.wrong.Load() != 0 {
		t.Fatalf("unexpected reads: east=%d search=%d other=%d", p.east.Load(), p.search.Load(), p.wrong.Load())
	}
}

type sourceIdentity struct{ publication, binding, digest string }

func checkSourceRead(t *testing.T, s listingServer, root, pub, service string) sourceIdentity {
	t.Helper()
	got := s.mallCall(t, root+"/observations/events", attemptPageRequest(), 200)
	if got["publication_id"] != pub || got["service"] != service || got["contract"] != "v1" {
		t.Fatal(got)
	}
	return sourceIdentity{pub, mallIdentifier(t, got, "binding_id"), mallIdentifier(t, got, "binding_digest")}
}

func checkOfflineBinding(t *testing.T, s listingServer, first sourceIdentity) {
	t.Helper()
	path := mallRoot + "/publications/" + first.publication + "/bindings/events"
	req, err := http.NewRequestWithContext(t.Context(), "GET", s.base+path, nil)
	requireDirectorySQL(t, err)
	req.Header.Set("Authorization", "Bearer "+s.token)
	resp, err := s.client.Do(req)
	requireDirectorySQL(t, err)
	defer closeListingResponse(t, resp.Body)
	var binding map[string]any
	requireDirectorySQL(t, json.NewDecoder(resp.Body).Decode(&binding))
	if resp.StatusCode != 200 || binding["binding_id"] != first.binding || binding["digest"] != first.digest || binding["service"] != "east" {
		t.Fatal(resp.StatusCode, binding)
	}
}

func checkRestartPreview(t *testing.T, s listingServer) {
	t.Helper()
	req := attemptPageRequest()
	req["revision"] = 2
	got := s.mallCall(t, sourceDraftPath+"/observations/events", req, 200)
	if got["draft_revision"] != float64(2) || got["source_ref"] != "es" || got["truncated"] != true || got["publication_id"] != nil {
		t.Fatal(got)
	}
}

func (p *sourceRestartProbe) publishFirst(t *testing.T, s listingServer) (string, sourceIdentity) {
	t.Helper()
	form := map[string]any{"yaml": "namespace: demo\nsubject: request\nidentity: [id]\naxis: state\nstart: began\ntarget: done", "revision": 0,
		"http": []catalog.HTTPBinding{{Dataset: "events", Service: "east", Path: "/events", Contract: "v1"}}}
	root := mallRoot + "/definitions/" + mallIdentifier(t, s.mallCall(t, sourceDraftPath, form, 200), "definition_id")
	pub := s.mallCall(t, root+"/publications", map[string]any{"revision": 1, "request_id": "east-first"}, 201)
	p.counts(t, 0, 0)
	first := checkSourceRead(t, s, root, mallIdentifier(t, pub, "publication_id"), "east")
	item := attemptDataset()
	item.Dataset = "events"
	delete(form, "http")
	form["revision"], form["datasets"] = 1, []catalog.DatasetBinding{item}
	s.mallCall(t, sourceDraftPath, form, 200)
	p.status.Store(504)
	failure := s.mallCall(t, root+"/observations/events", attemptPageRequest(), 504)
	if failure["message"] != "observation source timeout" || failure["page"] != nil {
		t.Fatal(failure)
	}
	p.counts(t, 2, 0)
	p.status.Store(408)
	req := attemptPageRequest()
	req["revision"] = 2
	failure = s.mallCall(t, sourceDraftPath+"/observations/events", req, 504)
	if failure["message"] != "observation source timeout" || failure["page"] != nil {
		t.Fatal(failure)
	}
	p.status.Store(0)
	checkRestartPreview(t, s)
	p.counts(t, 2, 2)
	return root, first
}

func TestWaterdDraftSourceRestart(t *testing.T) {
	withCatalog(t, func(t *testing.T, _ *sql.DB, store postgres.Store) {
		p := new(sourceRestartProbe)
		binary := buildCatalogWaterd(t, store)
		binary.workDir = t.TempDir()
		binary.infraURL = p.serve(t)
		registered := fmt.Sprintf(`[{"scope":"demo","service":"east","url":"%[1]s/events","contract":"v1"},{"scope":"other","service":"east","url":"%[1]s/other","contract":"v1"}]`, binary.infraURL)
		binary.httpSources = registered
		binary.esSources = fmt.Sprintf(`[{"scope":"demo","source_ref":"es","resource_ref":"attempts","version":"v1","index":"attempts","project_field":"project","project_value":"P","live_paging":true,"url":%q}]`, binary.infraURL)
		var root string
		var first, second sourceIdentity
		binary.withServer(t, "", func(s listingServer) { root, first = p.publishFirst(t, s) })
		binary.httpSources = fmt.Sprintf(`[{"scope":"other","service":"east","url":"%s/other","contract":"v1"}]`, binary.infraURL)
		binary.withServer(t, "", func(s listingServer) {
			checkOfflineBinding(t, s, first)
			got := s.mallCall(t, root+"/observations/events", attemptPageRequest(), 503)
			if got["code"] != "source_unconfigured" {
				t.Fatal(got)
			}
			checkRestartPreview(t, s)
			p.counts(t, 2, 3)
		})
		binary.httpSources = registered
		binary.withServer(t, "", func(s listingServer) {
			if got := checkSourceRead(t, s, root, first.publication, "east"); got != first {
				t.Fatal(got, first)
			}
			pub := s.mallCall(t, root+"/publications", map[string]any{"revision": 2, "request_id": "second-es", "expected_publication": first.publication}, 201)
			second = checkSourceRead(t, s, root, mallIdentifier(t, pub, "publication_id"), "es")
			if second.binding == first.binding || second.digest == first.digest {
				t.Fatal("new binding retained HTTP identity")
			}
			p.counts(t, 3, 4)
		})
		binary.withServer(t, "", func(s listingServer) {
			if got := checkSourceRead(t, s, root, second.publication, "es"); got != second {
				t.Fatal(got, second)
			}
			if got := checkSourceRead(t, s, mallRoot+"/publications/"+first.publication, first.publication, "east"); got != first {
				t.Fatal(got, first)
			}
			p.counts(t, 4, 5)
		})
	})
}
