//go:build integration

package integration

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DADAFSAF/water/internal/storage/postgres"
)

type gatewayAudit struct {
	mu       sync.Mutex
	hops     map[string]map[string]string
	requests map[string]string
	reached  chan struct{}
	proceed  chan struct{}
	once     sync.Once
}

func (a *gatewayAudit) capture(r *http.Request, outer bool) string {
	if r.Method != http.MethodPost {
		return ""
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	_ = r.Body.Close()
	r.Body = io.NopCloser(bytes.NewReader(body))
	var q gatewayRPC
	if err != nil || json.Unmarshal(body, &q) != nil {
		return ""
	}
	hop := "forward"
	if outer {
		hop = "gateway"
		if id := q.Params.Meta.Agent.ID; id != "" {
			a.mu.Lock()
			if a.requests == nil {
				a.requests = make(map[string]string)
			}
			value := r.Header.Get("X-Request-ID")
			if previous, found := a.requests[id]; found && previous != value {
				value = "inconsistent"
			}
			a.requests[id] = value
			a.mu.Unlock()
		}
	}
	a.record(hop, q)
	return q.Method
}

func (a *gatewayAudit) record(hop string, q gatewayRPC) {
	if q.Method != "tools/list" && q.Method != "tools/call" {
		return
	}
	id := q.Params.Meta.Agent.ID
	step := "list:" + q.Params.Cursor + " "
	if q.Method == "tools/call" {
		step = "call:" + q.Params.Name + ":" + q.Params.Arguments.Cursor + " "
	}
	a.mu.Lock()
	if a.hops[id] == nil {
		a.hops[id] = map[string]string{}
	}
	a.hops[id][hop] += step
	a.mu.Unlock()
	if hop == "target" && q.Params.Arguments.Cursor == "p2" {
		a.once.Do(func() { close(a.reached); <-a.proceed })
	}
}

func (a *gatewayAudit) verifyCorrelation(t *testing.T, id, line string) {
	t.Helper()
	if request := a.requests[id]; request == "" || !strings.Contains(line, "http_request_id="+request+" ") {
		t.Fatal("missing Water request correlation", id)
	}
	if !strings.Contains(line, "source_project=producer service=audit tool=events contract=v1") {
		t.Fatal("missing source context")
	}
}

func (a *gatewayAudit) verify(t *testing.T, log string) {
	t.Helper()
	a.mu.Lock()
	defer a.mu.Unlock()
	seen := map[string]bool{}
	var reads, checks, skipped, failed int
	for _, line := range strings.Split(log, "\n") {
		if !strings.Contains(line, "water MCP read") {
			continue
		}
		_, rest, ok := strings.Cut(line, "call_id=")
		id, _, _ := strings.Cut(rest, " ")
		hops := a.hops[id]
		if !ok || id == "" || seen[id] || hops == nil || hops["gateway"] != hops["forward"] {
			t.Fatal("missing or reused ID", id, hops)
		}
		seen[id] = true
		a.verifyCorrelation(t, id, line)
		if hops["gateway"] == "list: " && hops["target"] == "" && strings.Contains(line, "status=mcp_disconnected") {
			failed++
			continue
		}
		if hops["gateway"] != hops["target"] {
			t.Fatal("target does not match gateway", hops)
		}
		const pages = "list: list:next "
		switch {
		case strings.Contains(line, "operation=check") && hops["target"] == pages:
			checks++
		case strings.Contains(line, "status=mcp_contract_mismatch") && hops["target"] == pages:
			skipped++
		case strings.Contains(line, "operation=read") && strings.Contains(line, "status=ok") && (hops["target"] == pages+"call:events: " || hops["target"] == pages+"call:events:p2 "):
			reads++
		default:
			t.Fatal("unexpected discovery or dispatch", id, hops)
		}
	}
	if len(a.hops) != len(seen) || reads != 4 || checks != 2 || skipped != 1 || failed != 1 {
		t.Fatal("unmatched attempts", len(a.hops), len(seen), reads, checks, skipped, failed)
	}
	for _, s := range []string{"local-reader", "object_id", "order_no"} {
		if strings.Contains(log, s) {
			t.Fatal("credential or payload in log")
		}
	}
}

func TestGatewayTraceRecovery(t *testing.T) {
	withCatalog(t, func(t *testing.T, _ *sql.DB, store postgres.Store) {
		a := &gatewayAudit{hops: map[string]map[string]string{}, reached: make(chan struct{}), proceed: make(chan struct{})}
		lab := &gatewayLab{audit: a}
		bin := lab.binary(t, store)
		var logs bytes.Buffer
		bin.stderr = &logs
		w := contractWindow()
		w["object_id"] = "0007"
		var pub, root string
		const draft = mallRoot + "/definitions/trace/draft"
		bin.withServer(t, "", func(s listingServer) {
			id := mallIdentifier(t, s.mallCall(t, draft, toolDraft(1), 200), "definition_id")
			root = mallRoot + "/definitions/" + id
			pub = mallIdentifier(t, s.mallCall(t, root+"/publications", map[string]any{"revision": 1, "request_id": "first"}, 201), "publication_id")
			lab.mode.Store("optional")
			checkMapped(t, s.mallCall(t, root+"/elapsed", w, 200), "10")
			lab.mode.Store("required")
			got := s.mallCall(t, root+"/elapsed", w, 200)
			checkBlockedTool(t, got, "mcp_contract_mismatch")
			issue, _ := got["end"].(map[string]any)["drift"].(map[string]any)
			if issue["field"] != "input_schema" || issue["actual"] != "changed_required" || issue["dataset"] != "end" {
				t.Fatal(issue)
			}
			verifyToolHistory(t, s, root+"/history/"+pub)
			lab.mode.Store("forward-off")
			checkBlockedTool(t, s.mallCall(t, root+"/elapsed", w, 200), "mcp_disconnected")
			lab.mode.Store("page")
			a.switchMidRead(t, s, root, draft, pub, w)
		})
		bin.withServer(t, "", func(s listingServer) {
			lab.mode.Store("normal")
			before := lab.reads.Load()
			checkMapped(t, s.mallCall(t, root+"/elapsed", w, 200), "10")
			if lab.reads.Load() != before {
				t.Fatal("active HTTP binding changed after restart")
			}
			checkMapped(t, s.mallCall(t, mallRoot+"/publications/"+pub+"/elapsed", w, 200), "10")
		})
		if lab.writes.Load() != 0 || lab.reads.Load() != 4 {
			t.Fatal("unexpected tool calls", lab.reads.Load())
		}
		a.verify(t, logs.String())
	})
}

func verifyToolHistory(t *testing.T, s listingServer, path string) {
	t.Helper()
	issue := toolHistoryIssue(t, s, path)
	if issue["code"] != "mcp_contract_mismatch" || issue["field"] != "input_schema" || issue["dataset"] != "end" {
		t.Fatal(issue)
	}
}

func toolHistoryIssue(t *testing.T, s listingServer, path string) map[string]any {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, s.base+path, nil)
	requireDirectorySQL(t, err)
	req.Header.Set("Authorization", "Bearer "+s.token)
	resp, err := s.client.Do(req)
	requireDirectorySQL(t, err)
	defer closeListingResponse(t, resp.Body)
	var view map[string]any
	requireDirectorySQL(t, json.NewDecoder(resp.Body).Decode(&view))
	issue, _ := view["compatibility_issue"].(map[string]any)
	if resp.StatusCode != 200 || issue == nil {
		t.Fatal(view)
	}
	return issue
}

