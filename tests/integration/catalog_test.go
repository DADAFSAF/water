//go:build integration

package integration

import (
	"bytes"
	"database/sql"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/DADAFSAF/water/internal/catalog"
	"github.com/DADAFSAF/water/internal/storage/postgres"
	"github.com/DADAFSAF/water/migrations"
	_ "github.com/jackc/pgx/v5/stdlib"
)

func closeDB(t *testing.T, db *sql.DB) {
	t.Helper()
	if err := db.Close(); err != nil {
		t.Error(err)
	}
}
func cleanupSQL(t *testing.T, db *sql.DB, stmt string) {
	t.Helper()
	if _, err := db.Exec(stmt); err != nil {
		t.Error(err)
	}
}

func TestPublication(t *testing.T) {
	withCatalog(t, verifyPublication)
}

// Each scenario gets a migrated schema and the same restricted runtime grants.
func withCatalog(t *testing.T, verify func(*testing.T, *sql.DB, postgres.Store)) {
	t.Helper()
	ctx := t.Context()
	must := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	dsn := os.Getenv("WATER_TEST_DSN")
	if dsn == "" {
		t.Fatal("set WATER_TEST_DSN to a disposable water_test database")
	}
	db, e := sql.Open("pgx", dsn)
	must(e)
	defer closeDB(t, db)
	var name string
	must(db.QueryRow("select current_database()").Scan(&name))
	if name != "water_test" {
		t.Fatal("expected water_test")
	}
	schema := "water_" + time.Now().Format("20060102150405_000")
	_, e = db.Exec("create schema " + schema)
	must(e)
	role := schema + "_runtime"
	_, e = db.Exec("CREATE ROLE " + role + " NOLOGIN")
	must(e)
	defer cleanupSQL(t, db, "DROP ROLE "+role)
	defer cleanupSQL(t, db, "drop schema "+schema+" cascade")
	pool, e := sql.Open("pgx", dsn+" search_path="+schema)
	must(e)
	defer closeDB(t, pool)
	must(migrations.Apply(ctx, pool))
	must(migrations.Apply(ctx, pool))
	_, e = pool.Exec("GRANT USAGE ON SCHEMA " + schema + " TO " + role +
		"; GRANT SELECT, INSERT ON definitions,definition_versions,bindings,publications TO " + role +
		"; GRANT UPDATE(draft,draft_rev,updated_at) ON definitions TO " + role +
		"; GRANT UPDATE(effective_to) ON publications TO " + role +
		"; GRANT INSERT ON audit_events TO " + role +
		"; GRANT SELECT(request_id,target_kind,target_ref,actor_ref,action,outcome) ON audit_events TO " + role +
		"; GRANT SELECT, INSERT ON modules,endpoints TO " + role +
		"; GRANT UPDATE(name,updated_at) ON modules,endpoints TO " + role)
	must(e)
	runtime, e := sql.Open("pgx", dsn+" search_path="+schema+" role="+role)
	must(e)
	defer closeDB(t, runtime)
	var who string
	must(runtime.QueryRow("select current_user").Scan(&who))
	if who != role {
		t.Fatal(who)
	}
	for _, stmt := range []string{"UPDATE definition_versions SET body='{}'", "DELETE FROM audit_events", "UPDATE publications SET scope_ref='other'"} {
		if _, err := runtime.Exec(stmt); err == nil {
			t.Fatal("unexpected grant", stmt)
		}
	}
	verify(t, pool, postgres.Store{DB: runtime})
}

func verifyPublication(t *testing.T, pool *sql.DB, s postgres.Store) {
	ctx := t.Context()
	must := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	src, e := os.ReadFile("../../testdata/lifecycle/definition.yaml")
	must(e)
	id, e := s.Save(ctx, "tester", "item", src, 0)
	must(e)
	if _, e = s.Save(ctx, "tester", "item", src, 0); !errors.Is(e, catalog.ErrConflict) {
		t.Fatal("duplicate draft", e)
	}
	c := catalog.Change{Definition: id, Scope: "test", Actor: "tester", RequestID: "one", Revision: 1}
	one, e := s.Switch(ctx, c)
	must(e)
	var version string
	must(pool.QueryRow("select version_id from publications where id=$1", one).Scan(&version))
	_, e = s.Save(ctx, "tester", "item", bytes.ReplaceAll(src, []byte("axis: phase"), []byte("axis: stage")), 1)
	must(e)
	c.ExpectedPublication = one
	c.Revision = 2
	c.RequestID = "two"
	_, e = pool.Exec("ALTER TABLE audit_events ADD CONSTRAINT fail_test CHECK(request_id <> 'two')")
	must(e)
	if _, e = s.Switch(ctx, c); e == nil {
		t.Fatal("expected audit failure")
	}
	var active string
	must(pool.QueryRow("select id from publications where effective_to is null").Scan(&active))
	if active != one {
		t.Fatal(active)
	}
	var count int
	must(pool.QueryRow("select count(*) from definition_versions").Scan(&count))
	if count != 1 {
		t.Fatal("leaked version")
	}
	_, e = pool.Exec("ALTER TABLE audit_events DROP CONSTRAINT fail_test")
	must(e)

	winner := publishConcurrently(t, s, c)
	check := func(pub string, axis string) {
		d, e := s.Read(ctx, "test", pub)
		must(e)
		if d.Axis != axis {
			t.Fatal(d)
		}
	}
	check(one, "phase")
	check(winner, "stage")
	if _, e = s.Read(ctx, "other", one); !errors.Is(e, sql.ErrNoRows) {
		t.Fatal("scope leak")
	}
	c.ExpectedPublication = winner
	c.RollbackTo = version
	c.RequestID = "three"
	three, e := s.Switch(ctx, c)
	must(e)
	check(three, "phase")
	check(winner, "stage")
	must(pool.QueryRow("select count(*) from audit_events").Scan(&count))
	if count != 3 {
		t.Fatal(count)
	}
}
func publishConcurrently(t *testing.T, s postgres.Store, c catalog.Change) string {
	ctx := t.Context()
	type result struct {
		id  string
		err error
	}
	ch := make(chan result, 2)
	for range 2 {
		go func(c catalog.Change) { p, e := s.Switch(ctx, c); ch <- result{p, e} }(c)
	}
	a, b := <-ch, <-ch
	if a.err != nil {
		a, b = b, a
	}
	if a.err != nil {
		t.Fatal(a.err)
	}
	if !errors.Is(b.err, catalog.ErrConflict) {
		t.Fatal("expected conflict", b.err)
	}

	return a.id
}
