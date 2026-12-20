//go:build integration

package integration

import (
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/DADAFSAF/water/internal/catalog"

	"github.com/DADAFSAF/water/internal/storage/postgres"
	"github.com/DADAFSAF/water/migrations"
	"github.com/jackc/pgx/v5/pgconn"
)

func TestDirectoryUpgrade(t *testing.T) {
	withCatalog(t, func(t *testing.T, pool *sql.DB, _ postgres.Store) {
		var schema string
		requireDirectorySQL(t, pool.QueryRowContext(t.Context(), "SELECT current_schema()").Scan(&schema))
		schema += "_old"
		_, err := pool.ExecContext(t.Context(), "CREATE SCHEMA "+schema)
		requireDirectorySQL(t, err)
		defer cleanupSQL(t, pool, "DROP SCHEMA "+schema+" CASCADE")
		db, err := sql.Open("pgx", os.Getenv("WATER_TEST_DSN")+" search_path="+schema)
		requireDirectorySQL(t, err)
		defer closeDB(t, db)
		seedDirectoryUpgrade(t, db)
		requireDirectorySQL(t, migrations.Apply(t.Context(), db))
		requireDirectorySQL(t, migrations.Apply(t.Context(), db))
		var body string
		requireDirectorySQL(t, db.QueryRowContext(t.Context(), "SELECT draft->>'axis' FROM definitions WHERE code='legacy'").Scan(&body))
		if body != "phase" {
			t.Fatalf("legacy definition changed: %q", body)
		}
		verifyDirectory(t, db)
	})
}

func seedDirectoryUpgrade(t *testing.T, db *sql.DB) {
	t.Helper()
	ctx := t.Context()
	_, err := db.ExecContext(ctx, "CREATE TABLE water_migrations(name text PRIMARY KEY,digest text NOT NULL)")
	requireDirectorySQL(t, err)
	paths, err := filepath.Glob("../../migrations/00[1-7]_*.sql")
	requireDirectorySQL(t, err)
	if len(paths) != 7 {
		t.Fatal("expected seven legacy migrations")
	}
	for _, path := range paths {
		data, err := os.ReadFile(path)
		requireDirectorySQL(t, err)
		_, err = db.ExecContext(ctx, string(data))
		requireDirectorySQL(t, err)
		_, err = db.ExecContext(ctx, "INSERT INTO water_migrations VALUES ($1,$2)", filepath.Base(path), fmt.Sprintf("%x", sha256.Sum256(data)))
		requireDirectorySQL(t, err)
	}
	_, err = db.ExecContext(ctx, "INSERT INTO definitions(namespace,code,kind,owner_ref,draft) VALUES ('old','legacy','object','owner','{\"axis\":\"phase\"}')")
	requireDirectorySQL(t, err)
}

func verifyDirectory(t *testing.T, db *sql.DB) {
	t.Helper()
	ctx := t.Context()
	var modules, endpoints [2]int64
	var errs [2]error
	var jobs sync.WaitGroup
	for i, project := range []string{"Infra-P01", "Infra-P02"} {
		jobs.Go(func() {
			errs[i] = db.QueryRowContext(ctx, "INSERT INTO modules(project_id,name,active_from) VALUES ($1,'orders',now()) RETURNING id", project).Scan(&modules[i])
			if errs[i] != nil {
				return
			}
			errs[i] = db.QueryRowContext(ctx, "INSERT INTO endpoints(module_id,name,description,method,path,active_from) VALUES ($1,'detail','','GET','/orders/{id}',now()) RETURNING id", modules[i]).Scan(&endpoints[i])
		})
	}
	jobs.Wait()
	for _, err := range errs {
		requireDirectorySQL(t, err)
	}
	if modules[0] == modules[1] || endpoints[0] == endpoints[1] {
		t.Fatal("duplicate directory number")
	}
	_, err := db.ExecContext(ctx, "UPDATE endpoints SET name='order detail',updated_at=now() WHERE id=$1", endpoints[0])
	requireDirectorySQL(t, err)
	var project, name string
	requireDirectorySQL(t, db.QueryRowContext(ctx, "SELECT m.project_id,e.name FROM endpoints e JOIN modules m ON m.id=e.module_id WHERE e.id=$1", endpoints[0]).Scan(&project, &name))
	if project != "Infra-P01" || name != "order detail" {
		t.Fatal("rename changed identity or project")
	}
	rejectDirectorySQL(t, db, "23514", "UPDATE modules SET active_to=active_from WHERE id=$1", modules[0])
	rejectDirectorySQL(t, db, "23514", "UPDATE endpoints SET active_to=active_from WHERE id=$1", endpoints[0])
	rejectDirectorySQL(t, db, "23503", "UPDATE endpoints SET module_id=-1 WHERE id=$1", endpoints[0])
	rejectDirectorySQL(t, db, "23503", "DELETE FROM modules WHERE id=$1", modules[0])
}

