package transport

import (
	"context"
	"errors"

	"github.com/DADAFSAF/water/internal/catalog"
	"github.com/DADAFSAF/water/internal/source/registry"
)

type stateSourceIssue struct {
	registry.Decision
	dataset string
}

// Error reports the unsupported state dependency without reading source data.
func (s *stateSourceIssue) Error() string { return s.Message }

// Unwrap preserves the existing configuration failure classification.
func (s *stateSourceIssue) Unwrap() error { return catalog.ErrAdapterConfig }

type releaseIssue struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Dataset string `json:"dataset,omitempty"`
	Field   string `json:"field,omitempty"`
}

func releaseProblem(dataset string, decision registry.Decision) *releaseIssue {
	return &releaseIssue{Code: decision.Code, Message: decision.Message, Dataset: dataset, Field: decision.Field}
}

// Preserve the frozen configuration when current eligibility cannot be established.
// A later rollback request rechecks its own project and source registrations.
func (d Directory) releaseCompatibility(ctx context.Context, b catalog.BoundDraft) *releaseIssue {
	if issue := d.releaseProject(ctx, b); issue != nil {
		return issue
	}
	dataset, err := d.validateSources(b, (*registry.Registry).Validate)
	return sourceProblem(dataset, err)
}

func (d Directory) releaseProject(ctx context.Context, b catalog.BoundDraft) *releaseIssue {
	if d.ProjectLookup != nil || d.ProjectExists != nil {
		exists, err := d.projectIdentity(ctx, b.Scope)
		if err != nil {
			return releaseProblem("", identityDecision(err))
		}
		if !exists {
			return &releaseIssue{Code: "project_not_found", Message: "项目不存在"}
		}
		var issue *interfaceIssue
		if errors.As(d.releaseGate(ctx, b), &issue) {
			return releaseProblem(issue.dataset, issue.Decision)
		}
	}
	return nil
}

func sourceProblem(dataset string, err error) *releaseIssue {
	if err == nil {
		return nil
	}
	var issue *interfaceIssue
	if errors.As(err, &issue) {
		return releaseProblem(dataset, issue.Decision)
	}
	var state *stateSourceIssue
	if errors.As(err, &state) {
		return releaseProblem(dataset, state.Decision)
	}
	if errors.Is(err, errSourceRegistration) {
		return &releaseIssue{Dataset: dataset, Code: "source_registration_mismatch", Message: "当前来源登记与发布绑定不匹配"}
	}
	return releaseProblem(dataset, registry.DecisionFor(err))
}
