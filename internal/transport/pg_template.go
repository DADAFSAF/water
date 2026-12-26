package transport

import (
	"context"
	"encoding/json"
	"errors"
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
	Name    queryLabel      `json:"template_name"`
	Start   optionalMicros  `json:"start_us"`
	End     optionalMicros  `json:"end_us"`
	AsOf    optionalMicros  `json:"as_of_us"`
	Page    int             `json:"page"`
	Size    int             `json:"page_size"`
	Filters templateFilters `json:"filters"`
}

type templateFilters map[string]string

// UnmarshalJSON keeps an explicit empty string distinct from a null filter.
func (f *templateFilters) UnmarshalJSON(data []byte) error {
	var values map[string]queryOption[string]
	if err := json.Unmarshal(data, &values); err != nil {
		return err
	}
	if values == nil {
		return errors.New("expected template filters object")
	}
	out := make(templateFilters, len(values))
	for name, value := range values {
		out[name] = value.value
	}
	*f = out
	return nil
}

func (v templateValues) valid() bool {
	return v.Start.value != nil && v.End.value != nil && *v.Start.value < *v.End.value &&
		v.Page >= 1 && v.Page <= 1000000 && v.Size >= 1 && v.Size <= 200
}

func (v templateValues) request(started time.Time) pg.Request {
	if v.AsOf.value == nil {
		at := started.UnixMicro()
		v.AsOf.value = &at
	}
	return pg.Request{StartUS: v.Start.value, EndUS: v.End.value, AsOfUS: v.AsOf.value, Filters: v.Filters, Page: v.Page, PageSize: v.Size}
}

func (d Directory) generateTemplate(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Binding catalog.DatasetBinding `json:"binding"`
		Fields  []string               `json:"fields"`
		Filters queryOption[[]string]  `json:"filters"`
	}
	if !decodeNonNull(w, r, &input) {
		fail(w, r, "invalid template request", 400)
		return
	}
	sql, err := d.CountSources.GenerateTemplate(r.PathValue("project"), input.Binding, input.Fields, input.Filters.value)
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
	if !decodeNonNull(w, r, &input) || !input.valid() || input.Page != 1 || input.Size > 20 {
		fail(w, r, "preview requires page 1 and at most 20 rows", 400)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), budget.Query)
	defer cancel()
	if !d.matchDirectory(ctx, w, r, input.Filters) || !d.allowProjectRead(ctx, w, r) {
		return
	}
	d.runTemplate(ctx, w, r, input.Binding, input.execution(started), "")
}

func (d Directory) readTemplate(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	var input templateValues
	target := targetFor(r)
	if !target.valid() || !catalog.ValidDataset(r.PathValue("dataset")) || !decodeNonNull(w, r, &input) || !input.valid() {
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
	if queryBindingFailure(ctx, w, r, err) {
		return
	}
	d.runTemplate(ctx, w, r, binding.DatasetBinding, input.execution(started), pub)
}

type templateExecution struct {
	name    string
	request pg.Request
}

func (v templateValues) execution(started time.Time) templateExecution {
	return templateExecution{string(v.Name), v.request(started)}
}

func (d Directory) runTemplate(ctx context.Context, w http.ResponseWriter, r *http.Request, b catalog.DatasetBinding, selection templateExecution, pub string) {
	name, q := selection.name, selection.request
	b, err := b.SelectTemplate(name)
	if err != nil {
		fail(w, r, "template not bound", 422)
		return
	}
	rows, err := d.CountSources.QueryTemplate(ctx, r.PathValue("project"), b, q)
	if ctx.Err() != nil {
		fail(w, r, "template source timeout", 504)
		return
	}
	if !bindingFailure(w, r, err) {
		result := map[string]any{"publication_id": pub, "dataset": b.Dataset, "fields": b.Query.Fields, "rows": rows}
		if name != "" {
			result["template_name"] = name
		}
		writeRun(w, 200, result)
	}
}
