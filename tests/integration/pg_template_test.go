//go:build integration

package integration

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/DADAFSAF/water/internal/catalog"
	pg "github.com/DADAFSAF/water/internal/source/postgres"
	"github.com/DADAFSAF/water/internal/storage/postgres"
	"github.com/DADAFSAF/water/internal/transport"
)

func TestPGTemplatePublication(t *testing.T) {
	withCatalog(t, func(t *testing.T, owner *sql.DB, store postgres.Store) {
		r := templateFixture(t, owner)
		store.ValidateTemplates = r.ValidateTemplates
		b := templateDataset(t, r)
		d := catalog.BoundDraft{Scope: "P", Datasets: []catalog.DatasetBinding{b}}
		raw := []byte("namespace: P\nsubject: request\nidentity: [id]\naxis: state\nstart: began\ntarget: done")
		id, err := store.SaveProjectDraft(t.Context(), "writer", "sql", raw, 0, d)
		requireDirectorySQL(t, err)
		c := catalog.Change{Scope: "P", Definition: id, Actor: "writer", Revision: 1, RequestID: "pg-v1"}
		original, err := store.SwitchProjectDraft(t.Context(), c)
		requireDirectorySQL(t, err)
		assertTemplateRows(t, store, r, original)
		verifyConfirmedTemplate(t, owner, store, original, b)
		verifyTemplateHTTP(t, store, r, b, id, original)
		b.Query.SQL += "; SELECT 1"
		_, err = store.SaveProjectDraft(t.Context(), "writer", "sql", raw, 1, d)
		requireDirectorySQL(t, err)
		c.ExpectedPublication, c.Revision, c.RequestID = original, 2, "pg-v2"
		if _, err := store.SwitchProjectDraft(t.Context(), c); !errors.Is(err, catalog.ErrInvalidBinding) {
			t.Fatal(err)
		}
		assertTemplateRows(t, store, r, original)
	})
}

func verifyConfirmedTemplate(t *testing.T, db *sql.DB, store postgres.Store, pub string, expected catalog.DatasetBinding) {
	t.Helper()
	saved, err := store.ReadDatasetBinding(t.Context(), "P", pub, "rows")
	requireDirectorySQL(t, err)
	if saved.Query == nil || saved.Query.Generated != expected.Query.Generated || saved.Query.SQL != expected.Query.SQL || saved.Query.SQL == saved.Query.Generated {
		t.Fatal("published template lost the confirmed ordering")
	}
	var dataset, digest string
	err = db.QueryRowContext(t.Context(), `SELECT detail->'sql_templates'->0->>'dataset',detail->'sql_templates'->0->>'digest'
 FROM audit_events WHERE target_kind='publication' AND target_ref=$1 AND request_id='pg-v1'`, pub).Scan(&dataset, &digest)
	requireDirectorySQL(t, err)
	if dataset != "rows" || digest == "" || digest != saved.Digest {
		t.Fatalf("template audit did not match the active binding for %s", pub)
	}
}

func templateFixture(t *testing.T, db *sql.DB) *pg.CountRegistry {
	t.Helper()
	var schema string
	requireDirectorySQL(t, db.QueryRowContext(t.Context(), "select current_schema()").Scan(&schema))
	_, err := db.ExecContext(t.Context(), `CREATE TABLE events(project text,started_at bigint,request_time bigint,available bigint,id text);
 INSERT INTO events VALUES ('P',1,1,1,'first'),('P',2,2,2,'second'),('Q',0,0,0,'other'),('P',3,3,10,'late');`)
	requireDirectorySQL(t, err)
	r, err := pg.NewCountRegistry(db, fmt.Sprintf(`[{"scope":"P","source_ref":"pg","resource_ref":"events","version":"v1","schema":%q,"relation":"events"},{"scope":"Q","source_ref":"pg","resource_ref":"events","version":"v1","schema":%q,"relation":"events"}]`, schema, schema))
	requireDirectorySQL(t, err)
	return r
}

func templateDraft(t *testing.T, r *pg.CountRegistry, b catalog.DatasetBinding) *catalog.QueryTemplate {
	t.Helper()
	fields := []string{"record_id"}
	baseline, err := r.GenerateTemplate("P", b, fields, nil)
	requireDirectorySQL(t, err)
	b.Fields["occurred_at_us"] = "request_time"
	other, err := r.GenerateTemplate("Q", b, fields, nil)
	requireDirectorySQL(t, err)
	b.Fields["occurred_at_us"] = "started_at"
	if !strings.Contains(other, `"request_time"`) || !strings.Contains(baseline, `"started_at"`) {
		t.Fatal(baseline, other)
	}
	edited := strings.Replace(baseline, `"started_at" DESC`, `"started_at" ASC`, 1)
	return &catalog.QueryTemplate{Fields: fields, Generated: baseline, SQL: edited}
}

