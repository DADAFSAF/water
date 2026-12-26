package transport

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/DADAFSAF/water/internal/budget"
	"github.com/DADAFSAF/water/internal/catalog"
	"github.com/DADAFSAF/water/internal/core/metric"
	"github.com/DADAFSAF/water/internal/core/model"
	waterquery "github.com/DADAFSAF/water/internal/query"
	"github.com/DADAFSAF/water/internal/source"
	pgsource "github.com/DADAFSAF/water/internal/source/postgres"
)

const elapsedPattern = "POST /v1/projects/{project}/publications/{publication}/elapsed"
const currentElapsedPattern = "POST /v1/projects/{project}/definitions/{definition}/elapsed"

type elapsedSide struct {
	Adapter  string       `json:"adapter,omitempty"`
	Dataset  string       `json:"dataset"`
	Binding  string       `json:"binding_id,omitempty"`
	Digest   string       `json:"binding_digest,omitempty"`
	Service  string       `json:"service,omitempty"`
	Contract string       `json:"contract,omitempty"`
	Page     *source.Page `json:"page,omitempty"`
	Pages    int          `json:"pages_read,omitempty"`
	Reason   string       `json:"reason,omitempty"`
	at       int64
}

type elapsedResult struct {
	Publication string `json:"publication_id"`
	elapsedEvidence
}

type elapsedEvidence struct {
	Unit    string      `json:"elapsed_unit"`
	Value   *string     `json:"elapsed_value"`
	Object  string      `json:"object_id"`
	StartUS int64       `json:"start_us"`
	EndUS   int64       `json:"end_us"`
	Cutoff  int64       `json:"as_of_us"`
	Elapsed *int64      `json:"elapsed_us"`
	Reason  string      `json:"reason,omitempty"`
	Start   elapsedSide `json:"start"`
	End     elapsedSide `json:"end"`
}

func (d Directory) measureElapsed(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	var input observationPageRequest
	target := targetFor(r)
	if !target.valid() || !decode(w, r, &input) || !input.resolve(target, started) || input.hasPagination() {
		fail(w, r, "invalid elapsed query", 400)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), budget.Query)
	defer cancel()
	project := r.PathValue("project")
	publication, ok := d.pinRead(ctx, w, r, target, started)
	if !ok {
		return
	}
	spec, err := d.Bindings.ReadElapsedSpec(ctx, project, publication)
	if err != nil && (errors.Is(ctx.Err(), context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded)) {
		fail(w, r, "published elapsed declaration read timeout", http.StatusGatewayTimeout)
		return
	}
	if errors.Is(err, catalog.ErrElapsedNotFound) {
		fail(w, r, "published elapsed declaration not found", 404)
		return
	}
	if bindingFailure(w, r, err) {
		return
	}
	q := input.query()
	q.Limit = 200
	read := d.elapsedRead(ctx, project, q)
	evidence := evaluateElapsed(spec, q, func(dataset string) elapsedSide {
		return d.readElapsedSide(ctx, project, publication, dataset, q, read)
	})
	writeRun(w, 200, elapsedResult{Publication: publication, elapsedEvidence: evidence})
}

func evaluateElapsed(spec catalog.ElapsedSpec, q source.Query, read func(string) elapsedSide) elapsedEvidence {
	result := elapsedEvidence{Unit: spec.OutputUnit(), Object: q.ObjectID, StartUS: q.StartUS, EndUS: q.EndUS, Cutoff: q.AsOfUS}
	var reads sync.WaitGroup
	reads.Go(func() { result.Start = read(spec.Start) })
	reads.Go(func() { result.End = read(spec.End) })
	reads.Wait()
	if result.Start.Reason != "" || result.End.Reason != "" {
		result.Reason = "incomplete_evidence"
	} else {
		value, reason := metric.ElapsedUS(result.Start.at, result.End.at)
		result.Reason = reason
		if reason == "" {
			converted, err := model.ElapsedUS(0, value, result.Unit)
			if err != nil {
				result.Reason = "invalid_unit"
				return result
			}
			text := strings.TrimRight(strings.TrimRight(converted.FloatString(12), "0"), ".")
			result.Elapsed, result.Value = &value, &text
		}
	}
	return result
}

