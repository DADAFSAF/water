//go:build integration

package integration

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/DADAFSAF/water/internal/catalog"
	"github.com/DADAFSAF/water/internal/source/elasticsearch"
	"github.com/DADAFSAF/water/internal/storage/postgres"
	"github.com/DADAFSAF/water/internal/transport"
)

var adapterToken = strings.Repeat("a", 32)

func adapterHTTP(d transport.Directory, store postgres.Store) datasetHTTP {
	clients := []transport.Client{{Name: "writer", Scope: "P", Token: adapterToken, Directory: true, Queries: true}}
	return datasetHTTP{d.Routes(store, nil, clients, nil, nil, nil)}
}

func adapterCLI(t *testing.T, h datasetHTTP) func(any, ...string) map[string]any {
	t.Helper()
	server := httptest.NewServer(h.handler)
	t.Cleanup(server.Close)
	bin := filepath.Join(t.TempDir(), "water.exe")
	if out, err := exec.CommandContext(t.Context(), "go", "build", "-o", bin, "../../cmd/water").CombinedOutput(); err != nil {
		t.Fatalf("build CLI: %v %s", err, out)
	}
	return func(body any, args ...string) map[string]any {
		t.Helper()
		raw, err := json.Marshal(body)
		requireDirectorySQL(t, err)
		c := exec.CommandContext(t.Context(), bin, args...)
		c.Env = append(os.Environ(), "WATER_BASE_URL="+server.URL, "WATER_TOKEN="+adapterToken)
		c.Stdin = bytes.NewReader(raw)
		var diagnostics bytes.Buffer
		c.Stderr = &diagnostics
		out, err := c.Output()
		if err != nil {
			t.Fatalf("%v: %v %s", args, err, diagnostics.String())
		}
		var result map[string]any
		requireDirectorySQL(t, json.Unmarshal(out, &result))
		return result
	}
}

func TestAdapterRollback(t *testing.T) {
	withCatalog(t, func(t *testing.T, db *sql.DB, store postgres.Store) {
		es := httptest.NewServer(http.HandlerFunc(searchAttemptLog(t, new(atomic.Bool))))
		defer es.Close()
		search, err := elasticsearch.NewRegistry(fmt.Sprintf(`[{"scope":"P","source_ref":"es","resource_ref":"attempts","version":"v1","url":%q,"live_paging":true,"index":"attempts"}]`, es.URL))
		requireDirectorySQL(t, err)
		pg := templateFixture(t, db)
		d := transport.Directory{CountSources: pg, SearchSources: search, ProjectExists: func(context.Context, string) (bool, error) { return true, nil }}
		store.ValidateTemplates = pg.ValidateTemplates
		store.ValidateSources = d.ValidateRegistrations
		d.Store, d.Bindings = store, store
		h := adapterHTTP(d, store)
		cli := adapterCLI(t, h)
		b := templateDataset(t, pg)
		generated := cli(map[string]any{"binding": b, "fields": b.Query.Fields}, "template", "generate", "P")
		if generated["generated_sql"] != b.Query.Generated {
			t.Fatal(generated)
		}
		window := map[string]any{"binding": b, "start_us": 0, "end_us": 4, "as_of_us": 4, "page": 1, "page_size": 20}
		preview := cli(window, "template", "preview", "P")
		if fmt.Sprint(preview["rows"]) != "[[first] [second]]" {
			t.Fatal(preview)
		}
		delete(window, "binding")
		id, first, second := publishAdapterVersions(t, store, b)
		root := "/v1/projects/P/definitions/" + id
		check := func(pub, rows string) {
			t.Helper()
			got := h.call(t, adapterToken, "POST", root+"/sql-results/rows", window, 200)
			if got["publication_id"] != pub || fmt.Sprint(got["rows"]) != rows {
				t.Fatal(got)
			}
		}
		body := map[string]any{"revision": 2, "expected_publication": second, "target_publication": first, "request_id": "adapter-rollback"}
		withoutPG, withoutES := d, d
		withoutPG.CountSources = nil
		withoutES.SearchSources = nil
		for _, missing := range []transport.Directory{withoutPG, withoutES} {
			adapterHTTP(missing, store).call(t, adapterToken, "POST", root+"/rollback", body, 422)
			check(second, "[[second] [first]]")
		}
		changed := d
		changed.SearchSources, err = elasticsearch.NewRegistry(fmt.Sprintf(`[{"scope":"P","source_ref":"es","resource_ref":"attempts","version":"v1","url":%q,"live_paging":true,"index":"attempts","project_field":"service.name"}]`, es.URL))
		requireDirectorySQL(t, err)
		rejected := adapterHTTP(changed, store).call(t, adapterToken, "POST", root+"/rollback", body, 422)
		if rejected["message"] != catalog.ErrProjectMapping.Error() {
			t.Fatal(rejected)
		}
		check(second, "[[second] [first]]")
		checkRollbackGuards(t, db, store, id, first, second)
		check(second, "[[second] [first]]")
		result := cli(body, "model", "rollback", "P", id)
		restored := result["publication_id"].(string)
		if restored == first || restored == second {
			t.Fatal(result)
		}
		check(restored, fmt.Sprint(preview["rows"]))
		for request, expected := range map[string]string{"adapter-v1": first, "adapter-v2": second, "adapter-rollback": restored, "missing": ""} {
			result := cli(nil, "model", "history", "P", id, "--request-id", request)
			items := result["items"].([]any)
			if expected == "" && len(items) == 0 {
				continue
			}
			if len(items) != 1 {
				t.Fatal(request, items)
			}
			item := items[0].(map[string]any)
			if item["publication_id"] != expected || item["request_id"] != request {
				t.Fatal(request, item)
			}
		}
		h.call(t, adapterToken, "GET", root+"/history?request_id=x&request_id=y", nil, 400)
		h.call(t, adapterToken, "GET", root+"/history?request_id=", nil, 400)
		assertAttemptPages(t, h, adapterToken, "/v1/projects/P/publications/"+restored)
	})
}

