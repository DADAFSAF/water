package elasticsearch

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/DADAFSAF/water/internal/source"
)

func TestDirectoryEvidenceUsesSourceFields(t *testing.T) {
	r := Reader{fields: fields{Module: "module", Endpoint: "endpoint", EndpointName: "observed"}}
	for _, test := range []struct{ raw, wantName string }{
		{`{"module":[17],"endpoint":["101"],"observed":["提交订单"]}`, "提交订单"},
		{`{"module":[17],"endpoint":["101"]}`, ""},
	} {
		var h hit
		if err := json.Unmarshal([]byte(test.raw), &h.Fields); err != nil {
			t.Fatal(err)
		}
		var row source.Record
		if err := r.directoryFields(h, &row); err != nil || row.ModuleID != "17" || row.EndpointID != "101" || row.EndpointName != test.wantName || row.SourceModuleID == nil || string(*row.SourceModuleID) != "17" || row.SourceEndpointID == nil || string(*row.SourceEndpointID) != `"101"` {
			t.Fatal(row, err)
		}
	}
}

func TestDirectoryEvidenceAcrossPages(t *testing.T) {
	server := httptest.NewServer(directoryHits(t))
	defer server.Close()
	registry, err := NewRegistry(fmt.Sprintf(`[{"scope":"P","source_ref":"es","resource_ref":"logs","version":"1","url":%q,"live_paging":true,"index":"logs"}]`, server.URL))
	if err != nil {
		t.Fatal(err)
	}
	b := mappedLogs("project")
	b.Fields["module_id"], b.Fields["endpoint_id"], b.Fields["endpoint_name"] = "parent", "route", "observed"
	reader, err := registry.Resolve("P", b)
	if err != nil {
		t.Fatal(err)
	}
	q := source.Query{ObjectID: "R", StartUS: 0, EndUS: 5, AsOfUS: 3, Limit: 2}
	first, err := reader.Read(t.Context(), q)
	if err != nil || first.Next == "" || len(first.Items) != 2 {
		t.Fatal(first, err)
	}
	q.Cursor = first.Next
	second, err := reader.Read(t.Context(), q)
	if err != nil || second.Next != "" || len(second.Items) != 1 {
		t.Fatal(second, err)
	}
	rows := append(first.Items, second.Items...)
	for i, want := range [][4]string{{"a", "10", "101", "旧名称"}, {"b", "11", "102", "旧名称"}, {"c", "10", "101", ""}} {
		row := rows[i]
		if [4]string{row.ID, row.ModuleID, row.EndpointID, row.EndpointName} != want {
			t.Fatalf("unexpected directory evidence on row %d: %+v", i, row)
		}
	}
}

func directoryHits(t *testing.T) http.HandlerFunc {
	t.Helper()
	return func(w http.ResponseWriter, r *http.Request) {
		var body search
		if json.NewDecoder(r.Body).Decode(&body) != nil || body.Size != 3 {
			t.Error("unexpected search shape")
			return
		}
		for _, column := range []string{"parent", "route", "observed"} {
			if !slices.Contains(body.Fields, column) {
				t.Errorf("missing directory column %s", column)
			}
		}
		ids := []string{"a", "b", "c"}
		if len(body.After) > 0 {
			if len(body.After) != 2 || body.After[1] != "b" {
				t.Error("unexpected search position")
			}
			ids = ids[2:]
		}
		var hits []map[string]any
		for _, id := range ids {
			fields := map[string]any{
				"project": []string{"P"}, "object": []string{"R"}, "row": []string{id},
				"at": []int{1}, "visible": []int{2}, "rev": []int{1},
				"parent": []int{10}, "route": []int{101},
			}
			if id != "c" {
				fields["observed"] = []string{"旧名称"}
			}
			if id == "b" {
				fields["parent"] = []int{11}
				fields["route"] = []string{"102"}
			}
			hits = append(hits, map[string]any{"fields": fields, "sort": []any{1, id}})
		}
		if err := json.NewEncoder(w).Encode(map[string]any{"timed_out": false, "_shards": map[string]int{"failed": 0}, "hits": map[string]any{"hits": hits}}); err != nil {
			t.Error(err)
		}
	}
}
