//go:build integration

package integration

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"

	"github.com/DADAFSAF/water/internal/catalog"
	"github.com/DADAFSAF/water/internal/source/httpobs"
	"github.com/DADAFSAF/water/internal/storage/postgres"
	"github.com/DADAFSAF/water/internal/transport"
	"github.com/DADAFSAF/water/internal/workflow"
)

func operationRouter(t *testing.T, store postgres.Store, origin string, members, analysis, states bool) datasetHTTP {
	t.Helper()
	web, err := httpobs.NewRegistry(fmt.Sprintf(`[{"scope":"P","service":"svc","url":"%[1]s/events","contract":"v1","snapshots":"history","member_sums":%[2]t,"analysis":%[3]t},{"scope":"P","service":"svc","url":"%[1]s/states","contract":"v1","analysis":%[4]t}]`, origin, members, analysis, states))
	requireDirectorySQL(t, err)
	d := transport.Directory{Store: store, ObservationSources: web, ProjectExists: func(context.Context, string) (bool, error) { return true, nil }}
	requireDirectorySQL(t, d.ConfigureSources())
	store.ValidateSources = d.ValidateRegistrations
	d.Bindings = store
	return adapterHTTP(d, store)
}

func operationServer(t *testing.T, calls *atomic.Int32) *httptest.Server {
	t.Helper()
	raw, err := os.ReadFile("../../testdata/lifecycle/member-sum.json")
	requireDirectorySQL(t, err)
	var sample map[string]any
	requireDirectorySQL(t, json.Unmarshal(raw, &sample))
	sample["project_id"], sample["dataset"], sample["contract"] = "P", "primary", "v1"
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		switch r.URL.Query().Get("view") {
		case "members":
			_ = json.NewEncoder(w).Encode(sample)
		case "":
			_, _ = fmt.Fprint(w, `{"object_id":"x","existence":"present","coverage":{"complete":true},"items":[]}`)
		default:
			t.Error("unexpected operation reached the source")
			w.WriteHeader(500)
		}
	}))
}

func TestDeclaredCapabilityIsolation(t *testing.T) {
	withCatalog(t, func(t *testing.T, _ *sql.DB, store postgres.Store) {
		var calls atomic.Int32
		server := operationServer(t, &calls)
		defer server.Close()
		main := catalog.HTTPBinding{Dataset: "primary", Service: "svc", Path: "/events", Contract: "v1", MemberSum: &catalog.MemberSumSpec{Measure: "quantity", Unit: "件"}, Analysis: &workflow.Plan{Roles: []string{"finish"}, StateSources: []string{"other"}, Steps: []workflow.Step{{ID: "s", Op: "state", Property: "status", Kind: "text", Type: "label", Authority: "other"}, {ID: "users", Op: "distinct"}}}}
		bindings := []catalog.HTTPBinding{main, {Dataset: "other", Service: "svc", Path: "/states", Contract: "v1"}}
		draft := map[string]any{"revision": 0, "yaml": contractYAML, "http": bindings}
		const save = contractRoot + "definitions/ops/draft"
		for _, tc := range []struct {
			members, analysis, states bool
			op, field                 string
		}{
			{false, true, true, "member_sum", "member_sum"},
			{true, false, true, "analysis", "analysis"},
			{true, true, false, "analysis", "analysis.state_sources"},
		} {
			h := operationRouter(t, store, server.URL, tc.members, tc.analysis, tc.states)
			meta := h.call(t, adapterToken, "POST", contractRoot+"source-capabilities", map[string]any{"http": bindings}, 200)
			ops := contractOperations(t, meta, "primary")
			assertDeclaredMatrix(t, ops, tc.members, tc.analysis && tc.states)
			rejected := h.call(t, adapterToken, "POST", save, draft, 422)
			if rejected["dataset"] != "primary" || rejected["field"] != tc.field || rejected["code"] != ops[tc.op].(map[string]any)["code"] {
				t.Fatal(rejected, ops)
			}
		}
		full := operationRouter(t, store, server.URL, true, true, true)
		id := full.call(t, adapterToken, "POST", save, draft, 200)["definition_id"].(string)
		publish := contractRoot + "definitions/" + id + "/publications"
		release := map[string]any{"revision": 1, "request_id": "ops-release"}
		limited := operationRouter(t, store, server.URL, false, true, true)
		limited.call(t, adapterToken, "POST", publish, release, 422)
		pub := full.call(t, adapterToken, "POST", publish, release, 201)["publication_id"].(string)
		base := contractRoot + "publications/" + pub + "/"
		meta := map[string]any{"datasets": []string{"primary"}}
		check := func(h datasetHTTP, members bool) {
			rows := h.call(t, adapterToken, "POST", base+"source-capabilities", meta, 200)
			assertDeclaredMatrix(t, contractOperations(t, rows, "primary"), members, true)
		}
		check(limited, false)
		body := map[string]any{"group_id": "G", "membership_at_us": 10, "sample_at_us": 20, "as_of_us": 30}
		blocked := limited.call(t, adapterToken, "POST", base+"member-sums/primary", body, 503)
		if blocked["code"] != "source_unconfigured" || calls.Load() != 0 {
			t.Fatal(blocked, calls.Load())
		}
		got := limited.call(t, adapterToken, "POST", base+"observations/primary", contractWindow(), 200)
		if got["publication_id"] != pub || got["page"] == nil || calls.Load() != 1 {
			t.Fatal(got, calls.Load())
		}
		onlyMembers := operationRouter(t, store, server.URL, true, false, true)
		rows := onlyMembers.call(t, adapterToken, "POST", base+"source-capabilities", meta, 200)
		assertDeclaredMatrix(t, contractOperations(t, rows, "primary"), true, false)
		result := onlyMembers.call(t, adapterToken, "POST", base+"member-sums/primary", body, 200)
		if result["total"] != "8" || result["publication_id"] != pub {
			t.Fatal(result)
		}
		check(full, true)
		if calls.Load() != 2 {
			t.Fatal("capability recovery read business records")
		}
	})
}

func assertDeclaredMatrix(t *testing.T, ops map[string]any, members, analysis bool) {
	t.Helper()
	for op, expected := range map[string]bool{"observations": true, "snapshot": true, "history": true, "elapsed": true, "member_sum": members, "analysis": analysis, "aggregate": false} {
		if ops[op].(map[string]any)["supported"] != expected {
			t.Fatal(op, ops)
		}
	}
}
