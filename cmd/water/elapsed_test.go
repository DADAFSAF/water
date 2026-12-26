package main

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCatalogPages(t *testing.T) {
	const base = "/v1/projects/P/elapsed-publications"
	for _, tc := range []struct{ args, want string }{
		{"catalog P", base},
		{"catalog P --limit 1", base + "?limit=1"},
		{"catalog P cursor", base + "?before=cursor"},
		{"catalog P a&b --limit 100", base + "?before=a%26b&limit=100"},
	} {
		op, path, err := resolve(strings.Fields(tc.args))
		if err != nil || op.input || op.method != "GET" || path != tc.want {
			t.Fatal(tc.args, path, err)
		}
	}
	for _, args := range []string{"catalog P --limit", "catalog P --limit 0", "catalog P --limit 101", "catalog P x --limit many", "catalog P x y", "query --mode current-elapsed P"} {
		if _, _, err := resolve(strings.Fields(args)); err == nil {
			t.Fatal("accepted", args)
		}
	}
}

func TestCurrentElapsedUsesDefinition(t *testing.T) {
	const request = `{"object_id":"A","start_us":0,"end_us":15,"as_of_us":0}`
	const body = `{"publication_id":"pub","object_id":"A","start_us":0,"end_us":15,"as_of_us":0,"elapsed_us":null,"elapsed_unit":"us","elapsed_value":null,"start":{},"end":{}}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		if err != nil || string(raw) != request || r.Method != "POST" || r.URL.Path != "/v1/projects/P/definitions/id/elapsed" {
			t.Error("wrong definition request")
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, body)
	}))
	defer srv.Close()
	var out bytes.Buffer
	err := execute(strings.Fields("query --mode current-elapsed P id"), srv.URL, "fixture", strings.NewReader(request), &out, io.Discard)
	if err != nil || out.String() != body {
		t.Fatal(err, out.String())
	}
}
