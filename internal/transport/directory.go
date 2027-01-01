package transport

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/DADAFSAF/water/internal/catalog"
	"github.com/DADAFSAF/water/internal/core/semantic"
	"github.com/DADAFSAF/water/internal/source/elasticsearch"
	"github.com/DADAFSAF/water/internal/source/httpobs"
	"github.com/DADAFSAF/water/internal/source/infra"
	pgsource "github.com/DADAFSAF/water/internal/source/postgres"
	"github.com/DADAFSAF/water/internal/source/registry"
	"github.com/DADAFSAF/water/internal/task"
)

// DirectoryStore provides project-scoped directory operations.
type DirectoryStore interface {
	ImportEndpoints(context.Context, catalog.EndpointBatch) ([]catalog.EndpointDecision, error)
	ListModules(context.Context, string, int64, int) ([]catalog.Module, error)
	ListEndpoints(context.Context, string, int64, int64, int) ([]catalog.Endpoint, error)
	CreateModule(context.Context, catalog.Module) (int64, error)
	CreateEndpoint(context.Context, string, catalog.Endpoint) (int64, error)
	EndpointModule(context.Context, string, int64) (int64, error)
	ReadModule(context.Context, string, int64) (catalog.Module, error)
	ReadEndpoint(context.Context, string, int64, int64) (catalog.Endpoint, error)
	RenameModule(context.Context, string, int64, string) error
	RenameEndpoint(context.Context, string, int64, int64, string) error
}

// Directory enables registration backed by an authoritative project lookup.
type Directory struct {
	Sources            *registry.Registry
	Store              DirectoryStore
	Bindings           BindingStore
	ObservationSources *httpobs.Registry
	SearchSources      *elasticsearch.Registry
	CountSources       *pgsource.CountRegistry
	ProjectLookup      func(context.Context, string) (infra.Registration, error)
	ProjectExists      func(context.Context, string) (bool, error)
	EvolutionHistory   func() *task.History
}

func (d Directory) register(mux *http.ServeMux, keys access) {
	if d.Store == nil || d.ProjectExists == nil {
		return
	}
	d.registerBindings(mux, keys)
	const modules = "/v1/projects/{project}/modules"
	const endpoints = modules + "/{module}/endpoints"
	mux.HandleFunc("POST "+modules+"/{module}/endpoint-imports", keys.protect(d.importEndpoints))
	mux.HandleFunc("GET "+modules, keys.protect(d.list(false)))
	mux.HandleFunc("GET "+endpoints, keys.protect(d.list(true)))
	mux.HandleFunc("POST "+modules, keys.protect(d.create(false)))
	mux.HandleFunc("POST "+endpoints, keys.protect(d.create(true)))
	for _, method := range []string{"GET", "PATCH"} {
		mux.HandleFunc(method+" "+modules+"/{module}", keys.protect(d.record(false)))
		mux.HandleFunc(method+" "+endpoints+"/{endpoint}", keys.protect(d.record(true)))
	}
}

type moduleFields struct {
	Name string `json:"name"`
	From *int64 `json:"active_from_us"`
	To   *int64 `json:"active_to_us,omitempty"`
}

type endpointFields struct {
	moduleFields
	Description string `json:"description"`
	Method      string `json:"method"`
	Path        string `json:"path"`
}

func (f moduleFields) valid() bool {
	return strings.TrimSpace(f.Name) != "" && f.From != nil && (f.To == nil || *f.To > *f.From)
}

func (f moduleFields) period() catalog.Period {
	p := catalog.Period{From: time.UnixMicro(*f.From).UTC()}
	if f.To != nil {
		to := time.UnixMicro(*f.To).UTC()
		p.To = &to
	}
	return p
}

func fields(name string, p catalog.Period) moduleFields {
	from := p.From.UnixMicro()
	f := moduleFields{Name: name, From: &from}
	if p.To != nil {
		to := p.To.UnixMicro()
		f.To = &to
	}
	return f
}

