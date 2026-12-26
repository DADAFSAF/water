//go:build integration

package integration

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DADAFSAF/water/internal/catalog"
	"github.com/DADAFSAF/water/internal/source/elasticsearch"
	"github.com/DADAFSAF/water/internal/storage/postgres"
	"github.com/DADAFSAF/water/internal/transport"
)

func TestSharedIndexMappingIsolation(t *testing.T) {
	withCatalog(t, func(t *testing.T, _ *sql.DB, store postgres.Store) {
		var calls atomic.Int32
		logs := searchAttemptLog(t, new(atomic.Bool))
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			logs(w, r)
		}))
		defer server.Close()
		d := transport.Directory{ProjectExists: func(context.Context, string) (bool, error) { return true, nil }}
		entries := fmt.Sprintf(`{"scope":"P","source_ref":"es","resource_ref":"attempts","version":"v1","url":%[1]q,"live_paging":true,"index":"attempts"},
   {"scope":"P","source_ref":"es","resource_ref":"shared","version":"v1","url":%[1]q,"live_paging":true,"index":"shared","project_field":"project"}`, server.URL)
		search, err := elasticsearch.NewRegistry("[" + entries + "]")
		requireDirectorySQL(t, err)
		d.SearchSources = search
		store.ValidateSources = d.ValidateSources
		shared := attemptDataset()
		shared.Dataset, shared.Resource = "shared", "shared"
		draft := catalog.BoundDraft{Scope: "P", Datasets: []catalog.DatasetBinding{attemptDataset(), shared}}
		raw := []byte("namespace: P\nsubject: request\nidentity: [id]\naxis: state\nstart: began\ntarget: done")
		id, err := store.SaveProjectDraft(t.Context(), "writer", "logs", raw, 0, draft)
		requireDirectorySQL(t, err)
		first, err := store.SwitchProjectDraft(t.Context(), catalog.Change{Scope: "P", Definition: id, Actor: "writer", Revision: 1, RequestID: "mapping-v1"})
		requireDirectorySQL(t, err)
		_, err = store.SaveProjectDraft(t.Context(), "writer", "logs", raw, 1, draft)
		requireDirectorySQL(t, err)

		// A changed deployment disagrees on the project field for just one index.
		extra := fmt.Sprintf(`,{"scope":"Q","source_ref":"es","resource_ref":"shared","version":"v1","url":%q,"live_paging":true,"index":"shared","project_field":"service.name"}`, server.URL)
		d.SearchSources, err = elasticsearch.NewRegistry("[" + entries + extra + "]")
		requireDirectorySQL(t, err)
		store.ValidateSources = d.ValidateSources
		d.Store, d.Bindings = store, store
		h := adapterHTTP(d, store)
		base := "/v1/projects/P/definitions/" + id
		body := map[string]any{"revision": 2, "request_id": "mapping-v2", "expected_publication": first}
		publish := h.call(t, adapterToken, "POST", base+"/publications", body, 422)
		read := h.call(t, adapterToken, "POST", base+"/observations/shared", attemptPageRequest(), 422)
		if publish["message"] != catalog.ErrProjectMapping.Error() || read["message"] != publish["message"] || calls.Load() != 0 {
			t.Fatalf("publish %v, read %v, ES calls %d", publish, read, calls.Load())
		}
		active, err := store.ActivePublication(t.Context(), "P", id, time.Now())
		requireDirectorySQL(t, err)
		if active != first {
			t.Fatalf("failed publication replaced %s with %s", first, active)
		}
		assertAttemptPages(t, h, adapterToken, base)
		if calls.Load() != 2 {
			t.Fatalf("ES calls %d, want two independent pages", calls.Load())
		}
	})
}
