package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/DADAFSAF/water/internal/budget"
	"github.com/DADAFSAF/water/internal/jsoncheck"
	"github.com/DADAFSAF/water/internal/requestid"
	"github.com/DADAFSAF/water/internal/source/httpobs"
	sdk "github.com/DADAFSAF/yxqdlkaf-sdk/mcp-sdk/go"
	"github.com/google/jsonschema-go/jsonschema"
)

type readTransport struct{ token, requestID string }

// RoundTrip attaches only the deployment's read credential. No incoming headers are copied.
func (rt readTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	out := req.Clone(req.Context())
	if rt.requestID != "" {
		out.Header.Set("X-Request-ID", rt.requestID)
	}
	if rt.token != "" {
		out.Header.Set("Authorization", "Bearer "+rt.token)
	}
	return http.DefaultTransport.RoundTrip(out)
}

func newGateway(base, token string, self []string) httpobs.ToolCall {
	return func(ctx context.Context, t httpobs.Tool, args json.RawMessage) (json.RawMessage, error) {
		if err := t.CheckSource(self); err != nil {
			return nil, err
		}
		id := requestid.From(ctx)
		cfg := sdk.Config{Endpoint: base + "/" + t.Service + "/mcp", AllowedTools: []string{t.Name}, Timeout: budget.Query, Transport: readTransport{token: token, requestID: id}}
		started := time.Now()
		trace := sdk.Trace{CallID: rand.Text()}
		data, err := callGateway(ctx, cfg, t, args, trace)
		reason := "ok"
		var code httpobs.ToolError
		switch {
		case errors.As(err, &code):
			reason = string(code)
		case errors.Is(err, context.DeadlineExceeded):
			reason = "timeout"
		case errors.Is(err, context.Canceled):
			reason = "canceled"
		case err != nil:
			reason = "mcp_protocol_error"
		}
		operation := "read"
		if args == nil {
			operation = "check"
		}
		slog.Info("water MCP read", "operation", operation, "scope", t.Scope, "http_request_id", id, "call_id", trace.CallID, "source_project", t.Project, "service", t.Service, "tool", t.Name, "contract", t.Contract, "started_us", started.UnixMicro(), "duration_us", time.Since(started).Microseconds(), "status", reason)
		return data, err
	}
}

func callGateway(ctx context.Context, cfg sdk.Config, t httpobs.Tool, args json.RawMessage, trace sdk.Trace) (json.RawMessage, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := gatewayArguments(t, args); err != nil {
		return nil, err
	}
	client, err := sdk.Connect(ctx, cfg)
	if err != nil {
		return nil, gatewayError(err)
	}
	defer func() { _ = client.Close() }()
	var offered json.RawMessage
	check := func(actual sdk.Tool) error {
		if actual.Name != t.Name {
			return httpobs.ToolError("mcp_contract_mismatch")
		}
		offered = actual.OutputSchema
		return t.CheckContract(actual.InputSchema, actual.OutputSchema, actual.Annotations)
	}
	if args == nil {
		return nil, probeTool(ctx, client, trace, check)
	}
	result, err := client.CallCheckedTool(ctx, t.Name, args, trace, check)
	if err != nil {
		return nil, gatewayError(err)
	}
	return checkedPayload(t, offered, result)
}

func gatewayArguments(t httpobs.Tool, args json.RawMessage) error {
	if args == nil || conforms(t.Input, args) {
		return nil
	}
	if err := t.CheckInputContract(); err != nil {
		return err
	}
	return httpobs.ToolError("mcp_invalid_arguments")
}

// The gateway has already checked schema compatibility for this call. Explicit
// projections select their own fields. For the strict Water envelope, ignore
// only newly declared optional siblings, never arbitrary unknown keys.
func checkedPayload(t httpobs.Tool, offered json.RawMessage, result *sdk.Result) (json.RawMessage, error) {
	data, err := gatewayResult(result, t.Output, t.Envelope)
	if err != nil || len(t.Roles) != 0 || bytes.Equal(t.Output, offered) {
		return data, err
	}
	pinned := payloadProperties(t.Output, t.Envelope)
	current := payloadProperties(offered, t.Envelope)
	var fields map[string]json.RawMessage
	for key := range current {
		if _, known := pinned[key]; known {
			continue
		}
		if fields == nil {
			if !conforms(offered, result.StructuredContent) || json.Unmarshal(data, &fields) != nil {
				return nil, httpobs.ToolError("mcp_invalid_result")
			}
		}
		delete(fields, key)
	}
	if fields == nil {
		return data, nil
	}
	return json.Marshal(fields)
}

func payloadProperties(raw json.RawMessage, envelope string) map[string]json.RawMessage {
	var schema struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if json.Unmarshal(raw, &schema) != nil {
		return nil
	}
	if envelope != "" {
		return payloadProperties(schema.Properties["data"], "")
	}
	return schema.Properties
}

