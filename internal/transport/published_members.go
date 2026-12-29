package transport

import (
	"context"
	"errors"
	"net/http"

	"github.com/DADAFSAF/water/internal/core/model"

	"github.com/DADAFSAF/water/internal/budget"
	"github.com/DADAFSAF/water/internal/catalog"
	"github.com/DADAFSAF/water/internal/core/semantic"
	"github.com/DADAFSAF/water/internal/source"
	"github.com/DADAFSAF/water/internal/source/registry"
)

const publishedMembersPattern = "POST /v1/projects/{project}/publications/{publication}/member-sums/{dataset}"

type publishedMemberInput struct {
	GroupKey []model.KeyPart    `json:"group_key,omitempty"`
	Path     catalog.MemberPath `json:"relationship_path,omitempty"`
	Group    string             `json:"group_id"`
	At       *int64             `json:"membership_at_us"`
	ValueAt  *int64             `json:"sample_at_us"`
	Cutoff   *int64             `json:"as_of_us"`
}

func (p publishedMemberInput) valid() bool {
	return (memberText(p.Group) && p.GroupKey == nil || p.Group == "" && len(p.GroupKey) > 1) && memberTime(p.At) && memberTime(p.ValueAt) && memberTime(p.Cutoff)
}

type publishedMemberResult struct {
	Path []string `json:"relationship_path,omitempty"`
	memberResponse
	Project     string `json:"project_id"`
	Publication string `json:"publication_id"`
	Dataset     string `json:"dataset"`
	Binding     string `json:"binding_id"`
	Digest      string `json:"binding_digest"`
	Service     string `json:"service"`
	Contract    string `json:"contract"`
}

func (d Directory) readPublishedMembers(w http.ResponseWriter, r *http.Request) {
	var input publishedMemberInput
	project, pub, dataset := r.PathValue("project"), r.PathValue("publication"), r.PathValue("dataset")
	if !publicationID.MatchString(pub) || !catalog.ValidDataset(dataset) || !decodeNonNull(w, r, &input) || !input.valid() {
		fail(w, r, "invalid member query", 400)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), budget.Query)
	defer cancel()
	if !d.allowProjectRead(ctx, w, r) {
		return
	}
	b, err := d.Bindings.ReadHTTPBinding(ctx, project, pub, dataset)
	// The HTTP binding store reports a non-HTTP dataset as an unsupported observation.
	if errors.Is(err, source.ErrObservationUnsupported) {
		err = registry.ErrMemberUnsupported
	}
	if queryBindingFailure(ctx, w, r, err) {
		return
	}
	if interfaceFailure(w, r, d.readGate(ctx, project, b.HTTPBinding)) {
		return
	}
	if b.MemberSum == nil {
		respondFailure(w, r, 422, "member_sum_unsupported", "member sum not declared", "member sum not declared")
		return
	}
	d.resolveMembers(ctx, w, r, b, input)
}

func (d Directory) resolveMembers(ctx context.Context, w http.ResponseWriter, r *http.Request, b catalog.PublishedHTTPBinding, input publishedMemberInput) {
	var err error
	if !memberIdentity(input.Group, input.GroupKey, b.MemberSum.GroupKeys) {
		fail(w, r, "group key does not match published identity", 422)
		return
	}
	input.Path, err = b.MemberSum.ResolvePath(b.Digest, input.Path)
	var required *semantic.PathRequired
	if errors.As(err, &required) {
		writeRun(w, 409, map[string]any{"code": "path_required", "choices": required.Choices, "binding_digest": b.Digest})
		return
	}
	if err != nil {
		fail(w, r, "relationship path not bound", 422)
		return
	}
	d.fetchMembers(ctx, w, r, b, input)
}

func (d Directory) fetchMembers(ctx context.Context, w http.ResponseWriter, r *http.Request, b catalog.PublishedHTTPBinding, input publishedMemberInput) {
	project := r.PathValue("project")
	members, err := d.Sources.Members(project, b.HTTPBinding)
	if errors.Is(err, registry.ErrMemberUnsupported) {
		unsupportedOperation(w, r, err)
		return
	}
	if bindingFailure(w, r, err) {
		return
	}
	q := source.MemberQuery{MemberKeys: b.MemberSum.MemberKeys, GroupKeys: b.MemberSum.GroupKeys, GroupKey: input.GroupKey, Path: input.Path, Project: project, Dataset: b.Dataset, Contract: b.Contract, Measure: b.MemberSum.Measure, Unit: b.MemberSum.Unit,
		Group: input.Group, At: *input.At, ValueAt: *input.ValueAt, Cutoff: *input.Cutoff}
	snapshot, err := members.ReadMembers(ctx, q)
	switch {
	case ctx.Err() != nil || errors.Is(err, context.DeadlineExceeded):
		fail(w, r, "member source timeout", 504)
	case writeDrift(w, r, err, 502, "members"):
		return
	case err != nil:
		fail(w, r, "member source failed", 502)
	default:
		deliverMembers(w, r, b, memberRequest(snapshot), input.Path)
	}
}

func deliverMembers(w http.ResponseWriter, r *http.Request, b catalog.PublishedHTTPBinding, q memberRequest, path []string) {
	if !q.valid() {
		fail(w, r, "invalid member snapshot", 502)
		return
	}
	result, err := q.calculate()
	if err != nil {
		fail(w, r, "invalid or ambiguous member snapshot", 502)
		return
	}
	result.Origin = "published"
	writeRun(w, 200, publishedMemberResult{
		Path: path, memberResponse: result, Project: r.PathValue("project"), Publication: r.PathValue("publication"),
		Dataset: b.Dataset, Binding: b.ID, Digest: b.Digest, Service: b.Service, Contract: b.Contract,
	})
}
