//go:build integration

package integration

import (
	"database/sql"
	"fmt"
	"os"
	"testing"

	"github.com/DADAFSAF/water/internal/catalog"
	"github.com/DADAFSAF/water/internal/storage/postgres"
)

func TestGatewaySourceIsolation(t *testing.T) {
	withCatalog(t, func(t *testing.T, _ *sql.DB, store postgres.Store) {
		withListingSource(t, store, listingSource.verifyGatewayIsolation)
	})
}

func (f listingSource) verifyGatewayIsolation(t *testing.T, store postgres.Store) {
	lab := new(gatewayLab)
	es := new(sourceRestartProbe)
	bin := lab.binary(t, store)
	bin.sourceDSN = os.Getenv("WATER_TEST_DSN") + " search_path=" + f.schema + " role=" + f.role
	bin.analytics = fmt.Sprintf(`[{"scope":"demo","source_ref":"pg","resource_ref":"fixture","version":"v1","schema":%q,"relation":"listing_log"}]`, f.schema)
	bin.esSources = fmt.Sprintf(`[{"scope":"demo","source_ref":"es","resource_ref":"attempts","version":"v1","index":"attempts","project_field":"project","project_value":"P","live_paging":true,"url":%q}]`, es.serve(t))
	window := contractWindow()
	window["object_id"] = "0007"
	var root, pub, independent string
	var first sourceIdentity
	bin.withServer(t, "", func(s listingServer) {
		independent = publishIndependent(t, s)
		first = readIndependent(t, s, independent)
		draft := toolDraft(1)
		path := mallRoot + "/definitions/isolation/draft"
		root = mallRoot + "/definitions/" + mallIdentifier(t, s.mallCall(t, path, draft, 200), "definition_id")
		pub = mallIdentifier(t, s.mallCall(t, root+"/publications", map[string]any{"revision": 1, "request_id": "initial"}, 201), "publication_id")
		checkMapped(t, s.mallCall(t, root+"/elapsed", window, 200), "10")
		draft["revision"] = 1
		s.mallCall(t, path, draft, 200)
	})
	before := lab.gw.Load()
	disabled := bin
	disabled.toolSources = ""
	next := map[string]any{"revision": 2, "request_id": "republish", "expected_publication": pub}
	disabled.withServer(t, "", func(s listingServer) {
		issue := toolHistoryIssue(t, s, root+"/history/"+pub)
		if issue["code"] != "mcp_tool_unavailable" || issue["dataset"] != "end" {
			t.Error(issue)
		}
		if got := s.mallCall(t, root+"/publications", next, 422); got["code"] != "mcp_tool_unavailable" {
			t.Error(got)
		}
		checkBlockedTool(t, s.mallCall(t, root+"/elapsed", window, 200), "mcp_tool_unavailable")
		if readIndependent(t, s, independent) != first || lab.gw.Load() != before {
			t.Fatal("disabled MCP changed an independent binding or contacted the gateway")
		}
	})
	bin.withServer(t, "", func(s listingServer) {
		lab.tag.Store(false)
		issue := toolHistoryIssue(t, s, root+"/history/"+pub)
		if issue["code"] != "mcp_category_changed" || issue["dataset"] != "end" || lab.gw.Load() != before {
			t.Fatal(issue)
		}
		lab.tag.Store(true)
		lab.mode.Store("disabled")
		checkBlockedTool(t, s.mallCall(t, root+"/elapsed", window, 200), "mcp_tool_unavailable")
		lab.mode.Store("normal")
		checkMapped(t, s.mallCall(t, root+"/elapsed", window, 200), "10")
		s.mallCall(t, root+"/publications", next, 201)
		if readIndependent(t, s, independent) != first || lab.reads.Load() != 2 || lab.writes.Load() != 0 {
			t.Fatal("unexpected binding or tool dispatch after restart")
		}
	})
	es.counts(t, 0, 3)
}

func publishIndependent(t *testing.T, s listingServer) string {
	t.Helper()
	es := attemptDataset()
	es.Dataset = "events"
	pg := catalog.DatasetBinding{Dataset: "requests", Adapter: "postgres", Source: "pg", Resource: "fixture",
		DatasetMapping: catalog.DatasetMapping{Version: "v1", Fields: map[string]string{"project_id": "project", "occurred_at_us": "happened", "available_at_us": "visible"}}}
	form := map[string]any{"yaml": toolDraft(0)["yaml"], "revision": 0, "datasets": []catalog.DatasetBinding{pg, es}}
	id := mallIdentifier(t, s.mallCall(t, sourceDraftPath, form, 200), "definition_id")
	reply := s.mallCall(t, mallRoot+"/definitions/"+id+"/publications", map[string]any{"revision": 1, "request_id": "independent"}, 201)
	return mallIdentifier(t, reply, "publication_id")
}

func readIndependent(t *testing.T, s listingServer, pub string) sourceIdentity {
	t.Helper()
	path := mallRoot + "/publications/" + pub
	got := s.mallCall(t, path+"/counts/requests", map[string]any{"day": "1970-01-01", "time_zone": "UTC"}, 200)
	if got["publication_id"] != pub || got["count"] != float64(4) {
		t.Fatal(got)
	}
	return checkSourceRead(t, s, path, pub, "es")
}
