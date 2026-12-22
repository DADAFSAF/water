package transport

import (
	"bytes"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/DADAFSAF/water/internal/adapter/yi"
	"github.com/DADAFSAF/water/internal/task"
)

func TestRunOwnership(t *testing.T) {
	t.Parallel()
	clients := []Client{
		{Name: "owner", Scope: "demo", Evolution: true, Token: strings.Repeat("a", 32)},
		{Name: "other", Scope: "demo", Evolution: true, Token: strings.Repeat("b", 32)},
		{Name: "read", Scope: "demo", Queries: true, Token: strings.Repeat("c", 32)},
	}
	runs, err := task.NewRunner(task.Limits{Workers: 1, Entries: 1, PayloadBytes: 1 << 16, Retention: time.Minute}, RunAccess(nil, clients, nil), yi.ApplyContext)
	if err != nil {
		t.Fatal(err)
	}
	defer runs.Close()
	h := RunRoutes(missing{t}, nil, clients, yi.ApplyContext, nil, runs)
	body, err := os.ReadFile("../../testdata/lifecycle/evolution.json")
	if err != nil {
		t.Fatal(err)
	}
	submit := func(key string, status int) string {
		t.Helper()
		req := httptest.NewRequest("POST", "/v1/tasks/evolution", bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+clients[0].Token)
		req.Header.Set("Prefer", "respond-async")
		if key != "" {
			req.Header.Set("Idempotency-Key", key)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("got %d want %d", w.Code, status)
		}
		return w.Header().Get("Location")
	}
	submit("", 400)
	path := submit("same", 202)
	submit("new", 429)
	if path == "" || submit("same", 202) != path {
		t.Fatal("missing or unstable receipt")
	}
	for _, tc := range []struct {
		token  string
		status int
	}{{"invalid", 401}, {clients[2].Token, 403}, {clients[1].Token, 404}, {clients[0].Token, 200}} {
		for method, url := range map[string]string{"GET": path, "POST": path + "/cancel"} {
			req := httptest.NewRequest(method, url, nil)
			req.Header.Set("Authorization", "Bearer "+tc.token)
			w := httptest.NewRecorder()
			h.ServeHTTP(w, req)
			if w.Code != tc.status || w.Header().Get("Cache-Control") != "no-store" {
				t.Fatal(w.Code, w.Body.String())
			}
			if tc.status != 200 && strings.Contains(w.Body.String(), "run_id") {
				t.Fatal("leaked run")
			}
		}
	}
}

func TestAsyncHeaders(t *testing.T) {
	t.Parallel()
	for _, key := range []string{" ", "a b", "comma,key", strings.Repeat("x", 257)} {
		req := httptest.NewRequest("POST", "/v1/tasks/evolution", nil)
		req.Header.Set("Prefer", "respond-async")
		req.Header.Set("Idempotency-Key", key)
		if _, ok := asyncKey(req); ok {
			t.Fatal("accepted invalid key")
		}
	}
	req := httptest.NewRequest("POST", "/v1/tasks/evolution", nil)
	req.Header.Add("Idempotency-Key", "x")
	if _, ok := asyncKey(req); ok {
		t.Fatal("missing preference")
	}
	req.Header.Set("Prefer", "respond-async")
	req.Header.Add("Idempotency-Key", "x")
	if _, ok := asyncKey(req); ok {
		t.Fatal("duplicate key")
	}
}

func TestEvolutionInvalidEvidenceDoesNotReserveKey(t *testing.T) {
	clients := []Client{{Name: "owner", Scope: "demo", Token: strings.Repeat("x", 32), Evolution: true}}
	runs, err := task.NewRunner(task.Limits{Workers: 1, Entries: 1, PayloadBytes: 1 << 16, Retention: time.Minute}, RunAccess(nil, clients, nil), yi.ApplyContext)
	if err != nil {
		t.Fatal(err)
	}
	defer runs.Close()
	h := RunRoutes(missing{t}, nil, clients, yi.ApplyContext, nil, runs)
	raw, err := os.ReadFile("../../testdata/lifecycle/evolution.json")
	if err != nil {
		t.Fatal(err)
	}
	send := func(body string, async bool) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "/v1/tasks/evolution", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+clients[0].Token)
		if async {
			req.Header.Set("Prefer", "respond-async")
			req.Header.Set("Idempotency-Key", "corrected")
		}
		out := httptest.NewRecorder()
		h.ServeHTTP(out, req)
		return out
	}
	withFields := func(fields string) string {
		return strings.Replace(string(raw), `"id":"return"`, fields+`,"id":"return"`, 1)
	}
	for _, body := range []string{
		withFields(`"retracted":null`),
		withFields(`"order_scope":null,"position":null`),
		withFields(`"position":null`),
		withFields(`"order_scope":""`),
		withFields(`"order_scope":"source"`),
		withFields(`"position":0`),
		strings.Replace(string(raw), `"initial_state": "A"`, `"initial_state": null`, 1),
	} {
		for _, async := range []bool{false, true} {
			out := send(body, async)
			if out.Code != 400 || out.Header().Get("Location") != "" {
				t.Errorf("invalid evidence async=%t: status=%d receipt=%q", async, out.Code, out.Header().Get("Location"))
			}
		}
	}
	valid := withFields(`"retracted":false,"order_scope":"source","position":0`)
	if out := send(valid, false); out.Code != 200 || !strings.Contains(out.Body.String(), `"position":0`) {
		t.Fatal(out.Code, out.Body.String())
	}
	first := send(valid, true)
	retry := send(valid, true)
	if first.Code != 202 || retry.Code != 202 || first.Header().Get("Location") == "" || first.Header().Get("Location") != retry.Header().Get("Location") {
		t.Fatalf("valid request did not reuse its receipt: %d %d", first.Code, retry.Code)
	}
}
