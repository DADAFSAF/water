//go:build integration

package integration

import (
	"database/sql"
	"testing"

	"github.com/DADAFSAF/water/internal/storage/postgres"
)

func TestAuxiliaryDriftAndRecovery(t *testing.T) {
	withCatalog(t, func(t *testing.T, db *sql.DB, store postgres.Store) {
		h, prefix, token := sliceRouter(t, db, store)
		root := prefix + "requests"
		exec := func(statement string) {
			t.Helper()
			_, err := db.ExecContext(t.Context(), statement)
			requireDirectorySQL(t, err)
		}
		window := map[string]any{"start_us": 0, "end_us": 10, "as_of_us": 10}
		details := map[string]any{"start_us": 0, "end_us": 10, "as_of_us": 10, "page": 1, "page_size": 10}
		trend := map[string]any{"day": "1970-01-02", "time_zone": "UTC", "as_of_us": 10}
		check := func(path string, body map[string]any, metric, column, expected, actual string) {
			t.Helper()
			got := h.call(t, token, "POST", path, body, 422)
			drift, ok := got["drift"].(map[string]any)
			if !ok || got["code"] != "field_drift" || drift["dataset"] != "requests" || drift["metric"] != metric ||
				drift["field"] != column || drift["column"] != column || drift["expected"] != expected || drift["actual"] != actual {
				t.Fatalf("unexpected drift: %v", got)
			}
		}
		exec("ALTER TABLE slice_progress DROP COLUMN ready_partitions")
		check(root, window, "coverage", "ready_partitions", "text[]", "missing")
		check(root+"/trend", trend, "coverage", "ready_partitions", "text[]", "missing")
		h.call(t, token, "POST", root+"/details", details, 200)
		h.call(t, token, "POST", prefix+"aggregate-only", window, 200)
		exec("ALTER TABLE slice_progress ADD COLUMN ready_partitions text")
		check(root, window, "coverage", "ready_partitions", "text[]", "text")
		exec("ALTER TABLE slice_progress DROP COLUMN ready_partitions, ADD COLUMN ready_partitions text[]")
		h.call(t, token, "POST", root, window, 200)

		exec(assignmentRows + "ALTER TABLE assignments ALTER COLUMN retracted TYPE text USING retracted::text")
		h.call(t, token, "POST", root, window, 200)
		window["structure_at_us"] = 0
		details["assignment_at_event"] = true
		trend["structure_at_us"] = 0
		check(root, window, "assignment", "retracted", "boolean", "text")
		check(root+"/details", details, "assignment", "retracted", "boolean", "text")
		check(root+"/trend", trend, "assignment", "retracted", "boolean", "text")
		exec("ALTER TABLE assignments ALTER COLUMN retracted TYPE boolean USING retracted::boolean")
		h.call(t, token, "POST", root+"/details", details, 200)

		exec("ALTER TABLE slice_summary DROP COLUMN rule_version")
		h.call(t, token, "POST", root+"/trend", trend, 200)
		delete(trend, "structure_at_us")
		check(root+"/trend", trend, "daily_summary", "rule_version", "text", "missing")
		exec("INSERT INTO stats_slice VALUES ('P','next',86400000001,8,1,101,true,false,50)")
		facts := h.call(t, token, "POST", root+"/trend", trend, 200)
		if facts["reason"] != "coverage_unconfirmed" || facts["delta"] != nil {
			t.Fatal(facts)
		}
		trend["outcome"] = "failed"
		check(root+"/trend", trend, "daily_summary", "rule_version", "text", "missing")
		delete(trend, "outcome")
		exec("DELETE FROM stats_slice WHERE row_id='next'")
		exec(`INSERT INTO slice_progress VALUES
  ('P',0,86400000000,1,86400000000,'{a}','{a}'),
  ('P',86400000000,172800000000,1,172800000000,'{a}','{a}')`)
		got := h.call(t, token, "POST", root+"/trend", trend, 200)
		if got["delta"] != float64(-5) {
			t.Fatal(got)
		}
		exec("DELETE FROM slice_progress; ALTER TABLE slice_summary ADD COLUMN rule_version text")
		h.call(t, token, "POST", root+"/trend", trend, 200)
	})
}
