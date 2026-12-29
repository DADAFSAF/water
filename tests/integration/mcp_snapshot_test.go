//go:build integration

package integration

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/DADAFSAF/water/internal/catalog"
	"github.com/DADAFSAF/water/internal/storage/postgres"
)

const stateInput = `{"type":"object","properties":{"object_id":{"type":"string"},"view":{"const":"snapshot"},"at_us":{"type":"integer"},"as_of_us":{"type":"integer"}},"required":["object_id","view","as_of_us"],"additionalProperties":false}`

const stateToolConfig = `[{"scope":"demo","source_project":"producer","service":"audit","tool":"state","contract":"v1","envelope":"native","snapshots":"history","input_schema":` + stateInput + `,"output_schema":{"type":"object"}}]`

type stateRPC struct {
	ID     json.RawMessage
	Method string
	Params struct {
		Name, Cursor string
		Arguments    struct {
			Object string `json:"object_id"`
			View   string
			At     *int64 `json:"at_us"`
			Cutoff int64  `json:"as_of_us"`
		}
	}
}

func (f *gatewayLab) stateTarget(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodDelete {
		w.WriteHeader(204)
		return
	}
	var q stateRPC
	if r.Header.Get("Authorization") != "" || json.NewDecoder(r.Body).Decode(&q) != nil {
		w.WriteHeader(400)
		return
	}
	switch q.Method {
	case "initialize":
		rpcReply(w, q.ID, `"result":{"protocolVersion":"2025-11-25","capabilities":{"tools":{}},"serverInfo":{"name":"audit","version":"1"}}`)
	case "notifications/initialized":
		w.WriteHeader(202)
	case "tools/list":
		f.lists.Add(1)
		rpcReply(w, q.ID, `"result":`+f.stateInventory(q.Params.Cursor))
	case "tools/call":
		f.stateCall(w, q)
	default:
		w.WriteHeader(400)
	}
}

func (f *gatewayLab) stateInventory(cursor string) string {
	if cursor == "" {
		write := "change_state"
		if f.mode.Load() == "other-renamed" {
			write = "change_state_v2"
		}
		return fmt.Sprintf(`{"tools":[{"name":%q,"inputSchema":{"type":"object"},"annotations":{"readOnlyHint":false}}],"nextCursor":"state-page"}`, write)
	}
	if cursor != "state-page" || f.mode.Load() == "disabled" {
		return `{"tools":[]}`
	}
	input := stateInput
	if f.mode.Load() == "requires-region" {
		input = withRequiredRegion(input)
	}
	return `{"tools":[{"name":"state","annotations":{"readOnlyHint":true},"inputSchema":` + input + `,"outputSchema":{"type":"object"}}]}`
}

func withRequiredRegion(input string) string {
	return strings.NewReplacer(`"properties":{`, `"properties":{"region":{"type":"string"},`, `"required":[`, `"required":["region",`).Replace(input)
}

func (f *gatewayLab) stateCall(w http.ResponseWriter, q stateRPC) {
	a := q.Params.Arguments
	if q.Params.Name != "state" || a.View != "snapshot" || a.Object != "0007" || a.Cutoff == 0 {
		f.writes.Add(1)
		w.WriteHeader(400)
		return
	}
	f.reads.Add(1)
	if f.mode.Load() == "timeout" {
		w.WriteHeader(504)
		return
	}
	if f.mode.Load() == "lost" {
		w.WriteHeader(503)
		return
	}
	object, obs := "0007", offline
	if a.At != nil && *a.At == 36000000000 && a.Cutoff == 36300000000 {
		obs = online
	}
	switch f.mode.Load() {
	case "wrong":
		object = "other"
	case "future":
		obs = offline
	case "after-at":
		obs = strings.Replace(online, `"observed_at_us":32400000000`, `"observed_at_us":36000000001`, 1)
	case "empty":
		obs = "null"
	case "no-clock":
		obs = strings.Replace(online, `"observed_at_us":32400000000,`, "", 1)
	}
	rpcReply(w, q.ID, fmt.Sprintf(`"result":{"content":[],"structuredContent":{"status":"ok","data":{"object_id":%q,"observation":%s}}}`, object, obs))
}

