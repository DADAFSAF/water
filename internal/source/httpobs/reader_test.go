package httpobs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type example struct {
	ID      string          `json:"object_id"`
	StartUS int64           `json:"start_us"`
	EndUS   int64           `json:"end_us"`
	Cutoff  int64           `json:"as_of_us"`
	Start   json.RawMessage `json:"start"`
	End     json.RawMessage `json:"end"`
	Seconds *int64          `json:"expected_seconds"`
}

func readSample(t *testing.T, name string) example {
	t.Helper()
	data, err := os.ReadFile("../../../testdata/httpobs/" + name + ".json")
	if err != nil {
		t.Fatal(err)
	}
	var x example
	if err := json.Unmarshal(data, &x); err != nil {
		t.Fatal(err)
	}
	return x
}

func readerFor(t *testing.T, address string, authority bool) *Reader {
	t.Helper()
	r, err := New(address, authority, nil)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestTwoSources(t *testing.T) {
	for _, name := range []string{"complete", "missing-end"} {
		t.Run(name, func(t *testing.T) {
			x := readSample(t, name)
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				args := r.URL.Query()
				if r.Method != "GET" || args.Get("object_id") != x.ID || args.Get("limit") != "10" ||
					args.Get("start_us") != fmt.Sprint(x.StartUS) || args.Get("end_us") != fmt.Sprint(x.EndUS) ||
					args.Get("as_of_us") != fmt.Sprint(x.Cutoff) {
					t.Error("unexpected request")
				}
				switch r.URL.Path {
				case "/start":
					_, _ = w.Write(x.Start)
				case "/end":
					_, _ = w.Write(x.End)
				default:
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			q := Query{ObjectID: x.ID, StartUS: x.StartUS, EndUS: x.EndUS, AsOfUS: x.Cutoff, Limit: 10}
			start, err := readerFor(t, server.URL+"/start", false).Read(t.Context(), q)
			if err != nil || len(start.Items) != 1 {
				t.Fatalf("start: %+v %v", start, err)
			}
			end, err := readerFor(t, server.URL+"/end", false).Read(t.Context(), q)
			if err != nil || end.Existence != "present" || calls.Load() != 2 {
				t.Fatalf("end: %+v %v", end, err)
			}
			if x.Seconds == nil {
				if len(end.Items) != 0 || !*end.Coverage.Complete {
					t.Fatal("expected complete coverage without end event")
				}
				return
			}
			if len(end.Items) != 1 || *end.Items[0].Occurred-*start.Items[0].Occurred != *x.Seconds*1000000 {
				t.Fatal("evidence disagrees with hand-calculated interval")
			}
		})
	}
}

func TestUpstreamTimeoutStatus(t *testing.T) {
	for _, status := range []int{408, 504, 503} {
		var calls atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			http.Error(w, "private", status)
		}))
		t.Cleanup(server.Close)
		reader := readerFor(t, server.URL+"/events", true)
		page, err := reader.Read(t.Context(), Query{ObjectID: "R", EndUS: 5, Limit: 1})
		if err == nil || errors.Is(err, context.DeadlineExceeded) != (status != 503) ||
			strings.Contains(err.Error(), "private") || page.Existence != "" || calls.Load() != 1 {
			t.Fatal(status, err, page, calls.Load())
		}
	}
}

