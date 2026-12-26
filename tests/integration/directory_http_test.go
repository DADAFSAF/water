//go:build integration

package integration

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DADAFSAF/water/internal/catalog"
	"github.com/DADAFSAF/water/internal/source/httpobs"
	"github.com/DADAFSAF/water/internal/source/infra"
	"github.com/DADAFSAF/water/internal/storage/postgres"
	"github.com/DADAFSAF/water/internal/transport"
)

func TestDirectoryHTTP(t *testing.T) {
	withCatalog(t, func(t *testing.T, _ *sql.DB, store postgres.Store) {
		authority := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != "GET" {
				w.WriteHeader(405)
				return
			}
			switch r.URL.Path {
			case "/infra/api/project-registrations/Infra-P01", "/infra/api/project-registrations/Infra-P02":
				id := strings.TrimPrefix(r.URL.Path, "/infra/api/project-registrations/")
				_ = json.NewEncoder(w).Encode(map[string]any{"project_id": id, "enabled": false})
			case "/infra/api/project-registrations/offline":
				w.WriteHeader(503)
			default:
				http.NotFound(w, r)
			}
		}))
		defer authority.Close()
		projects, err := infra.NewProjects(authority.URL)
		requireDirectorySQL(t, err)
		clients := []transport.Client{
			{Name: "writer", Scope: "Infra-P01", Token: strings.Repeat("a", 32), Directory: true, Queries: true},
			{Name: "missing", Scope: "missing", Token: strings.Repeat("b", 32), Directory: true},
			{Name: "offline", Scope: "offline", Token: strings.Repeat("c", 32), Directory: true},
			{Name: "reader", Scope: "Infra-P01", Token: strings.Repeat("d", 32), Timeline: true},
			{Name: "peer", Scope: "Infra-P02", Token: strings.Repeat("e", 32), Directory: true, Queries: true},
		}
		sources, calls := directoryObservationSource(t)
		d := transport.Directory{Store: store, Bindings: store, ProjectExists: projects.Exists, ObservationSources: sources}
		handler := d.Routes(store, nil, clients, nil, nil, nil)
		req := func(method, path, token, body string, want int) map[string]any {
			t.Helper()
			r := httptest.NewRequest(method, path, strings.NewReader(body))
			if token != "" {
				r.Header.Set("Authorization", "Bearer "+token)
			}
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, r)
			if w.Code != want {
				t.Fatalf("%s %s: got %d want %d: %s", method, path, w.Code, want, w.Body)
			}
			var out map[string]any
			if want == 200 || want == 201 {
				requireDirectorySQL(t, json.Unmarshal(w.Body.Bytes(), &out))
			}
			return out
		}
		const modules = "/v1/projects/Infra-P01/modules"
		const form = `{"name":"orders","active_from_us":0}`
		token := clients[0].Token
		req("POST", modules, "", form, 401)
		req("POST", modules, clients[3].Token, form, 403)
		req("POST", "/v1/projects/missing/modules", token, form, 403)
		req("POST", "/v1/projects/missing/modules", clients[1].Token, form, 404)
		req("POST", "/v1/projects/offline/modules", clients[2].Token, form, 503)
		m := req("POST", modules, token, form, 201)
		module := modules + "/" + recordID(t, m)
		req("GET", module, token, "", 200)
		req("POST", module+"/endpoints", token, `{"name":"order","active_from_us":10,"active_to_us":10,"method":"POST","path":"/orders"}`, 400)
		e := req("POST", module+"/endpoints", token, `{"name":"order","active_from_us":0,"method":"POST","path":"/orders"}`, 201)
		endpoint := module + "/endpoints/" + recordID(t, e)
		req("PATCH", endpoint, token, `{"name":"order details"}`, 204)
		got := req("GET", endpoint, token, "", 200)
		if got["id"] != e["id"] || got["module_id"] != m["id"] || got["method"] != "POST" || got["name"] != "order details" {
			t.Fatalf("unexpected directory record: %v", got)
		}
		verifyDirectoryPages(t, store, req, token, recordID(t, m), recordID(t, e))
		verifyImportPeriod(t, req, token, module)
		verifyBindingAPI(t, req, token, clients[4].Token, calls)
		verifyLegacyDraftIsolation(t, store, req, token)
		verifyReleaseSwitch(t, req, token, clients[4].Token, func(enabled bool) {
			d.ObservationSources = nil
			if enabled {
				d.ObservationSources = sources
			}
			handler = d.Routes(store, nil, clients, nil, nil, nil)
		})
	})
}

