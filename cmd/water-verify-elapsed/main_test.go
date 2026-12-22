package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const publication = "04646209-0359-470e-bc1c-089ba36734ee"
const pinnedCase = `{"cases":[{"name":"source-v1","query":{"object_id":"x","start_us":0,"end_us":10,"as_of_us":10},
 "elapsed_unit":"us","elapsed_us":7,
 "start":{"dataset":"begin","service":"start_reader","contract":"v1","record":{"record_id":"s","revision":1,"occurred_at_us":1,"available_at_us":2}},
 "end":{"dataset":"finish","service":"end_reader","contract":"v2",
 "binding_id":"627e6553-d860-49c1-90ab-82b65da34212","binding_digest":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
 "record":{"record_id":"r","revision":2,"occurred_at_us":8,"available_at_us":9,"module_id":"3","endpoint_id":"9007199254740993"}}}]}`

const selectedRow = `{"object_id":"x","record_id":"r","revision":2,"occurred_at_us":8,"available_at_us":9,"module_id":"3","endpoint_id":"9007199254740993"}`
const publishedResult = `{"publication_id":"` + publication + `","object_id":"x","start_us":0,"end_us":10,"as_of_us":10,
 "elapsed_unit":"us","elapsed_us":7,"elapsed_value":"7",
 "start":{"dataset":"begin","service":"start_reader","contract":"v1","binding_id":"a","binding_digest":"b",
 "page":{"object_id":"x","existence":"present","coverage":{"complete":true},"items":[{"object_id":"x","record_id":"s","revision":1,"occurred_at_us":1,"available_at_us":2}]}},
 "end":{"dataset":"finish","service":"end_reader","contract":"v2",
 "binding_id":"627e6553-d860-49c1-90ab-82b65da34212","binding_digest":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
 "page":{"object_id":"x","existence":"present","coverage":{"complete":true},"items":[` + selectedRow + `]}}}`

func TestVerifyPublishedSource(t *testing.T) {
	t.Setenv("WATER_TOKEN", strings.Repeat("q", 32))
	file := filepath.Join(t.TempDir(), "expected.json")
	if err := os.WriteFile(file, []byte(pinnedCase), 0600); err != nil {
		t.Fatal(err)
	}
	wrong := strings.Replace(selectedRow, "9007199254740993", "9007199254740992", 1)
	for _, tc := range []struct{ name, from, to, reason string }{
		{"match", "", "", ""},
		{"service", "start_reader", "different", "start evidence: service"},
		{"contract", "v2", "v1", "end evidence: contract"},
		{"binding", "627e6553", "127e6553", "end evidence: binding ID"},
		{"digest", "aaaaaaaa", "bbbbbbbb", "end evidence: binding digest"},
		{"module", `"module_id":"3"`, `"module_id":"4"`, "end evidence: module ID"},
		{"endpoint", selectedRow, wrong, "end evidence: endpoint ID"},
		{"missing endpoint", `,"endpoint_id":"9007199254740993"`, "", "end evidence: endpoint ID"},
		{"mixed repeat", selectedRow, selectedRow + "," + wrong, "end evidence: endpoint ID"},
		{"reversed repeat", selectedRow, wrong + "," + selectedRow, "end evidence: endpoint ID"},
		{"duplicate", selectedRow, selectedRow + "," + selectedRow, ""},
		{"earlier revision", selectedRow, strings.Replace(wrong, `"revision":2`, `"revision":1`, 1) + "," + selectedRow, ""},
		{"withdrawn member", selectedRow, strings.Replace(wrong, `"record_id":"r"`, `"record_id":"old","retracted":true`, 1) + "," + selectedRow, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if r.Method != "POST" || r.URL.Path != "/v1/projects/P/publications/"+publication+"/elapsed" {
					t.Error("unexpected request")
				}
				body, err := io.ReadAll(r.Body)
				if err != nil || strings.Contains(string(body), "binding") || strings.Contains(string(body), "endpoint_id") {
					t.Error("expected evidence sent to source")
				}
				_, _ = io.WriteString(w, strings.Replace(publishedResult, tc.from, tc.to, 1))
			}))
			defer srv.Close()
			err := run(srv.URL, "P", publication, file, 1, time.Second)
			if calls.Load() != 1 || (tc.reason == "") != (err == nil) || err != nil && !strings.Contains(err.Error(), tc.reason) {
				t.Fatalf("requests=%d expected difference=%q got=%v", calls.Load(), tc.reason, err)
			}
		})
	}
}

func TestSourceManifestRejectedBeforeRead(t *testing.T) {
	t.Setenv("WATER_TOKEN", strings.Repeat("q", 32))
	file := filepath.Join(t.TempDir(), "expected.json")
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	for _, tc := range []struct{ old, value string }{
		{"start_reader", "/wrong/service"}, {"v2", ".."}, {"627e6553", "not-uuid"}, {"aaaaaaaa", "nohash"},
		{"9007199254740993", "0"}, {"9007199254740993", "9223372036854775808"},
		{`"module_id":"3"`, `"module_id":"03"`},
	} {
		data := strings.Replace(pinnedCase, tc.old, tc.value, 1)
		if err := os.WriteFile(file, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		err := run(srv.URL, "P", publication, file, 1, time.Second)
		if err == nil || !strings.Contains(err.Error(), "invalid acceptance case") || calls.Load() != 0 {
			t.Fatalf("invalid %q: calls=%d error=%v", tc.value, calls.Load(), err)
		}
	}
}

func TestReplayPublishedEvidence(t *testing.T) {
	t.Setenv("WATER_TOKEN", strings.Repeat("q", 32))
	file := filepath.Join(t.TempDir(), "expected.json")
	if err := os.WriteFile(file, []byte(pinnedCase), 0600); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		result := publishedResult
		if calls.Add(1) == 3 {
			result = strings.Replace(result, "aaaaaaaa", "bbbbbbbb", 1)
		}
		_, _ = io.WriteString(w, result)
	}))
	defer srv.Close()
	for _, bad := range []struct {
		rounds int
		pause  time.Duration
	}{{0, time.Second}, {1001, time.Second}, {2, 0}, {2, 2 * time.Minute}} {
		if err := run(srv.URL, "P", publication, file, bad.rounds, bad.pause); err == nil || calls.Load() != 0 {
			t.Fatal("invalid replay contacted server")
		}
	}
	start := time.Now()
	err := run(srv.URL, "P", publication, file, 5, 100*time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), "binding digest") || !strings.Contains(err.Error(), "round 3") || calls.Load() != 3 || time.Since(start) < 200*time.Millisecond {
		t.Fatalf("expected paced stop on third response, calls=%d err=%v", calls.Load(), err)
	}
}
