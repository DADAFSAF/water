//go:build integration

package integration

import (
	"database/sql"
	"strings"
	"testing"

	"github.com/DADAFSAF/water/internal/storage/postgres"
	"github.com/DADAFSAF/water/migrations"
)

func TestWaterSchemaBaseline(t *testing.T) {
	withCatalog(t, func(t *testing.T, db *sql.DB, _ postgres.Store) {
		ctx := t.Context()
		var tables string
		requireDirectorySQL(t, db.QueryRowContext(ctx, `SELECT string_agg(tablename,',' ORDER BY tablename COLLATE "C")
 FROM pg_tables WHERE schemaname=current_schema()`).Scan(&tables))
		const want = "audit_events,bindings,definition_versions,definitions,endpoints,evidence_refs,modules,publications,runs,water_migrations"
		if tables != want {
			t.Fatalf("unexpected Water tables: %s", tables)
		}
		const migration = "009_endpoints.sql"
		_, err := db.ExecContext(ctx, "UPDATE water_migrations SET digest='invalid' WHERE name=$1", migration)
		requireDirectorySQL(t, err)
		if err = migrations.Apply(ctx, db); err == nil || !strings.Contains(err.Error(), "migration changed: "+migration) {
			t.Fatalf("expected digest failure, got %v", err)
		}
		var count int
		requireDirectorySQL(t, db.QueryRowContext(ctx, "SELECT count(*) FROM water_migrations").Scan(&count))
		if count != 9 {
			t.Fatalf("expected nine recorded migrations, got %d", count)
		}
	})
}
