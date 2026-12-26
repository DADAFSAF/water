package postgres

import (
	"database/sql"
	"testing"

	"github.com/DADAFSAF/water/internal/catalog"
)

func TestCountRegistryFieldIntegrity(t *testing.T) {
	const start = `[{"scope":"P","source_ref":"pg","resource_ref":"rows","version":"v1","schema":"metrics","relation":"events"`
	db := new(sql.DB)
	for _, bad := range []string{`,"details":null`, `,"SCOPE":"Q"`, `,"versio\u006e":"v2"`, `,"dedicated":null`, `,"summary_relation":null`} {
		if _, err := NewCountRegistry(db, start+bad+"}]"); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
	r, err := NewCountRegistry(db, start+"}]")
	if err != nil {
		t.Fatal(err)
	}
	b := catalog.DatasetBinding{Adapter: "elasticsearch", Dataset: "raw", Source: "pg", Resource: "rows", DatasetMapping: catalog.DatasetMapping{Version: "v1", Fields: map[string]string{"project_id": "project", "occurred_at_us": "ts", "available_at_us": "visible"}}}
	if _, err := r.Resolve("P", b); err == nil {
		t.Error("PG accepted ES binding")
	}
	b.Adapter = "postgres"
	if _, err := r.Resolve("P", b); err != nil {
		t.Fatal(err)
	}
}
