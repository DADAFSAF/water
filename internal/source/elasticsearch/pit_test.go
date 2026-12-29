package elasticsearch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/DADAFSAF/water/internal/source"
)

type pitFixture struct {
	replaced         atomic.Bool
	opens, closes    atomic.Int32
	expired, changed atomic.Bool
}

func (f *pitFixture) handler(t *testing.T) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "POST /logs/_pit":
			f.opens.Add(1)
			_, _ = w.Write([]byte(`{"id":"opened"}`))
		case "DELETE /_pit":
			var closeID map[string]string
			if json.NewDecoder(r.Body).Decode(&closeID) != nil || closeID["id"] != "updated" {
				t.Error("wrong PIT closed", closeID)
			}
			f.closes.Add(1)
			w.WriteHeader(200)
		case "POST /_search":
			f.search(t, w, r)
		default:
			t.Error("unexpected ES route", r.URL)
			w.WriteHeader(400)
		}
	}
}

func (f *pitFixture) search(t *testing.T, w http.ResponseWriter, r *http.Request) {
	var body struct {
		PIT   map[string]string   `json:"pit"`
		After []any               `json:"search_after"`
		Query json.RawMessage     `json:"query"`
		Sort  []map[string]string `json:"sort"`
		Aggs  json.RawMessage     `json:"aggs"`
	}
	if json.NewDecoder(r.Body).Decode(&body) != nil || !strings.Contains(string(body.Query), `"lte":3`) || len(body.Sort) != 3 || body.Sort[2]["_shard_doc"] != "asc" {
		t.Error("bad snapshot request", body)
	}
	rows := []any{pitRow("a", 1, 5), pitRow("a", 2, 6)}
	if len(body.After) == 0 {
		if body.PIT["id"] != "opened" || !strings.Contains(string(body.Aggs), "visible") {
			t.Error("missing snapshot or progress")
		}
		if f.changed.Load() {
			rows = []any{pitRow("0", 1, 7), pitRow("a", 3, 6)}
		}
	} else {
		if fmt.Sprint(body.After) != "[1 a 5]" || body.PIT["id"] != "updated" {
			t.Error("wrong position", body.After, body.PIT)
		}
		if f.expired.Load() {
			w.WriteHeader(404)
			return
		}
		rows = rows[1:]
		if f.replaced.Load() {
			rows[0] = pitRow("a", 3, 6)
		}
	}
	if err := json.NewEncoder(w).Encode(map[string]any{"pit_id": "updated", "timed_out": false, "_shards": map[string]int{"failed": 0}, "hits": map[string]any{"hits": rows}, "aggregations": map[string]any{"progress": map[string]float64{"value": 2}}}); err != nil {
		t.Error(err)
	}
}

func pitRow(id string, revision, tie int) any {
	return map[string]any{"fields": map[string]any{"project": []string{"P"}, "row": []string{id}, "object": []string{"R"}, "rev": []int{revision}, "at": []int{1}, "visible": []int{2}}, "sort": []any{1, id, tie}}
}

func TestPreviewTimeoutClosesOpenedPIT(t *testing.T) {
	var opens, searches, closes atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "POST /logs/_pit":
			opens.Add(1)
			_, _ = fmt.Fprint(w, `{"id":"opened"}`)
		case "POST /_search":
			searches.Add(1)
			http.Error(w, "private", http.StatusGatewayTimeout)
		case "DELETE /_pit":
			var body map[string]string
			if json.NewDecoder(r.Body).Decode(&body) != nil || body["id"] != "opened" {
				t.Error("closed wrong snapshot", body)
			}
			closes.Add(1)
			w.WriteHeader(200)
		default:
			t.Error(r.URL)
			w.WriteHeader(400)
		}
	}))
	t.Cleanup(server.Close)
	reg, err := NewRegistry(fmt.Sprintf(`[{"scope":"P","source_ref":"es","resource_ref":"logs","version":"1","url":%q,"index":"logs"}]`, server.URL))
	if err != nil {
		t.Fatal(err)
	}
	reader, err := reg.Resolve("P", mappedLogs("project"))
	if err != nil {
		t.Fatal(err)
	}
	page, err := reader.Read(t.Context(), source.Query{SinglePage: true, ObjectID: "R", EndUS: 5, AsOfUS: 3, Limit: 1})
	if !errors.Is(err, context.DeadlineExceeded) || strings.Contains(err.Error(), "private") ||
		page.Next != "" || opens.Load() != 1 || searches.Load() != 1 || closes.Load() != 1 || len(reader.(Reader).pit.entries) != 0 {
		t.Fatal(page, err, opens.Load(), searches.Load(), closes.Load())
	}
}

