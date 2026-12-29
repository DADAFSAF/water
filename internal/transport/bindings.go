package transport

import (
	"context"
	"errors"
	"fmt"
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
	"github.com/DADAFSAF/water/internal/source/registry"
)

var errSourceRegistration = fmt.Errorf("%w: no matching source registration for this project, resource and contract", catalog.ErrInvalidBinding)

// BindingStore manages project-bound drafts and their published HTTP sources.
type BindingStore interface {
	PublicationBindings(context.Context, string, string, int64) (catalog.BoundDraft, error)
	ReadSourceBinding(context.Context, string, string, string) (catalog.PublishedSourceBinding, error)
	ListReleases(context.Context, string, string, catalog.ReleaseFilter) ([]catalog.Release, error)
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
	if !draftCode.MatchString(code) {
		fail(w, r, "invalid project draft", 400)
		return
	}
	if !decodeDraft(w, r, &input) {
		return
	}
	if input.Revision == nil ||
		*input.Revision < 0 || *input.Revision == math.MaxInt64 || len(input.YAML) == 0 || len(input.YAML) > 16384 {
		fail(w, r, "invalid project draft", 400)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	project := r.PathValue("project")
	bound := catalog.BoundDraft{Scope: project, HTTP: input.HTTP, Elapsed: input.Elapsed, Datasets: input.Datasets}
	if !validDraftBindings(w, r, bound) {
		return
	}
	if !d.requireProject(ctx, w, r, project) || interfaceFailure(w, r, d.draftGate(ctx, bound)) || !d.checkDraftOperations(w, r, bound) {
		return
	}
	id, err := d.Bindings.SaveProjectDraft(ctx, r.PathValue("client"), code, []byte(input.YAML), *input.Revision, bound)
	if !bindingFailure(w, r, err) {
		writeRun(w, 200, map[string]any{"definition_id": id, "revision": *input.Revision + 1})
	}
}

func (d Directory) requireProject(ctx context.Context, w http.ResponseWriter, r *http.Request, project string) bool {
	exists, err := d.projectIdentity(ctx, project)
	switch {
	case err != nil:
		identityFailure(w, r, err)
	case !exists:
		respondFailure(w, r, 404, "project_not_found", "项目不存在", "project not found")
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
	ctx, cancel := context.WithTimeout(r.Context(), releaseChecks)
	defer cancel()
	project := r.PathValue("project")
	if !d.requireProject(ctx, w, r, project) {
		return
	}
	gate := d.publicationGate(ctx, project, definition, input.Revision)
	if d.ObservationSources.HasTools() && bindingFailure(w, r, gate) {
		return
	}
	id, err := d.switchChecked(r.Context(), ctx, catalog.Change{InterfaceError: gate, Definition: definition, Scope: project,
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
	var tool httpobs.ToolError
	isTool := errors.As(err, &tool)
	if r.Header.Get("Accept") != "application/json" {
		if isTool {
			return toolFailure(w, r, err)
		}
		fail(w, r, drift.Error(), status)
		return true
	}
	w.Header().Add("Vary", "Accept")
	detail := *drift
	if metric != "" {
		detail.Dataset = r.PathValue("dataset")
		detail.Metric = metric
	}
	code, message := "field_drift", drift.Error()
	if isTool {
		code, message = string(tool), toolMessage(tool)
	}
	writeRun(w, status, map[string]any{"code": code, "status": status, "message": message, "drift": detail})
	return true
}

func bindingFailure(w http.ResponseWriter, r *http.Request, err error) bool {
	var issue *catalog.ProjectionIssue
	var state *stateSourceIssue
	switch {
	case errors.Is(err, catalog.ErrPublicationUnconfirmed):
		codedFailure(w, r, 503, "publication_unconfirmed", "commit outcome unknown, check history by request_id before retrying")
	case errors.As(err, &state):
		writeRejectedOperation(w, r, state.dataset, state.Decision)
	case errors.As(err, &issue):
		writeRejectedOperation(w, r, issue.Dataset, registry.Decision{Code: "mapping_invalid", Field: issue.Field, Message: "请检查必填映射、路径及重复字段 " + issue.Field})
	case err == nil:
		return false
	case interfaceFailure(w, r, err), fieldFailure(w, r, err):
		return true
	case errors.Is(err, httpobs.ErrUnconfigured), errors.Is(err, elasticsearch.ErrUnconfigured), errors.Is(err, pgsource.ErrAggregateUnconfigured):
		const msg = "source is not registered for this binding"
		respondFailure(w, r, 503, "source_unconfigured", msg, msg)
	case errors.Is(err, catalog.ErrConflict):
		codedFailure(w, r, 409, "publication_conflict", "draft or publication changed")
	case errors.Is(err, catalog.ErrBindingNotFound), errors.Is(err, catalog.ErrProjectDraftNotFound):
		codedFailure(w, r, 404, "catalog_record_not_found", "project record not found")
	case errors.Is(err, registry.ErrMemberUnsupported):
		unsupportedOperation(w, r, registry.ErrMemberUnsupported)
	case errors.Is(err, source.ErrObservationUnsupported):
		unsupportedOperation(w, r, source.ErrObservationUnsupported)
	case errors.Is(err, catalog.ErrProjectMapping), errors.Is(err, catalog.ErrInvalidBinding):
		bindingDiagnostic(w, r, err)
	case errors.Is(err, catalog.ErrInvalidProjectDraft):
		codedFailure(w, r, 422, "draft_invalid", "invalid draft or binding")
	default:
		catalogFailure(w, r, err)
	}
	return true
}

func bindingDiagnostic(w http.ResponseWriter, r *http.Request, err error) {
	var restriction *catalog.ElapsedRestriction
	if errors.As(err, &restriction) {
		writeCapabilityFailure(w, r, restriction.Dataset, err)
		return
	}
	var code, msg string
	switch {
	case errors.Is(err, catalog.ErrProjectMapping):
		code, msg = "source_project_mapping", catalog.ErrProjectMapping.Error()
	case errors.Is(err, catalog.ErrUnknownAdapter):
		code, msg = "source_adapter_unknown", "unknown source adapter"
	case errors.Is(err, catalog.ErrDuplicateDataset):
		code, msg = "duplicate_dataset", "duplicate dataset binding"
	case errors.Is(err, catalog.ErrBindingIntegrity):
		code, msg = "binding_integrity_failed", "published binding set or digest mismatch"
	case errors.Is(err, catalog.ErrAdapterConfig):
		code, msg = "source_config_invalid", "invalid adapter configuration"
	case errors.Is(err, errSourceRegistration):
		code, msg = "source_registration_mismatch", errSourceRegistration.Error()
	default:
		fail(w, r, "invalid draft or binding", 422)
		return
	}
	respondFailure(w, r, 422, code, msg, msg)
}
