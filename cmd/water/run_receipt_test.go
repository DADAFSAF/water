package main

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestRunStartRejectsUnusableReceipt(t *testing.T) {
	for _, tc := range []struct {
		name     string
		status   int
		response string
	}{
		{"sync", 200, `{"run_id":"not-accepted"}`},
		{"missing", 202, `{}`},
		{"empty", 202, `{"run_id":""}`},
		{"invalid", 202, `{"run_id":"a/b"}`},
		{"unrelated", 202, `{"run_id":"valid","result":{}}`},
		{"trailing", 202, `{"run_id":"valid"}{}`},
		{"malformed", 202, `{"run_id":`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				calls.Add(1)
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.response)
			}))
			defer server.Close()
			var out bytes.Buffer
			err := execute([]string{"run", "start", "stable-key"}, server.URL, "fixture", strings.NewReader("{}"), &out, io.Discard)
			if err == nil || out.Len() != 0 || calls.Load() != 1 {
				t.Fatalf("error %v, stdout %q, calls %d", err, out.String(), calls.Load())
			}
		})
	}
}
