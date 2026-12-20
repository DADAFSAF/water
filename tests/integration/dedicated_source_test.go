//go:build integration

package integration

import (
	"database/sql"
	"fmt"
	"strings"
	"testing"

	"github.com/DADAFSAF/water/internal/catalog"
	"github.com/DADAFSAF/water/internal/source"
	pg "github.com/DADAFSAF/water/internal/source/postgres"
	"github.com/DADAFSAF/water/internal/storage/postgres"
)

func TestDedicatedRelation(t *testing.T) {
	withCatalog(t, func(t *testing.T, db *sql.DB, _ postgres.Store) {
		var schema string
		requireDirectorySQL(t, db.QueryRowContext(t.Context(), "SELECT current_schema()").Scan(&schema))
		_, err := db.ExecContext(t.Context(), `CREATE TABLE private_events(id text, started bigint, available bigint);
 INSERT INTO private_events VALUES ('one',1,2),('late',1,10)`)
		requireDirectorySQL(t, err)
		entry := fmt.Sprintf(`{"scope":"P","source_ref":"pg","resource_ref":"events","version":"v1","schema":%q,"relation":"private_events","dedicated":true}`, schema)
		if _, err := pg.NewCountRegistry(db, "["+entry+","+strings.Replace(entry, `"P"`, `"Q"`, 1)+"]"); err == nil {
			t.Fatal("two owners accepted")
		}
		registry, err := pg.NewCountRegistry(db, "["+entry+"]")
		requireDirectorySQL(t, err)
		b := catalog.DatasetBinding{Adapter: "postgres", Source: "pg", Resource: "events", Dataset: "rows", DatasetMapping: catalog.DatasetMapping{Version: "v1", Fields: map[string]string{"project_id": catalog.DedicatedScope, "occurred_at_us": "started", "available_at_us": "available", "record_id": "id"}}}
		reader, err := registry.Resolve("P", b)
		requireDirectorySQL(t, err)
		got, err := reader.Aggregate(t.Context(), source.AggregateQuery{Project: "P", EndUS: 4, AsOfUS: 4})
		requireDirectorySQL(t, err)
		if len(got.Groups) != 1 || *got.Groups[0].Count != 1 {
			t.Fatal(got)
		}
		fields := []string{"record_id"}
		baseline, err := registry.GenerateTemplate("P", b, fields, nil)
		requireDirectorySQL(t, err)
		b.Query = &catalog.QueryTemplate{Generated: baseline, SQL: baseline, Fields: fields}
		start, end := int64(0), int64(4)
		rows, err := registry.QueryTemplate(t.Context(), "P", b, pg.Request{StartUS: &start, EndUS: &end, AsOfUS: &end, Page: 1, PageSize: 10})
		requireDirectorySQL(t, err)
		if fmt.Sprint(rows) != "[[one]]" {
			t.Fatal(rows)
		}
		if _, err := registry.Resolve("Q", b); err == nil {
			t.Fatal("foreign owner")
		}
		shared, err := pg.NewCountRegistry(db, "["+strings.Replace(entry, "true", "false", 1)+"]")
		requireDirectorySQL(t, err)
		if _, err := shared.Resolve("P", b); err == nil {
			t.Fatal("shared view accepted dedicated mapping")
		}
		if _, err := shared.GenerateTemplate("P", b, fields, nil); err == nil {
			t.Fatal("shared template accepted dedicated mapping")
		}
	})
}