func TestGatewayInputRecovery(t *testing.T) {
	withCatalog(t, func(t *testing.T, _ *sql.DB, store postgres.Store) {
		f := new(gatewayLab)
		bin := f.binaryFor(t, store, f.stateTarget)
		bin.httpSources = ""
		bin.toolSources = strings.Replace(stateToolConfig, `"at_us":{"type":"integer"}`, `"at_us":{"type":"string"}`, 1)
		h := catalog.HTTPBinding{Dataset: "checks", Service: "audit", Path: "/mcp-tools/producer/state", Contract: "v1"}
		draft := map[string]any{"revision": 0, "yaml": toolDraft(0)["yaml"], "http": []catalog.HTTPBinding{h}}
		in := map[string]any{"request_id": "recover", "revision": 1}
		var publish string
		bin.withServer(t, "", func(s listingServer) {
			id := mallIdentifier(t, s.mallCall(t, mallRoot+"/definitions/input/draft", draft, 200), "definition_id")
			publish = mallRoot + "/definitions/" + id + "/publications"
			got := s.mallCall(t, mallRoot+"/source-capabilities", map[string]any{"http": draft["http"]}, 200)
			ops := got["items"].([]any)[0].(map[string]any)["operations"].(map[string]any)
			history := ops["history"].(map[string]any)
			if ops["observations"].(map[string]any)["code"] != "observations_unsupported" {
				t.Fatal("input restriction replaced an independent decision", ops)
			}
			if history["supported"] != false || history["code"] != "mcp_contract_mismatch" || history["field"] != "input_schema" || f.gw.Load() != 0 {
				t.Error("incompatible capability", history, f.gw.Load())
			}
			rejected := s.mallCall(t, publish, in, 422)
			drift, _ := rejected["drift"].(map[string]any)
			if rejected["code"] != "mcp_contract_mismatch" || drift["dataset"] != "checks" || drift["column"] != "at_us" || f.reads.Load() != 0 {
				t.Fatal("missing release diagnosis", rejected)
			}
		})
		bin.toolSources = stateToolConfig
		bin.withServer(t, "", func(s listingServer) {
			pub := mallIdentifier(t, s.mallCall(t, publish, in, 201), "publication_id")
			path := mallRoot + "/publications/" + pub
			checkStateCapabilities(t, s, path, true)
			got := s.mallCall(t, path+"/snapshots/checks", stateWindow(36300000000), 200)
			if got["publication_id"] != pub || got["observation"].(map[string]any)["state"] != "online" || f.reads.Load() != 1 || f.writes.Load() != 0 {
				t.Fatal("failed to recover the original draft", got)
			}
		})
	})
}

func TestGatewaySnapshotRead(t *testing.T) {
	withCatalog(t, func(t *testing.T, _ *sql.DB, store postgres.Store) {
		f := new(gatewayLab)
		bin := f.binaryFor(t, store, f.stateTarget)
		bin.httpSources = ""
		h := catalog.HTTPBinding{Dataset: "checks", Service: "audit", Path: "/mcp-tools/producer/state", Contract: "v1"}
		draft := map[string]any{"revision": 0, "yaml": toolDraft(0)["yaml"], "http": []catalog.HTTPBinding{h}}
		var publish string
		in := map[string]any{"request_id": "first", "revision": 1}
		f.mode.Store("requires-region")
		bin.toolSources = withRequiredRegion(stateToolConfig)
		bin.withServer(t, "", func(s listingServer) {
			id := mallIdentifier(t, s.mallCall(t, mallRoot+"/definitions/state/draft", draft, 200), "definition_id")
			publish = mallRoot + "/definitions/" + id + "/publications"
			got := s.mallCall(t, publish, in, 422)
			if got["code"] != "mcp_contract_mismatch" || !strings.Contains(fmt.Sprint(got["message"]), "region") || f.reads.Load() != 0 || f.lists.Load() != 2 {
				t.Fatal("unusable registration passed publication", got)
			}
		})
		f.mode.Store("normal")
		bin.toolSources = stateToolConfig
		var base string
		bin.withServer(t, "", func(s listingServer) {
			pub := mallIdentifier(t, s.mallCall(t, publish, in, 201), "publication_id")
			base = mallRoot + "/publications/" + pub
			checkStateCapabilities(t, s, base, true)
			if f.lists.Load() != 4 || f.reads.Load() != 0 {
				t.Fatal("unexpected dispatch during publish or capability check")
			}
			f.checkStateReads(t, s, base)
		})
		f.mode.Store("normal")
		bin.toolSources = strings.Replace(stateToolConfig, "history", "current", 1)
		bin.withServer(t, "", func(s listingServer) {
			before := f.gw.Load()
			checkStateCapabilities(t, s, base, false)
			rejected := s.mallCall(t, base+"/snapshots/checks", stateWindow(36300000000), 422)
			if rejected["code"] != "history_unsupported" || f.gw.Load() != before {
				t.Fatal("history dispatched through current-only tool", rejected)
			}
			got := s.mallCall(t, base+"/snapshots/checks", map[string]any{"object_id": "0007"}, 200)
			if got["history_supported"] != false || got["observation"].(map[string]any)["state"] != "offline" {
				t.Fatal(got)
			}
		})
		if f.writes.Load() != 0 || f.plain.Load() != 0 || f.forwarded.Load() != f.gw.Load() {
			t.Fatal("unexpected protocol or tool")
		}
	})
}

