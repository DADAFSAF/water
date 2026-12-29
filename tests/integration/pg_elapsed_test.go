//go:build integration

package integration

import (
	"context"
	"database/sql"
	"fmt"
	"testing"

	"github.com/DADAFSAF/water/internal/catalog"
	pg "github.com/DADAFSAF/water/internal/source/postgres"
	"github.com/DADAFSAF/water/internal/storage/postgres"
	"github.com/DADAFSAF/water/internal/transport"
)

func elapsedTemplate(t *testing.T, r *pg.CountRegistry, name string) catalog.DatasetBinding {
	t.Helper()
	b := catalog.DatasetBinding{Dataset: name, Adapter: "postgres", Source: "events", Resource: name, DatasetMapping: catalog.DatasetMapping{Version: "v1", Fields: map[string]string{"project_id": "project", "object_id": "subject", "record_id": "id", "revision": "rev", "occurred_at_us": "happened", "available_at_us": "visible", "retracted": "withdrawn", "coverage_complete": "covered"}}}
	template := catalog.NamedTemplate{Name: "elapsed"}
	template.Fields = []string{"object_id", "record_id", "revision", "occurred_at_us", "available_at_us", "retracted", "coverage_complete"}
	template.Filters = []string{"object_id"}
	sqlText, err := r.GenerateTemplate("P", b, template.Fields, template.Filters)
	requireDirectorySQL(t, err)
	template.Generated, template.SQL = sqlText, sqlText
	b.Named = []catalog.NamedTemplate{template}
	return b
}

func TestPGElapsed(t *testing.T) {
	withCatalog(t, func(t *testing.T, db *sql.DB, store postgres.Store) {
		var schema string
		requireDirectorySQL(t, db.QueryRowContext(t.Context(), "select current_schema()").Scan(&schema))
		_, err := db.ExecContext(t.Context(), `CREATE TABLE starts(project text,subject text,id text,rev bigint,happened bigint,visible bigint,withdrawn bool,covered bool);
        CREATE TABLE ends (LIKE starts);
        INSERT INTO starts VALUES ('P','x','a',1,10,10,false,true),('P','y','outside',1,1,1,false,true),('Q','x','foreign',1,1,1,false,true);
        INSERT INTO ends VALUES ('P','x','b',1,20,25,false,true),('P','x','b',2,40,35,false,true),
        ('P','x','b',3,21,45,false,true),('P','x','b',4,21,50,true,true),('P','x','c',1,30,55,false,false),
        ('P','x','c',2,30,56,false,true),('P','x','c',2,31,57,false,true),
        ('P','x','c',3,32,58,false,true),('P','x','c',4,32,59,true,true);
        INSERT INTO ends SELECT 'P','x','later-'||i,1,30,70,false,true FROM generate_series(1,201) i;`)
		requireDirectorySQL(t, err)
		reg, err := pg.NewCountRegistry(db, fmt.Sprintf(`[{"scope":"P","source_ref":"events","resource_ref":"starts","version":"v1","schema":%q,"relation":"starts"},{"scope":"P","source_ref":"events","resource_ref":"ends","version":"v1","schema":%q,"relation":"ends"}]`, schema, schema))
		requireDirectorySQL(t, err)
		d := transport.Directory{Store: store, Bindings: store, CountSources: reg, ProjectExists: func(context.Context, string) (bool, error) { return true, nil }}
		store.ValidateSources = d.ValidateSources
		store.ValidateTemplates = reg.ValidateTemplates
		bound := catalog.BoundDraft{Scope: "P", Datasets: []catalog.DatasetBinding{elapsedTemplate(t, reg, "starts"), elapsedTemplate(t, reg, "ends")}, Elapsed: &catalog.ElapsedSpec{Start: "starts", End: "ends"}}
		id, err := store.SaveProjectDraft(t.Context(), "writer", "elapsed", []byte("namespace: P\nsubject: item\nidentity: [id]\naxis: state\nstart: began\ntarget: done"), 0, bound)
		requireDirectorySQL(t, err)
		h := datasetHTTP{d.Routes(store, nil, []transport.Client{{Name: "reader", Scope: "P", Token: "test", Queries: true, Directory: true}}, nil, nil, nil)}
		path := "/v1/projects/P/definitions/"
		body := map[string]any{"revision": 1, "object_id": "x", "start_us": 0, "end_us": 40, "as_of_us": 25}
		draft := h.call(t, "test", "POST", path+"elapsed/draft/elapsed", body, 200)
		if draft["elapsed_us"] != float64(10) {
			t.Fatal(draft)
		}
		pub, err := store.SwitchProjectDraft(t.Context(), catalog.Change{Scope: "P", Definition: id, Actor: "writer", Revision: 1, RequestID: "pg-elapsed"})
		requireDirectorySQL(t, err)
		delete(body, "revision")
		startsOnly, err := pg.NewCountRegistry(db, fmt.Sprintf(`[{"scope":"P","source_ref":"events","resource_ref":"starts","version":"v1","schema":%q,"relation":"starts"}]`, schema))
		requireDirectorySQL(t, err)
		partial := transport.Directory{Bindings: store, CountSources: startsOnly}
		reader := datasetHTTP{partial.Routes(store, nil, []transport.Client{{Name: "reader", Scope: "P", Token: "test", Queries: true}}, nil, nil, nil)}
		got := reader.call(t, "test", "POST", path+id+"/elapsed", body, 200)
		end := got["end"].(map[string]any)
		if got["elapsed_us"] != nil || end["reason"] != "source_unconfigured" || end["page"] != nil || got["start"].(map[string]any)["page"] == nil {
			t.Fatal("partial PG registration lost or invented evidence", got)
		}
		for _, tc := range []struct {
			cut    int
			value  any
			reason any
		}{
			{24, nil, "incomplete_coverage"}, {25, float64(10), nil}, {35, nil, "object_unknown"}, {45, float64(11), nil}, {50, nil, "missing_observation"}, {55, nil, "incomplete_coverage"}, {56, float64(20), nil}, {57, nil, "conflicting_revision"},
			{58, nil, "conflicting_revision"}, {59, nil, "conflicting_revision"}, {70, nil, "source_failed"}, {25, float64(10), nil},
		} {
			body["as_of_us"] = tc.cut
			body["revision"] = 1
			preview := h.call(t, "test", "POST", path+"elapsed/draft/elapsed", body, 200)
			if preview["draft_revision"] != float64(1) || preview["publication_id"] != nil || preview["elapsed_us"] != tc.value || preview["end"].(map[string]any)["reason"] != tc.reason {
				t.Fatal("draft", tc.cut, preview)
			}
			delete(body, "revision")
			got := h.call(t, "test", "POST", path+id+"/elapsed", body, 200)
			end := got["end"].(map[string]any)
			if got["publication_id"] != pub || got["elapsed_us"] != tc.value || end["reason"] != tc.reason || end["binding_id"] == nil || end["binding_digest"] == nil {
				t.Fatalf("cut %d: %v", tc.cut, got)
			}
		}
	})
}
