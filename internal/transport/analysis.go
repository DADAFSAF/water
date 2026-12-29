package transport

import (
	"context"
	"errors"
	"net/http"

	"github.com/DADAFSAF/water/internal/budget"
	"github.com/DADAFSAF/water/internal/catalog"
	"github.com/DADAFSAF/water/internal/core/semantic"
	"github.com/DADAFSAF/water/internal/source"
	"github.com/DADAFSAF/water/internal/source/httpobs"
	"github.com/DADAFSAF/water/internal/workflow"
)

const analysisPattern = "POST /v1/projects/{project}/publications/{publication}/analysis/{dataset}"

func validAnalysis(q workflow.Request) bool {
	return (memberText(q.Object) && q.Key == nil || q.Object == "" && len(q.Key) > 1) && memberTime(q.Start) && memberTime(q.End) && memberTime(q.At) && memberTime(q.Cutoff) && *q.Start < *q.End
}

func (d Directory) analyze(store reader) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		project, pub, dataset := r.PathValue("project"), r.PathValue("publication"), r.PathValue("dataset")
		var input analysisInput
		if !publicationID.MatchString(pub) || !catalog.ValidDataset(dataset) || !decodeNonNull(w, r, &input) || !input.windowValid() {
			fail(w, r, "invalid analysis request", 400)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), budget.Query)
		defer cancel()
		if !d.allowProjectRead(ctx, w, r) {
			return
		}
		b, err := d.Bindings.ReadHTTPBinding(ctx, project, pub, dataset)
		if ctx.Err() == nil && errors.Is(err, source.ErrObservationUnsupported) {
			d.sourceAnalysis(w, r.WithContext(ctx), input)
			return
		}
		q := input.Request
		if !validAnalysis(q) || !input.validAttachments(dataset) {
			fail(w, r, "invalid analysis request", 400)
			return
		}
		if queryBindingFailure(ctx, w, r, err) {
			return
		}
		if interfaceFailure(w, r, d.readGate(ctx, project, b.HTTPBinding)) || !resolveAnalysis(w, r, b, &q) {
			return
		}
		def, status := (query{Publication: pub}).resolve(ctx, store, project)
		if status != 200 {
			fail(w, r, "analysis definition unavailable", status)
			return
		}
		if _, err := q.Subject(def); err != nil {
			fail(w, r, "object key does not match published identity", 422)
			return
		}
		input.Request = q
		d.runPublished(w, r.WithContext(ctx), b, def, input)
	}
}

func resolveAnalysis(w http.ResponseWriter, r *http.Request, b catalog.PublishedHTTPBinding, q *workflow.Request) bool {
	if b.Analysis == nil {
		respondFailure(w, r, 422, "analysis_unsupported", "analysis not declared", "analysis not declared")
		return false
	}
	if b.Analysis.Includes("timeline") && r.PathValue("timeline_grant") != "yes" {
		fail(w, r, "timeline permission required", 403)
		return false
	}
	role, err := b.Analysis.Resolve(q.Role)
	var choose *semantic.RoleRequired
	if errors.As(err, &choose) {
		writeRun(w, 409, map[string]any{"code": "time_role_required", "choices": choose.Choices})
		return false
	}
	if err != nil {
		fail(w, r, "invalid time role", 422)
		return false
	}
	q.Role = role
	q.Strict = q.Strict || b.Analysis.RequireComplete
	return true
}

func (d Directory) httpAnalysis(r *http.Request, b catalog.PublishedHTTPBinding, def semantic.Definition, q workflow.Request) (analysisPart, error) {
	part := analysisPart{stateRef: stateRef{ID: b.ID, Digest: b.Digest, Dataset: b.Dataset, Status: "unavailable"}}
	if d.ObservationSources == nil {
		return part, httpobs.ErrUnconfigured
	}
	ctx := r.Context()
	project := r.PathValue("project")
	if err := d.readGate(ctx, project, b.HTTPBinding); err != nil {
		part.failure(err, "analysis")
		return part, err
	}
	data, err := d.ObservationSources.ReadAnalysis(ctx, project, b, q)
	var refs []stateRef
	var report workflow.Report
	if err == nil {
		if len(b.Analysis.StateSources) == 0 {
			report, err = b.Analysis.Run(ctx, def, q, data)
		} else {
			report, refs, err = d.runStateAnalysis(r, b, def, q, data)
		}
		err = stateValueError(err)
	}
	if cause := ctx.Err(); cause != nil {
		err = cause
	}
	if err != nil {
		part.failure(err, "analysis")
		return part, err
	}
	part.Status = "ok"
	part.Report = &report
	part.States = refs
	return part, nil
}

