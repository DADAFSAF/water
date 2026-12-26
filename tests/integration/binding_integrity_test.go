//go:build integration

package integration

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/DADAFSAF/water/internal/catalog"
	"github.com/DADAFSAF/water/internal/storage/postgres"
)

func TestBindingIntegrity(t *testing.T) {
	withCatalog(t, verifyBindingIntegrity)
}

func verifyBindingIntegrity(t *testing.T, pool *sql.DB, s postgres.Store) {
	t.Helper()
	ctx := t.Context()
	data, err := os.ReadFile("../../testdata/lifecycle/definition.yaml")
	requireDirectorySQL(t, err)
	b := catalog.BoundDraft{Scope: "P", HTTP: []catalog.HTTPBinding{{Dataset: "raw", Service: "s", Contract: "v1", Path: "/rows"}},
		Datasets: []catalog.DatasetBinding{{Dataset: "stats", Adapter: "postgres", Source: "pg", Resource: "daily", DatasetMapping: catalog.DatasetMapping{Version: "v1", Fields: map[string]string{"project_id": "project"}}}}}
	id, err := s.SaveBound(ctx, "tester", "bound", data, 0, b)
	requireDirectorySQL(t, err)
	c := catalog.Change{Scope: "P", Definition: id, Actor: "tester", RequestID: "first", Revision: 1}
	first, err := s.Switch(ctx, c)
	requireDirectorySQL(t, err)
	release, err := s.ReadRelease(ctx, "P", id, first)
	requireDirectorySQL(t, err)
	_, err = s.SaveBound(ctx, "tester", "bound", data, 1, b)
	requireDirectorySQL(t, err)
	c.Revision, c.ExpectedPublication, c.RequestID = 2, first, "next"
	second, err := s.Switch(ctx, c)
	requireDirectorySQL(t, err)
	c.ExpectedPublication, c.RollbackTo, c.RequestID = second, release.Version, "rollback"
	for _, patch := range []string{
		`capabilities='{}'`, `capabilities='{"read_only":"true"}'`, `capabilities='{"read_only":false}'`,
		`capabilities='{"read_only":true}',mapping=mapping||'{"unexpected":1}'::jsonb`,
		`mapping=(mapping-'unexpected')||CASE WHEN adapter='http' THEN '{"analysis":null}'::jsonb ELSE '{"query_template":null}'::jsonb END`,
	} {
		_, err = pool.ExecContext(ctx, "UPDATE bindings SET "+patch+" WHERE version_id=$1", release.Version)
		requireDirectorySQL(t, err)
		assertInvalidBindings(t, s, c, first)
	}
	_, err = pool.ExecContext(ctx, "UPDATE bindings SET mapping=mapping-'analysis'-'query_template' WHERE version_id=$1", release.Version)
	requireDirectorySQL(t, err)
	restored, err := s.Switch(ctx, c)
	requireDirectorySQL(t, err)
	_, err = s.ReadRelease(ctx, "P", id, restored)
	requireDirectorySQL(t, err)
	checkReactivation(t, pool, s, c, restored, second)
}

// An unchanged draft may be activated again, but a damaged frozen set is never repaired in place.
func checkReactivation(t *testing.T, pool *sql.DB, s postgres.Store, c catalog.Change, restored, second string) {
	t.Helper()
	ctx := t.Context()
	c.RollbackTo, c.ExpectedPublication, c.RequestID = "", restored, "republish"
	_, err := pool.ExecContext(ctx, `UPDATE bindings SET capabilities='{}'
 WHERE version_id=(SELECT version_id FROM publications WHERE id=$1) AND dataset_code='raw'`, second)
	requireDirectorySQL(t, err)
	_, err = s.Switch(ctx, c)
	expectBindingError(t, err, catalog.ErrInvalidBinding)
	_, err = pool.ExecContext(ctx, `UPDATE bindings SET capabilities='{"read_only":true}'
 WHERE version_id=(SELECT version_id FROM publications WHERE id=$1) AND dataset_code='raw'`, second)
	requireDirectorySQL(t, err)
	before, err := s.ReadHTTPBinding(ctx, "P", second, "raw")
	requireDirectorySQL(t, err)
	interruptReactivation(t, pool, s, c)
	again := publishConcurrently(t, s, c)
	var audits int
	requireDirectorySQL(t, pool.QueryRowContext(ctx, "SELECT count(*) FROM audit_events WHERE request_id=$1", c.RequestID).Scan(&audits))
	if audits != 1 {
		t.Fatalf("reactivation wrote %d audit events", audits)
	}
	after, err := s.ReadHTTPBinding(ctx, "P", again, "raw")
	requireDirectorySQL(t, err)
	if before.ID != after.ID || before.Digest != after.Digest {
		t.Fatal("reactivation replaced the frozen source")
	}
}

func assertInvalidBindings(t *testing.T, s postgres.Store, c catalog.Change, first string) {
	t.Helper()
	ctx := t.Context()
	_, err := s.ReadHTTPBinding(ctx, "P", first, "raw")
	expectBindingError(t, err, catalog.ErrInvalidBinding)
	_, err = s.ReadDatasetBinding(ctx, "P", first, "stats")
	expectBindingError(t, err, catalog.ErrInvalidBinding)
	_, err = s.ReadRelease(ctx, "P", c.Definition, first)
	expectBindingError(t, err, catalog.ErrInvalidBinding)
	_, err = s.Switch(ctx, c)
	expectBindingError(t, err, catalog.ErrInvalidBinding)
	_, err = s.ReadRelease(ctx, "P", c.Definition, c.ExpectedPublication)
	requireDirectorySQL(t, err)
}

