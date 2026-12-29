package transport

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/DADAFSAF/water/internal/budget"
	"github.com/DADAFSAF/water/internal/catalog"
	pg "github.com/DADAFSAF/water/internal/source/postgres"
)

type directoryProbe struct {
	DirectoryStore
	checks int
}

func (p *directoryProbe) ReadModule(_ context.Context, project string, module int64) (catalog.Module, error) {
	p.checks++
	if project != "A" || module != 1 {
		return catalog.Module{}, catalog.ErrDirectoryNotFound
	}
	return catalog.Module{ID: 1, ProjectID: project}, nil
}

func (p *directoryProbe) EndpointModule(_ context.Context, project string, endpoint int64) (int64, error) {
	p.checks++
	if project != "A" || endpoint != 101 {
		return 0, catalog.ErrDirectoryNotFound
	}
	return 1, nil
}

type bindingProbe struct {
	BindingStore
	reads int
}

type interruptedDirectory struct {
	DirectoryStore
	calls int
}

func (p *interruptedDirectory) ReadModule(ctx context.Context, _ string, _ int64) (catalog.Module, error) {
	p.calls++
	<-ctx.Done()
	return catalog.Module{}, catalog.ErrDirectoryNotFound
}

func (p *interruptedDirectory) EndpointModule(ctx context.Context, _ string, _ int64) (int64, error) {
	p.calls++
	<-ctx.Done()
	return 1, nil
}

func TestDirectoryFilterSharedDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store, bindings := new(interruptedDirectory), new(bindingProbe)
		d := Directory{Store: store, Bindings: bindings, CountSources: new(pg.CountRegistry)}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		w := httptest.NewRecorder()
		req := httptest.NewRequestWithContext(ctx, "POST", "/", nil)
		if d.matchDirectory(ctx, w, req, map[string]string{"endpoint_id": "101"}) || w.Code != 504 || store.calls != 0 {
			t.Errorf("canceled request: status=%d lookups=%d", w.Code, store.calls)
		}
		for _, tc := range []struct{ path, body string }{
			{"/counts/rows", `{"start_us":0,"end_us":10,"module_id":"1"}`},
			{"/sql-results/rows", `{"start_us":0,"end_us":10,"page":1,"page_size":1,"filters":{"module_id":"2","endpoint_id":"101"}}`},
		} {
			before := store.calls
			out, elapsed := requestDefinitionRead(t, d, tc.path, tc.body)
			if out.Code != 504 || elapsed != budget.Query || !strings.Contains(out.Body.String(), "gateway_timeout") || bindings.reads != 0 || store.calls != before+1 {
				t.Errorf("%s: %d %s elapsed=%s bindings=%d directory=%d", tc.path, out.Code, out.Body, elapsed, bindings.reads, store.calls-before)
			}
		}
		d.Store = new(directoryProbe)
		fresh := httptest.NewRequest("POST", "/", nil)
		fresh.SetPathValue("project", "A")
		if !d.matchDirectory(fresh.Context(), httptest.NewRecorder(), fresh, map[string]string{"module_id": "1", "endpoint_id": "101"}) {
			t.Fatal("valid directory filter blocked after timeout")
		}
		if out, _ := requestDefinitionRead(t, d, "/counts/rows", `{"start_us":0,"end_us":10,"module_id":"1"}`); out.Code != 404 || bindings.reads != 0 {
			t.Fatal("unexpected directory failure after recovery", out.Code, out.Body)
		}
	})
}

func (p *bindingProbe) ActivePublication(context.Context, string, string, time.Time) (string, error) {
	p.reads++
	return "", catalog.ErrNoActivePublication
}

func (p *bindingProbe) ReadDatasetBinding(context.Context, string, string, string) (catalog.PublishedDatasetBinding, error) {
	p.reads++
	return catalog.PublishedDatasetBinding{}, catalog.ErrBindingNotFound
}

func TestForeignEndpointStopsBeforeSourceResolution(t *testing.T) {
	const id = "11111111-1111-4111-8111-111111111111"
	const counts = "definitions/" + id + "/counts/rows"
	const window = `"day":"1970-01-01","time_zone":"UTC","as_of_us":1,`
	const page = `"page":1,"page_size":1,`
	const template = `"start_us":0,"end_us":1,` + page + `"filters":{`
	for _, route := range []struct{ path, prefix, suffix string }{
		{"publications/" + id + "/counts/rows", `"start_us":0,"end_us":1,"as_of_us":1,`, ""},
		{counts, window, ""}, {counts + "/trend", window, ""}, {counts + "/details", window + page, ""},
		{"sql-templates/preview", template, "}"}, {"definitions/" + id + "/sql-results/rows", template, "}"},
	} {
		t.Run(route.path, func(t *testing.T) {
			checkDirectoryRejections(t, route.path, "{"+route.prefix, route.suffix+"}")
		})
	}
}

