package transport

import (
	"context"
	"net/http"
	"time"

	"github.com/DADAFSAF/water/internal/budget"
	"github.com/DADAFSAF/water/internal/catalog"
	pg "github.com/DADAFSAF/water/internal/source/postgres"
)

const generateTemplatePattern = "POST /v1/projects/{project}/sql-templates/generate"
const previewTemplatePattern = "POST /v1/projects/{project}/sql-templates/preview"
const readTemplatePattern = "POST /v1/projects/{project}/definitions/{definition}/sql-results/{dataset}"

type templateValues struct {
	Start   *int64            `json:"start_us"`
	End     *int64            `json:"end_us"`
	AsOf    *int64            `json:"as_of_us"`
	Page    int               `json:"page"`
	Size    int               `json:"page_size"`
	Filters map[string]string `json:"filters"`
}

func (v templateValues) request(started time.Time) pg.Request {
	if v.AsOf == nil {
		at := started.UnixMicro()
		v.AsOf = &at
	}
	return pg.Request{StartUS: v.Start, EndUS: v.End, AsOfUS: v.AsOf, Filters: v.Filters, Page: v.Page, PageSize: v.Size}
}

func (d Directory) generateTemplate(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Binding catalog.DatasetBinding `json:"binding"`
		Fields  []string               `json:"fields"`
		Filters []string               `json:"filters"`
	}
	if !decode(w, r, &input) {
		fail(w, r, "invalid template request", 400)
		return
	}
	sql, err := d.CountSources.GenerateTemplate(r.PathValue("project"), input.Binding, input.Fields, input.Filters)
	if !bindingFailure(w, r, err) {
		writeRun(w, 200, map[string]string{"generated_sql": sql})
	}
}

func (d Directory) previewTemplate(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	var input struct {
		Binding catalog.DatasetBinding `json:"binding"`
		templateValues
	}
	if !decode(w, r, &input) || input.Page != 1 || input.Size < 1 || input.Size > 20 {
		fail(w, r, "preview requires page 1 and at most 20 rows", 400)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), budget.Query)
	defer cancel()
	if !d.matchDirectory(ctx, w, r, input.Filters) || !d.allowProjectRead(ctx, w, r) {
		return
	}
	d.runTemplate(ctx, w, r, input.Binding, input.request(started), "")
}

func (d Directory) readTemplate(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	var input templateValues
	target := targetFor(r)
	if !target.valid() || !draftCode.MatchString(r.PathValue("dataset")) || !decode(w, r, &input) {
		fail(w, r, "invalid template query", 400)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), budget.Query)
	defer cancel()
	if !d.matchDirectory(ctx, w, r, input.Filters) {
		return
	}
	pub, ok := d.pinRead(ctx, w, r, target, started)
	if !ok {
		return
	}
	binding, err := d.Bindings.ReadDatasetBinding(ctx, target.project, pub, r.PathValue("dataset"))
	if bindingFailure(w, r, err) {
		return
	}
	d.runTemplate(ctx, w, r, binding.DatasetBinding, input.request(started), pub)
}

func (d Directory) runTemplate(ctx context.Context, w http.ResponseWriter, r *http.Request, b catalog.DatasetBinding, q pg.Request, pub string) {
	rows, err := d.CountSources.QueryTemplate(ctx, r.PathValue("project"), b, q)
	if ctx.Err() != nil {
		fail(w, r, "template source timeout", 504)
		return
	}
	if !bindingFailure(w, r, err) {
		writeRun(w, 200, map[string]any{"publication_id": pub, "dataset": b.Dataset, "fields": b.Query.Fields, "rows": rows})
	}
}
