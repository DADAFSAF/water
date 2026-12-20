package main

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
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
		if err != nil || got != op || strings.Contains(path, "{") {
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
	const result = `{"elapsed_us":null,"as_of_us":1796097600000000}`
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
