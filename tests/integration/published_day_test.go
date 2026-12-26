//go:build integration

package integration

import (
	"database/sql"

	"testing"

	"github.com/DADAFSAF/water/internal/storage/postgres"
)

// Refresh through the same route as Console. Reuse the published definition
// across two endpoints, a directory rename and a late batch.
func TestPublishedDayRefresh(t *testing.T) {
	withCatalog(t, func(t *testing.T, db *sql.DB, store postgres.Store) {
		h, base, token := sliceRouter(t, db, store)
		exec := func(statement string) {
			t.Helper()
			_, err := db.ExecContext(t.Context(), statement)
			requireDirectorySQL(t, err)
		}
		exec(`UPDATE modules SET active_from=to_timestamp(0) WHERE project_id='P';
 UPDATE endpoints SET active_from=to_timestamp(0) WHERE id IN (101,102);
 DELETE FROM stats_slice WHERE project='P';
 INSERT INTO stats_slice SELECT 'P', n::text, 0, 1,
 CASE WHEN n<=10 THEN 1 ELSE 2 END, CASE WHEN n<=10 THEN 101 ELSE 102 END,
 true,n=1,5 FROM generate_series(1,100) n;`)
		q := map[string]any{"day": "1970-01-01", "time_zone": "UTC"}
		var pub string
		check := func(count, known, failed int, rate string) {
			t.Helper()
			got := h.call(t, token, "POST", base+"requests", q, 200)
			if pub == "" {
				pub, _ = got["publication_id"].(string)
			}
			stats := got["statistics"].(map[string]any)
			if pub == "" || got["publication_id"] != pub || got["count"] != float64(count) ||
				stats["known"] != float64(known) || stats["unknown"] != float64(count-known) ||
				stats["failed"] != float64(failed) {
				t.Fatal(got)
			}
			if _, fixed := q["as_of_us"]; !fixed && got["as_of_us"] != got["queried_at_us"] {
				t.Fatal(got)
			}
			if raw, exists := stats["failure_rate"]; exists {
				value, ok := raw.(string)
				if !ok {
					t.Fatal(stats)
				}
				assertDecimal(t, &value, rate)
			} else if rate != "" {
				t.Fatal("missing failure rate", stats)
			}
		}
		check(100, 100, 1, "0.01")
		q["module_id"], q["endpoint_id"] = "1", "101"
		check(10, 10, 1, "0.1")
		exec(`UPDATE endpoints SET name='renamed', active_to=to_timestamp(86400) WHERE id=101`)
		check(10, 10, 1, "0.1")
		q["module_id"], q["endpoint_id"] = "2", "102"
		check(90, 90, 0, "0")
		delete(q, "module_id")
		delete(q, "endpoint_id")
		exec(`INSERT INTO stats_slice SELECT 'P', n::text,86399999999,86400000001,1,101,false,true,5 FROM generate_series(101,105) n;
 INSERT INTO stats_slice VALUES ('P','next',86400000000,86400000001,1,101,true,true,5)`)
		q["as_of_us"] = 1
		check(100, 100, 1, "0.01")
		delete(q, "as_of_us")
		check(105, 100, 1, "0.01")
		q["require_complete"] = true
		check(105, 100, 1, "")
		delete(q, "require_complete")
		q["outcome"] = "unknown"
		check(5, 0, 0, "")
	})
}
