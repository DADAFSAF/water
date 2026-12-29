//go:build integration

package integration

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DADAFSAF/water/internal/catalog"
	"github.com/DADAFSAF/water/internal/storage/postgres"
	"github.com/DADAFSAF/water/internal/workflow"
)

func nextReply(meta string) string {
	body := strings.Replace(mappedReply(20), `"rev":1`, `"rev":2`, 1)
	return `{"meta":` + meta + "," + body[1:]
}

func (f *projectionFixture) continuation(body string) {
	f.next.Store(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, body)
	}))
}

func TestMappedPagination(t *testing.T) {
	withCatalog(t, func(t *testing.T, _ *sql.DB, store postgres.Store) {
		f := mappedService(t)
		roles := map[string]string{"meta.next": "next_cursor", "meta.snap": "snapshot_ref"}
		h := f.router(t, store, "object_id", roles)
		post := func(path string, body any, status int) map[string]any {
			return h.call(t, adapterToken, "POST", contractRoot+path, body, status)
		}
		b := []catalog.HTTPBinding{mappedBinding("start", "order_no", "a"), mappedBinding("end", "order_no", "b")}
		draft := map[string]any{"revision": 0, "yaml": contractYAML, "http": b, "elapsed": catalog.ElapsedSpec{Start: "start", End: "end", Unit: "us"}}
		const save = "definitions/pages/draft"
		for _, role := range []string{"next_cursor", "snapshot_ref"} {
			meta := post("source-capabilities", map[string]any{"http": b}, 200)
			op := contractOperations(t, meta, "start")["observations"].(map[string]any)
			failure := post(save, draft, 422)
			if op["code"] != "field_drift" || op["field"] != role || failure["code"] != op["code"] || failure["field"] != role || f.reads.Load() != 0 {
				t.Fatal(op, failure)
			}
			for _, item := range b {
				item.Projection.Envelope[role] = catalog.KeyPath{"meta", map[string]string{"next_cursor": "next", "snapshot_ref": "snap"}[role]}
			}
		}
		root := "definitions/" + post(save, draft, 200)["definition_id"].(string)
		pub := post(root+"/publications", map[string]any{"revision": 1, "request_id": "one"}, 201)["publication_id"].(string)
		f.body.Store(`{"meta":{"next":"more","snap":"first"},` + mappedReply(10)[1:])
		window := contractWindow()
		window["object_id"] = "0007"
		query := func() map[string]any { return post(root+"/elapsed", window, 200) }
		for _, tc := range []struct{ meta, reason string }{
			{`{"snap":"other"}`, "page_snapshot_changed"},
			{`null`, "source_failed"},
			{`[{"next":"more"}]`, "source_failed"},
			{`{"snap":"first","next":null}`, "source_failed"},
			{"timeout", "source_timeout"},
			{"interrupted", "source_failed"},
		} {
			f.continuation(nextReply(tc.meta))
			if tc.meta == "timeout" {
				f.next.Store(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(504) }))
			}
			if tc.meta == "interrupted" {
				f.next.Store(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					w.Header().Set("Content-Length", "500")
					_, _ = fmt.Fprint(w, `{"meta":`)
				}))
			}
			got := query()
			side := got["end"].(map[string]any)
			if got["elapsed_value"] != nil || side["reason"] != tc.reason || side["pages_read"] != float64(1) || side["page"] == nil {
				t.Fatal(tc, got)
			}
			if tc.meta == "null" && side["drift"].(map[string]any)["column"] != "meta" {
				t.Fatal(got)
			}
		}
		f.continuation(nextReply(`{"snap":"first"}`))
		h = f.router(t, store, "object_id", roles)
		before := f.reads.Load()
		got := query()
		checkMapped(t, got, "20")
		if f.reads.Load() != before+4 || got["end"].(map[string]any)["pages_read"] != float64(2) {
			t.Fatal(got)
		}
		verifyInFlightMapping(t, f, h, root, pub, draft)
	})
}

func verifyInFlightMapping(t *testing.T, f *projectionFixture, h datasetHTTP, root, pub string, draft map[string]any) {
	t.Helper()
	ready, resume := make(chan struct{}, 2), make(chan struct{})
	release := sync.OnceFunc(func() { close(resume) })
	defer release()
	f.next.Store(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case ready <- struct{}{}:
		default:
		}
		select {
		case <-resume:
			_, _ = fmt.Fprint(w, nextReply(`{"snap":"first"}`))
		case <-r.Context().Done():
		}
	}))
	window := contractWindow()
	window["object_id"] = "0007"
	raw, err := json.Marshal(window)
	requireDirectorySQL(t, err)
	req := httptest.NewRequest("POST", contractRoot+root+"/elapsed", strings.NewReader(string(raw)))
	req.Header.Set("Authorization", "Bearer "+adapterToken)
	rec := httptest.NewRecorder()
	done := make(chan struct{})
	go func() { defer close(done); h.handler.ServeHTTP(rec, req) }()
	select {
	case <-ready:
	case <-done:
		t.Fatal(rec.Body)
	case <-time.After(5 * time.Second):
		t.Fatal("second page never requested")
	}
	draft["revision"] = 1
	draft["http"].([]catalog.HTTPBinding)[1].Projection.Fields["occurred_at_us"] = catalog.KeyPath{"a"}
	h.call(t, adapterToken, "POST", contractRoot+"definitions/pages/draft", draft, 200)
	h.call(t, adapterToken, "POST", contractRoot+root+"/publications", map[string]any{"revision": 2, "request_id": "two", "expected_publication": pub}, 201)
	f.category.Store(`"category_codes":["mcp_code"]`)
	release()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("pending request did not finish")
	}
	var got map[string]any
	requireDirectorySQL(t, json.Unmarshal(rec.Body.Bytes(), &got))
	checkMapped(t, got, "20")
	if got["publication_id"] != pub {
		t.Fatal(got)
	}
	query := func(path string) map[string]any {
		return h.call(t, adapterToken, "POST", contractRoot+path+"/elapsed", window, 200)
	}
	before := f.reads.Load()
	if blocked := query(root); blocked["elapsed_value"] != nil || f.reads.Load() != before {
		t.Fatal(blocked)
	}
	f.category.Store(`"category_codes":[]`)
	checkMapped(t, query(root), "0")
	checkMapped(t, query("publications/"+pub), "20")
}

