//go:build integration

package integration

import (
	"database/sql"
	"debug/buildinfo"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/DADAFSAF/water/internal/catalog"
	"github.com/DADAFSAF/water/internal/storage/postgres"
)

type gatewayLab struct {
	audit                                               *gatewayAudit
	mode                                                atomic.Value
	gw, forwarded, lists, reads, writes, lookups, plain atomic.Int32
	tag                                                 atomic.Bool
}

func localEndpoint(t *testing.T, handler http.HandlerFunc) string {
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return srv.URL
}

// Use two distinct forwarding substitutes so a direct target call cannot satisfy the counters.
func (f *gatewayLab) relay(t *testing.T, target string, outer bool) string {
	u, err := url.Parse(target)
	requireDirectorySQL(t, err)
	proxy := httputil.NewSingleHostReverseProxy(u)
	return localEndpoint(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/audit/mcp" {
			http.NotFound(w, r)
			return
		}
		if outer {
			if r.Header.Get("Authorization") != "Bearer local-reader" || f.mode.Load() == "denied" {
				w.WriteHeader(403)
				return
			}
			f.gw.Add(1)
			r.Header.Del("Authorization")
		} else {
			f.forwarded.Add(1)
		}
		if f.audit != nil && f.audit.capture(r, outer) == "tools/list" && !outer && f.mode.Load() == "forward-off" {
			w.WriteHeader(503)
			return
		}
		proxy.ServeHTTP(w, r)
	})
}

type gatewayRPC struct {
	ID     json.RawMessage
	Method string
	Params struct {
		Name, Cursor string
		Meta         struct {
			Agent struct {
				ID string `json:"call_id"`
			} `json:"agent_platform"`
		} `json:"_meta"`
		Arguments struct {
			Object string `json:"object_id"`
			Cursor string
			Limit  int
		}
	}
}

func (f *gatewayLab) target(w http.ResponseWriter, r *http.Request) {
	if r.Method == "DELETE" {
		w.WriteHeader(204)
		return
	}
	var q gatewayRPC
	if r.Header.Get("Authorization") != "" || json.NewDecoder(r.Body).Decode(&q) != nil {
		w.WriteHeader(400)
		return
	}
	if f.audit != nil {
		f.audit.record("target", q)
	}
	var result string
	switch q.Method {
	case "initialize":
		result = `{"protocolVersion":"2025-11-25","capabilities":{"tools":{}},"serverInfo":{"name":"audit","version":"1"}}`
	case "notifications/initialized":
		w.WriteHeader(202)
		return
	case "tools/list":
		result = f.list(q.Params.Cursor)
	case "tools/call":
		f.call(w, q)
		return
	default:
		w.WriteHeader(400)
		return
	}
	rpcReply(w, q.ID, `"result":`+result)
}

func (f *gatewayLab) call(w http.ResponseWriter, q gatewayRPC) {
	if q.Params.Name != "events" || q.Params.Arguments.Object != "0007" || q.Params.Arguments.Limit < 1 {
		f.writes.Add(1)
		w.WriteHeader(400)
		return
	}
	f.reads.Add(1)
	if f.mode.Load() == "timeout" {
		w.WriteHeader(504)
		return
	}
	if f.mode.Load() == "protocol" {
		rpcReply(w, q.ID, `"error":{"code":-32603,"message":"private"}`)
		return
	}
	if f.mode.Load() == "lost" || f.mode.Load() == "missing" && q.Params.Arguments.Cursor != "" {
		w.WriteHeader(503)
		return
	}
	if f.mode.Load() == "args" {
		rpcReply(w, q.ID, `"error":{"code":-32602,"message":"private"}`)
		return
	}
	result := `{"content":[],"structuredContent":` + f.facts(q.Params.Arguments.Cursor) + "}"
	if f.mode.Load() == "failed" {
		result = `{"content":[],"isError":true}`
	}
	rpcReply(w, q.ID, `"result":`+result)
}

