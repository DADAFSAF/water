package transport

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"

	"github.com/DADAFSAF/water/internal/catalog"
	"github.com/DADAFSAF/water/internal/source"
	"github.com/DADAFSAF/water/internal/source/httpobs"
	"github.com/DADAFSAF/water/internal/source/infra"
	"github.com/DADAFSAF/water/internal/source/registry"
)

func (d Directory) sourceGate(ctx context.Context, project string, b catalog.SourceBinding) error {
	if b.Adapter != "http" {
		return nil
	}
	h, err := b.HTTP()
	if err != nil {
		return err
	}
	return d.readGate(ctx, project, h)
}

// Only consult the local registry here. Publication also runs this check under the draft lock.
func (d Directory) toolRegistration(project string, h catalog.HTTPBinding) (string, error) {
	if !strings.HasPrefix(h.Path, httpobs.ToolPath) {
		return "", nil
	}
	target := d.ObservationSources.ToolProject(project, h)
	if target == "" {
		return "", &interfaceIssue{dataset: h.Dataset, Decision: registry.Decision{Code: "mcp_tool_unavailable", Field: "service", Message: "当前未登记此 MCP 读取工具"}}
	}
	return target, nil
}

func (d Directory) readGate(ctx context.Context, project string, h catalog.HTTPBinding) error {
	target, err := d.toolRegistration(project, h)
	if err != nil {
		return err
	}
	if target == "" {
		return interfaceGate(ctx, project, "http")
	}
	info, err := d.toolIdentity(ctx, project, target)
	if err != nil {
		return &interfaceIssue{dataset: h.Dataset, Decision: identityDecision(err)}
	}
	return toolClassification(info, h.Dataset)
}

func toolClassification(info infra.Registration, dataset string) error {
	if !info.Exists {
		return &interfaceIssue{dataset: dataset, Decision: registry.Decision{Code: "project_not_found", Message: "来源项目不存在"}}
	}
	if !info.Classified {
		return &interfaceIssue{dataset: dataset, Decision: registry.Decision{Code: "project_category_unknown", Field: "category_codes", Message: "无法确认来源项目分类"}}
	}
	if !info.MCP {
		return &interfaceIssue{dataset: dataset, Decision: registry.Decision{Code: "mcp_category_changed", Field: "category_codes", Message: "来源项目已无 MCP 分类，请重新核对绑定"}}
	}
	return nil
}

// Pin each registered source independently. Two elapsed branches can share one lookup.
func (d Directory) toolIdentity(ctx context.Context, project, target string) (infra.Registration, error) {
	p, _ := ctx.Value(projectScopeKey{}).(*projectScope)
	if p == nil || p.project != project || d.ProjectLookup == nil {
		return infra.Registration{}, infra.ErrIdentity
	}
	if target == project {
		return p.info, p.err
	}
	if ctx.Err() != nil {
		return infra.Registration{}, ctx.Err()
	}
	lookup := sync.OnceValues(func() (infra.Registration, error) { return d.ProjectLookup(ctx, target) })
	actual, _ := p.targets.LoadOrStore(target, lookup)
	info, err := actual.(func() (infra.Registration, error))()
	if ctx.Err() != nil {
		return infra.Registration{}, ctx.Err()
	}
	return info, err
}

func (d Directory) draftGate(ctx context.Context, b catalog.BoundDraft) error {
	for _, h := range b.HTTP {
		if err := d.readGate(ctx, b.Scope, h); err != nil {
			return err
		}
	}
	return nil
}

// The store rechecks the same revision under lock after external lookups have finished.
func (d Directory) publicationGate(ctx context.Context, project, id string, rev int64) error {
	if !d.ObservationSources.HasTools() {
		return interfaceGate(ctx, project, "http")
	}
	b, err := d.Bindings.PublicationBindings(ctx, project, id, rev)
	if err != nil {
		return err
	}
	return d.releaseGate(ctx, b)
}

func (d Directory) releaseGate(ctx context.Context, b catalog.BoundDraft) error {
	if err := d.draftGate(ctx, b); err != nil {
		return err
	}
	dataset, err := d.ObservationSources.CheckTools(ctx, b)
	if err == nil {
		return nil
	}
	return toolIssue(dataset, err)
}

func toolIssue(dataset string, err error) *interfaceIssue {
	var issue httpobs.ToolError
	if errors.As(err, &issue) {
		failure := &interfaceIssue{dataset: dataset, Decision: registry.Decision{Code: string(issue), Message: toolMessage(issue)}}
		var drift *source.FieldDrift
		if errors.As(err, &drift) {
			detail := *drift
			detail.Dataset = dataset
			failure.drift = &detail
			failure.Field = drift.Field
			failure.Message += " (" + drift.Field + " / " + drift.Column + ", " + drift.Expected + " → " + drift.Actual + ")"
		}
		return failure
	}
	return &interfaceIssue{dataset: dataset, Decision: registry.Decision{Code: "mcp_discovery_timeout", Message: "MCP 工具核对超时或中断"}}
}

// Candidate and published capabilities inspect only local input requirements.
// Keep operation-specific denials (for example snapshot-only) intact.
func (d Directory) restrictToolInput(project string, b catalog.SourceBinding, ops map[string]registry.Decision) {
	if b.Adapter != "http" || !d.ObservationSources.HasTools() {
		return
	}
	h, err := b.HTTP()
	if err != nil {
		return
	}
	if err := d.ObservationSources.CheckToolInput(project, h); err != nil {
		issue := toolIssue(h.Dataset, err)
		for name, op := range ops {
			if op.Supported {
				ops[name] = issue.Decision
			}
		}
	}
}

func toolFailure(w http.ResponseWriter, r *http.Request, err error) bool {
	var issue httpobs.ToolError
	if !errors.As(err, &issue) {
		return false
	}
	message := toolMessage(issue)
	if message == "" {
		return false
	}
	respondFailure(w, r, 502, string(issue), message, message)
	return true
}

func toolMessage(issue httpobs.ToolError) string {
	return map[httpobs.ToolError]string{
		"mcp_tool_unavailable":     "未发现已登记的只读工具",
		"mcp_contract_mismatch":    "只读注解或工具契约已变化",
		"mcp_invalid_arguments":    "工具参数与契约不符",
		"mcp_access_denied":        "网关拒绝读取，请核对读取凭据",
		"mcp_result_unknown":       "请求可能已派发，未确认结果，请核实后再查询",
		"mcp_disconnected":         "无法连接读取网关",
		"mcp_tool_failed":          "工具返回执行失败",
		"mcp_invalid_result":       "工具返回的数据结构不符",
		"mcp_protocol_error":       "网关协议响应无效",
		"mcp_discovery_incomplete": "工具目录不完整或有歧义",
		"mcp_self_reference":       "不允许将 Water 自身作为来源",
	}[issue]
}