func TestFrozenBindingSet(t *testing.T) {
	withCatalog(t, func(t *testing.T, db *sql.DB, s postgres.Store) {
		ctx := t.Context()
		data := []byte("namespace: P\nsubject: sample\nidentity: [id]")
		b := catalog.BoundDraft{Scope: "P", HTTP: []catalog.HTTPBinding{
			{Dataset: "primary", Service: "s", Contract: "v1", Path: "/current"},
			{Dataset: "extra", Service: "s", Contract: "v1", Path: "/other"},
		}}
		id, err := s.SaveProjectDraft(ctx, "tester", "example", data, 0, b)
		requireDirectorySQL(t, err)
		c := catalog.Change{Scope: "P", Definition: id, Actor: "tester", RequestID: "first", Revision: 1}
		first, err := s.SwitchProjectDraft(ctx, c)
		requireDirectorySQL(t, err)
		v, err := s.ReadRelease(ctx, "P", id, first)
		requireDirectorySQL(t, err)
		b.HTTP[1].Path = "/replacement"
		_, err = s.SaveProjectDraft(ctx, "tester", "example", data, 1, b)
		requireDirectorySQL(t, err)
		c.ExpectedPublication, c.Revision, c.RequestID = first, 2, "second"
		second, err := s.SwitchProjectDraft(ctx, c)
		requireDirectorySQL(t, err)
		c.ExpectedPublication, c.RollbackTo, c.RequestID = second, v.Version, "restore"
		_, err = db.ExecContext(ctx, `UPDATE bindings SET scope_ref='isolated' WHERE version_id=$1 AND dataset_code='extra'`, v.Version)
		requireDirectorySQL(t, err)
		_, err = s.ReadRelease(ctx, "P", id, first)
		expectBindingError(t, err, catalog.ErrInvalidBinding)
		_, err = s.SwitchProjectDraft(ctx, c)
		expectBindingError(t, err, catalog.ErrInvalidBinding)
		_, err = db.ExecContext(ctx, `UPDATE bindings SET scope_ref='P' WHERE version_id=$1`, v.Version)
		requireDirectorySQL(t, err)
		verifySubstitutedBinding(t, db, s, c, first, second)
	})
}

func verifySubstitutedBinding(t *testing.T, db *sql.DB, s postgres.Store, c catalog.Change, first, second string) {
	t.Helper()
	ctx := t.Context()
	old, err := s.ReadHTTPBinding(ctx, "P", first, "extra")
	requireDirectorySQL(t, err)
	next, err := s.ReadHTTPBinding(ctx, "P", second, "extra")
	requireDirectorySQL(t, err)
	// The replacement row is valid in isolation, but belongs to a different release.
	set := func(b catalog.PublishedHTTPBinding) {
		_, err := db.ExecContext(ctx, "UPDATE bindings SET resource_ref=$1,digest=$2 WHERE id=$3", b.Path, b.Digest, old.ID)
		requireDirectorySQL(t, err)
	}
	set(next)
	_, err = s.ReadHTTPBinding(ctx, "P", first, "extra")
	expectBindingError(t, err, catalog.ErrInvalidBinding)
	_, err = s.SwitchProjectDraft(ctx, c)
	expectBindingError(t, err, catalog.ErrInvalidBinding)
	set(old)
	restored, err := s.SwitchProjectDraft(ctx, c)
	requireDirectorySQL(t, err)
	got, err := s.ReadHTTPBinding(ctx, "P", restored, "extra")
	requireDirectorySQL(t, err)
	if got.ID != old.ID || got.Path != old.Path {
		t.Fatal("binding changed after recovery")
	}
	// Legacy releases lack the version-level directory and retain row checks.
	_, err = db.ExecContext(ctx, `UPDATE definition_versions SET validation=validation-'binding_digests' WHERE id=$1`, c.RollbackTo)
	requireDirectorySQL(t, err)
	_, err = s.ReadRelease(ctx, "P", c.Definition, first)
	requireDirectorySQL(t, err)
	_, err = s.ReadHTTPBinding(ctx, "P", first, "extra")
	requireDirectorySQL(t, err)
}

func interruptReactivation(t *testing.T, db *sql.DB, s postgres.Store, c catalog.Change) {
	t.Helper()
	ctx := t.Context()
	tx, err := db.BeginTx(ctx, nil)
	requireDirectorySQL(t, err)
	defer func() { _ = tx.Rollback() }()
	_, err = tx.ExecContext(ctx, "LOCK TABLE audit_events IN ACCESS EXCLUSIVE MODE")
	requireDirectorySQL(t, err)
	wait, cancel := context.WithTimeout(ctx, 350*time.Millisecond)
	defer cancel()
	_, err = s.Switch(wait, c)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("blocked reactivation: %v", err)
	}
	requireDirectorySQL(t, tx.Rollback())
	active, err := s.ActivePublication(ctx, c.Scope, c.Definition, time.Now())
	requireDirectorySQL(t, err)
	if active != c.ExpectedPublication {
		t.Fatal("interrupted reactivation replaced active publication")
	}
}