func publishAdapterVersions(t *testing.T, store postgres.Store, b catalog.DatasetBinding) (string, string, string) {
	t.Helper()
	raw := []byte("namespace: P\nsubject: request\nidentity: [id]\naxis: state\nstart: began\ntarget: done")
	draft := catalog.BoundDraft{Scope: "P", Datasets: []catalog.DatasetBinding{b, attemptDataset()}}
	id, err := store.SaveProjectDraft(t.Context(), "writer", "sql", raw, 0, draft)
	requireDirectorySQL(t, err)
	change := catalog.Change{Scope: "P", Definition: id, Actor: "writer", Revision: 1, RequestID: "adapter-v1"}
	first, err := store.SwitchProjectDraft(t.Context(), change)
	requireDirectorySQL(t, err)
	draft.Datasets = draft.Datasets[:1]
	b.Query.SQL = b.Query.Generated
	_, err = store.SaveProjectDraft(t.Context(), "writer", "sql", raw, 1, draft)
	requireDirectorySQL(t, err)
	change.Revision, change.ExpectedPublication, change.RequestID = 2, first, "adapter-v2"
	second, err := store.SwitchProjectDraft(t.Context(), change)
	requireDirectorySQL(t, err)
	return id, first, second
}

func checkRollbackGuards(t *testing.T, db *sql.DB, store postgres.Store, id, first, second string) {
	t.Helper()
	ctx := t.Context()
	target, err := store.ReadRelease(ctx, "P", id, first)
	requireDirectorySQL(t, err)
	for _, guard := range []string{"sources", "templates"} {
		blocked := store
		seen := false
		reject := func(d catalog.BoundDraft) error {
			// Only v1 references both the SQL template and the search dataset.
			seen = d.Scope == "P" && len(d.Datasets) == 2
			return catalog.ErrInvalidBinding
		}
		if guard == "sources" {
			blocked.ValidateSources = reject
		} else {
			blocked.ValidateTemplates = reject
		}
		change := catalog.Change{Definition: id, Scope: "P", Actor: "writer", Revision: 2,
			RequestID: "reject-" + guard, ExpectedPublication: second, RollbackTo: target.Version}
		pub, err := blocked.SwitchProjectDraft(ctx, change)
		if !seen || pub != "" || !errors.Is(err, catalog.ErrInvalidBinding) {
			t.Fatalf("%s: checked historical bindings=%t, publication=%q, err=%v", guard, seen, pub, err)
		}
		var audited bool
		requireDirectorySQL(t, db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM audit_events WHERE request_id=$1)", change.RequestID).Scan(&audited))
		history, err := store.ReleaseHistory(ctx, "P", id, "", 3)
		requireDirectorySQL(t, err)
		if audited || len(history) != 2 || history[0].Publication != second || !history[0].Active {
			t.Fatalf("%s: rejected rollback changed history: %+v, audited=%t", guard, history, audited)
		}
	}
}
