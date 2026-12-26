//go:build integration

package integration

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/DADAFSAF/water/internal/catalog"
	"github.com/DADAFSAF/water/internal/core/semantic"
	"github.com/DADAFSAF/water/internal/storage/postgres"
)

func TestEndpointInterruptedRegistration(t *testing.T) {
	withCatalog(t, func(t *testing.T, db *sql.DB, s postgres.Store) {
		ctx := t.Context()
		period := catalog.Period{From: time.UnixMicro(0)}
		module, err := s.CreateModule(ctx, catalog.Module{ProjectID: "P", Name: "m", Period: period})
		requireDirectorySQL(t, err)
		v1 := publishDirectoryType(t, s, "P", "", "integer", 1)
		timeout := "0"
		e := catalog.Endpoint{ModuleID: module, Name: "original", Method: "GET", Path: "/sample", Period: period,
			TypePublication: v1, Attributes: semantic.Attributes{"extras": {"timeout": &timeout}}}
		lock, err := db.BeginTx(ctx, nil)
		requireDirectorySQL(t, err)
		defer func() { _ = lock.Rollback() }()
		_, err = lock.ExecContext(ctx, "LOCK TABLE endpoints IN ACCESS EXCLUSIVE MODE")
		requireDirectorySQL(t, err)
		blocked, cancel := context.WithTimeout(ctx, 250*time.Millisecond)
		_, err = s.CreateEndpoint(blocked, "P", e)
		cancel()
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("waiting insert: %v", err)
		}
		stopped, stop := context.WithCancel(ctx)
		stop()
		if _, err = s.CreateEndpoint(stopped, "P", e); !errors.Is(err, context.Canceled) {
			t.Fatalf("cancelled registration: %v", err)
		}
		requireDirectorySQL(t, lock.Rollback())
		publishDirectoryType(t, s, "P", v1, "boolean", 2)
		id, err := s.CreateEndpoint(ctx, "P", e)
		requireDirectorySQL(t, err)
		requireDirectorySQL(t, s.RenameEndpoint(ctx, "P", module, id, "renamed"))
		// Force a fresh connection and repository. No result can come from the old session.
		s.DB.SetMaxIdleConns(0)
		fresh := postgres.Store{DB: s.DB}
		rows, err := fresh.ListEndpoints(ctx, "P", module, 0, 10)
		requireDirectorySQL(t, err)
		if len(rows) != 1 || rows[0].ID != id || rows[0].Name != "renamed" || rows[0].TypePublication != v1 {
			t.Fatal(rows)
		}
		if value := rows[0].Attributes["extras"]["timeout"]; value == nil || *value != "0" {
			t.Fatal(rows)
		}
	})
}

func TestPublicationInterruptedAndRetried(t *testing.T) {
	withCatalog(t, func(t *testing.T, db *sql.DB, s postgres.Store) {
		ctx := t.Context()
		v1 := publishDirectoryType(t, s, "P", "", "integer", 1)
		id, err := s.Save(ctx, "tester", "handlers", []byte("namespace: P\nsubject: handler\nidentity: [id]"), 1)
		requireDirectorySQL(t, err)
		change := catalog.Change{Definition: id, Scope: "P", Actor: "tester", RequestID: "retry", Revision: 2, ExpectedPublication: v1}
		tx, err := db.BeginTx(ctx, nil)
		requireDirectorySQL(t, err)
		defer func() { _ = tx.Rollback() }()
		// Block the final audit write after the version and publication were staged.
		_, err = tx.ExecContext(ctx, "LOCK TABLE audit_events IN ACCESS EXCLUSIVE MODE")
		requireDirectorySQL(t, err)
		wait, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
		_, err = s.Switch(wait, change)
		cancel()
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("expected publish timeout, got %v", err)
		}
		requireDirectorySQL(t, tx.Rollback())
		active, err := s.ActivePublication(ctx, "P", id, time.Now())
		requireDirectorySQL(t, err)
		if active != v1 {
			t.Fatalf("interrupted publish switched to %s", active)
		}
		v2, err := s.Switch(ctx, change)
		requireDirectorySQL(t, err)
		if v2 == v1 {
			t.Fatal("retry did not advance publication")
		}
		var audits, versions int
		requireDirectorySQL(t, db.QueryRowContext(ctx, "SELECT (SELECT count(*) FROM audit_events WHERE request_id='retry'),(SELECT count(*) FROM definition_versions)").Scan(&audits, &versions))
		if audits != 1 || versions != 2 {
			t.Fatalf("audits=%d versions=%d", audits, versions)
		}
	})
}