func TestMappedStateRestriction(t *testing.T) {
	withCatalog(t, func(t *testing.T, _ *sql.DB, store postgres.Store) {
		f := mappedService(t)
		h := f.router(t, store, "object_id")
		plan := &workflow.Plan{Roles: []string{"finish"}, StateSources: []string{"second"}, Steps: []workflow.Step{{ID: "s", Op: "state", Property: "status", Kind: "text", Type: "label", Authority: "second"}}}
		first := catalog.HTTPBinding{Dataset: "first", Service: "web", Path: "/events", Contract: "v1", Analysis: plan}
		b := []catalog.HTTPBinding{first, mappedBinding("second", "order_no", "a")}
		meta := h.call(t, adapterToken, "POST", contractRoot+"source-capabilities", map[string]any{"http": b}, 200)
		op := contractOperations(t, meta, "first")["analysis"].(map[string]any)
		result := h.call(t, adapterToken, "POST", contractRoot+"definitions/states/draft", map[string]any{"revision": 0, "yaml": contractYAML, "http": b}, 422)
		if op["code"] != "analysis_unsupported" || op["field"] != "analysis.state_sources" || result["code"] != op["code"] || result["field"] != op["field"] || f.reads.Load() != 0 {
			t.Fatal(op, result)
		}
	})
}

// TestMappedWaterdRestart exercises deployed role changes with one durable publication.
func TestMappedWaterdRestart(t *testing.T) {
	withCatalog(t, func(t *testing.T, _ *sql.DB, store postgres.Store) {
		binary := buildCatalogWaterd(t, store)
		f := mappedProject(t, "demo")
		binary.infraURL = f.url
		binary.workDir = t.TempDir()
		original := f.registration(t, "demo", "object_id")
		binary.httpSources = original
		window := contractWindow()
		window["object_id"] = "0007"
		var path string
		var digest any
		binary.withServer(t, "", func(s listingServer) {
			bindings := []catalog.HTTPBinding{mappedBinding("start", "order_no", "a"), mappedBinding("end", "order_no", "b")}
			draft := map[string]any{"revision": 0, "yaml": strings.Replace(contractYAML, "namespace: P", "namespace: demo", 1), "http": bindings, "elapsed": catalog.ElapsedSpec{Start: "start", End: "end", Unit: "us"}}
			id := mallIdentifier(t, s.mallCall(t, mallRoot+"/definitions/mapped/draft", draft, 200), "definition_id")
			pub := mallIdentifier(t, s.mallCall(t, mallRoot+"/definitions/"+id+"/publications", map[string]any{"request_id": "one", "revision": 1}, 201), "publication_id")
			path = mallRoot + "/publications/" + pub + "/elapsed"
			digest = checkMapped(t, s.mallCall(t, path, window, 200), "10")
			if digest == nil || digest == "" {
				t.Fatal("missing mapping digest")
			}
		})
		before := f.reads.Load()
		f.body.Store(`{"meta":{"next":"more","snap":"first"},` + mappedReply(10)[1:])
		binary.httpSources = f.registration(t, "demo", "object_id", map[string]string{"meta.next": "next_cursor", "meta.snap": "snapshot_ref"})
		binary.withServer(t, "", func(s listingServer) {
			got := s.mallCall(t, path, window, 200)
			side := got["start"].(map[string]any)
			if got["elapsed_value"] != nil || side["reason"] != "field_drift" || side["drift"].(map[string]any)["field"] != "next_cursor" || f.reads.Load() != before {
				t.Fatal(got)
			}
		})
		binary.httpSources = original
		f.body.Store(mappedReply(20))
		binary.withServer(t, "", func(s listingServer) {
			f.lookupStatus.Store(504)
			blocked := s.mallCall(t, path, window, 503)
			if blocked["code"] != "project_lookup_timeout" || f.reads.Load() != before {
				t.Fatal("restart reused a previous project classification", blocked)
			}
			f.lookupStatus.Store(0)
			if checkMapped(t, s.mallCall(t, path, window, 200), "20") != digest {
				t.Fatal("recovery rebound the publication")
			}
		})
	})
}
