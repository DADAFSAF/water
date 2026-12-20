package transport

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/DADAFSAF/water/internal/budget"
	"github.com/DADAFSAF/water/internal/source"
)

const currentObservationsPattern = "POST /v1/projects/{project}/definitions/{definition}/observations/{dataset}"
const boundObservationsPattern = "POST /v1/projects/{project}/publications/{publication}/observations/{dataset}"

type observationPageRequest struct {
	Object string `json:"object_id"`
	countWindow
	Limit    *int   `json:"limit"`
	PageSize *int   `json:"page_size"`
	Cursor   string `json:"cursor"`
}

func (p *observationPageRequest) resolve(target readTarget, started time.Time) bool {
	if target.definition == "" {
		return p.Day == "" && p.Zone == "" && p.valid()
	}
	if p.Cutoff == nil {
		cutoff := started.UnixMicro()
		p.Cutoff = &cutoff
	}
	q, err := p.countWindow.resolve(target.project, started)
	if err != nil {
		return false
	}
	p.Start, p.End, p.Cutoff = &q.StartUS, &q.EndUS, &q.AsOfUS
	return p.valid()
}

func (p observationPageRequest) valid() bool {
	return strings.TrimSpace(p.Object) != "" && len(p.Object) <= 512 &&
		p.Start != nil && p.End != nil && p.Cutoff != nil && *p.Start < *p.End &&
		(p.Limit == nil || p.PageSize == nil) && validPageLimit(p.Limit) && validPageLimit(p.PageSize) && len(p.Cursor) <= 4096
}

func validPageLimit(n *int) bool { return n == nil || (*n >= 1 && *n <= 200) }

func (p observationPageRequest) query() source.Query {
	limit := 50
	if p.Limit != nil {
		limit = *p.Limit
	} else if p.PageSize != nil {
		limit = *p.PageSize
	}
	return source.Query{ObjectID: p.Object, StartUS: *p.Start, EndUS: *p.End, AsOfUS: *p.Cutoff, Cursor: p.Cursor, Limit: limit}
}

type observationBinding struct{ ID, Digest, Dataset, Service, Contract string }

func (d Directory) resolveObservation(ctx context.Context, project, pub, dataset string) (source.ObservationReader, observationBinding, error) {
	binding, err := d.Bindings.ReadHTTPBinding(ctx, project, pub, dataset)
	if errors.Is(err, source.ErrObservationUnsupported) {
		return d.resolveSearch(ctx, project, pub, dataset)
	}
	if err != nil {
		return nil, observationBinding{}, err
	}
	if d.ObservationSources == nil {
		return nil, observationBinding{}, errors.New("HTTP observation sources unavailable")
	}
	reader, err := d.ObservationSources.Resolve(project, binding.HTTPBinding)
	return reader, observationBinding{binding.ID, binding.Digest, binding.Dataset, binding.Service, binding.Contract}, err
}

func (d Directory) resolveSearch(ctx context.Context, project, pub, dataset string) (source.ObservationReader, observationBinding, error) {
	binding, err := d.Bindings.ReadDatasetBinding(ctx, project, pub, dataset)
	if err != nil {
		return nil, observationBinding{}, err
	}
	if binding.Adapter != "elasticsearch" {
		return nil, observationBinding{}, source.ErrObservationUnsupported
	}
	if d.SearchSources == nil {
		return nil, observationBinding{}, errors.New("observation sources unavailable for Elasticsearch")
	}
	reader, err := d.SearchSources.Resolve(project, binding.DatasetBinding)
	return reader, observationBinding{binding.ID, binding.Digest, binding.Dataset, binding.Source, binding.Version}, err
}

func (d Directory) readBoundObservations(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	var input observationPageRequest
	target := targetFor(r)
	dataset := r.PathValue("dataset")
	if !target.valid() || (dataset == "" || len(dataset) > 128) || !decode(w, r, &input) {
		fail(w, r, "invalid observation query", 400)
		return
	}
	// Resolve supplies a default cutoff. Only an implicit cutoff may change between pages.
	refresh := target.definition != "" && input.Cutoff == nil
	if !input.resolve(target, started) {
		fail(w, r, "invalid observation query", 400)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), budget.Query)
	defer cancel()
	pub, ok := d.pinRead(ctx, w, r, target, started)
	if !ok {
		return
	}
	q := input.query()
	q.RefreshVisibility = refresh
	if target.definition != "" && input.Limit == nil && input.PageSize == nil {
		q.Limit = 20
	}
	d.readObservationPage(ctx, w, r, pub, q, started)
}

type observationWindow struct {
	AsOf      int64 `json:"as_of_us"`
	QueriedAt int64 `json:"queried_at_us"`
	Start     int64 `json:"start_us"`
	End       int64 `json:"end_us"`
}

func (d Directory) readObservationPage(ctx context.Context, w http.ResponseWriter, r *http.Request, pub string, q source.Query, started time.Time) {
	reader, binding, err := d.resolveObservation(ctx, r.PathValue("project"), pub, r.PathValue("dataset"))
	if bindingFailure(w, r, err) {
		return
	}
	page, err := reader.Read(ctx, q)
	switch {
	case ctx.Err() != nil || errors.Is(err, context.DeadlineExceeded):
		fail(w, r, "observation source timeout", 504)
	case errors.Is(err, source.ErrInvalidCursor):
		fail(w, r, "invalid observation cursor", 400)
	case writeDrift(w, r, err, 502, "observations"):
		return
	case err != nil:
		fail(w, r, "observation source failed", 502)
	default:
		var window *observationWindow
		if r.PathValue("definition") != "" {
			window = &observationWindow{q.AsOfUS, started.UnixMicro(), q.StartUS, q.EndUS}
		}
		writeRun(w, 200, struct {
			Publication string `json:"publication_id"`
			*observationWindow
			Binding  string      `json:"binding_id"`
			Digest   string      `json:"binding_digest"`
			Dataset  string      `json:"dataset"`
			Service  string      `json:"service"`
			Contract string      `json:"contract"`
			Page     source.Page `json:"page"`
		}{pub, window, binding.ID, binding.Digest, binding.Dataset, binding.Service, binding.Contract, page})
	}
}