func probeTool(ctx context.Context, client *sdk.Client, trace sdk.Trace, check func(sdk.Tool) error) error {
	tools, err := client.ListTools(ctx, trace)
	if err != nil {
		return gatewayError(err)
	}
	if len(tools) != 1 {
		return httpobs.ToolError("mcp_tool_unavailable")
	}
	return check(tools[0])
}

// Resolve only local schema references. The decoded copy never replaces the original payload.
func conforms(schema, raw json.RawMessage) bool {
	var spec jsonschema.Schema
	if json.Unmarshal(schema, &spec) != nil {
		return false
	}
	resolved, err := spec.Resolve(nil)
	var value any
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if err != nil || d.Decode(&value) != nil {
		return false
	}
	checked, err := validationValue(value)
	return err == nil && resolved.Validate(checked) == nil
}

// jsonschema-go classifies json.Number by its string kind. Convert the validation
// copy only, without routing integer IDs and Unix timestamps through float64.
func validationValue(value any) (any, error) {
	var err error
	switch v := value.(type) {
	case json.Number:
		if strings.ContainsAny(v.String(), ".eE") {
			return v.Float64()
		}
		if n, e := v.Int64(); e == nil {
			return n, nil
		}
		return strconv.ParseUint(v.String(), 10, 64)
	case map[string]any:
		for k, x := range v {
			v[k], err = validationValue(x)
			if err != nil {
				break
			}
		}
	case []any:
		for i, x := range v {
			v[i], err = validationValue(x)
			if err != nil {
				break
			}
		}
	}
	return value, err
}

func gatewayResult(result *sdk.Result, output json.RawMessage, envelope string) (json.RawMessage, error) {
	if result == nil || !jsoncheck.Unambiguous(result.Raw) {
		return nil, httpobs.ToolError("mcp_protocol_error")
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(result.Raw, &fields) != nil || string(fields["isError"]) == "null" {
		return nil, httpobs.ToolError("mcp_protocol_error")
	}
	if result.IsError {
		return nil, httpobs.ToolError("mcp_tool_failed")
	}
	var object map[string]json.RawMessage
	if json.Unmarshal(result.StructuredContent, &object) != nil || object == nil || !conforms(output, result.StructuredContent) {
		return nil, httpobs.ToolError("mcp_invalid_result")
	}
	if envelope == "" {
		return result.StructuredContent, nil
	}
	return receipt(envelope, object)
}

// A successful RPC does not imply that the wrapped source read succeeded.
func receipt(envelope string, fields map[string]json.RawMessage) (json.RawMessage, error) {
	var status string
	var httpStatus int
	switch envelope {
	case "native":
		if json.Unmarshal(fields["status"], &status) != nil || status != "ok" {
			return nil, httpobs.ToolError("mcp_tool_failed")
		}
	case "openapi":
		if json.Unmarshal(fields["http_status"], &httpStatus) != nil || httpStatus < 200 || httpStatus >= 300 || string(fields["ok"]) != "true" || string(fields["body_present"]) != "true" {
			return nil, httpobs.ToolError("mcp_tool_failed")
		}
	default:
		return nil, httpobs.ToolError("mcp_invalid_result")
	}
	data := bytes.TrimSpace(fields["data"])
	if len(data) == 0 || data[0] != '{' {
		return nil, httpobs.ToolError("mcp_invalid_result")
	}
	return data, nil
}

func gatewayError(err error) error {
	var sdkErr *sdk.Error
	var issue httpobs.ToolError
	switch {
	case errors.Is(err, context.Canceled):
		return context.Canceled
	case errors.Is(err, context.DeadlineExceeded):
		return context.DeadlineExceeded
	case errors.As(err, &issue):
		return err
	case errors.As(err, &sdkErr):
		return gatewayFailure(sdkErr)
	default:
		return httpobs.ToolError("mcp_protocol_error")
	}
}

func gatewayFailure(e *sdk.Error) error {
	switch {
	case e.Kind == sdk.Timeout || e.HTTPStatus == 408 || e.HTTPStatus == 504:
		return context.DeadlineExceeded
	case e.Kind == sdk.Canceled:
		return context.Canceled
	case e.Kind == sdk.Denied:
		return httpobs.ToolError("mcp_access_denied")
	case e.Uncertain:
		return httpobs.ToolError("mcp_result_unknown")
	default:
		return gatewayKind(e.Kind)
	}
}

func gatewayKind(k sdk.Kind) error {
	switch k {
	case sdk.Invalid:
		return httpobs.ToolError("mcp_invalid_arguments")
	case sdk.Missing:
		return httpobs.ToolError("mcp_tool_unavailable")
	case sdk.Disconnected, sdk.Closed:
		return httpobs.ToolError("mcp_disconnected")
	case sdk.Incomplete, sdk.Limit:
		return httpobs.ToolError("mcp_discovery_incomplete")
	default:
		return httpobs.ToolError("mcp_protocol_error")
	}
}