func requireDirectorySQL(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func rejectDirectorySQL(t *testing.T, db *sql.DB, code, query string, id int64) {
	t.Helper()
	_, err := db.ExecContext(t.Context(), query, id)
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != code {
		t.Fatalf("expected SQLSTATE %s for %s, got %v", code, query, err)
	}
}

func TestDirectoryStore(t *testing.T) {
	withCatalog(t, func(t *testing.T, _ *sql.DB, store postgres.Store) {
		ctx := t.Context()
		period := catalog.Period{From: time.Unix(100, 0).UTC()}
		moduleID, err := store.CreateModule(ctx, catalog.Module{ProjectID: "Infra-P01", Name: "orders", Period: period})
		requireDirectorySQL(t, err)
		endpoint := catalog.Endpoint{ModuleID: moduleID, Name: "detail", Description: "order detail", Method: "POST", Path: "/orders/{id}", Period: period}
		endpointID, err := store.CreateEndpoint(ctx, "Infra-P01", endpoint)
		requireDirectorySQL(t, err)
		_, err = store.CreateEndpoint(ctx, "Infra-P02", endpoint)
		requireDirectoryMissing(t, err)
		_, err = store.ReadModule(ctx, "Infra-P02", moduleID)
		requireDirectoryMissing(t, err)
		_, err = store.ReadEndpoint(ctx, "Infra-P02", moduleID, endpointID)
		requireDirectoryMissing(t, err)
		_, err = store.ReadEndpoint(ctx, "Infra-P01", moduleID+1, endpointID)
		requireDirectoryMissing(t, err)
		requireDirectoryMissing(t, store.RenameModule(ctx, "Infra-P02", moduleID, "wrong"))
		requireDirectoryMissing(t, store.RenameEndpoint(ctx, "Infra-P02", moduleID, endpointID, "wrong"))
		requireDirectoryMissing(t, store.RenameEndpoint(ctx, "Infra-P01", moduleID+1, endpointID, "wrong"))
		requireDirectorySQL(t, store.RenameModule(ctx, "Infra-P01", moduleID, "commerce"))
		requireDirectorySQL(t, store.RenameEndpoint(ctx, "Infra-P01", moduleID, endpointID, "order detail"))
		module, err := store.ReadModule(ctx, "Infra-P01", moduleID)
		requireDirectorySQL(t, err)
		got, err := store.ReadEndpoint(ctx, "Infra-P01", moduleID, endpointID)
		requireDirectorySQL(t, err)
		if module.ID != moduleID || module.ProjectID != "Infra-P01" || module.Name != "commerce" ||
			got.ID != endpointID || got.ModuleID != moduleID || got.Name != "order detail" ||
			got.Description != endpoint.Description || got.Method != "POST" || got.Path != endpoint.Path ||
			!got.From.Equal(period.From) || got.To != nil {
			t.Fatalf("identity or metadata changed during rename: %+v %+v", module, got)
		}
	})
}

func requireDirectoryMissing(t *testing.T, err error) {
	t.Helper()
	if !errors.Is(err, catalog.ErrDirectoryNotFound) {
		t.Fatalf("expected directory record not found, got %v", err)
	}
}
