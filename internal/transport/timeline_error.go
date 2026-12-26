package transport

import (
	"errors"
	"fmt"
	"net/http"

	"github.com/DADAFSAF/water/internal/core/timeline"
)

// Only fixed guidance and zero-based request positions may cross this boundary.
var timelineGuidance = map[timeline.InputIssue]string{
	timeline.MissingAxis:         "定义未声明可用的状态轴，请检查 axis、start 和 target。",
	timeline.InvalidIdentity:     "对象身份与定义不匹配，请按 identity 的顺序提供全部非空键值，键值首尾不能有空白。",
	timeline.MissingAt:           "缺少现场时点，请提供有效的 at。",
	timeline.MissingCutoff:       "可知截止无效，请检查 as_of_us。",
	timeline.MissingAvailability: "缺少可见时间，无法判断该事件在截止时是否可用。请补充 available_at。",
	timeline.MissingEventID:      "缺少事件编号，请提供稳定的 id。",
	timeline.InvalidRevision:     "修订号无效，revision 必须为正整数。",
	timeline.MissingOccurrence:   "缺少发生时间，请补充 occurred_at。",
	timeline.RevisionConflict:    "同一事件的同一修订内容不一致，请先核对并纠正来源中的冲突记录。仅追加更高的 revision 不能消除已有冲突。",
	timeline.AmbiguousSequence:   "同一时刻的事件序号相同，无法确定先后顺序。请按来源依据补充不同的 sequence。",
	timeline.UnknownState:        "事件状态未在定义中声明，请核对 state 和所选定义的状态集合。",
}

func timelineInputFailure(w http.ResponseWriter, r *http.Request, err error) {
	var issue *timeline.InputError
	if !errors.As(err, &issue) || timelineGuidance[issue.Kind] == "" {
		timelineFailure(w, r, 422, "timeline_observations_invalid", "无法还原轨迹，请核对观测与定义。")
		return
	}
	msg := timelineGuidance[issue.Kind]
	switch len(issue.Positions) {
	case 1:
		msg = fmt.Sprintf("events[%d]：%s", issue.Positions[0], msg)
	case 2:
		msg = fmt.Sprintf("events[%d] 与 events[%d]：%s", issue.Positions[0], issue.Positions[1], msg)
	}
	timelineFailure(w, r, 422, string(issue.Kind), msg)
}

func timelineDefinitionFailure(w http.ResponseWriter, r *http.Request, status int) {
	switch status {
	case http.StatusBadRequest:
		timelineFailure(w, r, status, "timeline_publication_invalid", "发布编号格式无效，请提供 UUID。")
	case http.StatusNotFound:
		timelineFailure(w, r, status, "timeline_publication_not_found", "当前范围内找不到该发布，请核对项目和发布编号。")
	case http.StatusUnprocessableEntity:
		timelineFailure(w, r, status, "timeline_definition_invalid", "无法解析轨迹定义，请检查 YAML、身份及状态声明。")
	case http.StatusGatewayTimeout:
		timelineFailure(w, r, status, "timeline_definition_timeout", "读取已发布定义超时，请稍后重试。")
	default:
		timelineFailure(w, r, status, "timeline_definition_unavailable", "读取已发布定义失败，请检查定义存储是否可用。")
	}
}

func timelineFailure(w http.ResponseWriter, r *http.Request, status int, code, message string) {
	respondFailure(w, r, status, code, message, code+" "+message)
}
