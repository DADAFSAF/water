//go:build integration

package integration

import (
	"database/sql"
	"encoding/json"
	"os"
	"slices"
	"testing"

	_ "github.com/jackc/pgx/v5/stdlib"
)

// The fixture has one revision per (source,id,revision) and no withdrawals.
// Keep the effective-time predicate outside the selection of visible revisions.
const attributionSQL = `
WITH visible AS (
    SELECT DISTINCT ON (source,id) *
    FROM jsonb_to_recordset($1::jsonb) AS r(
        sku text, source text, id text, revision int, category text,
        valid_from_us bigint, valid_to_us bigint, available_at_us bigint, evidence_ref text)
    WHERE sku = $2 AND available_at_us <= $3
    ORDER BY source,id,revision DESC
)
SELECT COALESCE(json_agg(category || ':' || evidence_ref ORDER BY category,evidence_ref),'[]')
FROM visible
WHERE valid_from_us <= $4 AND $4 < valid_to_us`

func attributionDB(t *testing.T) *sql.DB {
	t.Helper()
	dsn := os.Getenv("WATER_TEST_DSN")
	if dsn == "" {
		t.Fatal("expected disposable water_test database")
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { closeDB(t, db) })
	var name string
	if err := db.QueryRowContext(t.Context(), "select current_database()").Scan(&name); err != nil || name != "water_test" {
		t.Fatalf("expected water_test: %v", err)
	}
	return db
}

func TestHistoricalAttributionPostgres(t *testing.T) {
	db := attributionDB(t)
	raw := string(attributionFixture(t))
	for _, tc := range attributionCases() {
		t.Run(tc.name, func(t *testing.T) {
			var data []byte
			err := db.QueryRowContext(t.Context(), attributionSQL, raw, "SKU-17", tc.cut.UnixMicro(), tc.anchor.UnixMicro()).Scan(&data)
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			if err := json.Unmarshal(data, &got); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(got, tc.want) {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}
