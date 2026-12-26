package transport

import (
	"context"
	"errors"
	"math"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/DADAFSAF/water/internal/catalog"
	"github.com/DADAFSAF/water/internal/source"
	"github.com/DADAFSAF/water/internal/source/elasticsearch"
	"github.com/DADAFSAF/water/internal/source/httpobs"
	pgsource "github.com/DADAFSAF/water/internal/source/postgres"
)

// BindingStore manages project-bound drafts and their published HTTP sources.
type BindingStore interface {
	ReleaseHistory(context.Context, string, string, string, int) ([]catalog.Release, error)
	ReadRelease(context.Context, string, string, string) (catalog.ReleaseSnapshot, error)
	ReadProjectDraft(context.Context, string, string) (catalog.ProjectDraft, error)
	SaveProjectDraft(context.Context, string, string, []byte, int64, catalog.BoundDraft) (string, error)
	SwitchProjectDraft(context.Context, catalog.Change) (string, error)
	ReadHTTPBinding(context.Context, string, string, string) (catalog.PublishedHTTPBinding, error)
	ReadDatasetBinding(context.Context, string, string, string) (catalog.PublishedDatasetBinding, error)
	ReadElapsedSpec(context.Context, string, string) (catalog.ElapsedSpec, error)
	ActivePublication(context.Context, string, string, time.Time) (string, error)
	ListElapsedPublications(context.Context, string, string, int) ([]catalog.ElapsedPublication, error)
}