func (d Directory) create(endpoint bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			endpointFields
			Publication queryLabel                       `json:"type_publication_id"`
			Groups      queryOption[semantic.Attributes] `json:"attributes"`
		}
		var module int64
		var ok bool
		if endpoint {
			module, ok = directoryID(r, "module")
			ok = ok && decode(w, r, &body) && strings.TrimSpace(body.Method) != "" && strings.TrimSpace(body.Path) != ""
		} else {
			ok = decode(w, r, &body.moduleFields)
		}
		if !ok || !body.valid() {
			fail(w, r, "invalid directory input", 400)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		project := r.PathValue("project")
		if !d.requireProject(ctx, w, r, project) {
			return
		}
		var id int64
		var err error
		if endpoint {
			if (body.Publication != "" && !publicationID.MatchString(string(body.Publication))) || (body.Publication == "" && body.Groups.value != nil) {
				directoryFailure(w, r, catalog.ErrEndpointType)
				return
			}
			id, err = d.Store.CreateEndpoint(ctx, project, catalog.Endpoint{TypePublication: string(body.Publication), Attributes: body.Groups.value, ModuleID: module, Name: body.Name, Description: body.Description, Method: body.Method, Path: body.Path, Period: body.period()})
		} else {
			id, err = d.Store.CreateModule(ctx, catalog.Module{ProjectID: project, Name: body.Name, Period: body.period()})
		}
		if !directoryFailure(w, r, err) {
			writeRun(w, 201, map[string]string{"id": strconv.FormatInt(id, 10)})
		}
	}
}

func (d Directory) record(endpoint bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		module, ok := directoryID(r, "module")
		var id int64
		if endpoint && ok {
			id, ok = directoryID(r, "endpoint")
		}
		if !ok {
			fail(w, r, "invalid directory ID", 400)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		project := r.PathValue("project")
		if !d.requireProject(ctx, w, r, project) {
			return
		}
		if r.Method == http.MethodPatch {
			d.rename(ctx, w, r, project, module, id)
			return
		}
		d.read(ctx, w, r, project, module, id)
	}
}

func (d Directory) rename(ctx context.Context, w http.ResponseWriter, r *http.Request, project string, module, id int64) {
	var body struct {
		Name string `json:"name"`
	}
	if !decode(w, r, &body) || strings.TrimSpace(body.Name) == "" {
		fail(w, r, "invalid directory input", 400)
		return
	}
	var err error
	if id == 0 {
		err = d.Store.RenameModule(ctx, project, module, body.Name)
	} else {
		err = d.Store.RenameEndpoint(ctx, project, module, id, body.Name)
	}
	if !directoryFailure(w, r, err) {
		w.WriteHeader(http.StatusNoContent)
	}
}

func (d Directory) read(ctx context.Context, w http.ResponseWriter, r *http.Request, project string, module, id int64) {
	if id == 0 {
		m, err := d.Store.ReadModule(ctx, project, module)
		if !directoryFailure(w, r, err) {
			writeRun(w, 200, moduleResponse(m))
		}
		return
	}
	e, err := d.Store.ReadEndpoint(ctx, project, module, id)
	if !directoryFailure(w, r, err) {
		writeRun(w, 200, endpointResponse(e))
	}
}

func directoryID(r *http.Request, name string) (int64, bool) {
	return parseDirectoryID(r.PathValue(name))
}

func directoryFailure(w http.ResponseWriter, r *http.Request, err error) bool {
	if err == nil {
		return false
	}
	switch {
	case errors.Is(err, catalog.ErrDirectoryNotFound):
		codedFailure(w, r, 404, "directory_not_found", "directory record not found")
	case errors.Is(err, catalog.ErrEndpointType):
		codedFailure(w, r, 400, "endpoint_type_invalid", "invalid endpoint type publication or attributes")
	case errors.Is(err, catalog.ErrDirectoryPeriod):
		codedFailure(w, r, 400, "endpoint_period_invalid", "endpoint period must be within module period")
	default:
		catalogFailure(w, r, err)
	}
	return true
}
