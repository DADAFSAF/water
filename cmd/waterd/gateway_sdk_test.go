package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DADAFSAF/water/internal/source/httpobs"
	sdk "github.com/DADAFSAF/yxqdlkaf-sdk/mcp-sdk/go"
)

func TestGatewayStartup(t *testing.T) {
	const tool = `[{"scope":"P","source_project":"producer","service":"audit","tool":"events","contract":"v1","input_schema":{"type":"object"},"output_schema":{"type":"object"}}]`
	for _, key := range []string{"WATER_PERMISSIONS", "WATER_HTTP_SOURCES", "WATER_ES_SOURCES", "WATER_MCP_SELF_CODES"} {
		t.Setenv(key, "")
	}
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	for _, tc := range []struct {
		name, config, origin, infra, token string
		valid                              bool
	}{
		{"disabled", "", "bad", "", "", true},
		{"missing-infra", tool, srv.URL, "", "", false},
		{"missing-gateway", tool, "", srv.URL, "", false},
		{"path", tool, srv.URL + "/audit/mcp", srv.URL, "", false},
		{"credential", tool, srv.URL, srv.URL, "not a token", false},
		{"configured", tool, srv.URL + "/", srv.URL, "test-token", true},
		{"disabled-again", "", srv.URL, srv.URL, "", true},
	} {
		t.Setenv("WATER_MCP_SOURCES", tc.config)
		t.Setenv("WATER_MCP_GATEWAY", tc.origin)
		t.Setenv("WATER_INFRA_URL", tc.infra)
		t.Setenv("WATER_MCP_READ_TOKEN", tc.token)
		_, d, err := testSettings(t).configureClients("P")
		cfg := testSettings(t)
		d.ObservationSources = cfg.networkObservationSources(d.ProjectLookup)
		if err != nil || d.ObservationSources.HasTools() != (tc.valid && tc.config != "") || calls.Load() != 0 {
			t.Fatal(tc.name, err, calls.Load())
		}
	}
}

func TestGatewaySelfAliasAtRegistration(t *testing.T) {
	const tool = `{"scope":"P","source_project":"producer","service":"audit","tool":"events","contract":"v1","input_schema":{"type":"object"},"output_schema":{"type":"object"}}`
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	for _, key := range []string{"WATER_PERMISSIONS", "WATER_HTTP_SOURCES", "WATER_ES_SOURCES", "WATER_MCP_READ_TOKEN"} {
		t.Setenv(key, "")
	}
	t.Setenv("WATER_INFRA_URL", srv.URL)
	t.Setenv("WATER_MCP_GATEWAY", srv.URL)
	t.Setenv("WATER_MCP_SOURCES", "["+tool+","+strings.Replace(tool, "audit", "water-alias", 1)+"]")
	for _, self := range []string{"alias, WATER-ALIAS ", "alias,water-alias-2", "water-alias"} {
		t.Setenv("WATER_MCP_SELF_CODES", self)
		_, d, err := testSettings(t).configureClients("P")
		cfg := testSettings(t)
		d.ObservationSources = cfg.networkObservationSources(d.ProjectLookup)
		if self == "alias,water-alias-2" {
			if err != nil || !d.ObservationSources.HasTools() {
				t.Fatal("unrelated code blocked registration", err)
			}
		} else {
			if err != nil || d.ObservationSources.HasTools() {
				t.Fatal("self alias registered or partial registry installed", err)
			}
			if err := testSettings(t).configureGateway(&d); !errors.Is(err, httpobs.ToolError("mcp_self_reference")) {
				t.Fatal("self alias diagnostic", err)
			}
		}
	}
	if calls.Load() != 0 {
		t.Fatal("startup contacted gateway or Infra")
	}
}

func TestGatewayBoundary(t *testing.T) {
	var calls atomic.Int32
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		select {
		case started <- struct{}{}:
		default:
		}
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	defer server.Close()
	defer close(release)
	invoke := newGateway(server.URL, "test-only", []string{"alias"})
	tool := httpobs.Tool{Service: "alias", Name: "events", Input: json.RawMessage(`{"type":"object","required":["object_id"],"properties":{"object_id":{"type":"string"}}}`)}
	args := json.RawMessage(`{"object_id":"0007"}`)
	if _, err := invoke(t.Context(), tool, args); !errors.Is(err, httpobs.ToolError("mcp_self_reference")) {
		t.Fatal(err)
	}
	tool.Service = "audit"
	limit, stop := context.WithTimeout(t.Context(), 2*time.Second)
	defer stop()
	if _, err := invoke(limit, tool, json.RawMessage(`{"object_id":7}`)); !errors.Is(err, httpobs.ToolError("mcp_invalid_arguments")) {
		t.Fatal(err)
	}
	if calls.Load() != 0 {
		t.Fatal("invalid request reached gateway")
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := invoke(ctx, tool, args); done <- err }()
	select {
	case <-started:
		cancel()
	case <-time.After(3 * time.Second):
		t.Fatal("no initialization")
	}
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("did not cancel")
	}
	if calls.Load() != 1 {
		t.Fatal("cancelled session retried")
	}
}

func TestGatewayPayload(t *testing.T) {
	payload := json.RawMessage(`{"id":"0007","value":9007199254740993,"extra":null}`)
	spec := json.RawMessage(`{"type":"object","required":["value"],"properties":{"value":{"type":"integer"}}}`)
	result := &sdk.Result{Raw: json.RawMessage(`{"structuredContent":` + string(payload) + "}"), StructuredContent: payload}
	got, err := gatewayResult(result, spec, "")
	if err != nil || string(got) != string(payload) {
		t.Fatal(err, string(got))
	}
	result.StructuredContent = json.RawMessage(`{"value":"5"}`)
	if _, err = gatewayResult(result, spec, ""); !errors.Is(err, httpobs.ToolError("mcp_invalid_result")) {
		t.Fatal(err)
	}
	result.Raw = json.RawMessage(`{"isError":null}`)
	if _, err = gatewayResult(result, spec, ""); !errors.Is(err, httpobs.ToolError("mcp_protocol_error")) {
		t.Fatal(err)
	}
}

func TestGatewayReceipts(t *testing.T) {
	for _, tc := range []struct {
		kind, raw string
		ok        bool
	}{
		{"native", `{"status":"ok","data":{"status":0}}`, true},
		{"native", `{"status":"failed","data":{"status":0}}`, false},
		{"openapi", `{"http_status":200,"ok":true,"body_present":true,"data":{"status":0}}`, true},
		{"openapi", `{"http_status":204,"ok":true,"body_present":false}`, false},
		{"openapi", `{"http_status":503,"ok":true,"body_present":true,"data":{}}`, false},
	} {
		var fields map[string]json.RawMessage
		if err := json.Unmarshal([]byte(tc.raw), &fields); err != nil {
			t.Fatal(err)
		}
		got, err := receipt(tc.kind, fields)
		if (err == nil) != tc.ok || tc.ok && string(got) != `{"status":0}` {
			t.Fatal(tc, string(got), err)
		}
	}
}