func recordID(t *testing.T, row map[string]any) string {
	t.Helper()
	id, _ := row["id"].(string)
	if n, err := strconv.ParseInt(id, 10, 64); err != nil || n <= 0 {
		t.Fatalf("invalid ID %q", id)
	}
	return id
}

func verifyDirectoryPages(t *testing.T, store postgres.Store, req func(string, string, string, string, int) map[string]any, token, moduleID, endpointID string) {
	t.Helper()
	const modules = "/v1/projects/Infra-P01/modules"
	module := modules + "/" + moduleID
	const form = `{"name":"shipping","active_from_us":0}`
	const endpointForm = `{"name":"create shipment","active_from_us":0,"method":"POST","path":"/shipments"}`
	other, err := store.CreateModule(t.Context(), catalog.Module{ProjectID: "other", Name: "other project", Period: catalog.Period{From: time.Unix(0, 0)}})
	requireDirectorySQL(t, err)
	req("GET", "/v1/projects/other/modules", token, "", 403)
	req("GET", modules+"/"+strconv.FormatInt(other, 10)+"/endpoints", token, "", 404)
	second := recordID(t, req("POST", modules, token, form, 201))
	req("POST", modules+"/"+second+"/endpoints", token, endpointForm, 201)
	secondEndpoint := recordID(t, req("POST", module+"/endpoints", token, endpointForm, 201))
	for _, tc := range []struct{ path, first, second string }{
		{modules, moduleID, second}, {module + "/endpoints", endpointID, secondEndpoint},
	} {
		page := req("GET", tc.path+"?limit=1", token, "", 200)
		assertDirectoryPage(t, page, tc.first, tc.first)
		page = req("GET", tc.path+"?limit=1&after_id="+tc.first, token, "", 200)
		assertDirectoryPage(t, page, tc.second, "")
		page = req("GET", tc.path+"?after_id="+tc.second, token, "", 200)
		items, ok := page["items"].([]any)
		if !ok || len(items) != 0 || page["next_after_id"] != nil {
			t.Fatalf("unexpected empty page: %v", page)
		}
		for _, bad := range []string{"limit=101", "limit=0", "limit=2&limit=3", "after_id=-1", "after_id=%zz", "unknown=1"} {
			req("GET", tc.path+"?"+bad, token, "", 400)
		}
	}
}

func assertDirectoryPage(t *testing.T, page map[string]any, id, next string) {
	t.Helper()
	items, ok := page["items"].([]any)
	if !ok || len(items) != 1 {
		t.Fatalf("expected one item: %v", page)
	}
	row, ok := items[0].(map[string]any)
	if !ok || recordID(t, row) != id {
		t.Fatalf("unexpected page item: %v", items[0])
	}
	got, _ := page["next_after_id"].(string)
	if got != next {
		t.Fatalf("next cursor %q, want %q", got, next)
	}
}

