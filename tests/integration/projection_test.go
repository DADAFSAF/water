//go:build integration

package integration

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/DADAFSAF/water/internal/catalog"
	"github.com/DADAFSAF/water/internal/source/httpobs"
	"github.com/DADAFSAF/water/internal/source/infra"
	"github.com/DADAFSAF/water/internal/storage/postgres"
	"github.com/DADAFSAF/water/internal/transport"
)

type projectionFixture struct {
	category, body, next         atomic.Value
	reads, lookups, lookupStatus atomic.Int32
	url                          string
}

func mappedService(t *testing.T) *projectionFixture {
	t.Helper()
	return mappedProject(t, "P")
}

func mappedProject(t *testing.T, project string) *projectionFixture {
	t.Helper()
	f := new(projectionFixture)
	f.category.Store(`"category_codes":["backend"]`)
	f.body.Store(mappedReply(10))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/infra/api/project-registrations/"+project {
			f.lookups.Add(1)
			if status := f.lookupStatus.Load(); status != 0 {
				http.Error(w, "private authority response", int(status))
				return
			}
			_, _ = fmt.Fprintf(w, `{"project_id":%q,%s}`, project, f.category.Load())
			return
		}
		f.reads.Add(1)
		if r.URL.Query().Get("cursor") == "more" {
			if handle, ok := f.next.Load().(http.HandlerFunc); ok {
				handle(w, r)
			} else {
				w.WriteHeader(http.StatusBadRequest)
			}
			return
		}
		_, _ = fmt.Fprint(w, f.body.Load())
	}))
	t.Cleanup(srv.Close)
	f.url = srv.URL
	return f
}

func mappedReply(end int) string {
	return fmt.Sprintf(`{"id":"0007","exists":"present","complete":true,"remark":false,"data":{"rows":[{"id":"r","order_no":"0007","trade_id":"0007","rev":1,"a":0,"b":%d,"seen":30,"void":false}]}}`, end)
}

func (f *projectionFixture) router(t *testing.T, store postgres.Store, role string, extra ...map[string]string) datasetHTTP {
	t.Helper()
	p, err := infra.NewProjects(f.url)
	requireDirectorySQL(t, err)
	web, err := httpobs.NewRegistry(f.registration(t, "P", role, extra...))
	requireDirectorySQL(t, err)
	d := transport.Directory{Store: store, ObservationSources: web, ProjectExists: p.Exists, ProjectLookup: p.Lookup}
	requireDirectorySQL(t, d.ConfigureSources())
	store.ValidateSources = d.ValidateRegistrations
	d.Bindings = store
	return adapterHTTP(d, store)
}

func (f *projectionFixture) registration(t *testing.T, project, role string, extra ...map[string]string) string {
	t.Helper()
	roles := map[string]string{"data.rows": "observations", "id": "object_id", "exists": "existence", "complete": "coverage.complete", "data.rows.id": "record_id", "data.rows.order_no": role, "data.rows.trade_id": "object_id", "data.rows.a": "occurred_at_us", "data.rows.b": "occurred_at_us", "data.rows.seen": "available_at_us", "data.rows.rev": "revision", "data.rows.void": "retracted"}
	for _, values := range extra {
		maps.Copy(roles, values)
	}
	raw, err := json.Marshal(roles)
	requireDirectorySQL(t, err)
	return fmt.Sprintf(`[{"scope":%q,"service":"web","url":"%s/events","contract":"v1","analysis":true,"field_roles":%s}]`, project, f.url, raw)
}

func mappedBinding(name, key, clock string) catalog.HTTPBinding {
	return catalog.HTTPBinding{Dataset: name, Service: "web", Path: "/events", Contract: "v1", Projection: &catalog.Projection{
		Operation: "observations", Records: catalog.KeyPath{"data", "rows"},
		Envelope: map[string]catalog.KeyPath{"object_id": {"id"}, "existence": {"exists"}, "coverage.complete": {"complete"}},
		Fields:   map[string]catalog.KeyPath{"record_id": {"id"}, "object_id": {key}, "revision": {"rev"}, "occurred_at_us": {clock}, "available_at_us": {"seen"}, "retracted": {"void"}},
	}}
}

