//go:build integration

package integration

import (
	"database/sql"
	"testing"

	"github.com/DADAFSAF/water/internal/storage/postgres"
)

// A daily summary has no evidence for changing the directory clock.
// Both days have a 10:00 event. Only the second day's event moved.
func TestAssignmentTrend(t *testing.T) {
	withCatalog(t, func(t *testing.T, db *sql.DB, store postgres.Store) {
		h, path, token := sliceRouter(t, db, store)
		exec := func(s string) { _, err := db.ExecContext(t.Context(), s); requireDirectorySQL(t, err) }
		exec(assignmentRows + `
 UPDATE assignments SET project_id='P' WHERE project_id='demo';
 INSERT INTO stats_slice VALUES
 ('P','prior',208800000000,208800000000,1,101,true,true,88),
 ('P','outside',209100000000,209100000000,1,101,true,true,88),
 ('P','move',295200000000,295200000000,1,101,true,true,88),
 ('P','copy',295200000000,295200000000,1,101,true,true,60),
 ('P','later',295200000000,295900000000,1,101,true,true,80),
 ('Q','foreign-trend',295200000000,295200000000,1,101,true,true,88);
 INSERT INTO slice_progress VALUES
 ('P',172800000000,259200000000,259200000000,259200000000,'{a}','{a}'),
 ('P',259200000000,345600000000,295440000000,295440000000,'{a}','{a}');`)
		query := map[string]any{"assignment_at_event": true, "day": "1970-01-04", "time_zone": "UTC", "module_id": "2", "outcome": "failed", "group_by": "kind", "slice": map[string]string{"channel": "1"}}
		run := func(cut int64, status int) map[string]any {
			query["as_of_us"] = cut
			return h.call(t, token, "POST", path+"requests/trend", query, status)
		}
		early := run(295499999999, 200)
		checkTrendPoint(t, early, "previous", 0, 0)
		checkTrendPoint(t, early, "current", 0, 2)
		if early["current"].(map[string]any)["half_hour_counts"] != nil {
			t.Fatal(early)
		}
		if early["reason"] != "assignment_incomplete" || early["delta"] != nil || early["groups"] != nil || early["change_percent"] != nil {
			t.Fatal(early)
		}
		moved := run(295500000000, 200)
		checkTrendPoint(t, moved, "previous", 0, 0)
		checkTrendPoint(t, moved, "current", 2, 0)
		bins := moved["current"].(map[string]any)["half_hour_counts"].([]any)
		if len(bins) != 21 || bins[19] != float64(0) || bins[20] != float64(2) {
			t.Fatal(moved)
		}
		if moved["reason"] != "zero_baseline" || moved["delta"] != float64(2) || moved["groups"].([]any)[0].(map[string]any)["value"] != "101" {
			t.Fatal(moved)
		}
		run(295680000000, 422)
		query["structure_at_us"] = 295200000000
		run(295500000000, 400)
		delete(query, "assignment_at_event")
		fixed := run(295500000000, 200)
		if fixed["change_percent"] != "100.00" || fixed["previous"].(map[string]any)["end_us"] != float64(209040000000) || fixed["current"].(map[string]any)["assignment"].(map[string]any)["structure_at_us"] != float64(295200000000) {
			t.Fatal(fixed)
		}
		query["structure_at_us"] = 0
		if zero := run(295500000000, 200); zero["current"].(map[string]any)["assignment"].(map[string]any)["structure_at_us"] != float64(0) {
			t.Fatal(zero)
		}
		delete(query, "module_id")
		delete(query, "slice")
		delete(query, "group_by")
		delete(query, "outcome")
		delete(query, "structure_at_us")
		query["assignment_at_event"] = true
		project := run(295680000000, 200)
		if project["delta"] != float64(1) || project["current"].(map[string]any)["assignment"].(map[string]any)["conflicts"] != float64(2) {
			t.Fatal(project)
		}
		exec(`DELETE FROM slice_progress WHERE window_start_us=172800000000;
 DELETE FROM stats_slice WHERE occurred<259200000000;
 INSERT INTO slice_summary VALUES ('P',172800000000,259200000000,1,'{}','old',99);`)
		gap := run(295500000000, 200)
		if gap["reason"] != "coverage_unconfirmed" || gap["previous"].(map[string]any)["count"] != nil {
			t.Fatal(gap)
		}
		delete(query, "assignment_at_event")
		if old := run(295500000000, 200); old["previous"].(map[string]any)["count"] != float64(99) {
			t.Fatal(old)
		}
	})
}

func checkTrendPoint(t *testing.T, result map[string]any, key string, count, missing int) {
	t.Helper()
	point := result[key].(map[string]any)
	a := point["assignment"].(map[string]any)
	if point["count"] != float64(count) || a["assignment_at_event"] != true || a["missing"] != float64(missing) || a["conflicts"] != float64(0) {
		t.Fatal(result)
	}
}
