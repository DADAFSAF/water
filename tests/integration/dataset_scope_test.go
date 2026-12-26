//go:build integration

package integration

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/DADAFSAF/water/internal/catalog"
	"github.com/DADAFSAF/water/internal/source/httpobs"
	"github.com/DADAFSAF/water/internal/storage/postgres"
	"github.com/DADAFSAF/water/internal/transport"
)

func TestDatasetBindingScope(t *testing.T) {
	withCatalog(t, func(t *testing.T, pool *sql.DB, s postgres.Store) {
		draft := catalog.BoundDraft{Scope: "P", Datasets: []catalog.DatasetBinding{
			{Dataset: "request_rows", Adapter: "postgres", Source: "pg-P", Resource: "requests",
				DatasetMapping: catalog.DatasetMapping{Version: "rows-v1", Fields: map[string]string{"project_id": "project_id", "endpoint_id": "route_id"}}},
			{Dataset: "request_logs", Adapter: "elasticsearch", Source: "es-P", Resource: "access",
				DatasetMapping: catalog.DatasetMapping{Version: "logs-v1", Fields: map[string]string{"project_id": "project.keyword", "endpoint_id": "route.id"}}},
		}}
		router, token, peer := datasetRouter(t, s)
		draftPath := "/v1/projects/P/definitions/service/draft"
		form := map[string]any{
			"yaml":     "namespace: P\nsubject: service\nidentity: [id]\naxis: health\nstart: before\ntarget: after",
			"revision": 0, "datasets": draft.Datasets,
		}
		id := router.call(t, token, "POST", draftPath, form, 200)["definition_id"].(string)
		path := fmt.Sprintf("/v1/projects/P/definitions/%s/publications", id)
		pub := router.call(t, token, "POST", path, map[string]any{"revision": 1, "request_id": "datasets-one"}, 201)["publication_id"].(string)
		base := fmt.Sprintf("/v1/projects/P/publications/%s/dataset-bindings/", pub)
		pg := router.call(t, token, "GET", base+"request_rows", nil, 200)
		es := router.call(t, token, "GET", base+"request_logs", nil, 200)
		if pg["source_ref"] != "pg-P" || es["source_ref"] != "es-P" || pg["version"] != "rows-v1" {
			t.Fatal(pg, es)
		}
		router.call(t, peer, "GET", base+"request_rows", nil, 403)
		router.call(t, peer, "GET", strings.Replace(base, "/P/", "/Q/", 1)+"request_rows", nil, 404)
		router.call(t, token, "GET", base+"missing", nil, 404)
		readPath := fmt.Sprintf("/v1/projects/P/publications/%s/observations/request_rows", pub)
		rejected := router.call(t, token, "POST", readPath, map[string]any{"object_id": "R", "start_us": 0, "end_us": 10, "as_of_us": 10}, 422)
		if rejected["message"] != "source does not support observation reads" {
			t.Fatal(rejected)
		}

		registerDatasetEndpoint(t, s)
		got := router.call(t, token, "GET", base+"request_rows", nil, 200)
		if got["binding_id"] != pg["binding_id"] {
			t.Fatal("endpoint registration changed the project binding")
		}
		verifyDatasetAmbiguity(t, pool, s, pub)
	})
}

type datasetHTTP struct{ handler http.Handler }

func datasetRouter(t *testing.T, s postgres.Store) (datasetHTTP, string, string) {
	token, peer := strings.Repeat("a", 32), strings.Repeat("b", 32)
	t.Helper()
	registry, err := httpobs.NewRegistry(`[{"scope":"P","service":"test","contract":"v1","url":"http://127.0.0.1:1/samples"}]`)
	requireDirectorySQL(t, err)
	directory := transport.Directory{Store: s, Bindings: s, ObservationSources: registry, ProjectExists: func(context.Context, string) (bool, error) { return true, nil }}
	clients := []transport.Client{{Name: "tester", Scope: "P", Token: token, Directory: true, Queries: true}, {Name: "peer", Scope: "Q", Token: peer, Directory: true}}
	return datasetHTTP{directory.Routes(s, nil, clients, nil, nil, nil)}, token, peer
}