func TestOnePagePreviewReleasesPIT(t *testing.T) {
	f := new(pitFixture)
	server := httptest.NewServer(f.handler(t))
	t.Cleanup(server.Close)
	reg, err := NewRegistry(fmt.Sprintf(`[{"scope":"P","source_ref":"es","resource_ref":"logs","version":"1","url":%q,"index":"logs"}]`, server.URL))
	if err != nil {
		t.Fatal(err)
	}
	reader, err := reg.Resolve("P", mappedLogs("project"))
	if err != nil {
		t.Fatal(err)
	}
	q := source.Query{SinglePage: true, ObjectID: "R", EndUS: 5, AsOfUS: 3, Limit: 1}
	page, err := reader.Read(t.Context(), q)
	if err != nil || len(page.Items) != 1 || page.Next == "" || f.opens.Load() != 1 || f.closes.Load() != 1 || len(reader.(Reader).pit.entries) != 0 {
		t.Fatal(page, err, f.opens.Load(), f.closes.Load())
	}
}

func TestPITVisibilityAndExpiry(t *testing.T) {
	for _, outcome := range []string{"success", "expired", "replaced"} {
		f := new(pitFixture)
		server := httptest.NewServer(f.handler(t))
		t.Cleanup(server.Close)
		config := fmt.Sprintf(`[{"scope":"P","source_ref":"es","resource_ref":"logs","version":"1","url":%q,"index":"logs"}]`, server.URL)
		reg, err := NewRegistry(config)
		if err != nil {
			t.Fatal(err)
		}
		reader, err := reg.Resolve("P", mappedLogs("project"))
		if err != nil {
			t.Fatal(err)
		}
		q := source.Query{BindingScope: "V1/B", ObjectID: "R", EndUS: 5, AsOfUS: 3, RefreshVisibility: true, Limit: 1}
		first, err := reader.Read(t.Context(), q)
		if err != nil || first.Next == "" || first.Snapshot == "" || first.Items[0].Revision != 1 {
			t.Fatal(first, err)
		}
		f.changed.Store(true)
		f.expired.Store(outcome == "expired")
		f.replaced.Store(outcome == "replaced")
		q.Cursor, q.AsOfUS = first.Next, 9
		rejectWrongScope(t, reader, q)
		rejectFreshInstance(t, config, q)
		second, err := reader.Read(t.Context(), q)
		if outcome != "success" {
			if !errors.Is(err, source.ErrInvalidCursor) {
				t.Fatal(err)
			}
		} else if err != nil || second.Next != "" || second.Items[0].Revision != 2 || second.Snapshot != first.Snapshot || *second.SnapshotAsOf != 3 || *second.ObservedMax != 2 || *second.Coverage.Complete {
			t.Fatal(second, err)
		}
		if _, err = reader.Read(t.Context(), q); !errors.Is(err, source.ErrInvalidCursor) || f.opens.Load() != 1 || f.closes.Load() != 1 {
			t.Fatal("cursor reused or leaked", err)
		}
	}
}

func rejectWrongScope(t *testing.T, reader source.ObservationReader, q source.Query) {
	t.Helper()
	for _, change := range []func(*source.Query){
		func(v *source.Query) { v.BindingScope = "V2/B" },
		func(v *source.Query) { v.EndUS++ },
		func(v *source.Query) { v.Limit++ },
		func(v *source.Query) { v.RefreshVisibility = false },
	} {
		wrong := q
		change(&wrong)
		if _, err := reader.Read(t.Context(), wrong); !errors.Is(err, source.ErrInvalidCursor) {
			t.Fatal(err)
		}
	}
}

