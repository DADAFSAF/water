package elasticsearch

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/DADAFSAF/water/internal/catalog"
	"github.com/DADAFSAF/water/internal/source"
)

func mappedLogs(field string) catalog.DatasetBinding {
	return catalog.DatasetBinding{Dataset: "events", Adapter: "elasticsearch", Source: "es", Resource: "logs", DatasetMapping: catalog.DatasetMapping{Version: "1", Fields: map[string]string{
		"project_id": field, "object_id": "object", "record_id": "row", "occurred_at_us": "at", "available_at_us": "visible", "revision": "rev",
	}}}
}

func TestSharedIndexPages(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var body search
		if json.NewDecoder(r.Body).Decode(&body) != nil || body.Size != 2 {
			t.Error("invalid page")
			return
		}
		raw, _ := json.Marshal(body.Query)
		name := ""
		for _, v := range []string{"svc-p", "svc-q"} {
			if strings.Contains(string(raw), `"term":{"service.name":"`+v+`"}`) {
				name += v
			}
		}
		if name != "svc-p" && name != "svc-q" {
			t.Error(string(raw))
			return
		}
		ids := []string{name + "1", name + "2"}
		if len(body.After) > 0 {
			if len(body.After) != 2 || body.After[1] != ids[0] {
				t.Error(body.After)
			}
			ids = ids[1:]
		}
		writeLogs(t, w, name, ids)
	}))
	defer server.Close()
	raw := fmt.Sprintf(`[{"scope":"P","source_ref":"es","resource_ref":"logs","version":"1","url":%q,"live_paging":true,"index":"logs","project_field":"service.name","project_value":"svc-p"},
 {"scope":"Q","source_ref":"es","resource_ref":"logs","version":"1","url":%q,"live_paging":true,"index":"logs","project_field":"service.name","project_value":"svc-q"}]`, server.URL, server.URL)
	registry, err := NewRegistry(raw)
	if err != nil {
		t.Fatal(err)
	}
	checkAmbiguousService(t, raw, server.URL)
	if _, err := registry.Resolve("P", mappedLogs("other")); err == nil {
		t.Fatal("project field changed")
	}
	var cursor string
	for _, project := range []string{"P", "Q"} {
		reader, err := registry.Resolve(project, mappedLogs("service.name"))
		if err != nil {
			t.Fatal(err)
		}
		q := source.Query{ObjectID: "same", EndUS: 10, AsOfUS: 5, Limit: 1}
		if project == "Q" {
			q.Cursor = cursor
			if _, err := reader.Read(t.Context(), q); err == nil {
				t.Fatal("reused another project's cursor")
			}
			q.Cursor = ""
		}
		cursor = checkLogPages(t, reader, q, "svc-"+strings.ToLower(project))
	}
	if calls.Load() != 4 {
		t.Fatal(calls.Load())
	}
}

func checkAmbiguousService(t *testing.T, raw, origin string) {
	t.Helper()
	ambiguous := strings.Replace(raw, "svc-q", "svc-p", 1)
	third := fmt.Sprintf(`,{"scope":"R","source_ref":"es","resource_ref":"logs","version":"1","url":%q,"live_paging":true,"index":"logs","project_field":"service.name","project_value":"svc-r"}]`, origin)
	registry, err := NewRegistry(strings.TrimSuffix(ambiguous, "]") + third)
	if err != nil {
		t.Fatal(err)
	}
	for _, scope := range []string{"P", "Q"} {
		if _, err := registry.Resolve(scope, mappedLogs("service.name")); !errors.Is(err, catalog.ErrProjectMapping) {
			t.Fatal("ambiguous mapping", err)
		}
	}
	if _, err := registry.Resolve("R", mappedLogs("service.name")); err != nil {
		t.Fatal(err)
	}
}

func checkLogPages(t *testing.T, reader source.ObservationReader, q source.Query, name string) string {
	t.Helper()
	first, err := reader.Read(t.Context(), q)
	if err != nil || first.Next == "" || len(first.Items) != 1 || first.Items[0].ID != name+"1" {
		t.Fatal(first, err)
	}
	q.Cursor = first.Next
	second, err := reader.Read(t.Context(), q)
	if err != nil || second.Next != "" || len(second.Items) != 1 || second.Items[0].ID != name+"2" {
		t.Fatal(second, err)
	}
	return first.Next
}

func writeLogs(t *testing.T, w http.ResponseWriter, name string, ids []string) {
	t.Helper()
	hits := []map[string]any{}
	for _, id := range ids {
		fields := map[string]any{"object": []string{"same"}, "row": []string{id}, "at": []int{1}, "visible": []int{2}, "rev": []int{1}}
		if name != "" {
			fields["service.name"] = []string{name}
		}
		hits = append(hits, map[string]any{"sort": []any{1, id}, "fields": fields})
	}
	if err := json.NewEncoder(w).Encode(map[string]any{"timed_out": false, "_shards": map[string]int{"failed": 0}, "hits": map[string]any{"hits": hits}}); err != nil {
		t.Error(err)
	}
}

func TestDedicatedIndex(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body search
		if json.NewDecoder(r.Body).Decode(&body) != nil || strings.Contains(fmt.Sprint(body), catalog.DedicatedScope) {
			t.Error("sent virtual field")
		}
		writeLogs(t, w, "", []string{"one"})
	}))
	defer server.Close()
	entry := fmt.Sprintf(`{"scope":"P","source_ref":"es","resource_ref":"logs","version":"1","url":%q,"live_paging":true,"index":"single","dedicated":true}`, server.URL)
	if _, err := NewRegistry("[" + entry + "," + strings.Replace(entry, `"P"`, `"Q"`, 1) + "]"); err == nil {
		t.Fatal("duplicate ownership")
	}
	registry, err := NewRegistry("[" + entry + "]")
	if err != nil {
		t.Fatal(err)
	}
	reader, err := registry.Resolve("P", mappedLogs(catalog.DedicatedScope))
	if err != nil {
		t.Fatal(err)
	}
	result, err := reader.Read(t.Context(), source.Query{ObjectID: "same", EndUS: 10, AsOfUS: 5, Limit: 1})
	if err != nil || len(result.Items) != 1 {
		t.Fatal(result, err)
	}
}
