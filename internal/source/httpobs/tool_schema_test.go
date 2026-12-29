package httpobs

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/DADAFSAF/water/internal/catalog"
	"github.com/DADAFSAF/water/internal/source"
)

func TestToolSchemaCompatibility(t *testing.T) {
	const open = `{"type":"object"}`
	const rows = `{"type":"object","properties":{"items":{"type":"array","items":{"type":"object","properties":{"clock":{"type":"integer","x-unit":"us"}}}}}}`
	const extra = `{"type":"object","properties":{"remark":{"type":"boolean"}}}`
	hints := json.RawMessage(`{"readOnlyHint":true}`)
	for _, tc := range []struct{ name, pin, actual, field string }{
		{"optional", open, extra, ""},
		{"nested", rows, strings.Replace(rows, `"clock":`, `"remark":{"type":"boolean"},"clock":`, 1), ""},
		{"unit", rows, strings.Replace(rows, "us", "ms", 1), "output_schema"},
		{"removed", rows, strings.Replace(rows, "clock", "other", 1), "output_schema"},
		{"mapped", open, strings.Replace(extra, "remark", "id", 1), "output_schema"},
		{"closed", `{"type":"object","additionalProperties":false}`, `{"type":"object","additionalProperties":false,"properties":{"remark":{"type":"boolean"}}}`, "output_schema"},
		{"required", open, `{"type":"object","required":["region"]}`, "output_schema"},
		{"missing", open, "null", "output_schema"},
		{"ref", open, `{"type":"object","properties":{"remark":{"type":"string","$ref":"#"}}}`, "output_schema"},
	} {
		tool := Tool{Input: json.RawMessage(open), Output: json.RawMessage(tc.pin), Roles: map[string]string{"id": "object_id", "items.clock": "occurred_at_us"}}
		err := tool.CheckContract(json.RawMessage(extra), json.RawMessage(tc.actual), hints)
		var drift *source.FieldDrift
		if tc.field == "" && err != nil || tc.field != "" && (!errors.Is(err, ToolError("mcp_contract_mismatch")) || !errors.As(err, &drift) || drift.Field != tc.field) {
			t.Errorf("%s: %v", tc.name, err)
		} else if tc.name == "unit" && (drift.Column != "items.clock.x-unit" || drift.Expected != "us" || drift.Actual != "ms") {
			t.Fatal(drift)
		}
	}
	tool := Tool{Input: json.RawMessage(open), Output: json.RawMessage(open)}
	if tool.Matches(json.RawMessage(strings.Replace(extra, "remark", "limit", 1)), tool.Output, hints) {
		t.Fatal("accepted a changed limit")
	}
}

func TestToolLiteralPropertyPaths(t *testing.T) {
	const open = `{"type":"object"}`
	const both = `{"type":"object","properties":{"device.id":{"type":"integer","unit":"us"},"device":{"type":"object","properties":{"id":{"type":"integer","unit":"ms"}}},"a\\b":{"type":"integer","unit":"ns"}}}`
	hints := json.RawMessage(`{"readOnlyHint":true}`)
	tool := Tool{Input: json.RawMessage(open), Output: json.RawMessage(both)}
	for unit, column := range map[string]string{"us": `device\.id.unit`, "ms": "device.id.unit", "ns": `a\\b.unit`} {
		offered := strings.Replace(both, `"`+unit+`"`, `"s"`, 1)
		err := tool.CheckContract(tool.Input, json.RawMessage(offered), hints)
		var drift *source.FieldDrift
		if !errors.As(err, &drift) || drift.Column != column || drift.Expected != unit {
			t.Errorf("%s: %v %#v", column, err, drift)
		}
	}
	tool.Output = json.RawMessage(open)
	for _, tc := range []struct {
		name, role string
		compatible bool
	}{
		{"device.id", "device.id", true},
		{"device.id", `device\.id`, false},
		{"device.id", `device\.id.child`, false},
		{`a\\b`, `a\\b`, false},
		{`a\\b`, "other", true},
	} {
		tool.Roles = map[string]string{tc.role: "object_id"}
		offered := json.RawMessage(`{"type":"object","properties":{"` + tc.name + `":{"type":"string"}}}`)
		if got := tool.Matches(tool.Input, offered, hints); got != tc.compatible {
			t.Errorf("property %s, role %s: compatible=%v", tc.name, tc.role, got)
		}
	}
}