func verifyBindingAPI(t *testing.T, req func(string, string, string, string, int) map[string]any, token, peer string, calls *atomic.Int32) {
	t.Helper()
	const root = "/v1/projects/Infra-P01"
	const peerRoot = "/v1/projects/Infra-P02"
	const yaml = `namespace: Infra-P01\nsubject: order\nidentity: [id]\naxis: phase\nstart: A\ntarget: B`
	const form = `{"revision":0,"yaml":"` + yaml + `","http":[{"dataset":"payment","service":"mall","path":"/pay","contract":"v1"},{"dataset":"receipt","service":"mall","path":"/receipt","contract":"v1"}],"elapsed":{"start_dataset":"payment","end_dataset":"receipt"}}`
	draft := root + "/definitions/elapsed/draft"
	req("POST", draft, peer, form, 403)
	req("POST", peerRoot+"/definitions/elapsed/draft", peer, form, 422)
	data := req("POST", draft, token, form, 200)
	id, _ := data["definition_id"].(string)
	if id == "" || data["revision"] != float64(1) {
		t.Fatalf("invalid draft: %v", data)
	}
	req("POST", draft, token, form, 409)
	loaded := req("GET", draft, token, "", 200)
	if loaded["definition_id"] != id || loaded["revision"] != float64(1) || loaded["active_publication"] != nil ||
		loaded["scope"] != "Infra-P01" || loaded["yaml"] == "" || loaded["elapsed"] == nil {
		t.Fatalf("unexpected saved draft: %v", loaded)
	}
	req("GET", peerRoot+"/definitions/elapsed/draft", peer, "", 404)
	req("GET", draft, peer, "", 403)
	previewPath := draft + "/elapsed"
	revisionOne := `{"revision":1,"object_id":"order-1","start_us":0,"end_us":20,"as_of_us":30}`
	req("POST", previewPath, peer, revisionOne, 403)
	req("POST", previewPath, strings.Repeat("d", 32), revisionOne, 403)
	assertDraftPreview(t, req("POST", previewPath, token, revisionOne, 200), id, 1, 7)
	if got := req("GET", draft, token, "", 200); got["active_publication"] != nil {
		t.Fatal("preview created a publication")
	}
	leaf := "/definitions/" + id + "/publications"
	const first = `{"revision":1,"request_id":"first"}`
	req("POST", peerRoot+leaf, peer, first, 404)
	pub, _ := req("POST", root+leaf, token, first, 201)["publication_id"].(string)
	if pub == "" {
		t.Fatal("missing publication")
	}
	binding := "/publications/" + pub + "/bindings/payment"
	old := req("GET", root+binding, token, "", 200)
	req("GET", peerRoot+binding, peer, "", 404)
	req("GET", root+binding, peer, "", 403)

	updated := strings.Replace(strings.Replace(form, `"revision":0`, `"revision":1`, 1), "/pay", "/payment-v2", 1)
	req("POST", draft, token, updated, 200)
	req("POST", previewPath, token, revisionOne, 409)
	revisionTwo := strings.Replace(revisionOne, `"revision":1`, `"revision":2`, 1)
	assertDraftPreview(t, req("POST", previewPath, token, revisionTwo, 200), id, 2, 5)
	edited := req("GET", draft, token, "", 200)
	if edited["revision"] != float64(2) || edited["active_publication"] != pub {
		t.Fatalf("draft edit changed active publication: %v", edited)
	}
	req("POST", root+leaf, token, first, 409)
	second := `{"revision":2,"expected_publication":"` + pub + `","request_id":"second"}`
	newPub, _ := req("POST", root+leaf, token, second, 201)["publication_id"].(string)
	current := req("GET", root+"/publications/"+newPub+"/bindings/payment", token, "", 200)
	historical := req("GET", root+binding, token, "", 200)
	if old["path"] != "/pay" || current["path"] != "/payment-v2" || historical["path"] != old["path"] ||
		old["binding_id"] != historical["binding_id"] || old["digest"] != historical["digest"] || old["digest"] == current["digest"] {
		t.Fatalf("binding changed across publications: %v %v %v", old, current, historical)
	}
	verifyBoundObservationPages(t, req, token, peer, [2]string{pub, newPub}, calls)
	verifyElapsedAPI(t, req, token, [2]string{pub, newPub})
	verifyElapsedPublications(t, req, token, peer, [2]string{pub, newPub})
}

