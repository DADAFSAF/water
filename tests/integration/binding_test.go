//go:build integration

package integration

import (
	"database/sql"
	"errors"
	"os"
	"testing"

	"github.com/DADAFSAF/water/internal/catalog"
	"github.com/DADAFSAF/water/internal/storage/postgres"
)

func TestPublishedHTTPBindings(t *testing.T) {
	withCatalog(t, verifyPublishedHTTPBindings)
}

func verifyPublishedHTTPBindings(t *testing.T, pool *sql.DB, s postgres.Store) {
	t.Helper()
	ctx := t.Context()
	source, err := os.ReadFile("../../testdata/lifecycle/definition.yaml")
	requireDirectorySQL(t, err)
	v1 := catalog.HTTPBinding{Dataset: "receipt", Service: "mall", Path: "/observations/receipt", Contract: "observations-v1"}
	paid := catalog.HTTPBinding{Dataset: "payment", Service: "mall", Path: "/observations/payment", Contract: "observations-v1"}
	draft := catalog.BoundDraft{Scope: "mall-project", HTTP: []catalog.HTTPBinding{paid, v1}}
	definition, err := s.SaveBound(ctx, "tester", "bound", source, 0, draft)
	requireDirectorySQL(t, err)
	change := catalog.Change{Definition: definition, Scope: "other", Actor: "tester", RequestID: "wrong-scope", Revision: 1}
	_, err = s.Switch(ctx, change)
	expectBindingError(t, err, catalog.ErrInvalidBinding)

	change.Scope, change.RequestID = draft.Scope, "bound-one"
	first, err := s.Switch(ctx, change)
	requireDirectorySQL(t, err)
	original := assertBinding(t, s, first, v1)
	assertBinding(t, s, first, paid)
	_, err = s.ReadHTTPBinding(ctx, "other", first, v1.Dataset)
	expectBindingError(t, err, catalog.ErrBindingNotFound)
	_, err = s.ReadHTTPBinding(ctx, draft.Scope, first, "missing")
	expectBindingError(t, err, catalog.ErrBindingNotFound)

	v2 := v1
	v2.Path = "/observations/receipt-v2"
	draft.HTTP[1] = v2
	_, err = s.SaveBound(ctx, "tester", "bound", source, 1, draft)
	requireDirectorySQL(t, err)
	if got := assertBinding(t, s, first, v1); got != original {
		t.Fatal("draft changed the old binding")
	}
	// An edit through the existing YAML-only API keeps the binding draft.
	_, err = s.Save(ctx, "tester", "bound", source, 2)
	requireDirectorySQL(t, err)
	change.ExpectedPublication, change.Revision, change.RequestID = first, 3, "fail-bound"
	_, err = pool.ExecContext(ctx, "ALTER TABLE audit_events ADD CONSTRAINT fail_bound CHECK(request_id <> 'fail-bound')")
	requireDirectorySQL(t, err)
	if _, err = s.Switch(ctx, change); err == nil {
		t.Fatal("expected audit failure")
	}
	assertBindingRollback(t, pool, first)

	change.RequestID = "bound-two"
	second, err := s.Switch(ctx, change)
	requireDirectorySQL(t, err)
	current := assertBinding(t, s, second, v2)
	if current.ID == original.ID || current.Digest == original.Digest {
		t.Fatal("new source reused old binding identity")
	}
	assertBinding(t, s, first, v1)
	var version string
	requireDirectorySQL(t, pool.QueryRowContext(ctx, "SELECT version_id FROM publications WHERE id=$1", first).Scan(&version))
	change.ExpectedPublication, change.RollbackTo, change.RequestID = second, version, "bound-rollback"
	historical, err := s.Switch(ctx, change)
	requireDirectorySQL(t, err)
	if got := assertBinding(t, s, historical, v1); got != original {
		t.Fatal("rollback did not restore original binding")
	}
}

func assertBindingRollback(t *testing.T, pool *sql.DB, first string) {
	t.Helper()
	var snapshots, bindings int
	var active string
	requireDirectorySQL(t, pool.QueryRowContext(t.Context(), `SELECT
  (SELECT count(*) FROM definition_versions),
  (SELECT count(*) FROM bindings),
  (SELECT id FROM publications WHERE effective_to IS NULL)`).Scan(&snapshots, &bindings, &active))
	if snapshots != 1 || bindings != 2 || active != first {
		t.Fatal("failed publication left partial state")
	}
}

func assertBinding(t *testing.T, s postgres.Store, pub string, want catalog.HTTPBinding) catalog.PublishedHTTPBinding {
	t.Helper()
	got, err := s.ReadHTTPBinding(t.Context(), "mall-project", pub, want.Dataset)
	requireDirectorySQL(t, err)
	if got.HTTPBinding != want || got.ID == "" || got.Digest == "" {
		t.Fatalf("binding = %+v, want %+v", got, want)
	}
	return got
}

func expectBindingError(t *testing.T, got, want error) {
	t.Helper()
	if !errors.Is(got, want) {
		t.Fatalf("binding error = %v, want %v", got, want)
	}
}