var draftCode = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,127}$`)

func (d Directory) registerBindings(mux *http.ServeMux, keys access) {
	if d.Bindings == nil {
		return
	}
	const root = "/v1/projects/{project}"
	const base = root + "/definitions/{definition}"
	mux.HandleFunc("GET "+base+"/history", keys.protect(d.history))
	mux.HandleFunc("GET "+base+"/history/{publication}", keys.protect(d.inspectRelease))
	mux.HandleFunc("POST "+base+"/rollback", keys.protect(d.rollback))
	mux.HandleFunc("GET "+root+"/definitions/{code}/draft", keys.protect(d.readProjectDraft))
	mux.HandleFunc("POST "+root+"/definitions/{code}/draft", keys.protect(d.saveProjectDraft))
	mux.HandleFunc("POST "+root+"/definitions/{definition}/publications", keys.protect(d.publishProjectDraft))
	mux.HandleFunc("GET "+root+"/publications/{publication}/bindings/{dataset}", keys.protect(d.readPublishedBinding))
	mux.HandleFunc("GET "+root+"/publications/{publication}/dataset-bindings/{dataset}", keys.protect(d.readDatasetBinding))
}

func (d Directory) readProjectDraft(w http.ResponseWriter, r *http.Request) {
	code := r.PathValue("code")
	if !draftCode.MatchString(code) {
		fail(w, r, "invalid definition code", 400)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	value, err := d.Bindings.ReadProjectDraft(ctx, r.PathValue("project"), code)
	if !bindingFailure(w, r, err) {
		writeRun(w, 200, value)
	}
}

func (d Directory) saveProjectDraft(w http.ResponseWriter, r *http.Request) {
	var input struct {
		YAML     string                   `json:"yaml"`
		Revision *int64                   `json:"revision"`
		HTTP     []catalog.HTTPBinding    `json:"http"`
		Elapsed  *catalog.ElapsedSpec     `json:"elapsed"`
		Datasets []catalog.DatasetBinding `json:"datasets"`
	}
	code := r.PathValue("code")
	if !draftCode.MatchString(code) || !decodeWithNulls(w, r, &input, catalog.BindingNull) || input.Revision == nil ||
		*input.Revision < 0 || *input.Revision == math.MaxInt64 || len(input.YAML) == 0 || len(input.YAML) > 16384 {
		fail(w, r, "invalid project draft", 400)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	project := r.PathValue("project")
	bound := catalog.BoundDraft{Scope: project, HTTP: input.HTTP, Elapsed: input.Elapsed, Datasets: input.Datasets}
	if err := bound.Validate(); err != nil {
		bindingFailure(w, r, err)
		return
	}
	if !d.requireProject(ctx, w, r, project) {
		return
	}
	id, err := d.Bindings.SaveProjectDraft(ctx, r.PathValue("client"), code, []byte(input.YAML), *input.Revision, bound)
	if !bindingFailure(w, r, err) {
		writeRun(w, 200, map[string]any{"definition_id": id, "revision": *input.Revision + 1})
	}
}

func (d Directory) requireProject(ctx context.Context, w http.ResponseWriter, r *http.Request, project string) bool {
	exists, err := d.ProjectExists(ctx, project)
	switch {
	case err != nil:
		fail(w, r, "project lookup unavailable", 503)
	case !exists:
		fail(w, r, "project not found", 404)
	default:
		return true
	}
	return false
}

func (d Directory) publishProjectDraft(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Revision  int64  `json:"revision"`
		Expected  string `json:"expected_publication"`
		RequestID string `json:"request_id"`
	}
	definition := r.PathValue("definition")
	if !publicationID.MatchString(definition) || !decodeNonNull(w, r, &input) || input.Revision < 1 ||
		(input.Expected != "" && !publicationID.MatchString(input.Expected)) ||
		strings.TrimSpace(input.RequestID) == "" || len(input.RequestID) > 128 {
		fail(w, r, "invalid publication request", 400)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	project := r.PathValue("project")
	if !d.requireProject(ctx, w, r, project) {
		return
	}
	id, err := d.Bindings.SwitchProjectDraft(ctx, catalog.Change{Definition: definition, Scope: project,
		Actor: r.PathValue("client"), RequestID: input.RequestID, Revision: input.Revision, ExpectedPublication: input.Expected})
	if !bindingFailure(w, r, err) {
		writeRun(w, 201, map[string]string{"publication_id": id})
	}
}

func (d Directory) readPublishedBinding(w http.ResponseWriter, r *http.Request) {
	id, dataset := r.PathValue("publication"), r.PathValue("dataset")
	if !publicationID.MatchString(id) || !catalog.ValidDataset(dataset) {
		fail(w, r, "invalid publication or dataset", 400)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	b, err := d.Bindings.ReadHTTPBinding(ctx, r.PathValue("project"), id, dataset)
	if !bindingFailure(w, r, err) {
		writeRun(w, 200, struct {
			ID     string `json:"binding_id"`
			Digest string `json:"digest"`
			catalog.HTTPBinding
		}{b.ID, b.Digest, b.HTTPBinding})
	}
}

func (d Directory) readDatasetBinding(w http.ResponseWriter, r *http.Request) {
	id, dataset := r.PathValue("publication"), r.PathValue("dataset")
	if !publicationID.MatchString(id) || !catalog.ValidDataset(dataset) {
		fail(w, r, "invalid publication or dataset", 400)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	binding, err := d.Bindings.ReadDatasetBinding(ctx, r.PathValue("project"), id, dataset)
	if !bindingFailure(w, r, err) {
		writeRun(w, 200, binding)
	}
}

func fieldFailure(w http.ResponseWriter, r *http.Request, err error) bool {
	return writeDrift(w, r, err, 422, "")
}

func writeDrift(w http.ResponseWriter, r *http.Request, err error, status int, metric string) bool {
	var drift *source.FieldDrift
	if !errors.As(err, &drift) {
		return false
	}
	if r.Header.Get("Accept") != "application/json" {
		fail(w, r, drift.Error(), status)
		return true
	}
	w.Header().Add("Vary", "Accept")
	detail := *drift
	if metric != "" {
		detail.Dataset = r.PathValue("dataset")
		detail.Metric = metric
	}
	writeRun(w, status, map[string]any{"code": "field_drift", "status": status, "message": drift.Error(), "drift": detail})
	return true
}

func bindingFailure(w http.ResponseWriter, r *http.Request, err error) bool {
	switch {
	case err == nil:
		return false
	case fieldFailure(w, r, err):
		return true
	case errors.Is(err, httpobs.ErrUnconfigured), errors.Is(err, elasticsearch.ErrUnconfigured), errors.Is(err, pgsource.ErrAggregateUnconfigured):
		const msg = "source is not registered for this binding"
		respondFailure(w, r, 503, "source_unconfigured", msg, msg)
	case errors.Is(err, catalog.ErrConflict):
		fail(w, r, "draft or publication changed", 409)
	case errors.Is(err, catalog.ErrBindingNotFound), errors.Is(err, catalog.ErrProjectDraftNotFound):
		fail(w, r, "project record not found", 404)
	case errors.Is(err, source.ErrObservationUnsupported):
		fail(w, r, "source does not support observation reads", 422)
	case errors.Is(err, catalog.ErrProjectMapping):
		fail(w, r, "missing or ambiguous project mapping", 422)
	case errors.Is(err, catalog.ErrInvalidBinding), errors.Is(err, catalog.ErrInvalidProjectDraft):
		fail(w, r, "invalid draft or binding", 422)
	default:
		fail(w, r, "source catalog unavailable", 503)
	}
	return true
}
