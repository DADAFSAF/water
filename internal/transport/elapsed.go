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
	"github.com/DADAFSAF/water/internal/source/httpobs"
	pgsource "github.com/DADAFSAF/water/internal/source/postgres"
	"github.com/DADAFSAF/water/internal/source/registry"
)

const elapsedPattern = "POST /v1/projects/{project}/publications/{publication}/elapsed"
const currentElapsedPattern = "POST /v1/projects/{project}/definitions/{definition}/elapsed"

type elapsedSide struct {
	Adapter  string             `json:"adapter,omitempty"`
	Dataset  string             `json:"dataset"`
	Binding  string             `json:"binding_id,omitempty"`
	Digest   string             `json:"binding_digest,omitempty"`
	Service  string             `json:"service,omitempty"`
	Contract string             `json:"contract,omitempty"`
	Page     *source.Page       `json:"page,omitempty"`
	Pages    int                `json:"pages_read,omitempty"`
	Drift    *source.FieldDrift `json:"drift,omitempty"`
	Reason   string             `json:"reason,omitempty"`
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
	if err != nil && lookupInterrupted(ctx, err) {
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
	evidence := d.evaluateBound(ctx, project, spec, q, func(dataset string) (catalog.PublishedSourceBinding, error) {
		if err := ctx.Err(); err != nil {
			return catalog.PublishedSourceBinding{}, err
		}
		return d.Bindings.ReadSourceBinding(ctx, project, publication, dataset)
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

type elapsedLookup func(string) (catalog.PublishedSourceBinding, error)
type elapsedRead func(elapsedSide, catalog.SourceBinding) elapsedSide
type observationReadKey struct{ adapter, service, path, contract string }

func (d Directory) evaluateBound(ctx context.Context, project string, spec catalog.ElapsedSpec, q source.Query, lookup elapsedLookup) elapsedEvidence {
	read := d.elapsedRead(ctx, project, q)
	return evaluateElapsed(spec, q, func(dataset string) elapsedSide { return readElapsedSide(ctx, dataset, lookup, read) })
}

func readElapsedSide(ctx context.Context, dataset string, lookup elapsedLookup, read elapsedRead) elapsedSide {
	side := elapsedSide{Dataset: dataset}
	b, err := lookup(dataset)
	if err == nil && b.Dataset == dataset {
		side.Binding, side.Digest = b.ID, b.Digest
		side.Service, side.Contract = b.SourceRef, b.Version
		if b.Adapter != "http" {
			side.Adapter = b.Adapter
		} else if h, err := b.HTTP(); err == nil && strings.HasPrefix(h.Path, httpobs.ToolPath) {
			side.Adapter = "mcp"
		}
		if ctx.Err() == nil {
			return read(side, b.SourceBinding)
		}
	}
	switch {
	case ctx.Err() != nil || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled):
		side.Reason = "source_timeout"
	case errors.Is(err, catalog.ErrBindingIntegrity), err == nil && b.Dataset != dataset:
		side.Reason = "binding_integrity_failed"
	default:
		side.Reason = "binding_unavailable"
	}
	return side
}

func (d Directory) elapsedRead(ctx context.Context, project string, q source.Query) elapsedRead {
	var mu sync.Mutex
	loads := make(map[observationReadKey]func() (waterquery.ObservationPages, error))
	return func(side elapsedSide, b catalog.SourceBinding) elapsedSide {
		var issue *interfaceIssue
		if errors.As(d.sourceGate(ctx, project, b), &issue) {
			side.Reason = issue.Code
			return side
		}
		reader, path, err := d.Sources.Elapsed(project, b)
		if err != nil {
			var limit *registry.Restriction
			side.Reason = "source_unconfigured"
			if side.fieldIssue(err) {
				side.Reason = "field_drift"
			} else if errors.As(err, &limit) {
				side.Reason = limit.Code
			} else if errors.Is(err, catalog.ErrInvalidBinding) {
				side.Reason = "source_config_invalid"
			}
			return side
		}
		load := func() (waterquery.ObservationPages, error) { return waterquery.ReadObservationPages(ctx, reader, q, 3) }
		if path != "" {
			key := observationReadKey{b.Adapter, b.SourceRef, path, b.Version}
			mu.Lock()
			if loads[key] == nil {
				loads[key] = sync.OnceValues(load)
			}
			load = loads[key]
			mu.Unlock()
		}
		pages, err := load()
		return elapsedReadResult(side, pages, err, q.AsOfUS)
	}
}

func (side *elapsedSide) fieldIssue(err error) bool {
	var issue *source.FieldDrift
	if !errors.As(err, &issue) {
		return false
	}
	detail := *issue
	detail.Dataset, detail.Metric = side.Dataset, "elapsed"
	side.Drift = &detail
	return true
}

func elapsedReadResult(side elapsedSide, pages waterquery.ObservationPages, err error, cutoff int64) elapsedSide {
	side.Page, side.Pages = pages.Page, pages.Count
	var toolErr httpobs.ToolError
	// Classify the completed read using its own error. The shared deadline
	// can expire while the caller is processing an already accepted page.
	switch {
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		side.Reason = "source_timeout"
	case errors.As(err, &toolErr):
		side.Reason = string(toolErr)
		side.fieldIssue(err)
	case side.fieldIssue(err):
		side.Reason = "source_failed" // Preserve legacy read failure and return the field diagnosis.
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
	case page.Coverage.Complete == nil || !*page.Coverage.Complete:
		return 0, "incomplete_coverage"
	case page.Existence == "unknown" && len(page.Items) == 0:
		return 0, "object_unknown"
	}
	candidates := make([]metric.ElapsedCandidate, 0, len(page.Items))
	for _, r := range page.Items {
		if r.RetractionUnknown {
			return 0, "retraction_unknown"
		}
		candidates = append(candidates, metric.ElapsedCandidate{ID: r.ID, Revision: r.Revision,
			OccurredUS: *r.Occurred, AvailableUS: *r.Available, Retracted: r.Retracted})
	}
	return metric.SelectElapsedEvent(candidates, cutoff)
}
