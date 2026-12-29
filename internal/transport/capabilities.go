package transport

import (
	"context"
	"errors"
	"net/http"

	"github.com/DADAFSAF/water/internal/budget"
	"github.com/DADAFSAF/water/internal/catalog"
	"github.com/DADAFSAF/water/internal/source/registry"
)

const candidateCapabilitiesPattern = "POST /v1/projects/{project}/source-capabilities"
const publishedCapabilitiesPattern = "POST /v1/projects/{project}/publications/{publication}/source-capabilities"

type capabilityRow struct {
	Dataset    string                       `json:"dataset"`
	Binding    string                       `json:"binding_id,omitempty"`
	Digest     string                       `json:"binding_digest,omitempty"`
	Operations map[string]registry.Decision `json:"operations"`
}

func (d Directory) capabilities(w http.ResponseWriter, r *http.Request) {
	project, pub := r.PathValue("project"), r.PathValue("publication")
	plan, ok := d.capabilityInput(w, r, project, pub)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), budget.Query)
	defer cancel()
	if !d.allowProjectRead(ctx, w, r) {
		return
	}
	rows := make([]capabilityRow, 0, len(plan.names))
	for _, name := range plan.names {
		if queryBindingFailure(ctx, w, r, ctx.Err()) {
			return
		}
		b, err := plan.lookup(ctx, name)
		if queryBindingFailure(ctx, w, r, err) {
			return
		}
		ops := d.Sources.Capabilities(project, b.SourceBinding)
		if issue, found := plan.states[name]; found && ops["analysis"].Supported {
			ops["analysis"] = issue
		}
		var issue *interfaceIssue
		if errors.As(d.sourceGate(ctx, project, b.SourceBinding), &issue) {
			for op, decision := range ops {
				// Counts resolve the aggregate reader without consulting the interface protocol.
				if op == "aggregate" && decision.Code == "aggregate_unsupported" {
					continue
				}
				ops[op] = issue.Decision
			}
		} else {
			d.restrictToolInput(project, b.SourceBinding, ops)
		}
		rows = append(rows, capabilityRow{name, b.ID, b.Digest, ops})
	}
	if !queryBindingFailure(ctx, w, r, ctx.Err()) {
		writeRun(w, 200, map[string]any{"project_id": project, "publication_id": pub, "items": rows})
	}
}

type capabilityPlan struct {
	names  []string
	lookup func(context.Context, string) (catalog.PublishedSourceBinding, error)
	states map[string]registry.Decision
}

func (d Directory) capabilityInput(w http.ResponseWriter, r *http.Request, project, pub string) (capabilityPlan, bool) {
	if pub != "" {
		var input struct {
			Datasets []string `json:"datasets"`
		}
		if !publicationID.MatchString(pub) || !decodeNonNull(w, r, &input) || !validDatasetNames(input.Datasets) {
			fail(w, r, "invalid published capability request", 400)
			return capabilityPlan{}, false
		}
		return capabilityPlan{names: input.Datasets, lookup: func(ctx context.Context, name string) (catalog.PublishedSourceBinding, error) {
			return d.publishedSource(ctx, project, pub, name)
		}}, true
	}
	var input struct {
		HTTP     []catalog.HTTPBinding    `json:"http"`
		Datasets []catalog.DatasetBinding `json:"datasets"`
	}
	if !decodeDraft(w, r, &input) {
		return capabilityPlan{}, false
	}
	draft := catalog.BoundDraft{Scope: project, HTTP: input.HTTP, Datasets: input.Datasets}
	if !validDraftBindings(w, r, draft) {
		return capabilityPlan{}, false
	}
	names := make([]string, 0, len(input.HTTP)+len(input.Datasets))
	for _, b := range input.HTTP {
		names = append(names, b.Dataset)
	}
	for _, b := range input.Datasets {
		names = append(names, b.Dataset)
	}
	return capabilityPlan{names: names, states: d.stateRestrictions(draft), lookup: func(_ context.Context, name string) (catalog.PublishedSourceBinding, error) {
		b, err := draftSource(catalog.ProjectDraft{BoundDraft: draft}, name)
		return catalog.PublishedSourceBinding{SourceBinding: b}, err
	}}, true
}

func validDatasetNames(names []string) bool {
	if len(names) == 0 || len(names) > 64 {
		return false
	}
	seen := make(map[string]bool, len(names))
	for _, name := range names {
		if seen[name] || !catalog.ValidDataset(name) {
			return false
		}
		seen[name] = true
	}
	return true
}

func (d Directory) checkDraftOperations(w http.ResponseWriter, r *http.Request, b catalog.BoundDraft) bool {
	states := d.stateRestrictions(b)
	for _, h := range b.HTTP {
		if h.Projection != nil {
			binding, err := h.SourceBinding()
			if err == nil {
				err = d.Sources.ValidateRegistration(b.Scope, binding)
			}
			if err != nil {
				writeCapabilityFailure(w, r, h.Dataset, err)
				return false
			}
		}
		for _, op := range []string{"member_sum", "analysis"} {
			if op == "member_sum" && h.MemberSum == nil || op == "analysis" && h.Analysis == nil {
				continue
			}
			decision := d.Sources.DeclarationDecision(b.Scope, h, op)
			if issue, found := states[h.Dataset]; op == "analysis" && decision.Supported && found {
				decision = issue
			}
			if !decision.Supported {
				writeRejectedOperation(w, r, h.Dataset, decision)
				return false
			}
		}
	}
	name, err := d.elapsedRoleIssue(b)
	if err != nil {
		writeCapabilityFailure(w, r, name, err)
	}
	return err == nil
}

func (d Directory) elapsedRoleIssue(b catalog.BoundDraft) (string, error) {
	if b.Elapsed == nil {
		return "", nil
	}
	for _, name := range []string{b.Elapsed.Start, b.Elapsed.End} {
		binding, err := draftSource(catalog.ProjectDraft{BoundDraft: b}, name)
		if err == nil {
			_, _, err = d.Sources.Elapsed(b.Scope, binding)
		}
		if err != nil {
			return name, err
		}
	}
	return "", nil
}

func writeCapabilityFailure(w http.ResponseWriter, r *http.Request, dataset string, err error) {
	writeRejectedOperation(w, r, dataset, registry.DecisionFor(err))
}

func writeRejectedOperation(w http.ResponseWriter, r *http.Request, dataset string, decision registry.Decision) {
	w.Header().Add("Vary", "Accept")
	msg := dataset + " · " + decision.Message
	if r.Header.Get("Accept") != "application/json" {
		http.Error(w, msg, http.StatusUnprocessableEntity)
		return
	}
	writeRun(w, 422, map[string]any{"status": 422, "code": decision.Code, "dataset": dataset, "field": decision.Field, "message": msg})
}

func unsupportedOperation(w http.ResponseWriter, r *http.Request, err error) {
	respondFailure(w, r, 422, registry.DecisionFor(err).Code, err.Error(), err.Error())
}
