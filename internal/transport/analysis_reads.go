package transport

import (
	"context"
	"net/http"
	"time"

	"github.com/DADAFSAF/water/internal/catalog"
	"github.com/DADAFSAF/water/internal/core/semantic"
)

// analysisReads pins all bindings before any of the independent reads starts.
type analysisReads struct {
	directory            Directory
	input                analysisInput
	project, publication string
	now                  int64
	steps                map[string]analysisRead
	req                  *http.Request
}

func (d Directory) newAnalysisReads(r *http.Request, i analysisInput) *analysisReads {
	return &analysisReads{
		directory: d, input: i, req: r.Clone(r.Context()),
		project: r.PathValue("project"), publication: r.PathValue("publication"),
		now: time.Now().UnixMicro(), steps: map[string]analysisRead{},
	}
}

func (i analysisInput) validAttachments(main string) bool {
	if i.Aggregate != "" && (!catalog.ValidDataset(i.Aggregate) || i.Aggregate == main || i.Aggregate == i.Evidence) {
		return false
	}
	if i.Evidence == "" {
		return i.PageSize == nil
	}
	return catalog.ValidDataset(i.Evidence) && i.Evidence != main && i.Key == nil && memberText(i.Object) && (i.PageSize == nil || *i.PageSize > 0 && *i.PageSize <= 200)
}

type analysisRead struct {
	binding stateRef
	read    func() analysisPart
}

func (a *analysisReads) count(b catalog.PublishedDatasetBinding) {
	a.steps["aggregate"] = analysisRead{binding: newPart(b).stateRef, read: func() analysisPart {
		return a.directory.analysisCount(a.req.Context(), b, a.input, a.project, a.now)
	}}
}

func (a *analysisReads) evidence(b catalog.PublishedDatasetBinding) {
	a.steps["evidence"] = analysisRead{binding: newPart(b).stateRef, read: func() analysisPart {
		return a.directory.analysisEvidence(a.req.Context(), b, a.input, a.project, a.publication)
	}}
}

func (a *analysisReads) attach(w http.ResponseWriter, r *http.Request) bool {
	for _, ref := range []struct {
		dataset, adapter string
		add              func(catalog.PublishedDatasetBinding)
	}{
		{a.input.Aggregate, "postgres", a.count}, {a.input.Evidence, "elasticsearch", a.evidence},
	} {
		if ref.dataset == "" {
			continue
		}
		b, err := a.directory.Bindings.ReadDatasetBinding(r.Context(), a.project, a.publication, ref.dataset)
		if queryBindingFailure(r.Context(), w, r, err) {
			return false
		}
		if b.Adapter != ref.adapter {
			fail(w, r, "invalid analysis dataset capability", 422)
			return false
		}
		ref.add(b)
	}
	return true
}

func (d Directory) runPublished(w http.ResponseWriter, r *http.Request, b catalog.PublishedHTTPBinding, def semantic.Definition, i analysisInput) {
	if i.Aggregate == "" && i.Evidence == "" {
		part, err := d.httpAnalysis(r, b, def, i.Request)
		writeHTTPAnalysis(w, r, b, part, err)
		return
	}
	reads := d.newAnalysisReads(r, i)
	if !reads.attach(w, r) {
		return
	}
	ref := stateRef{Dataset: b.Dataset, ID: b.ID, Digest: b.Digest}
	reads.steps["analysis"] = analysisRead{binding: ref, read: func() analysisPart {
		// Multi-source callers receive the part status even if the main dataset failed.
		part, _ := d.httpAnalysis(reads.req, b, def, i.Request)
		return part
	}}
	reads.run(w, r)
}

// Each source owns one buffered reply. A slow driver may still be cleaning up
// when the request expires. It must never block on a departed reader.
func (step analysisRead) start(ctx context.Context) <-chan analysisPart {
	reply := make(chan analysisPart, 1)
	go func() {
		if ctx.Err() != nil {
			return
		}
		part := step.read()
		if ctx.Err() == nil {
			reply <- part
		}
	}()
	return reply
}

func (step analysisRead) wait(ctx context.Context, reply <-chan analysisPart) analysisPart {
	select {
	case part := <-reply:
		return part
	case <-ctx.Done():
		// A sibling may have finished before another source consumed the budget.
		select {
		case part := <-reply:
			return part
		default:
			ref := step.binding
			ref.Status = "unavailable"
			ref.failure(ctx.Err(), "")
			return analysisPart{stateRef: ref}
		}
	}
}

// Independent sources share the same requested clocks but never imply joint coverage.
func (a *analysisReads) run(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	pending := make(map[string]<-chan analysisPart, len(a.steps))
	for name, step := range a.steps {
		pending[name] = step.start(ctx)
	}
	i := a.input
	result := map[string]any{"project_id": a.project, "publication_id": a.publication, "start_us": *i.Start, "end_us": *i.End, "as_of_us": *i.Cutoff, "queried_at_us": a.now}
	partial := false
	for name, reply := range pending {
		part := a.steps[name].wait(ctx, reply)
		result[name] = part
		partial = partial || part.Status != "ok"
	}
	result["partial"] = partial
	writeRun(w, 200, result)
}