func rejectFreshInstance(t *testing.T, config string, q source.Query) {
	t.Helper()
	fresh, err := NewRegistry(config)
	if err != nil {
		t.Fatal(err)
	}
	reader, err := fresh.Resolve("P", mappedLogs("project"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = reader.Read(t.Context(), q); !errors.Is(err, source.ErrInvalidCursor) {
		t.Fatalf("fresh registry accepted a cursor from another process: %v", err)
	}
}

func TestPITConcurrentResumeIsIsolated(t *testing.T) {
	f := new(pitFixture)
	server := httptest.NewServer(f.handler(t))
	defer server.Close()
	config := fmt.Sprintf(`[{"scope":"P","source_ref":"es","resource_ref":"logs","version":"1","url":%q,"index":"logs"}]`, server.URL)
	reg, err := NewRegistry(config)
	if err != nil {
		t.Fatal(err)
	}
	reader, err := reg.Resolve("P", mappedLogs("project"))
	if err != nil {
		t.Fatal(err)
	}
	q := source.Query{BindingScope: "V1/B", ObjectID: "R", EndUS: 5, AsOfUS: 3, RefreshVisibility: true, Limit: 1}
	first, err := reader.Read(t.Context(), q)
	if err != nil {
		t.Fatal(err)
	}
	*first.ObservedMax = 0
	q.Cursor = first.Next
	f.changed.Store(true)
	results := make(chan error, 2)
	for range 2 {
		go func() {
			p, err := reader.Read(t.Context(), q)
			if err == nil && (p.ObservedMax == nil || *p.ObservedMax != 2) {
				err = errors.New("lost progress")
			}
			results <- err
		}()
	}
	x, y := <-results, <-results
	if x != nil {
		x, y = y, x
	}
	if x != nil || !errors.Is(y, source.ErrInvalidCursor) || f.closes.Load() != 1 {
		t.Fatal(x, y, f.closes.Load())
	}
}

func TestAmbiguousSearchResponse(t *testing.T) {
	const valid = `{"timed_out":false,"_shards":{"failed":0},"hits":{"hits":[]}}`
	for _, tc := range []struct{ key, replacement string }{
		{`"timed_out":false`, `"timed_out":true,"timed_out":false`},
		{`"failed":0`, `"failed":1,"FAILED":0`},
		{`"hits":[]`, `"hits":[{}],"hi\u0074s":[]`},
	} {
		if _, err := decodeSearch(strings.NewReader(strings.Replace(valid, tc.key, tc.replacement, 1))); err == nil {
			t.Errorf("accepted ambiguous %s", tc.key)
		}
	}
	if _, err := decodeSearch(strings.NewReader(valid)); err != nil {
		t.Fatal(err)
	}
}

func TestAmbiguousPITDoesNotStartSearch(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != "/logs/_pit" {
			t.Errorf("used unverified PIT: %s", r.URL.Path)
			w.WriteHeader(400)
			return
		}
		_, _ = w.Write([]byte(`{"id":"old","ID":"new"}`))
	}))
	defer server.Close()
	reg, err := NewRegistry(fmt.Sprintf(`[{"scope":"P","source_ref":"es","resource_ref":"logs","version":"1","url":%q,"index":"logs"}]`, server.URL))
	if err != nil {
		t.Fatal(err)
	}
	reader, err := reg.Resolve("P", mappedLogs("project"))
	if err != nil {
		t.Fatal(err)
	}
	q := source.Query{BindingScope: "V1/B", ObjectID: "R", EndUS: 5, AsOfUS: 3, RefreshVisibility: true, Limit: 1}
	if _, err := reader.Read(t.Context(), q); err == nil || calls.Load() != 1 {
		t.Fatalf("err=%v calls=%d", err, calls.Load())
	}
}