func assertTemplateRows(t *testing.T, s postgres.Store, r *pg.CountRegistry, pub string) {
	t.Helper()
	b, err := s.ReadDatasetBinding(t.Context(), "P", pub, "rows")
	requireDirectorySQL(t, err)
	start, end := int64(0), int64(4)
	q := pg.Request{StartUS: &start, EndUS: &end, AsOfUS: &end, Page: 1, PageSize: 20}
	rows, err := r.QueryTemplate(t.Context(), "P", b.DatasetBinding, q)
	requireDirectorySQL(t, err)
	if len(rows) != 2 || rows[0][0] != "first" || rows[1][0] != "second" {
		t.Fatal(rows)
	}
	for _, edit := range []string{"DELETE FROM events", strings.Replace(b.Query.SQL, "$1", "$2", 1), strings.Replace(b.Query.SQL, "record_id", "other", 1)} {
		invalid := *b.Query
		invalid.SQL = edit
		candidate := b.DatasetBinding
		candidate.Query = &invalid
		_, err = r.QueryTemplate(t.Context(), "P", candidate, q)
		expectBindingError(t, err, catalog.ErrInvalidBinding)
	}
	_, err = r.QueryTemplate(t.Context(), "Q", b.DatasetBinding, q)
	// The same physical registration can exist in Q, but the service always
	// resolves the publication and its binding in the caller's scoped store.
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.ReadDatasetBinding(t.Context(), "Q", pub, "rows")
	expectBindingError(t, err, catalog.ErrBindingNotFound)
}

func verifyTemplateHTTP(t *testing.T, store postgres.Store, r *pg.CountRegistry, b catalog.DatasetBinding, id, pub string) {
	t.Helper()
	token := strings.Repeat("a", 32)
	d := transport.Directory{Store: store, Bindings: store, CountSources: r, ProjectExists: func(context.Context, string) (bool, error) { return true, nil }}
	h := datasetHTTP{d.Routes(store, nil, []transport.Client{{Name: "reader", Scope: "P", Token: token, Directory: true, Queries: true}}, nil, nil, nil)}
	prefix := "/v1/projects/P/"
	generated := h.call(t, token, "POST", prefix+"sql-templates/generate", map[string]any{"binding": b, "fields": b.Query.Fields}, 200)
	if generated["generated_sql"] != b.Query.Generated {
		t.Fatal(generated)
	}
	query := map[string]any{"start_us": 0, "end_us": 4, "as_of_us": 4, "page": 1, "page_size": 20, "binding": b}
	query["page_size"] = 21
	h.call(t, token, "POST", prefix+"sql-templates/preview", query, 400)
	query["page_size"] = 20
	query["page"] = 2
	h.call(t, token, "POST", prefix+"sql-templates/preview", query, 400)
	query["page"] = 1
	preview := h.call(t, token, "POST", prefix+"sql-templates/preview", query, 200)
	delete(query, "binding")
	current := h.call(t, token, "POST", prefix+"definitions/"+id+"/sql-results/rows", query, 200)
	if current["publication_id"] != pub || fmt.Sprint(preview["rows"]) != "[[first] [second]]" || fmt.Sprint(preview["rows"]) != fmt.Sprint(current["rows"]) {
		t.Fatal(preview, current)
	}
	// At cutoff 1 only "first" is visible. Check each path against the hand baseline.
	one := int64(1)
	zero, four := int64(0), int64(4)
	rows, err := r.QueryTemplate(t.Context(), "P", b, pg.Request{StartUS: &zero, EndUS: &four, AsOfUS: &one, Page: 1, PageSize: 20})
	requireDirectorySQL(t, err)
	if len(rows) != 1 || len(rows[0]) != 1 || rows[0][0] != "first" {
		t.Fatalf("template at 1: %v", rows)
	}
	query["as_of_us"] = one
	single := h.call(t, token, "POST", prefix+"definitions/"+id+"/sql-results/rows", query, 200)
	if single["publication_id"] != pub || fmt.Sprint(single["rows"]) != "[[first]]" {
		t.Fatalf("HTTP at 1: %v", single)
	}
	query["sql"] = b.Query.SQL
	h.call(t, token, "POST", prefix+"definitions/"+id+"/sql-results/rows", query, 400)
}

func templateDataset(t *testing.T, r *pg.CountRegistry) catalog.DatasetBinding {
	t.Helper()
	b := catalog.DatasetBinding{Dataset: "rows", Adapter: "postgres", Source: "pg", Resource: "events", DatasetMapping: catalog.DatasetMapping{Version: "v1",
		Fields: map[string]string{"project_id": "project", "occurred_at_us": "started_at", "available_at_us": "available", "record_id": "id"}}}
	b.Query = templateDraft(t, r, b)
	return b
}
