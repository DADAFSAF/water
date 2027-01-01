package httpobs

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/DADAFSAF/water/internal/catalog"
	"github.com/DADAFSAF/water/internal/jsoncheck"
	"github.com/DADAFSAF/water/internal/source"
)

// ToolPath separates gateway references from direct HTTP addresses.
const ToolPath = "/mcp-tools/"

// Tool identifies one approved read contract. The gateway origin is configured separately.
type Tool struct {
	Envelope      string            `json:"envelope,omitempty"`
	Scope         string            `json:"scope"`
	Project       string            `json:"source_project"`
	Service       string            `json:"service"`
	Name          string            `json:"tool"`
	Contract      string            `json:"contract"`
	Input         json.RawMessage   `json:"input_schema"`
	Output        json.RawMessage   `json:"output_schema"`
	Roles         map[string]string `json:"field_roles,omitempty"`
	Authoritative bool              `json:"authoritative,omitempty"`
	Snapshots     string            `json:"snapshots,omitempty"`
}

// ToolCall returns only the original structured payload. Nil arguments request
// discovery and contract verification only. Business reads always pass a JSON object.
type ToolCall func(context.Context, Tool, json.RawMessage) (json.RawMessage, error)

type toolReader struct {
	spec Tool
	call ToolCall
}

var code = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,79}$`)
var toolName = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,128}$`)

func (t Tool) key() sourceKey {
	return sourceKey{t.Scope, t.Service, ToolPath + t.Project + "/" + t.Name, t.Contract}
}

func (t Tool) valid() bool {
	b := catalog.HTTPBinding{Dataset: "validation", Service: t.Service, Path: t.key().path, Contract: t.Contract}
	if t.Envelope != "" && t.Envelope != "native" && t.Envelope != "openapi" {
		return false
	}
	if !code.MatchString(t.Service) || !code.MatchString(t.Project) || !toolName.MatchString(t.Name) || !b.Valid() || t.Scope == "" {
		return false
	}
	if strings.EqualFold(t.Service, "mcp_code") {
		return false
	}
	return (t.Snapshots == "" || t.Snapshots == "current" || t.Snapshots == "history") && schema(t.Input) != nil && schema(t.Output) != nil
}

func schema(raw json.RawMessage) map[string]any {
	var result map[string]any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if !jsoncheck.Check(raw, nil) || dec.Decode(&result) != nil || result["type"] != "object" {
		return nil
	}
	return result
}

// Matches checks the registered contract against a single discovery.
func (t Tool) Matches(input, output, hints json.RawMessage) bool {
	return t.CheckContract(input, output, hints) == nil
}

// CheckSource rejects Water and its deployed service aliases before registration or dispatch.
func (t Tool) CheckSource(self []string) error {
	if strings.EqualFold(t.Service, "water") || strings.EqualFold(t.Project, "water") {
		return ToolError("mcp_self_reference")
	}
	for _, alias := range self {
		if name := strings.TrimSpace(alias); name != "" && strings.EqualFold(t.Service, name) {
			return ToolError("mcp_self_reference")
		}
	}
	return nil
}

// WithTools adds immutable gateway registrations without changing existing HTTP readers.
func (r *Registry) WithTools(config string, call ToolCall, self ...string) (*Registry, error) {
	var tools []Tool
	invalid := errors.New("invalid or duplicate MCP read contract")
	if call == nil || !jsoncheck.Decode([]byte(config), &tools, jsoncheck.NonNull) || len(tools) == 0 {
		return nil, invalid
	}
	out := &Registry{readers: map[sourceKey]*Reader{}, tools: true}
	if r != nil {
		for k, v := range r.readers {
			out.readers[k] = v
		}
	}
	for _, t := range tools {
		if err := t.CheckSource(self); err != nil {
			return nil, err
		}
		k := t.key()
		if !t.valid() || out.readers[k] != nil {
			return nil, invalid
		}
		out.readers[k] = &Reader{tool: &toolReader{t, call}, roles: t.Roles, authoritative: t.Authoritative, snapshots: t.Snapshots}
	}
	return out, nil
}

// HasTools indicates whether this deployment supports gateway reads.
func (r *Registry) HasTools() bool { r = r.resolved(); return r != nil && r.tools }

// ToolProject returns only a registered source identity, never one parsed from user input.
func (r *Registry) ToolProject(scope string, b catalog.HTTPBinding) string {
	r = r.resolved()
	if r != nil {
		reader := r.readers[sourceKey{scope, b.Service, b.Path, b.Contract}]
		if reader != nil && reader.tool != nil {
			return reader.tool.spec.Project
		}
	}
	return ""
}

// CheckToolInput checks a registered tool locally without discovery or a business read.
// Missing registrations and other protocols retain their own capability decisions.
func (r *Registry) CheckToolInput(scope string, b catalog.HTTPBinding) error {
	r = r.resolved()
	if !r.HasTools() {
		return nil
	}
	reader := r.readers[sourceKey{scope, b.Service, b.Path, b.Contract}]
	if reader == nil || reader.tool == nil {
		return nil
	}
	return reader.tool.spec.CheckInputContract()
}

// CheckTools verifies each referenced tool once before a publication change.
// No metadata transaction is open while awaiting the gateway.
func (r *Registry) CheckTools(ctx context.Context, b catalog.BoundDraft) (string, error) {
	if len(b.HTTP) == 0 || !r.HasTools() {
		return "", nil
	}
	r = r.resolved()
	if !r.HasTools() {
		return "", nil
	}
	seen := make(map[*toolReader]bool)
	for _, h := range b.HTTP {
		reader := r.readers[sourceKey{b.Scope, h.Service, h.Path, h.Contract}]
		if reader == nil || reader.tool == nil || seen[reader.tool] {
			continue
		}
		if err := ctx.Err(); err != nil {
			return h.Dataset, err
		}
		seen[reader.tool] = true
		_, err := reader.tool.call(ctx, reader.tool.spec, nil)
		if ctx.Err() != nil {
			return h.Dataset, ctx.Err()
		}
		if err != nil {
			return h.Dataset, err
		}
	}
	return "", ctx.Err()
}

// ToolError carries a safe, stable classification without remote error details.
type ToolError string

// Error contains only the stable code.
func (e ToolError) Error() string { return string(e) }

// SnapshotOnly prevents the observation resolver advertising a state tool as an event source.
func (r *Reader) SnapshotOnly() bool { return r.tool != nil && r.snapshots != "" }

func (r *Reader) readTool(ctx context.Context, args url.Values, dst any) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	raw, err := toolArguments(args)
	if err != nil {
		return err
	}
	data, err := r.tool.call(ctx, r.tool.spec, raw)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return err
	}
	return r.decodeTool(data, dst)
}

func toolArguments(args url.Values) (json.RawMessage, error) {
	fields := make(map[string]any, len(args))
	for k, v := range args {
		if k == "limit" || strings.HasSuffix(k, "_us") {
			n, err := strconv.ParseInt(v[0], 10, 64)
			if err != nil {
				return nil, ToolError("mcp_invalid_arguments")
			}
			fields[k] = n
		} else {
			fields[k] = v[0]
		}
	}
	return json.Marshal(fields)
}

func (r *Reader) decodeTool(data json.RawMessage, dst any) error {
	err := r.decodeResponse(bytes.NewReader(data), dst)
	var drift *source.FieldDrift
	if err != nil && !errors.As(err, &drift) {
		return ToolError("mcp_invalid_result")
	}
	return err
}
