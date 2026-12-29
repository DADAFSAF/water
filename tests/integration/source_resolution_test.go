//go:build integration

package integration

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/DADAFSAF/water/internal/catalog"
	"github.com/DADAFSAF/water/internal/source/httpobs"
	pgsource "github.com/DADAFSAF/water/internal/source/postgres"
	"github.com/DADAFSAF/water/internal/storage/postgres"
	"github.com/DADAFSAF/water/internal/transport"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

// Count physical reads on the dedicated business connection, excluding metadata checks.
type sourceSQLTrace struct{ reads atomic.Int32 }

func (trace *sourceSQLTrace) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	if strings.Contains(data.SQL, `"test_requests"`) {
		trace.reads.Add(1)
	}
	return ctx
}

func (*sourceSQLTrace) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func (trace *sourceSQLTrace) open(t *testing.T) *sql.DB {
	t.Helper()
	cfg, err := pgx.ParseConfig(os.Getenv("WATER_TEST_DSN"))
	requireDirectorySQL(t, err)
	if cfg.Database != "water_test" {
		t.Fatal("expected disposable water_test database")
	}
	cfg.Tracer = trace
	db := stdlib.OpenDB(*cfg)
	t.Cleanup(func() { closeDB(t, db) })
	return db
}

func TestPublishedSourceResolution(t *testing.T) {
	withCatalog(t, func(t *testing.T, db *sql.DB, store postgres.Store) {
		var schema string
		requireDirectorySQL(t, db.QueryRow("SELECT current_schema()").Scan(&schema))
		_, err := db.Exec("CREATE TABLE test_requests(project text, occurred bigint, available bigint); INSERT INTO test_requests VALUES ('P',1,2),('Q',1,2)")
		requireDirectorySQL(t, err)
		trace := new(sourceSQLTrace)
		pg, err := pgsource.NewCountRegistry(trace.open(t), fmt.Sprintf(`[{"scope":"P","source_ref":"pg","resource_ref":"requests","version":"v1","schema":%q,"relation":"test_requests"}]`, schema))
		requireDirectorySQL(t, err)
		var east, west, search atomic.Int32
		hits := searchAttemptLog(t, new(atomic.Bool))
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/events":
				east.Add(1)
				_, _ = fmt.Fprint(w, `{"object_id":"R","existence":"present","items":[],"coverage":{"complete":true}}`)
			case "/attempts/_search":
				search.Add(1)
				hits(w, r)
			default:
				west.Add(1)
				w.WriteHeader(500)
			}
		}))
		defer server.Close()
		sources := func(enabled bool) transport.Directory {
			d := transport.Directory{Store: store, CountSources: pg, SearchSources: searchFixture(t, server.URL, "attempts", ""), ProjectExists: func(context.Context, string) (bool, error) { return true, nil }}
			if enabled {
				registry, err := httpobs.NewRegistry(fmt.Sprintf(`[{"scope":"P","service":"east","url":"%[1]s/events","contract":"v1"},{"scope":"P","service":"west","url":"%[1]s/other","contract":"v1"}]`, server.URL))
				requireDirectorySQL(t, err)
				d.ObservationSources = registry
			}
			requireDirectorySQL(t, d.ConfigureSources())
			s := store
			s.ValidateSources = d.ValidateRegistrations
			d.Bindings = s
			return d
		}
		d := sources(true)
		store.ValidateSources = d.ValidateRegistrations
		pub := publishSourceCapabilities(t, store, catalog.HTTPBinding{Dataset: "events", Service: "east", Path: "/events", Contract: "v1"})
		if east.Load()+west.Load()+search.Load()+trace.reads.Load() != 0 {
			t.Fatal("publication read a source")
		}
		base := "/v1/projects/P/publications/" + pub
		ids := map[string]string{}
		check := func(h datasetHTTP) { t.Helper(); checkPublishedSources(t, h, db, pub, ids) }
		check(adapterHTTP(d, store))
		offline := adapterHTTP(sources(false), store)
		offline.call(t, adapterToken, "POST", base+"/observations/events", attemptPageRequest(), 503)
		check(adapterHTTP(sources(true), store))
		if east.Load() != 2 || west.Load() != 0 || search.Load() != 2 {
			t.Fatal(east.Load(), west.Load(), search.Load())
		}
		router := adapterHTTP(d, store)
		verifyMemberRestrictions(t, router, base)
		verifySourceSwitch(t, d, store, offline, pub, ids["events"])
		checkStoredESConflict(t, db, router, pub, ids["attempts"])
		router.call(t, adapterToken, "POST", base+"/observations/never-configured", attemptPageRequest(), 404)
		_, err = db.Exec("UPDATE bindings SET resource_ref='/other' WHERE id=$1", ids["events"])
		requireDirectorySQL(t, err)
		failed := router.call(t, adapterToken, "POST", base+"/observations/events", attemptPageRequest(), 422)
		if failed["code"] != "binding_integrity_failed" {
			t.Fatal(failed)
		}
		_, err = db.Exec("DELETE FROM bindings WHERE id=$1", ids["events"])
		requireDirectorySQL(t, err)
		for _, dataset := range []string{"events", "attempts"} {
			result := router.call(t, adapterToken, "POST", base+"/observations/"+dataset, attemptPageRequest(), 422)
			if result["code"] != "binding_integrity_failed" {
				t.Fatal(result)
			}
		}
		if east.Load() != 5 || west.Load() != 0 || search.Load() != 4 || trace.reads.Load() != 2 {
			t.Fatal(failed, east.Load(), west.Load(), search.Load(), trace.reads.Load())
		}
	})
}

