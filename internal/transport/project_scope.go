package transport

import (
	"context"
	"errors"
	"net/http"
	"sync"

	"github.com/DADAFSAF/water/internal/source"
	"github.com/DADAFSAF/water/internal/source/infra"
	"github.com/DADAFSAF/water/internal/source/registry"
)

type projectScopeKey struct{}
type projectScope struct {
	targets sync.Map
	once    sync.Once
	project string
	info    infra.Registration
	err     error
}

func (d Directory) withProject(r *http.Request) *http.Request {
	if d.ProjectLookup == nil {
		return r
	}
	return r.WithContext(context.WithValue(r.Context(), projectScopeKey{}, &projectScope{}))
}

func (d Directory) projectIdentity(ctx context.Context, id string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	exists, err := d.lookupIdentity(ctx, id)
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	return exists, err
}

func (d Directory) lookupIdentity(ctx context.Context, id string) (bool, error) {
	p, _ := ctx.Value(projectScopeKey{}).(*projectScope)
	if p == nil {
		return d.ProjectExists(ctx, id)
	}
	p.once.Do(func() { p.project = id; p.info, p.err = d.ProjectLookup(ctx, id) })
	if p.project != id {
		return false, infra.ErrIdentity
	}
	return p.info.Exists, p.err
}

type interfaceIssue struct {
	registry.Decision
	dataset string
	drift   *source.FieldDrift
}

// Error exposes a safe diagnostic without source data.
func (i *interfaceIssue) Error() string { return i.Message }

// Only the authority can select a protocol. Legacy standalone readers have no Infra lookup.
func interfaceGate(ctx context.Context, project, adapter string) error {
	p, _ := ctx.Value(projectScopeKey{}).(*projectScope)
	if adapter != "http" || p == nil {
		return nil
	}
	if p.project != project || !p.info.Classified {
		return &interfaceIssue{Decision: registry.Decision{Code: "project_category_unknown", Field: "category_codes", Message: "Infra 未提供有效的项目分类，无法确认接口协议"}}
	}
	if p.info.MCP {
		return &interfaceIssue{Decision: registry.Decision{Code: "mcp_tool_unavailable", Field: "service", Message: "项目为 MCP，读取工具尚未就绪，不能改用 HTTP"}}
	}
	return nil
}

func interfaceFailure(w http.ResponseWriter, r *http.Request, err error) bool {
	var issue *interfaceIssue
	if !errors.As(err, &issue) {
		return false
	}
	status := 422
	switch issue.Code {
	case "project_not_found":
		status = 404
	case "mcp_discovery_timeout", "mcp_disconnected", "mcp_access_denied", "mcp_discovery_incomplete", "mcp_protocol_error", "project_identity_mismatch", "project_lookup_timeout", "project_unavailable":
		status = 503
	}
	if issue.drift != nil && r.Header.Get("Accept") == "application/json" {
		w.Header().Add("Vary", "Accept")
		writeRun(w, status, map[string]any{"status": status, "code": issue.Code, "message": issue.Message, "drift": issue.drift})
		return true
	}
	respondFailure(w, r, status, issue.Code, issue.Message, issue.Message)
	return true
}

func identityFailure(w http.ResponseWriter, r *http.Request, err error) {
	issue := identityDecision(err)
	respondFailure(w, r, 503, issue.Code, issue.Message, "project lookup unavailable")
}

func identityDecision(err error) registry.Decision {
	switch {
	case errors.Is(err, infra.ErrIdentity):
		return registry.Decision{Code: "project_identity_mismatch", Message: "Infra 项目标识不匹配"}
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		return registry.Decision{Code: "project_lookup_timeout", Message: "Infra 项目查询超时或中断"}
	default:
		return registry.Decision{Code: "project_unavailable", Message: "Infra 项目查询不可用"}
	}
}
