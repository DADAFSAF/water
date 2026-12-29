package transport

import (
	"context"
	"net/http"

	"github.com/DADAFSAF/water/internal/budget"
	"github.com/DADAFSAF/water/internal/catalog"
)

const elapsedPreviewPattern = "POST /v1/projects/{project}/definitions/{code}/draft/elapsed"

func (d Directory) previewElapsed(w http.ResponseWriter, r *http.Request) {
	var input struct {
		observationPageRequest
		Revision int64 `json:"revision"`
	}
	project, code := r.PathValue("project"), r.PathValue("code")
	if !draftCode.MatchString(code) || !decode(w, r, &input) || !input.explicitWindow() ||
		input.hasPagination() || input.Revision < 1 {
		fail(w, r, "invalid draft preview", 400)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), budget.Query)
	defer cancel()
	if !d.allowProjectRead(ctx, w, r) {
		return
	}
	draft, err := d.loadPreviewDraft(ctx, project, code, input.Revision)
	if err != nil && queryBindingFailure(ctx, w, r, err) {
		return
	}
	if draft.Elapsed == nil {
		fail(w, r, "draft has no elapsed declaration", 422)
		return
	}
	q := input.query()
	q.Limit = 200
	evidence := d.evaluateBound(ctx, project, *draft.Elapsed, q, func(dataset string) (catalog.PublishedSourceBinding, error) {
		b, err := draftSource(draft, dataset)
		return catalog.PublishedSourceBinding{SourceBinding: b}, err
	})
	writeRun(w, 200, struct {
		Definition string `json:"definition_id"`
		Revision   int64  `json:"draft_revision"`
		elapsedEvidence
	}{draft.Definition, draft.Revision, evidence})
}
