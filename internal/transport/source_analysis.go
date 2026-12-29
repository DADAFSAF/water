package transport

import (
	"context"
	"errors"
	"net/http"

	"github.com/DADAFSAF/water/internal/catalog"
	"github.com/DADAFSAF/water/internal/source"
	"github.com/DADAFSAF/water/internal/workflow"
)

type analysisInput struct {
	workflow.Request
	Aggregate string `json:"aggregate_dataset,omitempty"`
	Evidence  string `json:"evidence_dataset,omitempty"`
	PageSize  *int   `json:"page_size,omitempty"`
}

func (i analysisInput) windowValid() bool {
	return memberTime(i.Start) && memberTime(i.End) && memberTime(i.Cutoff) && *i.Start < *i.End
}

type analysisPart struct {
	Report *workflow.Report `json:"report,omitempty"`
	States []stateRef       `json:"state_sources,omitempty"`
	stateRef
	Count      *int64             `json:"count,omitempty"`
	Statistics *source.Statistics `json:"statistics,omitempty"`
	Coverage   *source.Coverage   `json:"coverage,omitempty"`
	Page       *source.Page       `json:"page,omitempty"`
}

func (i analysisInput) validFor(b catalog.PublishedDatasetBinding) bool {
	if i.Aggregate != "" || i.Key != nil || i.At != nil || i.Role != "" {
		return false
	}
	switch b.Adapter {
	case "postgres":
		if i.Evidence == "" {
			return i.Object == "" && i.PageSize == nil
		}
		if !catalog.ValidDataset(i.Evidence) || i.Evidence == b.Dataset {
			return false
		}
	case "elasticsearch":
		if i.Evidence != "" || i.Strict {
			return false
		}
	default:
		return false
	}
	return memberText(i.Object) && (i.PageSize == nil || *i.PageSize > 0 && *i.PageSize <= 200)
}

func (d Directory) sourceAnalysis(w http.ResponseWriter, r *http.Request, i analysisInput) {
	ctx := r.Context()
	project, pub := r.PathValue("project"), r.PathValue("publication")
	b, err := d.Bindings.ReadDatasetBinding(ctx, project, pub, r.PathValue("dataset"))
	if queryBindingFailure(ctx, w, r, err) {
		return
	}
	if !i.validFor(b) {
		fail(w, r, "invalid source analysis request", 400)
		return
	}
	reads := d.newAnalysisReads(r, i)
	if b.Adapter == "postgres" {
		reads.count(b)
	} else {
		reads.evidence(b)
	}
	if !reads.attach(w, r) {
		return
	}
	reads.run(w, r)
}

func newPart(b catalog.PublishedDatasetBinding) analysisPart {
	return analysisPart{stateRef: stateRef{Dataset: b.Dataset, ID: b.ID, Digest: b.Digest, Status: "unavailable"}}
}

func (p *stateRef) failure(err error, metric string) {
	var drift *source.FieldDrift
	if errors.As(err, &drift) {
		detail := *drift
		detail.Dataset = p.Dataset
		if detail.Metric == "" {
			detail.Metric = metric
		}
		p.Drift = &detail
	} else if errors.Is(err, context.DeadlineExceeded) {
		p.Status = "timeout"
	}
}

func (d Directory) analysisCount(ctx context.Context, b catalog.PublishedDatasetBinding, i analysisInput, project string, now int64) analysisPart {
	p := newPart(b)
	binding, err := b.SourceBinding()
	if err != nil {
		return p
	}
	reader, err := d.Sources.Aggregate(project, binding)
	if err != nil {
		p.failure(err, "aggregate")
		return p
	}
	page, err := reader.Aggregate(ctx, source.AggregateQuery{Project: project, StartUS: *i.Start, EndUS: *i.End, AsOfUS: *i.Cutoff, QueriedAtUS: now, RequireComplete: i.Strict})
	if err != nil || len(page.Groups) != 1 || page.Groups[0].Count == nil {
		p.failure(err, "aggregate")
		return p
	}
	p.Status, p.Count, p.Statistics, p.Coverage = "ok", page.Groups[0].Count, page.Groups[0].Statistics, &page.Coverage
	return p
}

func (d Directory) analysisEvidence(ctx context.Context, b catalog.PublishedDatasetBinding, i analysisInput, project, pub string) analysisPart {
	p := newPart(b)
	binding, err := b.SourceBinding()
	if err != nil {
		return p
	}
	reader, err := d.Sources.Observation(project, binding)
	if err != nil {
		p.failure(err, "evidence")
		return p
	}
	size := 20
	if i.PageSize != nil {
		size = *i.PageSize
	}
	page, err := reader.Read(ctx, source.Query{BindingScope: pub + "/" + b.ID + "/" + b.Digest, ObjectID: i.Object, StartUS: *i.Start, EndUS: *i.End, AsOfUS: *i.Cutoff, Limit: size})
	if err != nil {
		p.failure(err, "evidence")
		return p
	}
	p.Status, p.Page = "ok", &page
	return p
}
