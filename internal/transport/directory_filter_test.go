package transport

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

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