func stateWindow(cutoff int64) map[string]any {
	return map[string]any{"object_id": "0007", "at_us": int64(36000000000), "as_of_us": cutoff}
}

func checkStateCapabilities(t *testing.T, s listingServer, base string, history bool) {
	t.Helper()
	got := s.mallCall(t, base+"/source-capabilities", map[string]any{"datasets": []string{"checks"}}, 200)
	row := got["items"].([]any)[0].(map[string]any)
	ops := row["operations"].(map[string]any)
	for key, want := range map[string]bool{"snapshot": true, "history": history, "elapsed": false, "observations": false} {
		if ops[key].(map[string]any)["supported"] != want {
			t.Fatal(key, ops)
		}
	}
}

func (f *gatewayLab) checkStateReads(t *testing.T, s listingServer, base string) {
	t.Helper()
	path := base + "/snapshots/checks"
	for _, tc := range []struct {
		mode   string
		status int
		code   string
		calls  int32
	}{
		{"normal", 200, "", 1}, {"other-renamed", 200, "", 1}, {"empty", 200, "", 1},
		{"disabled", 502, "mcp_tool_unavailable", 0}, {"timeout", 504, "gateway_timeout", 1},
		{"lost", 502, "mcp_result_unknown", 1}, {"no-clock", 502, "field_drift", 1},
		{"wrong", 502, "mcp_invalid_result", 1}, {"future", 502, "mcp_invalid_result", 1},
		{"after-at", 502, "mcp_invalid_result", 1}, {"normal", 200, "", 1},
	} {
		f.mode.Store(tc.mode)
		before, lists := f.reads.Load(), f.lists.Load()
		got := s.mallCall(t, path, stateWindow(36300000000), tc.status)
		if f.reads.Load() != before+tc.calls || f.lists.Load() != lists+2 {
			t.Fatal("unexpected discovery or dispatch", tc.mode)
		}
		if tc.code != "" {
			if got["code"] != tc.code || got["observation"] != nil {
				t.Errorf("%s: %v", tc.mode, got)
			}
			if tc.code == "mcp_invalid_result" || tc.code == "field_drift" {
				checkStateDrift(t, tc.mode, got)
			}
		} else if tc.mode == "empty" {
			if v, ok := got["observation"]; !ok || v != nil {
				t.Fatal(got)
			}
		} else if got["observation"].(map[string]any)["state"] != "online" {
			t.Fatal(got)
		}
	}
	before := f.reads.Load()
	t.Run("independent cutoffs", func(t *testing.T) {
		for cutoff, want := range map[int64]string{36300000000: "online", 36900000000: "offline"} {
			t.Run(want, func(t *testing.T) {
				t.Parallel()
				got := s.mallCall(t, path, stateWindow(cutoff), 200)
				if got["observation"].(map[string]any)["state"] != want {
					t.Fatal(got)
				}
			})
		}
	})
	if f.reads.Load() != before+2 {
		t.Fatal("shared snapshot across requests")
	}
}

func checkStateDrift(t *testing.T, mode string, got map[string]any) {
	t.Helper()
	want := map[string]string{"wrong": "object_id", "future": "available_at_us", "after-at": "observed_at_us", "no-clock": "observed_at_us"}
	detail, _ := got["drift"].(map[string]any)
	column := want[mode]
	if mode != "wrong" {
		column = "observation." + column
	}
	if detail["field"] != want[mode] || detail["column"] != column || detail["dataset"] != "checks" || detail["metric"] != "snapshot" || detail["actual"] == "other" {
		t.Fatal(mode, got)
	}
}
