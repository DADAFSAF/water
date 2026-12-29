package registry

import (
	"errors"

	"github.com/DADAFSAF/water/internal/catalog"
	"github.com/DADAFSAF/water/internal/source"
)

// Restriction carries contract diagnostics, never values from a source.
type Restriction = catalog.ElapsedRestriction

// Decision describes a configured operation, independent of runtime availability.
type Decision struct {
	Supported bool   `json:"supported"`
	Code      string `json:"code"`
	Message   string `json:"message"`
	Field     string `json:"field,omitempty"`
}

// DecisionFor maps source metadata errors to safe operation diagnostics.
func DecisionFor(err error) Decision {
	var drift *source.FieldDrift
	var missing *Restriction
	switch {
	case err == nil:
		return Decision{Supported: true, Code: "supported", Message: "可用"}
	case errors.As(err, &drift):
		return Decision{Code: "field_drift", Field: drift.Field, Message: drift.Column + " · 期望 " + drift.Expected + "，实际 " + drift.Actual}
	case errors.As(err, &missing):
		text := "请核对耗时模板字段、顺序及过滤条件并重新生成 SQL"
		if missing.Code == "elapsed_unsupported" {
			text = "来源不支持耗时观测"
		}
		if missing.Code == "elapsed_field_missing" {
			text = "耗时模板缺少 " + missing.Field + "，请补齐字段并重新生成 SQL"
		}
		if missing.Code == "elapsed_template_missing" {
			text = "请先生成并保存 elapsed 模板"
		}
		return Decision{Code: missing.Code, Field: missing.Field, Message: text}
	case errors.Is(err, catalog.ErrProjectMapping):
		return Decision{Code: "source_project_mapping", Field: "project_id", Message: "项目映射不匹配"}
	case errors.Is(err, catalog.ErrInvalidBinding):
		return Decision{Code: "source_config_invalid", Message: "请核对字段映射、模板及来源配置"}
	default:
		return operationDecision(err)
	}
}

func operationDecision(err error) Decision {
	switch {
	case errors.Is(err, source.ErrSnapshotHistoryUnsupported):
		return Decision{Code: "history_unsupported", Message: "来源只提供当前快照"}
	case errors.Is(err, source.ErrSnapshotUnsupported):
		return Decision{Code: "snapshot_unsupported", Message: "来源未声明对象快照"}
	case errors.Is(err, source.ErrObservationUnsupported):
		return Decision{Code: "observations_unsupported", Message: "来源不支持原始观测"}
	case errors.Is(err, ErrMemberUnsupported):
		return Decision{Code: "member_sum_unsupported", Message: "来源不支持成员求和"}
	case errors.Is(err, ErrAggregateUnsupported):
		return Decision{Code: "aggregate_unsupported", Message: "来源不支持汇总"}
	default:
		return Decision{Code: "source_unconfigured", Message: "项目下未登记匹配的来源、资源或契约"}
	}
}

// Elapsed resolves a dedicated observation reader and an optional request-local sharing key.
func (r *Registry) Elapsed(project string, b catalog.SourceBinding) (source.ObservationReader, string, error) {
	a, err := r.lookup(project, b)
	if err != nil {
		return nil, "", err
	}
	if a.Elapsed == nil {
		return nil, "", &Restriction{Code: "elapsed_unsupported"}
	}
	return a.Elapsed(project, b)
}

// Snapshot resolves state independently of cursor or observation support.
func (r *Registry) Snapshot(project string, b catalog.SourceBinding, history bool) (source.SnapshotReader, error) {
	a, err := r.lookup(project, b)
	if err != nil {
		return nil, err
	}
	if a.Snapshot == nil {
		return nil, source.ErrSnapshotUnsupported
	}
	return a.Snapshot(project, b, history)
}

// Capabilities uses the same resolvers as execution. It never invokes a reader.
func (r *Registry) Capabilities(project string, b catalog.SourceBinding) map[string]Decision {
	_, obs := r.Observation(project, b)
	_, aggregate := r.Aggregate(project, b)
	_, current := r.Snapshot(project, b, false)
	_, history := r.Snapshot(project, b, true)
	_, _, elapsed := r.Elapsed(project, b)
	result := map[string]Decision{"observations": DecisionFor(obs), "aggregate": DecisionFor(aggregate), "snapshot": DecisionFor(current), "history": DecisionFor(history), "elapsed": DecisionFor(elapsed)}
	result["member_sum"] = Decision{Code: "member_sum_unsupported", Message: "未声明成员求和"}
	result["analysis"] = Decision{Code: "analysis_unsupported", Message: "未声明分析流程"}
	if h, err := b.HTTP(); err == nil {
		if h.MemberSum != nil {
			result["member_sum"] = r.DeclarationDecision(project, h, "member_sum")
		}
		if h.Analysis != nil {
			result["analysis"] = r.DeclarationDecision(project, h, "analysis")
		}
	}
	return result
}

// DeclarationDecision checks one declared operation without requiring unrelated grants.
func (r *Registry) DeclarationDecision(project string, h catalog.HTTPBinding, operation string) Decision {
	var err error
	switch operation {
	case "member_sum":
		_, err = r.Members(project, h)
	case "analysis":
		if h.Analysis == nil {
			return Decision{Code: "analysis_unsupported", Field: operation, Message: "未声明分析流程"}
		}
		h.MemberSum = nil
		_, err = r.declaredReader(project, h)
	default:
		return DecisionFor(catalog.ErrAdapterConfig)
	}
	decision := DecisionFor(err)
	if !decision.Supported {
		decision.Field = operation
		if decision.Code == "source_unconfigured" {
			decision.Message = map[string]string{"analysis": "请检查服务登记及分析能力", "member_sum": "请检查服务登记及成员求和能力"}[operation]
		}
	}
	return decision
}