func verifyLegacyDraftIsolation(t *testing.T, store postgres.Store, req func(string, string, string, string, int) map[string]any, token string) {
	t.Helper()
	const root = "/v1/projects/Infra-P01"
	const source = "namespace: Infra-P01\nsubject: order\nidentity: [id]\naxis: phase\nstart: A\ntarget: B"
	id, err := store.Save(t.Context(), "legacy", "legacy", []byte(source), 0)
	requireDirectorySQL(t, err)
	req("POST", root+"/definitions/"+id+"/publications", token, `{"revision":1,"request_id":"legacy"}`, 404)
	body, err := json.Marshal(map[string]any{"yaml": source, "revision": 1, "http": []catalog.HTTPBinding{
		{Dataset: "payment", Service: "mall", Path: "/pay", Contract: "v1"},
	}})
	requireDirectorySQL(t, err)
	req("POST", root+"/definitions/legacy/draft", token, string(body), 409)
}

func directoryObservationSource(t *testing.T) (*httpobs.Registry, *atomic.Int32) {
	t.Helper()
	calls := new(atomic.Int32)
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		query := r.URL.Query()
		if r.Method != "GET" || query.Get("object_id") == "" || query.Get("start_us") != "0" ||
			query.Get("end_us") != "20" || query.Get("as_of_us") != "30" || (query.Get("limit") != "1" && query.Get("limit") != "200") {
			w.WriteHeader(400)
			return
		}
		writeElapsedFixture(w, r.URL.Path, query.Get("object_id"), query.Get("cursor"))
	}))
	t.Cleanup(source.Close)
	raw, err := json.Marshal([]map[string]string{
		{"scope": "Infra-P01", "service": "mall", "contract": "v1", "url": source.URL + "/pay"},
		{"scope": "Infra-P01", "service": "mall", "contract": "v1", "url": source.URL + "/payment-v2"},
		{"scope": "Infra-P01", "service": "mall", "contract": "v1", "url": source.URL + "/receipt"},
	})
	requireDirectorySQL(t, err)
	registry, err := httpobs.NewRegistry(string(raw))
	requireDirectorySQL(t, err)
	return registry, calls
}

func verifyBoundObservationPages(t *testing.T, req func(string, string, string, string, int) map[string]any, token, peer string, publications [2]string, calls *atomic.Int32) {
	t.Helper()
	const query = `{"object_id":"order-1","start_us":0,"end_us":20,"as_of_us":30,"limit":1}`
	before := calls.Load()
	for i, pub := range publications {
		path := "/publications/" + pub + "/observations/"
		req("POST", "/v1/projects/Infra-P02"+path+"payment", peer, query, 404)
		req("POST", "/v1/projects/Infra-P01"+path+"missing", token, query, 404)
		got := req("POST", "/v1/projects/Infra-P01"+path+"payment", token, query, 200)
		page, ok := got["page"].(map[string]any)
		if !ok {
			t.Fatalf("missing source page: %v", got)
		}
		rows, ok := page["items"].([]any)
		if !ok || len(rows) != 1 {
			t.Fatalf("missing source record: %v", page)
		}
		row, ok := rows[0].(map[string]any)
		if !ok || row["record_id"] != [2]string{"v1", "v2"}[i] || got["publication_id"] != pub ||
			got["binding_id"] == "" || got["binding_digest"] == "" {
			t.Fatalf("wrong bound observation: %v", got)
		}
	}
	if got := calls.Load() - before; got != 2 {
		t.Fatalf("upstream calls = %d, want 2", got)
	}
}

func writeElapsedFixture(w http.ResponseWriter, path, id, cursor string) {
	times := map[string]int{"/pay": 10, "/payment-v2": 12, "/receipt": 17}
	at, ok := times[path]
	if !ok || (path == "/receipt" && (id == "failed" || (id == "failed-next" && cursor != ""))) {
		w.WriteHeader(503)
		return
	}
	record := "v1"
	if path == "/payment-v2" {
		record = "v2"
	}
	if path == "/receipt" && id == "zero" {
		at = 10
	}
	makeRow := func(key string) map[string]any {
		return map[string]any{"record_id": key, "object_id": id, "revision": 1, "occurred_at_us": at, "available_at_us": at + 1, "retracted": false}
	}
	rows := []map[string]any{makeRow(record)}
	if path == "/receipt" && id == "missing" {
		rows = rows[:0]
	}
	if path == "/receipt" && id == "ambiguous" {
		rows = append(rows, makeRow("second"))
	}
	coverage := map[string]any{"complete": true}
	page := map[string]any{"object_id": id, "existence": "present", "coverage": coverage, "items": rows}
	if path == "/receipt" && id == "paged" {
		page["next_cursor"] = "more"
	}
	if path == "/receipt" && id == "foreign-row" {
		foreign := makeRow("foreign-record")
		foreign["object_id"] = "other-order"
		page["items"] = append(rows, foreign)
	}
	if path == "/receipt" {
		setRevisionPages(page, id, cursor, rows)
		setElapsedFixturePagination(page, id, cursor, rows)
	}
	if path == "/receipt" && id == "partial" {
		coverage["complete"] = false
		coverage["reason"] = "source data is partial"
	}
	_ = json.NewEncoder(w).Encode(page)
}

