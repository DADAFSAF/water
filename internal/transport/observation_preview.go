package transport

import (
	"context"
	"errors"
	"net/http"

	"github.com/DADAFSAF/water/internal/budget"
	"github.com/DADAFSAF/water/internal/catalog"
	"github.com/DADAFSAF/water/internal/source"
)

const observationPreviewPattern = "POST /v1/projects/{project}/definitions/{code}/draft/observations/{dataset}"

type observationPreviewInput struct {
	Revision int64          `json:"revision"`
	Object   string         `json:"object_id"`
	Start    optionalMicros `json:"start_us"`
	End      optionalMicros `json:"end_us"`
	Cutoff   optionalMicros `json:"as_of_us"`
	Limit    int            `json:"limit"`
}

func (p observationPreviewInput) query() (source.Query, bool) {
	if p.Revision < 1 || p.Start.value == nil || p.End.value == nil || p.Cutoff.value == nil || p.Limit > 20 {
		return source.Query{}, false
	}
	q := source.Query{ObjectID: p.Object, StartUS: *p.Start.value, EndUS: *p.End.value, AsOfUS: *p.Cutoff.value, Limit: p.Limit, SinglePage: true}
	return q, q.Valid()
}

// The catalog validates uniqueness across both legacy lists before returning a draft.
func draftSource(draft catalog.ProjectDraft, dataset string) (catalog.SourceBinding, error) {
	for _, b := range draft.HTTP {
		if b.Dataset == dataset {
			return b.SourceBinding()
		}
	}
	for _, b := range draft.Datasets {
		if b.Dataset == dataset {
			return b.SourceBinding()
		}
	}
	return catalog.SourceBinding{}, catalog.ErrBindingNotFound
}

func (d Directory) previewObservations(w http.ResponseWriter, r *http.Request) {
	project, code, dataset := r.PathValue("project"), r.PathValue("code"), r.PathValue("dataset")
	input := observationPreviewInput{Limit: 20}
	if !draftCode.MatchString(code) || !catalog.ValidDataset(dataset) || !decodeNonNull(w, r, &input) {
		fail(w, r, "invalid draft observation preview", 400)
		return
	}
	q, ok := input.query()
	if !ok {
		fail(w, r, "invalid preview revision, object, window or limit", 400)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), budget.Query)
	defer cancel()
	if queryBindingFailure(ctx, w, r, ctx.Err()) || !d.allowProjectRead(ctx, w, r) {
		return
	}
	draft, err := d.loadPreviewDraft(ctx, project, code, input.Revision)
	if queryBindingFailure(ctx, w, r, err) {
		return
	}
	d.readDraftPage(ctx, w, r, draft, q)
}

func (d Directory) loadPreviewDraft(ctx context.Context, project, code string, revision int64) (catalog.ProjectDraft, error) {
	if err := ctx.Err(); err != nil {
		return catalog.ProjectDraft{}, err
	}
	draft, err := d.Bindings.ReadProjectDraft(ctx, project, code)
	switch {
	case err != nil:
		return catalog.ProjectDraft{}, err
	case draft.Scope != project:
		return catalog.ProjectDraft{}, catalog.ErrProjectMapping
	case draft.Revision != revision:
		return catalog.ProjectDraft{}, catalog.ErrConflict
	default:
		return draft, nil
	}
}

func (d Directory) readDraftPage(ctx context.Context, w http.ResponseWriter, r *http.Request, draft catalog.ProjectDraft, q source.Query) {
	b, err := draftSource(draft, r.PathValue("dataset"))
	if queryBindingFailure(ctx, w, r, err) {
		return
	}
	if interfaceFailure(w, r, d.sourceGate(ctx, draft.Scope, b)) {
		return
	}
	reader, err := d.Sources.Observation(draft.Scope, b)
	if queryBindingFailure(ctx, w, r, err) {
		return
	}
	page, err := reader.Read(ctx, q)
	switch {
	case ctx.Err() != nil || errors.Is(err, context.DeadlineExceeded):
		fail(w, r, "observation source timeout", 504)
	case writeDrift(w, r, err, 502, "observations"), toolFailure(w, r, err):
		return
	case err != nil:
		fail(w, r, "observation source failed", 502)
	default:
		truncated := page.Next != ""
		page.Next = ""
		writeRun(w, 200, struct {
			Definition string      `json:"definition_id"`
			Revision   int64       `json:"draft_revision"`
			Dataset    string      `json:"dataset"`
			SourceRef  string      `json:"source_ref"`
			Version    string      `json:"version"`
			Truncated  bool        `json:"truncated"`
			Page       source.Page `json:"page"`
		}{draft.Definition, draft.Revision, b.Dataset, b.SourceRef, b.Version, truncated, page})
	}
}
