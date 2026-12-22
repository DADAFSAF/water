package main

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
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
		{"duplicate", 202, `{"run_id":"first","run_id":"other"}`},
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

func TestRunReadVerifiesReceiptBeforeOutput(t *testing.T) {
	result, err := os.ReadFile("../../doc/external/evolution-response.json")
	if err != nil {
		t.Fatal(err)
	}
	success := func(old, replacement string) string {
		return `{"run_id":"r1","state":"succeeded","result":` + strings.Replace(string(result), old, replacement, 1) + "}"
	}
	for _, tc := range []struct {
		name, action string
		status       int
		body         string
		valid        bool
	}{
		{"success after cancel", "cancel", 200, `{"run_id":"r1","state":"succeeded","result":` + string(result) + "}", true},
		{"missing digest", "show", 200, success(`"result_digest"`, `"other"`), false},
		{"invalid digest", "cancel", 200, success("sha256:", "sha256:X"), false},
		{"empty algorithm", "show", 200, success(`"algorithm_version":`, `"algorithm_version":"","other":`), false},
		{"missing transition", "show", 200, success(`"applied": [`, `"applied": [null,`), false},
		{"invalid exclusion", "cancel", 200, success(`"excluded": []`, `"excluded": [{}]`), false},
		{"at exclusive end", "show", 200, success(`"occurred_at_us": 20`, `"occurred_at_us": 30`), false},
		{"after cutoff", "show", 200, success(`"available_at_us": 40`, `"available_at_us": 41`), false},
		{"partial track", "show", 200, success(`"axis":`, `"coverage":{"initial_state":"A","complete":false,"evidence_ref":"source"},"axis":`), true},
		{"partial duration", "show", 200, success(`"axis":`, `"coverage":{"initial_state":"A","complete":false,"evidence_ref":"source"},"closed_intervals":[{"start_us":0,"end_us":20,"duration_us":20}],"axis":`), false},
		{"wrong duration", "show", 200, success(`"axis":`, `"coverage":{"initial_state":"A","complete":true,"evidence_ref":"source"},"closed_intervals":[{"start_us":0,"end_us":20,"duration_us":21}],"axis":`), false},
		{"missing coverage flag", "show", 200, success(`"axis":`, `"coverage":{"initial_state":"A","evidence_ref":"source"},"axis":`), false},
		{"unconfirmed duration", "show", 200, success(`"axis":`, `"closed_intervals":[{"start_us":0,"end_us":20,"duration_us":20}],"axis":`), false},
		{"confirmed duration", "show", 200, success(`"axis":`, `"coverage":{"initial_state":"A","complete":true,"evidence_ref":"source"},"closed_intervals":[{"start_us":0,"end_us":20,"duration_us":20}],"axis":`), true},
		{"invalid problem IDs", "show", 200, `{"run_id":"r1","state":"failed","problem":{"code":"invalid_input","ids":[null]}}`, false},
		{"running", "show", 200, `{"run_id":"r1","state":"running"}`, true},
		{"cancelled", "cancel", 200, `{"run_id":"r1","state":"cancelled"}`, true},
		{"failed", "show", 200, `{"run_id":"r1","state":"failed","problem":{"code":"invalid_input"}}`, true},
		{"wrong task", "show", 200, `{"run_id":"r2","state":"running"}`, false},
		{"wrong status", "cancel", 202, `{"run_id":"r1","state":"cancelled"}`, false},
		{"invalid state", "show", 200, `{"run_id":"r1","state":"done"}`, false},
		{"no error", "show", 200, `{"run_id":"r1","state":"failed"}`, false},
		{"no result", "show", 200, `{"run_id":"r1","state":"succeeded","result":{}}`, false},
		{"late result", "cancel", 200, `{"run_id":"r1","state":"cancelled","result":{}}`, false},
		{"stray error", "show", 200, `{"run_id":"r1","state":"timed_out","problem":{"code":"x"}}`, false},
		{"duplicate", "show", 200, `{"run_id":"other","run_id":"r1","state":"running"}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			}))
			defer server.Close()
			var out bytes.Buffer
			err := execute([]string{"run", tc.action, "r1"}, server.URL, "token", nil, &out, io.Discard)
			if (err == nil) != tc.valid || (tc.valid && out.String() != tc.body) || (!tc.valid && out.Len() != 0) {
				t.Fatalf("error=%v output=%s", err, out.String())
			}
		})
	}
}

func TestInvalidRunIDRejectedBeforeRequest(t *testing.T) {
	for _, id := range []string{"a b", "a,b", strings.Repeat("a", 129)} {
		for _, action := range []string{"show", "cancel"} {
			if _, _, err := resolve([]string{"run", action, id}); err == nil {
				t.Errorf("accepted %s %q", action, id)
			}
		}
	}
}