func setElapsedFixturePagination(page map[string]any, id, cursor string, rows []map[string]any) {
	switch id {
	case "progress-drift", "pinned", "drift", "failed-next", "foreign-next":
	default:
		return
	}
	page["snapshot_ref"] = "snapshot-receipt"
	if id == "progress-drift" {
		page["snapshot_as_of_us"] = 30
		page["observed_max_available_us"] = 18
		if cursor != "" {
			page["observed_max_available_us"] = 19
		}
	}
	if cursor == "" {
		if id == "pinned" {
			page["items"] = rows[:0]
		}
		page["next_cursor"] = "continue"
		return
	}
	switch id {
	case "drift":
		page["snapshot_ref"] = "different-snapshot"
		rows[0]["record_id"] = "rejected"
	case "foreign-next":
		page["object_id"] = "other-order"
	}
}

func verifyElapsedAPI(t *testing.T, req func(string, string, string, string, int) map[string]any, token string, pubs [2]string) {
	t.Helper()
	for _, tc := range []struct {
		pub    int
		object string
		want   any
		reason string
	}{
		{0, "order-1", float64(7), ""}, {1, "order-1", float64(5), ""}, {0, "zero", float64(0), ""},
		{0, "missing", nil, "missing_observation"}, {0, "ambiguous", nil, "ambiguous_observation"}, {0, "failed", nil, "source_failed"},
		{0, "paged", nil, "additional_pages"}, {0, "partial", nil, "incomplete_coverage"},
		{0, "page-correct", float64(9), ""}, {0, "page-retract", nil, "missing_observation"},
		{0, "page-conflict", nil, "conflicting_revision"}, {0, "page-watermark", nil, "page_snapshot_changed"},
		{0, "page-null", nil, "source_failed"}, {0, "pinned", float64(7), ""}, {0, "drift", nil, "page_snapshot_changed"},
		{0, "progress-drift", nil, "page_snapshot_changed"}, {0, "failed-next", nil, "source_failed"},
		{0, "foreign-row", nil, "source_failed"}, {0, "foreign-next", nil, "source_failed"},
	} {
		query := `{"object_id":"` + tc.object + `","start_us":0,"end_us":20,"as_of_us":30}`
		got := req("POST", "/v1/projects/Infra-P01/publications/"+pubs[tc.pub]+"/elapsed", token, query, 200)
		start, _ := got["start"].(map[string]any)
		end, _ := got["end"].(map[string]any)
		reason, _ := end["reason"].(string)
		value, ok := got["elapsed_us"]
		if !ok || value != tc.want || reason != tc.reason || start["page"] == nil ||
			start["binding_id"] == "" || end["binding_id"] == "" {
			t.Fatalf("elapsed for %s: %+v", tc.object, got)
		}
		if tc.object == "foreign-row" {
			assertRejectedElapsedPage(t, got, end)
		}
		if tc.object == "progress-drift" || tc.object == "drift" || tc.object == "failed-next" || tc.object == "foreign-next" {
			assertAcceptedElapsedPage(t, got, end)
		}
		checkRevisionPages(t, tc.object, got, end)
		if tc.object == "pinned" && end["pages_read"] != float64(2) {
			t.Fatalf("expected two pages: %v", end)
		}
	}
}