func writeHTTPAnalysis(w http.ResponseWriter, r *http.Request, b catalog.PublishedHTTPBinding, part analysisPart, err error) {
	project := r.PathValue("project")
	switch {
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		fail(w, r, "analysis timeout", 504)
	case errors.Is(err, httpobs.ErrUnconfigured):
		bindingFailure(w, r, err)
	case writeDrift(w, r, err, 502, "analysis"):
		return
	case err != nil:
		fail(w, r, "invalid or unavailable analysis snapshot", 502)
	default:
		writeRun(w, 200, map[string]any{
			"project_id": project, "publication_id": r.PathValue("publication"),
			"binding_id": b.ID, "binding_digest": b.Digest, "dataset": b.Dataset,
			"contract": b.Contract, "service": b.Service, "state_sources": part.States, "report": part.Report,
		})
	}
}

type stateRef struct {
	Drift   *source.FieldDrift `json:"drift,omitempty"`
	Dataset string             `json:"dataset"`
	ID      string             `json:"binding_id"`
	Digest  string             `json:"binding_digest"`
	Status  string             `json:"status"`
}

func (d Directory) runStateAnalysis(r *http.Request, main catalog.PublishedHTTPBinding, def semantic.Definition, q workflow.Request, data workflow.Snapshot) (workflow.Report, []stateRef, error) {
	prepared, err := main.Analysis.PrepareStates(r.Context(), def, q, data, main.Dataset)
	if err != nil {
		return workflow.Report{}, nil, err
	}
	refs, err := d.additionalStates(r, main, q, prepared)
	if err != nil {
		return workflow.Report{}, nil, err
	}
	report, err := prepared.Run(r.Context())
	return report, refs, err
}

func (d Directory) additionalStates(r *http.Request, main catalog.PublishedHTTPBinding, q workflow.Request, prepared *workflow.StateQuery) ([]stateRef, error) {
	project, pub := r.PathValue("project"), r.PathValue("publication")
	var refs []stateRef
	for _, id := range main.Analysis.StateSources {
		b, err := d.stateBinding(r.Context(), project, pub, id)
		if err != nil {
			return nil, err
		}
		ref := stateRef{Dataset: id, ID: b.ID, Digest: b.Digest, Status: "complete"}
		// The optional source budget also covers validation and merging.
		ctx, cancel := context.WithTimeout(r.Context(), budget.Query/5)
		other, err := d.ObservationSources.ReadAnalysis(ctx, project, b, q)
		if err == nil {
			err = stateValueError(prepared.Add(ctx, id, other))
		}
		if cause := ctx.Err(); err != nil && cause != nil {
			err = cause
		}
		cancel()
		if cause := r.Context().Err(); cause != nil {
			return nil, cause
		}
		switch {
		case errors.Is(err, context.DeadlineExceeded):
			ref.Status = "timeout"
		case err != nil:
			ref.Status = "unavailable"
			ref.failure(err, "state")
		default:
			if !*other.Complete {
				ref.Status = "partial"
			}
		}
		refs = append(refs, ref)
	}
	return refs, nil
}

func stateValueError(err error) error {
	if errors.Is(err, workflow.ErrStateValue) {
		return source.MissingField("facts.value", "published state type and unit")
	}
	return err
}

func (d Directory) stateBinding(ctx context.Context, project, publication, id string) (catalog.PublishedHTTPBinding, error) {
	var empty catalog.PublishedHTTPBinding
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	b, err := d.Bindings.ReadHTTPBinding(ctx, project, publication, id)
	if cause := ctx.Err(); cause != nil {
		return empty, cause
	}
	if err != nil {
		return empty, err
	}
	if b.Analysis != nil || b.Dataset != id {
		return empty, catalog.ErrInvalidBinding
	}
	return b, nil
}