func checkStoredESConflict(t *testing.T, db *sql.DB, h datasetHTTP, pub, id string) {
	t.Helper()
	var definition string
	requireDirectorySQL(t, db.QueryRow("SELECT definition_id FROM publications WHERE id=$1", pub).Scan(&definition))
	// An empty slice used to disappear when recomputing the legacy digest.
	_, err := db.Exec(`UPDATE bindings SET mapping=mapping || '{"query_templates":[]}'::jsonb WHERE id=$1`, id)
	requireDirectorySQL(t, err)
	path := "/v1/projects/P/publications/" + pub
	for _, got := range []map[string]any{
		h.call(t, adapterToken, "POST", path+"/observations/attempts", attemptPageRequest(), 422),
		h.call(t, adapterToken, "GET", path+"/dataset-bindings/attempts", nil, 422),
		h.call(t, adapterToken, "GET", "/v1/projects/P/definitions/"+definition+"/history/"+pub, nil, 422),
	} {
		if got["code"] != "binding_integrity_failed" || got["page"] != nil {
			t.Fatal(got)
		}
	}
	_, err = db.Exec("UPDATE bindings SET mapping=mapping-'query_templates' WHERE id=$1", id)
	requireDirectorySQL(t, err)
	got := h.call(t, adapterToken, "GET", path+"/dataset-bindings/attempts", nil, 200)
	if got["binding_id"] != id {
		t.Fatal(got)
	}
}

func verifySourceSwitch(t *testing.T, d transport.Directory, store postgres.Store, offline datasetHTTP, pub, original string) {
	t.Helper()
	h := adapterHTTP(d, store)
	ctx := t.Context()
	draft, err := store.ReadProjectDraft(ctx, "P", "capabilities")
	requireDirectorySQL(t, err)
	_, err = store.SaveProjectDraft(ctx, "writer", "capabilities", []byte(draft.YAML), draft.Revision, draft.BoundDraft)
	requireDirectorySQL(t, err)
	root := "/v1/projects/P/definitions/" + draft.Definition
	bad := offline.call(t, adapterToken, "POST", root+"/publications", map[string]any{"revision": draft.Revision + 1, "expected_publication": pub, "request_id": "unconfigured"}, 422)
	if bad["code"] != "source_registration_mismatch" {
		t.Fatal(bad)
	}
	draft, err = store.ReadProjectDraft(ctx, "P", "capabilities")
	requireDirectorySQL(t, err)
	if draft.ActivePublication != pub || draft.ActiveRevision != 1 {
		t.Fatal("failed publication switched active binding")
	}
	es := attemptDataset()
	es.Dataset = "events"
	draft.HTTP = nil
	draft.Datasets = append(draft.Datasets, es)
	_, err = store.SaveProjectDraft(ctx, "writer", "capabilities", []byte(draft.YAML), draft.Revision, draft.BoundDraft)
	requireDirectorySQL(t, err)
	saved, err := store.ReadProjectDraft(ctx, "P", "capabilities")
	requireDirectorySQL(t, err)
	verifyDraftObservationPreview(t, h, saved)
	read := func(path, wantPub, id string) {
		t.Helper()
		got := h.call(t, adapterToken, "POST", path+"/observations/events", attemptPageRequest(), 200)
		if got["publication_id"] != wantPub || got["binding_id"] != id {
			t.Fatal(got)
		}
	}
	read(root, pub, original)
	change := map[string]any{"revision": saved.Revision, "request_id": "switch", "expected_publication": pub}
	second := h.call(t, adapterToken, "POST", root+"/publications", change, 201)["publication_id"].(string)
	current, err := store.ReadDatasetBinding(ctx, "P", second, "events")
	requireDirectorySQL(t, err)
	read(root, second, current.ID)
	read("/v1/projects/P/publications/"+pub, pub, original)
	change["target_publication"], change["expected_publication"], change["request_id"] = pub, second, "rollback"
	rejected := offline.call(t, adapterToken, "POST", root+"/rollback", change, 422)
	if rejected["code"] != "source_registration_mismatch" {
		t.Fatal(rejected)
	}
	back := h.call(t, adapterToken, "POST", root+"/rollback", change, 201)["publication_id"].(string)
	read(root, back, original)
}

