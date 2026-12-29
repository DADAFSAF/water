package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/DADAFSAF/water/internal/catalog"
	"github.com/DADAFSAF/water/internal/source"
	"github.com/DADAFSAF/water/internal/source/httpobs"
	sdk "github.com/DADAFSAF/yxqdlkaf-sdk/mcp-sdk/go"
)

func TestGatewayIncompatibleRegistration(t *testing.T) {
	tool := httpobs.Tool{Service: "audit", Name: "events", Input: json.RawMessage(`{"type":"object","properties":{"limit":{"type":"string"}}}`)}
	_, err := callGateway(t.Context(), sdk.Config{}, tool, json.RawMessage(`{"limit":1}`), sdk.Trace{})
	var drift *source.FieldDrift
	if !errors.Is(err, httpobs.ToolError("mcp_contract_mismatch")) || !errors.As(err, &drift) || drift.Column != "limit" {
		t.Fatal(err)
	}
}

func TestGatewayWrappedExtension(t *testing.T) {
	tool := httpobs.Tool{Input: json.RawMessage(`{"type":"object"}`), Envelope: "native",
		Output: json.RawMessage(`{"type":"object","properties":{"data":{"type":"object","properties":{"object_id":{"type":"string"}}}}}`)}
	offered := json.RawMessage(`{"type":"object","properties":{"data":{"type":"object","properties":{"object_id":{"type":"string"},"remark":{"type":"boolean"}}}}}`)
	if err := tool.CheckContract(tool.Input, offered, json.RawMessage(`{"readOnlyHint":true}`)); err != nil {
		t.Fatal(err)
	}
	result := &sdk.Result{Raw: json.RawMessage(`{"content":[]}`), StructuredContent: json.RawMessage(`{"status":"ok","data":{"object_id":"0007","remark":true}}`)}
	if got, err := checkedPayload(tool, offered, result); err != nil || string(got) != `{"object_id":"0007"}` {
		t.Fatal(string(got), err)
	}
	result.StructuredContent = json.RawMessage(`{"status":"ok","data":{"object_id":"0007","remark":1}}`)
	if _, err := checkedPayload(tool, offered, result); !errors.Is(err, httpobs.ToolError("mcp_invalid_result")) {
		t.Fatal(err)
	}
}

func TestGatewayOptionalResult(t *testing.T) {
	const config = `[{"scope":"P","source_project":"producer","service":"audit","tool":"events","contract":"v1","input_schema":{"type":"object"},"output_schema":{"type":"object"}}]`
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     json.RawMessage
			Method string
		}
		if json.NewDecoder(r.Body).Decode(&req) != nil {
			w.WriteHeader(400)
			return
		}
		var result string
		switch req.Method {
		case "initialize":
			result = `{"protocolVersion":"2025-11-25","capabilities":{"tools":{}},"serverInfo":{"name":"audit","version":"1"}}`
		case "notifications/initialized":
			w.WriteHeader(202)
			return
		case "tools/list":
			result = `{"tools":[{"name":"events","inputSchema":{"type":"object"},"outputSchema":{"type":"object","properties":{"remark":{"type":"string"}}},"annotations":{"readOnlyHint":true}}]}`
		case "tools/call":
			key := "remark"
			if calls.Add(1) == 2 {
				key = "undeclared"
			}
			result = fmt.Sprintf(`{"content":[],"structuredContent":{%q:"extra","object_id":"0007","existence":"present","coverage":{"complete":true},"items":[{"record_id":"001","object_id":"0007","revision":1,"occurred_at_us":0,"available_at_us":9007199254740993,"retracted":false}]}}`, key)
		default:
			w.WriteHeader(400)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":%s}`, req.ID, result)
	}))
	defer srv.Close()
	registry, err := (*httpobs.Registry)(nil).WithTools(config, newGateway(srv.URL, "", nil))
	if err != nil {
		t.Fatal(err)
	}
	reader, err := registry.Resolve("P", catalog.HTTPBinding{Dataset: "events", Service: "audit", Path: "/mcp-tools/producer/events", Contract: "v1"})
	if err != nil {
		t.Fatal(err)
	}
	q := source.Query{ObjectID: "0007", EndUS: 10, AsOfUS: 9007199254740993, Limit: 20}
	for i := 1; i <= 3; i++ {
		got, err := reader.Read(t.Context(), q)
		if i == 2 {
			if !errors.Is(err, httpobs.ToolError("mcp_invalid_result")) {
				t.Fatal(i, got, err)
			}
		} else if err != nil || len(got.Items) != 1 || got.Items[0].ID != "001" || *got.Items[0].Available != q.AsOfUS || *got.Items[0].Occurred != 0 {
			t.Error(i, got, err)
		}
	}
	if calls.Load() != 3 {
		t.Fatal(calls.Load())
	}
}
