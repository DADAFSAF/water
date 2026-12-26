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
		if count != 10 {
			t.Fatalf("expected ten recorded migrations, got %d", count)
		}
	})
}

func TestUpgradeEndpointType(t *testing.T) {
	withCatalog(t, func(t *testing.T, db *sql.DB, s postgres.Store) {
		ctx := t.Context()
		// Recreate the 009 shape in the disposable schema with an existing endpoint.
		_, err := db.ExecContext(ctx, `ALTER TABLE endpoints DROP COLUMN attributes, DROP COLUMN type_publication_id;
 DELETE FROM water_migrations WHERE name='010_endpoint_type.sql';
 INSERT INTO modules(project_id,name,active_from) VALUES ('P','legacy',now());
 INSERT INTO endpoints(module_id,name,method,path,description,active_from)
 SELECT id,'legacy','GET','/old','',active_from FROM modules WHERE project_id='P'`)
		requireDirectorySQL(t, err)
		requireDirectorySQL(t, migrations.Apply(ctx, db))
		requireDirectorySQL(t, migrations.Apply(ctx, db))
		old, err := s.ReadEndpoint(ctx, "P", 1, 1)
		requireDirectorySQL(t, err)
		if old.Path != "/old" || old.Attributes != nil || old.TypePublication != "" {
			t.Fatal(old)
		}
	})
}