func registerDatasetEndpoint(t *testing.T, s postgres.Store) {
	t.Helper()
	period := catalog.Period{From: time.Unix(0, 0)}
	module, err := s.CreateModule(t.Context(), catalog.Module{ProjectID: "P", Name: "service", Period: period})
	requireDirectorySQL(t, err)
	_, err = s.CreateEndpoint(t.Context(), "P", catalog.Endpoint{ModuleID: module, Name: "new", Method: "GET", Path: "/new", Period: period})
	requireDirectorySQL(t, err)
}

func verifyDatasetAmbiguity(t *testing.T, pool *sql.DB, s postgres.Store, pub string) {
	t.Helper()
	_, err := pool.ExecContext(t.Context(), `INSERT INTO bindings(version_id,scope_ref,dataset_code,source_ref,adapter,resource_ref,mapping,capabilities,digest)
 SELECT version_id,scope_ref,dataset_code,'duplicate',adapter,resource_ref,mapping,capabilities,digest
 FROM bindings WHERE dataset_code='request_rows'`)
	requireDirectorySQL(t, err)
	_, err = s.ReadDatasetBinding(t.Context(), "P", pub, "request_rows")
	expectBindingError(t, err, catalog.ErrInvalidBinding)
}

func (h datasetHTTP) call(t *testing.T, token, method, path string, body any, want int) map[string]any {
	t.Helper()
	data, err := json.Marshal(body)
	requireDirectorySQL(t, err)
	request := httptest.NewRequest(method, path, strings.NewReader(string(data)))
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Accept", "application/json")
	response := httptest.NewRecorder()
	h.handler.ServeHTTP(response, request)
	if response.Code != want {
		t.Fatalf("%s: got %d want %d: %s", path, response.Code, want, response.Body)
	}
	var got map[string]any
	requireDirectorySQL(t, json.Unmarshal(response.Body.Bytes(), &got))
	return got
}

func TestDatasetReferenceRoundTrip(t *testing.T) {
	withCatalog(t, func(t *testing.T, db *sql.DB, s postgres.Store) {
		h, token, _ := datasetRouter(t, s)
		form := map[string]any{
			"yaml": "namespace: P\nsubject: sample\nidentity: [id]", "revision": 0,
			"datasets": []any{map[string]any{"dataset": "_facts", "adapter": "postgres", "source_ref": "pg", "resource_ref": "daily", "version": "v1", "fields": map[string]string{"project_id": "project"}}},
		}
		id := h.call(t, token, "POST", "/v1/projects/P/definitions/sample/draft", form, 200)["definition_id"].(string)
		path := "/v1/projects/P/definitions/" + id + "/publications"
		pub := h.call(t, token, "POST", path, map[string]any{"revision": 1, "request_id": "publish"}, 201)["publication_id"].(string)
		read := "/v1/projects/P/publications/" + pub + "/dataset-bindings/_facts"
		original := h.call(t, token, "GET", read, nil, 200)
		if original["dataset"] != "_facts" {
			t.Fatal(original)
		}
		// A valid per-row digest must also agree with the immutable version.
		_, err := db.ExecContext(t.Context(), `UPDATE definition_versions SET validation=jsonb_set(validation,'{binding_digests,_facts}','"other"') WHERE definition_id=$1`, id)
		requireDirectorySQL(t, err)
		h.call(t, token, "GET", read, nil, 422)
		_, err = db.ExecContext(t.Context(), `UPDATE definition_versions SET validation=validation-'binding_digests' WHERE definition_id=$1`, id)
		requireDirectorySQL(t, err)
		if got := h.call(t, token, "GET", read, nil, 200); got["binding_id"] != original["binding_id"] {
			t.Fatal(got)
		}
	})
}