func assertRejectedElapsedPage(t *testing.T, got, end map[string]any) {
	t.Helper()
	if end["page"] != nil || end["pages_read"] != nil {
		t.Fatalf("received evidence from a rejected page: %v", end)
	}
	assertIncompleteElapsed(t, got)
}

func assertAcceptedElapsedPage(t *testing.T, got, end map[string]any) {
	t.Helper()
	page, ok := end["page"].(map[string]any)
	if !ok || end["pages_read"] != float64(1) || page["snapshot_ref"] != "snapshot-receipt" || page["next_cursor"] != "continue" {
		t.Fatalf("unexpected accepted page: %v", end)
	}
	rows, ok := page["items"].([]any)
	if !ok || len(rows) != 1 || rows[0].(map[string]any)["record_id"] != "v1" {
		t.Fatalf("unexpected accepted observations: %v", page)
	}
	assertIncompleteElapsed(t, got)
}

func assertIncompleteElapsed(t *testing.T, got map[string]any) {
	t.Helper()
	value, present := got["elapsed_value"]
	if got["reason"] != "incomplete_evidence" || !present || value != nil {
		t.Fatalf("partial evidence produced a display value: %v", got)
	}
}

func verifyElapsedPublications(t *testing.T, req func(string, string, string, string, int) map[string]any, token, peer string, pubs [2]string) {
	t.Helper()
	const path = "/v1/projects/Infra-P01/elapsed-publications"
	req("GET", path, peer, "", 403)
	req("GET", path+"?before=bad", token, "", 400)
	first := req("GET", path+"?limit=1", token, "", 200)
	assertElapsedPage(t, first, pubs[1], pubs[1], true)
	last := req("GET", path+"?limit=1&before="+pubs[1], token, "", 200)
	assertElapsedPage(t, last, pubs[0], "", false)
	cross := req("GET", "/v1/projects/Infra-P02/elapsed-publications?before="+pubs[1], peer, "", 200)
	items, ok := cross["items"].([]any)
	if !ok || len(items) != 0 {
		t.Fatalf("cross-project cursor returned records: %v", cross)
	}
}

func assertElapsedPage(t *testing.T, page map[string]any, id, next string, active bool) {
	t.Helper()
	rows, ok := page["items"].([]any)
	if !ok || len(rows) != 1 {
		t.Fatalf("unexpected publication page: %v", page)
	}
	row, ok := rows[0].(map[string]any)
	gotNext, _ := page["next_before"].(string)
	if !ok || row["publication_id"] != id || row["code"] != "elapsed" ||
		(row["effective_to"] == nil) != active || gotNext != next {
		t.Fatalf("unexpected publication: %v", page)
	}
}

func assertDraftPreview(t *testing.T, got map[string]any, id string, rev, want float64) {
	t.Helper()
	start, _ := got["start"].(map[string]any)
	end, _ := got["end"].(map[string]any)
	if got["definition_id"] != id || got["draft_revision"] != rev || got["elapsed_us"] != want ||
		got["publication_id"] != nil || start["binding_id"] != nil || end["binding_id"] != nil ||
		start["page"] == nil || end["page"] == nil {
		t.Fatalf("unexpected draft trial: %v", got)
	}
}

func verifyImportPeriod(t *testing.T, req func(string, string, string, string, int) map[string]any, token, module string) {
	t.Helper()
	path := module + "/endpoint-imports"
	const batch = `"active_from_us":0,"items":[{"method":"GET","path":"/period","name":"period"}]}`
	req("POST", path, token, `{"apply":true,"active_to_us":null,`+batch, 400)
	preview := req("POST", path, token, "{"+batch, 200)
	if preview["applied"] != false || preview["conflicts"] != float64(0) {
		t.Fatal(preview)
	}
	req("POST", path, token, `{"apply":true,"active_to_us":1,`+batch, 200)
	req("POST", path, token, `{"apply":true,`+batch, 409)
	req("POST", path, token, strings.Replace(`{"apply":true,`+batch, `"active_from_us":0`, `"active_from_us":1`, 1), 200)
}