func checkDirectoryRejections(t *testing.T, path, prefix, suffix string) {
	t.Helper()
	token := strings.Repeat("t", 32)
	directory := new(directoryProbe)
	bindings := new(bindingProbe)
	infra := 0
	d := Directory{Store: directory, Bindings: bindings, CountSources: new(pg.CountRegistry),
		ProjectExists: func(context.Context, string) (bool, error) { infra++; return true, nil }}
	clients := []Client{{Name: "console", Scope: "A", Token: token, Queries: true, Directory: true}}
	handler := d.Routes(nil, nil, clients, nil, nil, nil)
	for _, tc := range []struct {
		filter         string
		status, checks int
	}{
		{`"endpoint_id":"202"`, 404, 1},
		{`"module_id":"2","endpoint_id":"101"`, 404, 1},
		{`"module_id":"2"`, 404, 1},
		{`"module_id":""`, 400, 0},
		{`"endpoint_id":null`, 400, 0},
		{`"record_id":null`, 400, 0},
		{`"module_id":"1","endpoint_id":""`, 400, 0},
		{`"module_id":"+1"`, 400, 0},
		{`"endpoint_id":"0101"`, 400, 0},
		{`"module_id":"0"`, 400, 0},
		{`"endpoint_id":"9223372036854775808"`, 400, 0},
	} {
		directory.checks, infra, bindings.reads = 0, 0, 0
		r := httptest.NewRequest("POST", "/v1/projects/A/"+path, strings.NewReader(prefix+tc.filter+suffix))
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != tc.status || directory.checks != tc.checks || infra != 0 || bindings.reads != 0 {
			t.Errorf("%s: status %d, directory %d, Infra %d, bindings %d", tc.filter, w.Code, directory.checks, infra, bindings.reads)
		}
	}
}

func TestTemplateValuesBeforePublicationLookup(t *testing.T) {
	d := Directory{Bindings: new(bindingProbe), CountSources: new(pg.CountRegistry)}
	for _, tc := range []struct {
		params string
		status int
	}{
		{`"page":1,"page_size":1,"filters":null`, 400},
		{`"page":1,"page_size":1,"filters":{"record_id":null}`, 400},
		{`"page":1,"page_size":1,"filters":{"record_id":""}`, 404},
		{`"page":1000000,"page_size":200`, 404},
		{`"page":1000001,"page_size":1`, 400},
		{`"page":1,"page_size":201`, 400},
		{`"page":0,"page_size":1`, 400},
	} {
		out, _ := requestDefinitionRead(t, d, "/sql-results/events", `{"start_us":0,"end_us":1,`+tc.params+"}")
		if out.Code != tc.status {
			t.Errorf("%s got %d want %d", tc.params, out.Code, tc.status)
		}
	}
}

func TestDirectoryInputBeforeProjectLookup(t *testing.T) {
	const root = "/v1/projects/A/modules"
	const batch = `"active_from_us":0,"items":[{"method":"GET","path":"/orders","name":"orders"}]}`
	lookups := 0
	d := Directory{Store: new(directoryProbe), ProjectExists: func(context.Context, string) (bool, error) {
		lookups++
		return false, nil
	}}
	token := strings.Repeat("t", 32)
	h := d.Routes(nil, nil, []Client{{Name: "console", Scope: "A", Token: token, Directory: true, Queries: true}}, nil, nil, nil)
	for _, tc := range []struct{ method, path, body string }{
		{"GET", "/01", ""},
		{"PATCH", "/+1", `{"name":"new"}`},
		{"GET", "/1/endpoints/01", ""},
		{"POST", "/01/endpoint-imports", "{" + batch},
		{"GET", "?after_id=01", ""},
		{"GET", "/1/endpoints?after_id=%2B1", ""},
		{"POST", "/1/endpoint-imports", `{"apply":true,"active_to_us":null,` + batch},
		{"POST", "/1/endpoint-imports", `{"apply":null,` + batch},
	} {
		lookups = 0
		req := httptest.NewRequest(tc.method, root+tc.path, strings.NewReader(tc.body))
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != 400 || lookups != 0 {
			t.Errorf("%s %s %s: status=%d lookups=%d", tc.method, tc.path, tc.body, w.Code, lookups)
		}
	}
}
func (p *bindingProbe) ReadSourceBinding(context.Context, string, string, string) (catalog.PublishedSourceBinding, error) {
	p.reads++
	return catalog.PublishedSourceBinding{}, catalog.ErrBindingNotFound
}