func TestSourceFailures(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		switch r.URL.Path {
		case "/redirect":
			http.Redirect(w, r, "/other", http.StatusFound)
		case "/slow":
			<-r.Context().Done()
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	q := Query{ObjectID: "x&y", EndUS: 100, Limit: 1}
	for _, path := range []string{"/redirect", "/missing", "/slow"} {
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		page, err := readerFor(t, server.URL+path, true).Read(ctx, q)
		cancel()
		if err == nil || page.Existence != "" {
			t.Fatal("failure interpreted as evidence", path)
		}
		if path == "/slow" && !errors.Is(err, context.DeadlineExceeded) {
			t.Fatal(err)
		}
	}
	if calls.Load() != 3 {
		t.Fatal("followed redirect or retried")
	}
}

func TestWithdrawalPresence(t *testing.T) {
	var page Page
	raw := `{"items":[{},{"retracted":false},{"retracted":true}]}`
	if err := decodeObservation(strings.NewReader(raw), &page); err != nil {
		t.Fatal(err)
	}
	rows := page.Items
	if len(rows) != 3 || !rows[0].RetractionUnknown || rows[1].RetractionUnknown || rows[1].Retracted || !rows[2].Retracted {
		t.Fatal(rows)
	}
}

func TestPageContract(t *testing.T) {
	q := Query{ObjectID: "x", StartUS: 1, EndUS: 5, AsOfUS: 6, Limit: 1}
	const empty = `{"object_id":"x","existence":"unknown","coverage":{"complete":true},"items":[]}`
	absent := strings.Replace(empty, "unknown", "absent", 1)
	const row = `{"object_id":"x","record_id":"a","revision":1,"occurred_at_us":1,"available_at_us":6,"retracted":false}`
	full := strings.Replace(empty, "[]", "["+row+"]", 1)
	for _, tc := range []struct {
		name, body    string
		authority, ok bool
	}{
		{"unknown", empty, false, true}, {"authority", absent, true, true}, {"not authority", absent, false, false},
		{"cutoff inclusive", full, false, true}, {"end exclusive", strings.Replace(full, "us\":1", "us\":5", 1), false, false},
		{"future", strings.Replace(full, "us\":6", "us\":7", 1), false, false},
		{"other object", strings.Replace(full, `"x","record_id"`, `"y","record_id"`, 1), false, false},
		{"missing clock", strings.Replace(full, `"available_at_us":6,`, "", 1), false, false},
		{"partial", strings.Replace(empty, "true", `false,"reason":"gap"`, 1), false, true},
		{"unknown coverage", strings.Replace(empty, "true", "null", 1), false, false},
		{"trailing", full + empty, false, false}, {"oversize", empty + strings.Repeat(" ", maxPageBytes), false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var page Page
			err := decodeObservation(strings.NewReader(tc.body), &page)
			if err == nil {
				err = page.Validate(q, tc.authority)
			}
			if (err == nil) != tc.ok {
				t.Fatalf("expected success %v, got %v", tc.ok, err)
			}
		})
	}
}

func TestObservationSnapshotClocks(t *testing.T) {
	for _, tc := range []struct {
		meta  string
		valid bool
	}{
		{"", true},
		{`,"snapshot_ref":"S"`, true},
		{`,"snapshot_ref":"S","snapshot_as_of_us":3,"observed_max_available_us":2`, true},
		{`,"snapshot_ref":"S","snapshot_as_of_us":4,"observed_max_available_us":2`, false},
		{`,"snapshot_ref":"S","snapshot_as_of_us":3,"observed_max_available_us":1`, false},
		{`,"snapshot_ref":"S","snapshot_as_of_us":3,"observed_max_available_us":4`, false},
		{`,"snapshot_ref":"S","snapshot_as_of_us":3`, false},
		{`,"observed_max_available_us":2`, false},
		{`,"snapshot_as_of_us":3,"observed_max_available_us":2`, false},
	} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = fmt.Fprintf(w, `{"object_id":"A","existence":"present","coverage":{"complete":true},"items":[{"object_id":"A","record_id":"x","revision":1,"occurred_at_us":0,"available_at_us":2}]%s}`, tc.meta)
		}))
		_, err := readerFor(t, server.URL+"/page", false).Read(t.Context(), Query{ObjectID: "A", EndUS: 1, AsOfUS: 3, Limit: 1})
		server.Close()
		if (err == nil) != tc.valid {
			t.Errorf("%s: %v", tc.meta, err)
		}
	}
}