func TestToolReadParameters(t *testing.T) {
	hints := json.RawMessage(`{"readOnlyHint":true}`)
	const snapshot = `{"type":"object","required":["object_id","view","as_of_us"],"properties":{"view":{},"object_id":{},"as_of_us":{}},"additionalProperties":false}`
	for _, tc := range []struct{ mode, input, bad string }{
		{"", `{"type":"object","required":["object_id","limit","start_us","end_us","as_of_us"]}`, ""},
		{"", `{"type":"object","required":["region"]}`, "region"},
		{"", `{"type":"object","required":["cursor"]}`, "cursor"},
		{"", `{"type":"object","properties":{"limit":false}}`, "limit"},
		{"current", snapshot, ""},
		{"history", snapshot, "at_us"},
		{"history", strings.Replace(snapshot, `"properties":{`, `"properties":{"at_us":{},`, 1), ""},
		{"current", `{"type":"object","required":["at_us"]}`, "at_us"},
	} {
		tool := Tool{Input: json.RawMessage(tc.input), Output: json.RawMessage(`{"type":"object"}`), Snapshots: tc.mode}
		err := tool.CheckContract(tool.Input, tool.Output, hints)
		var drift *source.FieldDrift
		if tc.bad == "" && err != nil || tc.bad != "" && (!errors.Is(err, ToolError("mcp_contract_mismatch")) || !errors.As(err, &drift) || drift.Column != tc.bad) {
			t.Errorf("%s %s: %v", tc.mode, tc.input, err)
		}
	}
}

func TestToolInputTypeCompatibility(t *testing.T) {
	hints := json.RawMessage(`{"readOnlyHint":true}`)
	for _, tc := range []struct{ mode, fields, bad string }{
		{"", `"object_id":{"type":"integer"}`, "object_id"},
		{"", `"limit":{"type":"string"}`, "limit"},
		{"", `"cursor":{"type":"integer"}`, "cursor"},
		{"", `"cursor":{"type":"string"}`, ""},
		{"", `"start_us":{"type":["null","string"]}`, "start_us"},
		{"", `"end_us":{"type":"number"},"object_id":{"type":["string","null"]}`, ""},
		{"history", `"at_us":{"type":"string"}`, "at_us"},
		{"current", `"view":{"const":"history"}`, "view"},
		{"current", `"view":{"enum":["preview","snapshot"]}`, ""},
		{"current", `"view":{"enum":["preview"]}`, "view"},
	} {
		spec := json.RawMessage(`{"type":"object","properties":{` + tc.fields + `}}`)
		tool := Tool{Input: spec, Output: json.RawMessage(`{"type":"object"}`), Snapshots: tc.mode}
		err := tool.CheckContract(spec, tool.Output, hints)
		var drift *source.FieldDrift
		if tc.bad == "" && err != nil || tc.bad != "" && (!errors.Is(err, ToolError("mcp_contract_mismatch")) || !errors.As(err, &drift) || drift.Field != "input_schema" || drift.Column != tc.bad) {
			t.Errorf("%s: %v", tc.fields, err)
		}
	}
}

func TestToolDiscoveryCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	calls := 0
	config := strings.TrimSuffix(snapshotConfig, "]") + "," + strings.TrimPrefix(strings.Replace(snapshotConfig, "audit", "other", 1), "[")
	reg, err := (*Registry)(nil).WithTools(config, func(_ context.Context, tool Tool, args json.RawMessage) (json.RawMessage, error) {
		calls++
		if args != nil {
			t.Fatal("check dispatched a read")
		}
		if calls == 1 {
			cancel()
		}
		return nil, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	b := catalog.HTTPBinding{Service: "audit", Dataset: "first", Path: ToolPath + "P/state", Contract: "v1"}
	second := b
	second.Service, second.Dataset = "other", "second"
	draft := catalog.BoundDraft{Scope: "P", HTTP: []catalog.HTTPBinding{b, b, second}}
	if dataset, err := reg.CheckTools(ctx, draft); dataset != "first" || !errors.Is(err, context.Canceled) || calls != 1 {
		t.Fatal(dataset, err, calls)
	}
	if _, err := reg.CheckTools(ctx, draft); !errors.Is(err, context.Canceled) || calls != 1 {
		t.Fatal("reused canceled context", err, calls)
	}
	if _, err := reg.CheckTools(t.Context(), draft); err != nil || calls != 3 {
		t.Fatal("recovery did not check both tools exactly once", err, calls)
	}
}
