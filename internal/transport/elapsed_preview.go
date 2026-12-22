package transport

import (
	"context"
	"errors"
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
	draft, err := d.Bindings.ReadProjectDraft(ctx, project, code)
	if err != nil && (errors.Is(ctx.Err(), context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded)) {
		fail(w, r, "draft read timeout", http.StatusGatewayTimeout)
		return
	}
	if bindingFailure(w, r, err) {
		return
	}
	if input.Revision != draft.Revision {
		bindingFailure(w, r, catalog.ErrConflict)
		return
	}
	if draft.Elapsed == nil {
		fail(w, r, "draft has no elapsed declaration", 422)
		return
	}
	byDataset := make(map[string]catalog.HTTPBinding, len(draft.HTTP))
	for _, binding := range draft.HTTP {
		byDataset[binding.Dataset] = binding
	}
	q := input.query()
	q.Limit = 200
	read := d.elapsedRead(ctx, project, q)
	evidence := evaluateElapsed(*draft.Elapsed, q, func(dataset string) elapsedSide {
		side := elapsedSide{Dataset: dataset}
		binding, ok := byDataset[dataset]
		if !ok {
			for _, b := range draft.Datasets {
				if b.Dataset == dataset {
					return d.elapsedPG(ctx, project, q, side, b)
				}
			}
			side.Reason = "binding_unavailable"
			return side
		}
		if ctx.Err() != nil {
			side.Service, side.Contract = binding.Service, binding.Contract
			side.Reason = "source_timeout"
			return side
		}
		return read(side, binding)
	})
	writeRun(w, 200, struct {
		Definition string `json:"definition_id"`
		Revision   int64  `json:"draft_revision"`
		elapsedEvidence
	}{draft.Definition, draft.Revision, evidence})
}