func TestMappedReleaseLifecycle(t *testing.T) {
	withCatalog(t, func(t *testing.T, _ *sql.DB, store postgres.Store) {
		f := mappedService(t)
		h := f.router(t, store, "object_id")
		post := func(path string, body any, status int) map[string]any {
			return h.call(t, adapterToken, "POST", contractRoot+path, body, status)
		}
		bindings := []catalog.HTTPBinding{mappedBinding("start", "order_no", "a"), mappedBinding("end", "trade_id", "b")}
		draft := map[string]any{"revision": 0, "yaml": contractYAML, "http": bindings, "elapsed": catalog.ElapsedSpec{Start: "start", End: "end", Unit: "us"}}
		window := contractWindow()
		window["object_id"] = "0007"
		const save = "definitions/mapped/draft"
		delete(bindings[0].Projection.Fields, "retracted")
		for _, path := range []string{"source-capabilities", save} {
			input := map[string]any{"http": bindings}
			if path == save {
				input = draft
			}
			issue := post(path, input, 422)
			if issue["code"] != "mapping_invalid" || issue["field"] != "projection.fields.retracted" || f.reads.Load() != 0 {
				t.Fatal(issue)
			}
		}
		bindings[0].Projection.Fields["retracted"] = catalog.KeyPath{"void"}
		root := "definitions/" + post(save, draft, 200)["definition_id"].(string)
		window["revision"] = 1
		checkMapped(t, post(save+"/elapsed", window, 200), "10")
		delete(window, "revision")
		publish := map[string]any{"revision": 1, "request_id": "one"}
		f.category.Store(`"category_codes":["backend","mcp_code"]`)
		post(root+"/publications", publish, 422)
		f.category.Store(`"category_codes":[]`)
		v1 := post(root+"/publications", publish, 201)["publication_id"].(string)
		h = f.router(t, store, "object_id")
		before := f.lookups.Load()
		a := checkMapped(t, post(root+"/elapsed", window, 200), "10")
		if f.lookups.Load() != before+1 {
			t.Fatal("classification was not pinned")
		}
		f.body.Store(mappedReply(20))
		checkMapped(t, post(root+"/elapsed", window, 200), "20")
		bindings[0] = mappedBinding("start", "trade_id", "a")
		bindings[1] = mappedBinding("end", "trade_id", "b")
		draft["revision"] = 1
		post(save, draft, 200)
		if checkMapped(t, post(root+"/elapsed", window, 200), "20") != a {
			t.Fatal("draft changed active mapping")
		}
		v2 := post(root+"/publications", map[string]any{"revision": 2, "request_id": "two", "expected_publication": v1}, 201)["publication_id"].(string)
		if checkMapped(t, post(root+"/elapsed", window, 200), "20") == a {
			t.Fatal("mapping omitted from digest")
		}
		rollback := map[string]any{"revision": 2, "request_id": "back", "target_publication": v1, "expected_publication": v2}
		verifyAuthorityFailures(t, f, h, root, v1, rollback)
		verifyMappedHistory(t, f, h, root, v1, rollback)
		h = f.router(t, store, "changed")
		verifyMappingDrift(t, h, root, v1, rollback)
		checkMapped(t, post(root+"/elapsed", window, 200), "20")
		old := "publications/" + v1 + "/elapsed"
		got := post(old, window, 200)
		if got["start"].(map[string]any)["reason"] != "field_drift" || got["elapsed_value"] != nil {
			t.Fatal(got)
		}
		h = f.router(t, store, "object_id")
		if checkMapped(t, post(old, window, 200), "20") != a {
			t.Fatal("old mapping lost")
		}
		post(root+"/rollback", rollback, 201)
		if checkMapped(t, post(root+"/elapsed", window, 200), "20") != a {
			t.Fatal("rollback did not restore mapping")
		}
		checkCategoryChanges(t, f, h, v1, window, bindings)
	})
}

func checkMapped(t *testing.T, got map[string]any, value string) any {
	t.Helper()
	if got["elapsed_value"] != value || got["object_id"] != "0007" {
		t.Fatal(got)
	}
	return got["start"].(map[string]any)["binding_digest"]
}