func rpcReply(w http.ResponseWriter, id json.RawMessage, result string) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,%s}`, id, result)
}

func (f *gatewayLab) list(cursor string) string {
	f.lists.Add(1)
	if cursor == "" {
		return `{"tools":[{"name":"write","inputSchema":{"type":"object"}}],"nextCursor":"next"}`
	}
	tool := `{"tools":[{"name":"events","inputSchema":{"type":"object"},"outputSchema":{"type":"object"},"annotations":{"readOnlyHint":true}}]}`
	return f.inventory(tool)
}
func (f *gatewayLab) inventory(tool string) string {
	switch f.mode.Load() {
	case "renamed":
		return strings.Replace(tool, "events", "renamed", 1)
	case "disabled":
		return `{"tools":[]}`
	case "write":
		return strings.Replace(tool, "true", "false", 1)
	case "loop":
		return `{"tools":[],"nextCursor":"next"}`
	}
	return f.inventorySchema(tool)
}

func (f *gatewayLab) inventorySchema(tool string) string {
	switch f.mode.Load() {
	case "optional":
		return strings.Replace(tool, `"outputSchema":{`, `"outputSchema":{"properties":{"remark":{"type":"boolean"}},`, 1)
	case "required":
		return strings.Replace(tool, `"inputSchema":{`, `"inputSchema":{"required":["region"],`, 1)
	case "schema":
		return strings.Replace(tool, `"outputSchema":{`, `"outputSchema":{"required":["extra"],`, 1)
	}
	return tool
}

func (f *gatewayLab) facts(cursor string) string {
	data := mappedReply(10)
	mode := f.mode.Load()
	if mode == "empty" {
		return `{"id":"0007","exists":"present","complete":true,"data":{"rows":[]}}`
	}
	if mode == "wrong" {
		return strings.ReplaceAll(data, "0007", "0008")
	}
	if mode == "drift" {
		return strings.Replace(data, `"rev":1`, `"rev":"1"`, 1)
	}
	if mode == "withdraw" {
		return strings.Replace(data, `"void":false`, `"void":true`, 1)
	}
	return pageFacts(data, cursor, mode.(string))
}
func pageFacts(data, cursor, mode string) string {
	if mode == "multiple" || mode == "reverse" {
		row := data[strings.Index(data, `[{`)+1 : len(data)-3]
		other := strings.Replace(row, `"id":"r"`, `"id":"s"`, 1)
		if mode == "reverse" {
			row, other = other, row
		}
		return data[:strings.Index(data, `[{`)+1] + row + "," + other + "]}}"
	}
	if mode != "page" && mode != "changed" && mode != "missing" {
		return data
	}
	if cursor == "" {
		return `{"meta":{"next":"p2","snap":"S"},` + data[1:]
	}
	snap := "S"
	if mode == "changed" {
		snap = "T"
	}
	return fmt.Sprintf(`{"meta":{"snap":"%s"},%s`, snap, strings.Replace(mappedReply(20), `"rev":1`, `"rev":2`, 1)[1:])
}

func (f *gatewayLab) origin(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/infra/api/project-registrations/demo":
		_, _ = fmt.Fprint(w, `{"project_id":"demo","category_codes":[]}`)
	case "/infra/api/project-registrations/producer":
		f.lookups.Add(1)
		if !f.tag.Load() {
			_, _ = fmt.Fprint(w, `{"project_id":"producer","category_codes":[]}`)
			return
		}
		_, _ = fmt.Fprint(w, `{"project_id":"producer","category_codes":["backend","mcp_code"]}`)
	case "/events":
		f.plain.Add(1)
		_, _ = fmt.Fprint(w, f.facts(r.URL.Query().Get("cursor")))
	default:
		http.NotFound(w, r)
	}
}

func (f *gatewayLab) binary(t *testing.T, store postgres.Store) waterdFixture {
	t.Helper()
	return f.binaryFor(t, store, f.target)
}

func (f *gatewayLab) binaryFor(t *testing.T, store postgres.Store, target http.HandlerFunc) waterdFixture {
	t.Helper()
	bin := buildCatalogWaterd(t, store)
	requirePublishedSDK(t, bin.binary)
	f.mode.Store("normal")
	f.tag.Store(true)
	gw := f.relay(t, f.relay(t, localEndpoint(t, target), false), true)
	origin := localEndpoint(t, f.origin)
	c := &projectionFixture{url: origin}
	web := c.registration(t, "demo", "object_id", map[string]string{"meta.next": "next_cursor", "meta.snap": "snapshot_ref"})
	var config []map[string]any
	requireDirectorySQL(t, json.Unmarshal([]byte(web), &config))
	roles, err := json.Marshal(config[0]["field_roles"])
	requireDirectorySQL(t, err)
	tool := fmt.Sprintf(`[{"scope":"demo","source_project":"producer","service":"audit","tool":"events","contract":"v1","input_schema":{"type":"object"},"output_schema":{"type":"object"},"field_roles":%s}]`, roles)
	bin.workDir = filepath.Dir(bin.binary)
	bin.infraURL, bin.httpSources, bin.gateway, bin.toolSources = origin, web, gw, tool
	return bin
}

func requirePublishedSDK(t *testing.T, binary string) {
	t.Helper()
	info, err := buildinfo.ReadFile(binary)
	requireDirectorySQL(t, err)
	for _, dep := range info.Deps {
		if dep.Path == "github.com/DADAFSAF/yxqdlkaf-sdk/mcp-sdk/go" && dep.Version != "" && dep.Sum != "" && dep.Replace == nil {
			return
		}
	}
	t.Fatal("waterd must link a published MCP SDK without a local replacement")
}

func toolDraft(n int) map[string]any {
	b := []catalog.HTTPBinding{mappedBinding("start", "order_no", "a"), mappedBinding("end", "order_no", "b")}
	for i := range b {
		b[i].Projection.Envelope["next_cursor"] = catalog.KeyPath{"meta", "next"}
		b[i].Projection.Envelope["snapshot_ref"] = catalog.KeyPath{"meta", "snap"}
		if i >= 2-n {
			b[i].Service = "audit"
			b[i].Path = "/mcp-tools/producer/events"
		}
	}
	return map[string]any{"revision": 0, "yaml": strings.Replace(contractYAML, "namespace: P", "namespace: demo", 1), "http": b, "elapsed": catalog.ElapsedSpec{Start: "start", End: "end", Unit: "us"}}
}

func TestGatewayRelease(t *testing.T) {
	withCatalog(t, func(t *testing.T, _ *sql.DB, store postgres.Store) {
		lab := new(gatewayLab)
		bin := lab.binary(t, store)
		window := contractWindow()
		window["object_id"] = "0007"
		var pub, root string
		bin.withServer(t, "", func(s listingServer) {
			draft := toolDraft(1)
			route := mallRoot + "/definitions/gateway/draft"
			lab.tag.Store(false)
			s.mallCall(t, route, draft, 422)
			lab.tag.Store(true)
			id := mallIdentifier(t, s.mallCall(t, route, draft, 200), "definition_id")
			root = mallRoot + "/definitions/" + id
			in := map[string]any{"request_id": "first", "revision": 1}
			lab.tag.Store(false)
			s.mallCall(t, root+"/publications", in, 422)
			lab.tag.Store(true)
			if lab.gw.Load() != 0 {
				t.Fatal("unexpected gateway call during configuration")
			}
			window["revision"] = 1
			checkMapped(t, s.mallCall(t, route+"/elapsed", window, 200), "10")
			delete(window, "revision")
			lab.mode.Store("write")
			before := lab.reads.Load()
			denied := s.mallCall(t, root+"/publications", in, 422)
			if denied["code"] != "mcp_contract_mismatch" || lab.reads.Load() != before {
				t.Fatal(denied)
			}
			lab.mode.Store("normal")
			pub = mallIdentifier(t, s.mallCall(t, root+"/publications", in, 201), "publication_id")
			lab.verifyFailures(t, s, window, pub)
			lab.verifyPairs(t, s, window)
			lab.verifyToolRollback(t, s, root, pub, window)
		})
		bin.withServer(t, "", func(s listingServer) {
			path := mallRoot + "/publications/" + pub + "/elapsed"
			lab.mode.Store("page")
			checkMapped(t, s.mallCall(t, path, window, 200), "20")
			lab.tag.Store(false)
			checkBlockedTool(t, s.mallCall(t, path, window, 200), "mcp_category_changed")
			lab.tag.Store(true)
			checkMapped(t, s.mallCall(t, path, window, 200), "20")
		})
		bin.toolSources = ""
		lab.mode.Store("normal")
		bin.withServer(t, "", func(s listingServer) {
			checkBlockedTool(t, s.mallCall(t, root+"/elapsed", window, 200), "mcp_tool_unavailable")
			window["revision"] = 1
			s.mallCall(t, mallRoot+"/definitions/combo0/draft/elapsed", window, 200)
			delete(window, "revision")
		})
		if lab.gw.Load() != lab.forwarded.Load() || lab.writes.Load() != 0 {
			t.Fatal("forwarding or write count mismatch")
		}
	})
}

func checkBlockedTool(t *testing.T, got map[string]any, reason string) {
	t.Helper()
	side := got["end"].(map[string]any)
	if got["elapsed_value"] != nil || side["adapter"] != "mcp" || side["reason"] != reason || got["start"].(map[string]any)["page"] == nil {
		t.Fatal(reason, got)
	}
}

func (f *gatewayLab) verifyFailures(t *testing.T, s listingServer, w map[string]any, pub string) {
	t.Helper()
	path := mallRoot + "/publications/" + pub
	for _, tc := range []struct {
		mode, reason string
		calls        int32
	}{
		{"normal", "", 1}, {"write", "mcp_contract_mismatch", 0}, {"disabled", "mcp_tool_unavailable", 0}, {"renamed", "mcp_tool_unavailable", 0},
		{"schema", "mcp_contract_mismatch", 0}, {"loop", "mcp_discovery_incomplete", 0}, {"denied", "mcp_access_denied", 0},
		{"failed", "mcp_tool_failed", 1}, {"args", "mcp_invalid_arguments", 1}, {"lost", "mcp_result_unknown", 1}, {"timeout", "source_timeout", 1}, {"protocol", "mcp_protocol_error", 1},
	} {
		f.mode.Store(tc.mode)
		lists, reads := f.lists.Load(), f.reads.Load()
		got := s.mallCall(t, path+"/elapsed", w, 200)
		if tc.reason != "" {
			checkBlockedTool(t, got, tc.reason)
		} else {
			checkMapped(t, got, "10")
		}
		if f.reads.Load() != reads+tc.calls || tc.mode != "denied" && f.lists.Load() != lists+2 {
			t.Fatal(tc, "unexpected tool count", f.lists.Load()-lists, f.reads.Load()-reads)
		}
	}
	f.mode.Store("missing")
	got := s.mallCall(t, path+"/elapsed", w, 200)
	checkBlockedTool(t, got, "mcp_result_unknown")
	if got["end"].(map[string]any)["pages_read"] != float64(1) {
		t.Fatal(got)
	}
	f.mode.Store("write")
	rejected := s.mallCall(t, path+"/observations/end", w, 502)
	drift, _ := rejected["drift"].(map[string]any)
	if rejected["code"] != "mcp_contract_mismatch" || drift["dataset"] != "end" || drift["metric"] != "observations" || drift["field"] != "annotations" {
		t.Fatal(rejected)
	}
	f.mode.Store("normal")
	s.mallCall(t, path+"/observations/end", w, 200)
}

func (f *gatewayLab) verifyPairs(t *testing.T, s listingServer, w map[string]any) {
	t.Helper()
	for n := 0; n <= 2; n++ {
		draft := toolDraft(n)

		// A new definition per protocol combination keeps the same published query intact.
		code := fmt.Sprintf("combo%d", n)
		draft["revision"] = 0
		route := mallRoot + "/definitions/" + code + "/draft"
		s.mallCall(t, route, draft, 200)
		w["revision"] = 1
		for _, tc := range []struct {
			mode, value, reason string
			pages               int32
		}{
			{"normal", "10", "", 1}, {"page", "20", "", 2}, {"changed", "", "page_snapshot_changed", 2},
			{"reverse", "", "ambiguous_observation", 1}, {"multiple", "", "ambiguous_observation", 1},
			{"withdraw", "", "missing_observation", 1}, {"empty", "", "missing_observation", 1},
			{"wrong", "", "source_failed", 1}, {"drift", "", "source_failed", 1},
		} {
			f.mode.Store(tc.mode)
			reads, plain, lookups := f.reads.Load(), f.plain.Load(), f.lookups.Load()
			got := s.mallCall(t, route+"/elapsed", w, 200)
			if tc.reason == "" {
				checkMapped(t, got, tc.value)
			} else if got["elapsed_value"] != nil || got["end"].(map[string]any)["reason"] != tc.reason {
				t.Fatal(n, tc, got)
			}
			if f.reads.Load()-reads != int32(n)*tc.pages || f.plain.Load()-plain != int32(2-n)*tc.pages || n > 0 && f.lookups.Load()-lookups != 1 {
				t.Fatal("wrong request counts", tc, n, got)
			}
		}
		delete(w, "revision")
	}
}

func (f *gatewayLab) verifyToolRollback(t *testing.T, s listingServer, root, pub string, w map[string]any) {
	t.Helper()
	f.mode.Store("normal")
	draft := toolDraft(0)
	draft["revision"] = 1
	s.mallCall(t, mallRoot+"/definitions/gateway/draft", draft, 200)
	next := s.mallCall(t, root+"/publications", map[string]any{"revision": 2, "expected_publication": pub, "request_id": "second"}, 201)
	rollback := map[string]any{"revision": 2, "expected_publication": next["publication_id"], "target_publication": pub, "request_id": "restore"}
	f.tag.Store(false)
	before := f.reads.Load()
	rejected := s.mallCall(t, root+"/rollback", rollback, 422)
	if rejected["code"] != "mcp_category_changed" {
		t.Fatal(rejected)
	}
	checkMapped(t, s.mallCall(t, root+"/elapsed", w, 200), "10")
	f.tag.Store(true)
	f.mode.Store("disabled")
	if got := s.mallCall(t, root+"/rollback", rollback, 422); got["code"] != "mcp_tool_unavailable" {
		t.Fatal(got)
	}
	f.mode.Store("normal")
	s.mallCall(t, root+"/rollback", rollback, 201)
	if f.reads.Load() != before {
		t.Fatal("rollback called a tool")
	}
	checkMapped(t, s.mallCall(t, root+"/elapsed", w, 200), "10")
	if f.reads.Load() != before+1 {
		t.Fatal("restored tool was not used")
	}
}
