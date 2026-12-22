//go:build integration

package integration

import (
	"database/sql"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/DADAFSAF/water/internal/catalog"
	pg "github.com/DADAFSAF/water/internal/source/postgres"
	"github.com/DADAFSAF/water/internal/storage/postgres"
	"github.com/DADAFSAF/water/internal/transport"
)

// Each upstream SQL emits occurrence, visibility and a canonical observation.
// Compare both the independent SQL result and the published HTTP response.
func TestUpstreamReference(t *testing.T) {
	for _, tc := range []struct {
		name       string
		cutoff     int
		early, all string
	}{
		{"warehouse", 20, "19/20/O/100/closed/a", "19/20/O/100/closed/a,19/35/O/100/paid/a,29/35/O/100/closed/b"},
		{"attribution", 30, "30/x/first,30/y/unassigned", "30/x/first,30/y/unassigned,35/x/late,35/y/unassigned"},
		{"share", 9, "x/a/100/51,x/b/100/50", "x/a/100/51,x/b/100/50,y/a/100/26,y/b/100/77"},
		{"payment", 20, "20/A/2/100.00,20/B/1/20.00", "20/A/2/100.00,20/B/1/20.00,30/A/2/95.00,30/B/1/20.00"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			withCatalog(t, func(t *testing.T, db *sql.DB, store postgres.Store) {
				r := loadUpstream(t, db, tc.name, tc.all)
				verifyUpstream(t, store, r, snapshotCheck{0, tc.cutoff, 40, tc.early, tc.all})
			})
		})
	}
}

func loadUpstream(t *testing.T, db *sql.DB, name, want string) *pg.CountRegistry {
	t.Helper()
	data, err := os.ReadFile("../../testdata/lifecycle/" + name + "-reference.sql")
	requireDirectorySQL(t, err)
	_, err = db.ExecContext(t.Context(), "CREATE TABLE facts(project text DEFAULT 'P', id bigint GENERATED ALWAYS AS IDENTITY, occurred bigint, available bigint, payload text); INSERT INTO facts(occurred,available,payload) "+string(data))
	requireDirectorySQL(t, err)
	var schema, got string
	err = db.QueryRowContext(t.Context(), "SELECT current_schema(),string_agg(payload,',' ORDER BY payload) FROM facts").Scan(&schema, &got)
	requireDirectorySQL(t, err)
	if got != want {
		t.Fatalf("upstream: want %s, got %s", want, got)
	}
	_, err = db.ExecContext(t.Context(), "INSERT INTO facts(project,occurred,available,payload) VALUES ('Q',0,0,'other'),('P',40,40,'right-edge')")
	requireDirectorySQL(t, err)
	r, err := pg.NewCountRegistry(db, fmt.Sprintf(`[{"scope":"P","source_ref":"pg","resource_ref":"facts","version":"v1","schema":%q,"relation":"facts"}]`, schema))
	requireDirectorySQL(t, err)
	return r
}

func publishUpstream(t *testing.T, s postgres.Store, r *pg.CountRegistry) (string, string) {
	t.Helper()
	s.ValidateTemplates = r.ValidateTemplates
	b := catalog.DatasetBinding{Dataset: "facts", Adapter: "postgres", Source: "pg", Resource: "facts", DatasetMapping: catalog.DatasetMapping{Version: "v1", Fields: map[string]string{"project_id": "project", "occurred_at_us": "occurred", "available_at_us": "available", "record_id": "id", "value": "payload"}}}
	fields := []string{"value"}
	sqlText, err := r.GenerateTemplate("P", b, fields, nil)
	requireDirectorySQL(t, err)
	b.Query = &catalog.QueryTemplate{Fields: fields, SQL: sqlText, Generated: sqlText}
	raw := []byte("namespace: P\nsubject: fact\nidentity: [id]\naxis: state\nstart: began\ntarget: done")
	id, err := s.SaveProjectDraft(t.Context(), "writer", "facts", raw, 0, catalog.BoundDraft{Scope: "P", Datasets: []catalog.DatasetBinding{b}})
	requireDirectorySQL(t, err)
	pub, err := s.SwitchProjectDraft(t.Context(), catalog.Change{Scope: "P", Definition: id, Actor: "writer", Revision: 1, RequestID: "facts-v1"})
	requireDirectorySQL(t, err)
	return id, pub
}

func upstreamValues(t *testing.T, raw any) string {
	t.Helper()
	rows, ok := raw.([]any)
	if !ok {
		t.Fatalf("invalid result: %v", raw)
	}
	var values []string
	for _, row := range rows {
		cells, ok := row.([]any)
		if !ok || len(cells) != 1 {
			t.Fatalf("invalid row: %v", row)
		}
		values = append(values, fmt.Sprint(cells[0]))
	}
	slices.Sort(values)
	return strings.Join(values, ",")
}

type snapshotCheck struct {
	before, cutoff, final int
	early, all            string
}

func verifyUpstream(t *testing.T, store postgres.Store, r *pg.CountRegistry, tc snapshotCheck) {
	t.Helper()
	id, pub := publishUpstream(t, store, r)
	token := strings.Repeat("x", 32)
	dir := transport.Directory{Store: store, Bindings: store, CountSources: r}
	api := datasetHTTP{dir.Routes(store, nil, []transport.Client{{Name: "reader", Scope: "P", Token: token, Queries: true}}, nil, nil, nil)}
	path := "/v1/projects/P/definitions/" + id + "/sql-results/facts"
	for _, check := range []struct {
		cutoff int
		want   string
	}{{tc.before, ""}, {tc.cutoff, tc.early}, {tc.final, tc.all}, {tc.cutoff, tc.early}} {
		query := map[string]any{"start_us": 0, "end_us": 40, "as_of_us": check.cutoff, "page": 1, "page_size": 20}
		result := api.call(t, token, "POST", path, query, 200)
		if result["publication_id"] != pub || upstreamValues(t, result["rows"]) != check.want {
			t.Fatalf("cutoff %d: %v", check.cutoff, result)
		}
	}
}
