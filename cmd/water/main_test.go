package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"testing/iotest"
)

func TestCommandsFollowContract(t *testing.T) {
	for name, id := range commands {
		op, err := lookup(id)
		if err != nil {
			t.Fatal(name, err)
		}
		args := strings.Fields(name)
		for range strings.Count(op.path, "{") {
			args = append(args, "x")
		}
		got, path, err := resolve(args)
		if err != nil || !reflect.DeepEqual(got, op) || strings.Contains(path, "{") {
			t.Fatalf("%s: %s %v", name, path, err)
		}
	}
	for _, args := range []string{"query --mode unknown", "query --mode elapsed demo", "model publish .. abc", "model import a/b d", "run show .", "run show x y", "query --mode snapshot p x d extra"} {
		if _, _, err := resolve(strings.Fields(args)); err == nil {
			t.Fatal(args)
		}
	}
}

func TestElapsedPreservesJSON(t *testing.T) {
	const body = `{"object_id":"A","start_us":1796090400000001,"end_us":1796097600000000,"as_of_us":1796097600000000}`
	const result = `{"publication_id":"id","object_id":"A","start_us":1796090400000001,"end_us":1796097600000000,"elapsed_us":null,"as_of_us":1796097600000000,"elapsed_unit":"us","elapsed_value":null,"start":{},"end":{}}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		if err != nil || string(raw) != body || r.Method != "POST" || r.URL.Path != "/v1/projects/P/publications/id/elapsed" || r.Header.Get("Authorization") != "Bearer fixture" || r.Header.Get("Accept") != "application/json" {
			t.Error("unexpected request")
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Request-ID", "test")
		_, _ = io.WriteString(w, result)
	}))
	defer srv.Close()
	var out, log bytes.Buffer
	err := execute(strings.Fields("query --mode elapsed P id"), srv.URL, "fixture", strings.NewReader(body), &out, &log)
	if err != nil || out.String() != result || log.String() != "HTTP 200 request_id=test\n" {
		t.Fatal(err, out.String(), log.String())
	}
}

func TestNoCredentialRedirect(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/queries" {
			t.Error("followed redirect")
		}
		http.Redirect(w, r, "/other", http.StatusTemporaryRedirect)
	}))
	defer srv.Close()
	var out bytes.Buffer
	if err := execute([]string{"query"}, srv.URL, "fixture", strings.NewReader("{}"), &out, io.Discard); err == nil || out.Len() != 0 {
		t.Fatal("accepted redirect")
	}
	for _, base := range []string{"http://example.org", "https://secret@example.org", "https://example.org/?key=abc"} {
		if _, err := endpoint(base); err == nil {
			t.Fatal("accepted invalid endpoint")
		}
	}
}

func TestStartRequiresExplicitKey(t *testing.T) {
	for _, key := range []string{"", "a b", "a,b", strings.Repeat("a", 257)} {
		if _, _, err := taskKey([]string{"run", "start", key}); err == nil {
			t.Fatal("accepted invalid key")
		}
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Idempotency-Key") != "run-key" || r.Header.Get("Prefer") != "respond-async" || r.URL.Path != "/v1/tasks/evolution" {
			t.Error("missing async contract")
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(202)
		_, _ = io.WriteString(w, `{"run_id":"sample"}`)
	}))
	defer srv.Close()
	var out bytes.Buffer
	err := execute([]string{"run", "start", "run-key"}, srv.URL, "fixture", strings.NewReader("{}"), &out, io.Discard)
	if err != nil || out.String() != `{"run_id":"sample"}` {
		t.Fatal(err)
	}
}

func TestPublishedAnalysisCLI(t *testing.T) {
	const body = `{"object_id":"G","start_us":0,"end_us":10,"at_us":9,"as_of_us":20,"time_role":"finish"}`
	const result = `{"project_id":"P","publication_id":"pub","binding_id":"B","binding_digest":"digest","dataset":"events","service":"source","contract":"v1","report":{"steps":[{"value":"5/2"}]}}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		if err != nil || string(raw) != body || r.Method != "POST" || r.URL.Path != "/v1/projects/P/publications/pub/analysis/events" || r.Header.Get("Authorization") != "Bearer fixture" {
			t.Error("unexpected analysis request")
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, result)
	}))
	defer srv.Close()
	var out, log bytes.Buffer
	err := execute(strings.Fields("query --mode analysis P pub events"), srv.URL, "fixture", strings.NewReader(body), &out, &log)
	if err != nil || out.String() != result {
		t.Fatal(err, out.String(), log.String())
	}
}

