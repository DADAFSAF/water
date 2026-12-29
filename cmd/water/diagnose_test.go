package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDiagnoseObservation(t *testing.T) {
	for _, tc := range []struct {
		mode  string
		calls int
	}{{"unready", 1}, {"unsupported", 2}, {"unavailable", 3}, {"mismatch", 3}, {"ok", 3}} {
		t.Run(tc.mode, func(t *testing.T) {
			calls := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				w.Header().Set("X-Request-ID", "probe")
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/readyz":
					if r.Method != "GET" || r.Header.Get("Authorization") != "" {
						t.Error("unexpected ready request")
					}
					if tc.mode == "unready" {
						w.WriteHeader(503)
					}
				case "/v1/projects/P/publications/V/source-capabilities":
					supported := "true"
					if tc.mode == "unsupported" {
						supported = "false"
					}
					_, _ = w.Write([]byte(`{"project_id":"P","publication_id":"V","items":[{"dataset":"events","binding_id":"b","binding_digest":"d","operations":{"observations":{"supported":` + supported + `,"code":"unsupported"}}}]}`))
				case "/v1/projects/P/publications/V/observations/events":
					if tc.mode == "unavailable" {
						http.Error(w, "private", http.StatusServiceUnavailable)
						return
					}
					digest := "d"
					if tc.mode == "mismatch" {
						digest = "other"
					}
					_, _ = w.Write([]byte(`{"publication_id":"V","binding_id":"b","binding_digest":"` + digest + `","dataset":"events","service":"s","contract":"v","page":{"object_id":"private","items":[],"coverage":{"complete":false}}}`))
				default:
					t.Error(r.URL.Path)
					w.WriteHeader(404)
				}
			}))
			defer srv.Close()
			var out, diag strings.Builder
			err := execute([]string{"diagnose", "P", "V", "events"}, srv.URL, "testtoken", strings.NewReader(`{"object_id":"private","start_us":0,"end_us":2,"as_of_us":3}`), &out, &diag)
			if (err == nil) != (tc.mode == "ok") || calls != tc.calls || strings.Contains(out.String()+diag.String(), "private") || strings.Count(diag.String(), "request_id=probe") != tc.calls {
				t.Fatal(err, out.String(), diag.String(), calls)
			}
			if err == nil && !strings.Contains(out.String(), `"coverage_complete":false`) {
				t.Fatal(out.String())
			}
		})
	}
}