func (a *gatewayAudit) switchMidRead(t *testing.T, s listingServer, root, draft, pub string, w map[string]any) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	unblock := sync.OnceFunc(func() { close(a.proceed) })
	defer unblock()
	data, err := json.Marshal(w)
	requireDirectorySQL(t, err)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.base+root+"/elapsed", bytes.NewReader(data))
	requireDirectorySQL(t, err)
	req.Header.Set("Authorization", "Bearer "+s.token)
	req.Header.Set("Content-Type", "application/json")
	done := make(chan error, 1)
	var got map[string]any
	go func() {
		resp, err := s.client.Do(req)
		if err == nil {
			err = json.NewDecoder(resp.Body).Decode(&got)
			_ = resp.Body.Close()
		}
		done <- err
	}()
	select {
	case <-a.reached:
	case err := <-done:
		t.Fatal("missing page two", err, got)
	case <-time.After(5 * time.Second):
		t.Fatal("page two timed out")
	}
	next := toolDraft(0)
	next["revision"] = 1
	s.mallCall(t, draft, next, 200)
	s.mallCall(t, root+"/publications", map[string]any{"revision": 2, "expected_publication": pub, "request_id": "next"}, 201)
	unblock()
	requireDirectorySQL(t, <-done)
	checkMapped(t, got, "20")
	if got["end"].(map[string]any)["adapter"] != "mcp" || got["publication_id"] != pub {
		t.Fatal("mixed publications", got)
	}
}