func verifyDraftObservationPreview(t *testing.T, h datasetHTTP, saved catalog.ProjectDraft) {
	t.Helper()
	const root = "/v1/projects/P/definitions/capabilities/draft/observations/"
	sample := attemptPageRequest()
	sample["revision"] = saved.Revision - 1
	h.call(t, adapterToken, "POST", root+"events", sample, 409)
	sample["revision"] = saved.Revision
	h.call(t, adapterToken, "POST", root+"absent", sample, 404)
	h.call(t, adapterToken, "POST", root+"requests", sample, 422)
	got := h.call(t, adapterToken, "POST", root+"events", sample, 200)
	page := got["page"].(map[string]any)
	if got["definition_id"] != saved.Definition || got["draft_revision"] != float64(saved.Revision) || got["dataset"] != "events" || got["source_ref"] != "es" || got["version"] != "v1" || got["truncated"] != true {
		t.Fatal(got)
	}
	if len(page["items"].([]any)) != 2 || page["next_cursor"] != nil || got["publication_id"] != nil || got["binding_id"] != nil || got["binding_digest"] != nil {
		t.Fatal(got)
	}
}

func checkPublishedSources(t *testing.T, router datasetHTTP, db *sql.DB, pub string, ids map[string]string) {
	t.Helper()
	base := "/v1/projects/P/publications/" + pub
	// Captured from the legacy publication code with the same three declarations.
	want := map[string]string{
		"events":   "ff34fb34c491177680a9241b7a14b2f793ba9fd4eedf83698e77e15eb01a8a4d",
		"attempts": "32121bd834eddc9a3cbebdb6b306e78ac04afbef680c1c10df4b12065e46bf10",
		"requests": "a62fc04815ed0dcefff30397c65e6205d4da847066e052b47cd77e711d5c71f6",
	}

	for _, k := range []string{"events", "attempts", "requests"} {
		var id, digest string
		requireDirectorySQL(t, db.QueryRow("SELECT b.id,b.digest FROM bindings b JOIN publications p ON b.version_id=p.version_id WHERE p.id=$1 AND b.dataset_code=$2", pub, k).Scan(&id, &digest))
		path, body := "/observations/"+k, attemptPageRequest()
		if k == "requests" {
			path = "/counts/requests"
			body = map[string]any{"start_us": 0, "end_us": 10, "as_of_us": 3}
		}
		got := router.call(t, adapterToken, "POST", base+path, body, 200)
		if got["binding_id"] != id || got["binding_digest"] != digest || got["publication_id"] != pub || got["dataset"] != k {
			t.Fatal(got)
		}
		if k == "requests" {
			if got["count"] != float64(1) {
				t.Fatal(got)
			}
		} else if len(got["page"].(map[string]any)["items"].([]any)) != map[string]int{"events": 0, "attempts": 2}[k] {
			t.Fatal(got)
		}
		if digest != want[k] || id == "" || ids[k] != "" && ids[k] != id {
			t.Fatal(k, id, digest)
		}
		ids[k] = id
	}

}

func verifyMemberRestrictions(t *testing.T, h datasetHTTP, base string) {
	t.Helper()
	names := []string{"events", "attempts", "requests"}
	meta := h.call(t, adapterToken, "POST", base+"/source-capabilities", map[string]any{"datasets": names}, 200)
	body := map[string]any{"group_id": "g", "membership_at_us": 1, "sample_at_us": 1, "as_of_us": 2}
	for _, name := range names {
		decision := contractOperations(t, meta, name)["member_sum"].(map[string]any)
		got := h.call(t, adapterToken, "POST", base+"/member-sums/"+name, body, 422)
		if decision["supported"] != false || decision["code"] != "member_sum_unsupported" || got["code"] != decision["code"] {
			t.Fatalf("%s: member decision=%v, response=%v", name, decision, got)
		}
	}
	h.call(t, adapterToken, "POST", base+"/member-sums/never-configured", body, 404)
}