func (d Directory) readElapsedSide(ctx context.Context, project, publication, dataset string, q source.Query, read elapsedRead) elapsedSide {
	side := elapsedSide{Dataset: dataset}
	if ctx.Err() != nil {
		side.Reason = "source_timeout"
		return side
	}
	binding, err := d.Bindings.ReadHTTPBinding(ctx, project, publication, dataset)
	if errors.Is(err, source.ErrObservationUnsupported) && ctx.Err() == nil {
		var pg catalog.PublishedDatasetBinding
		pg, err = d.Bindings.ReadDatasetBinding(ctx, project, publication, dataset)
		if err == nil {
			side.Binding, side.Digest = pg.ID, pg.Digest
			return d.elapsedPG(ctx, project, q, side, pg.DatasetBinding)
		}
	}
	if err != nil {
		side.Reason = "binding_unavailable"
		if ctx.Err() != nil || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
			side.Reason = "source_timeout"
		}
		return side
	}
	side.Binding, side.Digest = binding.ID, binding.Digest
	if ctx.Err() != nil {
		side.Service, side.Contract = binding.Service, binding.Contract
		side.Reason = "source_timeout"
		return side
	}
	return read(side, binding.HTTPBinding)
}

type elapsedRead func(elapsedSide, catalog.HTTPBinding) elapsedSide

type observationReadKey struct{ service, path, contract string }

func (d Directory) elapsedRead(ctx context.Context, project string, q source.Query) elapsedRead {
	var mu sync.Mutex
	loads := make(map[observationReadKey]func() (waterquery.ObservationPages, error))
	return func(side elapsedSide, binding catalog.HTTPBinding) elapsedSide {
		side.Service, side.Contract = binding.Service, binding.Contract
		if d.ObservationSources == nil {
			side.Reason = "source_unconfigured"
			return side
		}
		reader, err := d.ObservationSources.Resolve(project, binding)
		if err != nil {
			side.Reason = "source_unconfigured"
			return side
		}
		key := observationReadKey{binding.Service, binding.Path, binding.Contract}
		mu.Lock()
		load := loads[key]
		if load == nil {
			load = sync.OnceValues(func() (waterquery.ObservationPages, error) {
				return waterquery.ReadObservationPages(ctx, reader, q, 3)
			})
			loads[key] = load
		}
		mu.Unlock()
		pages, err := load()
		return elapsedReadResult(side, pages, err, q.AsOfUS)
	}
}

func elapsedReadResult(side elapsedSide, pages waterquery.ObservationPages, err error, cutoff int64) elapsedSide {
	side.Page, side.Pages = pages.Page, pages.Count
	// Classify the completed read using its own error. The shared deadline
	// can expire while the caller is processing an already accepted page.
	switch {
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		side.Reason = "source_timeout"
	case errors.Is(err, pgsource.ErrAggregateUnconfigured):
		side.Reason = "source_unconfigured"
	case errors.Is(err, source.ErrElapsedConflict):
		side.Reason = "conflicting_revision"
	case errors.Is(err, waterquery.ErrObservationPageDrift):
		side.Reason = "page_snapshot_changed"
	case err != nil:
		side.Reason = "source_failed"
	default:
		side.at, side.Reason = elapsedEvent(*side.Page, cutoff)
	}
	return side
}

func elapsedEvent(page source.Page, cutoff int64) (int64, string) {
	switch {
	case page.Existence == "absent":
		return 0, "object_absent"
	case page.Next != "":
		return 0, "additional_pages"
	case !*page.Coverage.Complete:
		return 0, "incomplete_coverage"
	case page.Existence == "unknown" && len(page.Items) == 0:
		return 0, "object_unknown"
	}
	candidates := make([]metric.ElapsedCandidate, 0, len(page.Items))
	for _, r := range page.Items {
		candidates = append(candidates, metric.ElapsedCandidate{ID: r.ID, Revision: r.Revision,
			OccurredUS: *r.Occurred, AvailableUS: *r.Available, Retracted: r.Retracted})
	}
	return metric.SelectElapsedEvent(candidates, cutoff)
}

func (d Directory) elapsedPG(ctx context.Context, project string, q source.Query, side elapsedSide, b catalog.DatasetBinding) elapsedSide {
	side.Adapter = "postgres"
	side.Service, side.Contract = b.Source, b.Version
	if ctx.Err() != nil {
		side.Reason = "source_timeout"
		return side
	}
	if d.CountSources == nil {
		side.Reason = "source_unconfigured"
		return side
	}
	page, err := d.CountSources.ElapsedPage(ctx, project, b, q)
	if err != nil {
		// A completed revision check remains conclusive even if the other side exhausts the budget.
		if ctx.Err() != nil && !errors.Is(err, source.ErrElapsedConflict) {
			err = ctx.Err()
		}
		return elapsedReadResult(side, waterquery.ObservationPages{}, err, q.AsOfUS)
	}
	return elapsedReadResult(side, waterquery.ObservationPages{Page: &page, Count: 1}, nil, q.AsOfUS)
}