func TestQueryRequiresCompleteContractResponse(t *testing.T) {
	const body = `{"origin":"caller","subject":{},"as_of":"2026-01-01T00:00:00Z","facts":[]}`
	for _, tc := range []struct {
		name, media, data string
		status            int
	}{
		{"missing facts", "application/json", `{"origin":"caller","subject":{},"as_of":"x"}`, 200},
		{"wrong facts type", "application/json", `{"origin":"caller","subject":{},"as_of":"x","facts":{}}`, 200},
		{"duplicate facts", "application/json", `{"origin":"caller","subject":{},"as_of":"x","facts":null,"facts":[]}`, 200},
		{"wrong status", "application/json", body, 202},
		{"wrong media", "application/jsonp", body, 200},
		{"empty", "application/json", "", 200},
		{"incomplete", "application/json", `{"value":`, 200},
		{"extra document", "application/json", body + body, 200},
		{"non object", "application/json", "null", 200},
		{"disconnected", "application/json", body, 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			attempts := atomic.Int32{}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if attempts.Add(1) == 1 {
					w.Header().Set("Content-Type", tc.media)
					if tc.name == "disconnected" {
						w.Header().Set("Content-Length", "999")
					}
					w.WriteHeader(tc.status)
					_, _ = io.WriteString(w, tc.data)
					return
				}
				w.Header().Set("Content-Type", "application/json; charset=utf-8")
				_, _ = io.WriteString(w, body)
			}))
			defer server.Close()
			var out bytes.Buffer
			query := func() error {
				return execute([]string{"query"}, server.URL, "fixture", strings.NewReader("{}"), &out, io.Discard)
			}
			if err := query(); err == nil || out.Len() != 0 || attempts.Load() != 1 {
				t.Fatalf("err=%v output=%q attempts=%d", err, out.String(), attempts.Load())
			}
			if err := query(); err != nil || out.String() != body || attempts.Load() != 2 {
				t.Fatalf("retry err=%v output=%q", err, out.String())
			}
		})
	}
}

func TestCLIObjectAndPublicationContract(t *testing.T) {
	for _, raw := range []string{"null", "[]", "{\"id\":\"\xff\"}"} {
		if err := attachJSON(&http.Request{}, strings.NewReader(raw)); err == nil {
			t.Fatalf("accepted invalid input %q", raw)
		}
	}
	for _, id := range []string{"publishProjectDraft", "rollbackDefinition"} {
		op, err := lookup(id)
		if err != nil || op.success != http.StatusCreated {
			t.Fatalf("operation %s: %+v, %v", id, op, err)
		}
	}
}

func TestCLIInterruptedRead(t *testing.T) {
	for _, cause := range []error{context.DeadlineExceeded, context.Canceled} {
		var out bytes.Buffer
		err := writeDocument(&out, io.MultiReader(strings.NewReader("{}"), iotest.ErrReader(cause)), nil)
		if !errors.Is(err, cause) || out.Len() != 0 {
			t.Fatalf("error=%v output=%q", err, out.String())
		}
	}
}

func TestPublicationLostReplyThenReadHistory(t *testing.T) {
	const root = "/v1/projects/P/definitions/D/"
	const history = `{"active_publication":"v2","items":[]}`
	var writes atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.Method + " " + r.URL.Path {
		case "POST " + root + "publications":
			writes.Add(1)
			w.Header().Set("Content-Length", "200")
			w.WriteHeader(http.StatusCreated)
			_, _ = io.WriteString(w, `{"publication_id":"v2"}`)
		case "GET " + root + "history":
			_, _ = io.WriteString(w, history)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	var out bytes.Buffer
	err := execute(strings.Fields("model publish P D"), server.URL, "fixture", strings.NewReader(`{"revision":2,"request_id":"fixture"}`), &out, io.Discard)
	if !errors.Is(err, io.ErrUnexpectedEOF) || out.Len() != 0 || writes.Load() != 1 {
		t.Fatalf("lost reply: %v, output=%q, writes=%d", err, out.String(), writes.Load())
	}
	err = execute(strings.Fields("model history P D"), server.URL, "fixture", nil, &out, io.Discard)
	if err != nil || out.String() != history || writes.Load() != 1 {
		t.Fatalf("history: %v, output=%q, writes=%d", err, out.String(), writes.Load())
	}
}