func checkCategoryChanges(t *testing.T, f *projectionFixture, h datasetHTTP, pub string, window map[string]any, b []catalog.HTTPBinding) {
	t.Helper()
	before := f.reads.Load()
	path := contractRoot + "publications/" + pub + "/observations/start"
	for _, tc := range []struct{ field, reason string }{
		{`"category_codes":["mcp_code","web"]`, "mcp_tool_unavailable"},
		{`"other":[]`, "project_category_unknown"},
		{`"category_codes":null`, "project_category_unknown"},
		{`"category_codes":[" mcp_code"]`, "project_category_unknown"},
	} {
		f.category.Store(tc.field)
		meta := h.call(t, adapterToken, "POST", contractRoot+"source-capabilities", map[string]any{"http": b}, 200)
		op := contractOperations(t, meta, "start")["observations"].(map[string]any)
		got := h.call(t, adapterToken, "POST", path, window, 422)
		if op["code"] != tc.reason || got["code"] != tc.reason || op["supported"] != false {
			t.Fatal(meta, got)
		}
	}
	h.call(t, adapterToken, "POST", contractRoot+"source-capabilities", map[string]any{"http": b, "category_codes": []string{}}, 400)
	if before != f.reads.Load() {
		t.Fatal("blocked call reached source")
	}
	f.category.Store(`"category_codes":["mcp_code_extra"]`)
	h.call(t, adapterToken, "POST", path, window, 200)
}

func verifyMappedHistory(t *testing.T, f *projectionFixture, h datasetHTTP, root, v1 string, rollback map[string]any) {
	t.Helper()
	reads := f.reads.Load()
	path := contractRoot + root + "/history/" + v1
	for _, tc := range []struct{ category, code string }{
		{`"category_codes":["backend","mcp_code"]`, "mcp_tool_unavailable"},
		{`"category_codes":null`, "project_category_unknown"},
		{`"category_codes":[]`, ""},
	} {
		f.category.Store(tc.category)
		before := f.lookups.Load()
		view := h.call(t, adapterToken, "GET", path, nil, 200)
		if f.lookups.Load() != before+1 || view["publication_id"] != v1 || view["compatible"] != (tc.code == "") || len(view["http"].([]any)) != 2 {
			t.Fatal(view)
		}
		if tc.code == "" {
			if view["compatibility_issue"] != nil {
				t.Fatal(view)
			}
			continue
		}
		issue := view["compatibility_issue"].(map[string]any)
		rejected := h.call(t, adapterToken, "POST", contractRoot+root+"/rollback", rollback, 422)
		if issue["code"] != tc.code || issue["dataset"] != nil || rejected["code"] != tc.code {
			t.Fatal(view, rejected)
		}
	}
	if reads != f.reads.Load() {
		t.Fatal("history or rejected rollback read a business source")
	}
}

func verifyMappingDrift(t *testing.T, h datasetHTTP, root, v1 string, rollback map[string]any) {
	t.Helper()
	view := h.call(t, adapterToken, "GET", contractRoot+root+"/history/"+v1, nil, 200)
	issue := view["compatibility_issue"].(map[string]any)
	if view["compatible"] != false || issue["code"] != "field_drift" || issue["dataset"] != "start" || issue["field"] != "object_id" {
		t.Fatal(view)
	}
	rejected := h.call(t, adapterToken, "POST", contractRoot+root+"/rollback", rollback, 422)
	if rejected["drift"].(map[string]any)["dataset"] != "start" {
		t.Fatal(rejected)
	}
}

func verifyAuthorityFailures(t *testing.T, f *projectionFixture, h datasetHTTP, root, v1 string, rollback map[string]any) {
	t.Helper()
	reads := f.reads.Load()
	defer f.lookupStatus.Store(0)
	for _, tc := range []struct {
		upstream int32
		status   int
		code     string
	}{
		{408, 503, "project_lookup_timeout"}, {504, 503, "project_lookup_timeout"},
		{503, 503, "project_unavailable"}, {404, 404, "project_not_found"},
	} {
		f.lookupStatus.Store(tc.upstream)
		before := f.lookups.Load()
		view := h.call(t, adapterToken, "GET", contractRoot+root+"/history/"+v1, nil, 200)
		issue, _ := view["compatibility_issue"].(map[string]any)
		rejected := h.call(t, adapterToken, "POST", contractRoot+root+"/rollback", rollback, tc.status)
		if view["compatible"] != false || view["publication_id"] != v1 || issue["code"] != tc.code || rejected["code"] != tc.code || issue["dataset"] != nil {
			t.Fatalf("upstream=%d issue=%v rollback=%v", tc.upstream, issue, rejected)
		}
		if f.lookups.Load() != before+2 || f.reads.Load() != reads {
			t.Fatal("history and rollback must independently check Infra without business reads")
		}
	}
}
