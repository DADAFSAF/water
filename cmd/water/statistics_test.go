package main

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestStatisticsCommands(t *testing.T) {
	const current = "/v1/projects/P/definitions/d/counts/requests"
	const published = "/v1/projects/P/publications/v/counts/requests"
	const filters = `"module_id":"1","endpoint_id":"101","start_us":0,"end_us":10,"as_of_us":3`
	for _, tc := range []struct{ args, path, body string }{
		{"sql-results P d rows", "/v1/projects/P/definitions/d/sql-results/rows", `{"start_us":0,"end_us":10,"page":1,"page_size":20}`},
		{"current-observations P d logs", "/v1/projects/P/definitions/d/observations/logs", `{"object_id":"A","day":"yesterday","time_zone":"UTC","page_size":20}`},
		{"observations P v logs", "/v1/projects/P/publications/v/observations/logs", `{"object_id":"A","start_us":0,"end_us":10,"as_of_us":3}`},
		{"count P d requests", current, "{" + filters + "}"},
		{"details P d requests", current + "/details", "{" + filters + `,"page":2,"page_size":50}`},
		{"published-count P v requests", published, "{" + filters + "}"},
	} {
		t.Run(tc.args, func(t *testing.T) {
			const result = `{"publication_id":"v","dataset":"requests"}`
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				data, err := io.ReadAll(r.Body)
				if err != nil || r.Method != "POST" || r.URL.RequestURI() != tc.path || string(data) != tc.body || r.Header.Get("Content-Type") != "application/json" {
					t.Errorf("unexpected statistics request: %s %s %q", r.Method, r.URL.RequestURI(), data)
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, result)
			}))
			defer server.Close()
			var out bytes.Buffer
			err := execute(strings.Fields("query --mode "+tc.args), server.URL, "fixture", strings.NewReader(tc.body), &out, io.Discard)
			if err != nil || out.String() != result {
				t.Fatalf("statistics response %q: %v", out.String(), err)
			}
		})
	}
}

func TestStatisticsRejectedScope(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, `{"message":"directory record not found"}`)
	}))
	defer server.Close()
	for _, mode := range []string{"count", "details", "published-count"} {
		var out, diagnostic bytes.Buffer
		args := []string{"query", "--mode", mode, "P", "id", "requests"}
		err := execute(args, server.URL, "fixture", strings.NewReader(`{"endpoint_id":"999"}`), &out, &diagnostic)
		if err == nil || out.Len() != 0 || !strings.Contains(diagnostic.String(), "HTTP 404") {
			t.Errorf("%s accepted missing scope: %q %v", mode, out.String(), err)
		}
	}
}
