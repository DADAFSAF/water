//go:build integration

package integration

import (
	"database/sql"
	"testing"

	"github.com/DADAFSAF/water/internal/storage/postgres"
)

func TestTrendCoverageAndRules(t *testing.T) {
	withCatalog(t, func(t *testing.T, db *sql.DB, store postgres.Store) {
		h, path, token := sliceRouter(t, db, store)
		run := func() map[string]any {
			return h.call(t, token, "POST", path+"requests/trend", map[string]any{"day": "1970-01-03", "time_zone": "Asia/Shanghai", "outcome": "failed"}, 200)
		}
		exec := func(statement string) {
			_, err := db.ExecContext(t.Context(), statement)
			requireDirectorySQL(t, err)
		}
		exec(`INSERT INTO stats_slice
  SELECT 'P',day::text||kind,day+offset_us,day+offset_us,1,101,true,kind IN ('http','business'),100
  FROM (VALUES (57600000000::bigint),(144000000000)) d(day)
  CROSS JOIN (VALUES ('http',1000::bigint),('business',2000),('later',50000000000)) e(kind,offset_us);
  UPDATE stats_slice SET failed=true WHERE row_id LIKE '%later';`)
		missing := run()
		if missing["current"].(map[string]any)["half_hour_counts"] != nil {
			t.Fatal(missing)
		}
		if missing["reason"] != "coverage_unconfirmed" || missing["change_percent"] != nil {
			t.Fatal(missing)
		}
		exec(`INSERT INTO slice_progress VALUES
  ('P',57600000000,144000000000,1,144000000000,'{a}','{a}'),
  ('P',144000000000,230400000000,1,181800000000,'{a}','{a}');`)
		checkAlignedTrend(t, run())
		exec(`UPDATE stats_slice SET module=2 WHERE occurred>=144000000000 AND row_id LIKE '%http'`)
		group := func(key string, scope any, status int) map[string]any {
			req := map[string]any{"day": "1970-01-03", "time_zone": "Asia/Shanghai", "outcome": "failed", "group_by": key}
			if scope != nil {
				req["slice"] = scope
			}
			return h.call(t, token, "POST", path+"requests/trend", req, status)
		}
		group("channel", map[string]string(nil), 400) // A typed nil map encodes as an explicit null.
		result := group("channel", nil, 200)
		groups := result["groups"].([]any)
		if len(groups) != 2 || groups[0].(map[string]any)["delta"] != float64(-1) || groups[1].(map[string]any)["delta"] != float64(1) {
			t.Fatal(result)
		}
		drill := group("kind", map[string]string{"channel": "2"}, 200)
		if drill["delta"] != float64(1) || drill["reason"] != "zero_baseline" || drill["groups"].([]any)[0].(map[string]any)["value"] != "101" {
			t.Fatal(drill)
		}
		group("module", nil, 422)
		group("channel", map[string]string{"unknown": "1"}, 422)
		exec(`UPDATE stats_slice SET module=NULL WHERE module=2`)
		unassigned := group("kind", map[string]any{"channel": nil}, 200)
		if unassigned["delta"] != float64(1) {
			t.Fatal(unassigned)
		}
		exec(`INSERT INTO stats_slice SELECT 'P','extra'||n,144000000100,144000000100,n,101,true,true,100 FROM generate_series(1,201)n`)
		limited := group("channel", nil, 200)
		if limited["group_reason"] != "group_limit" || limited["groups"] != nil || limited["delta"] != float64(201) {
			t.Fatal(limited)
		}
		exec(`DELETE FROM stats_slice WHERE row_id LIKE 'extra%'`)
		exec(`DELETE FROM slice_progress WHERE window_start_us=57600000000;
  DELETE FROM stats_slice WHERE occurred<144000000000;`)
		gap := run()
		if gap["previous"].(map[string]any)["count"] != nil || gap["delta"] != nil {
			t.Fatal(gap)
		}
		exec(`INSERT INTO slice_summary VALUES ('P',57600000000,144000000000,1,'{"outcome":"failed"}','http-only',1);`)
		checkSummaryRecovery(t, exec, run, group)
	})
}

func checkSummaryRecovery(t *testing.T, exec func(string), run func() map[string]any, group func(string, any, int) map[string]any) {
	t.Helper()
	old := group("channel", nil, 200)
	if old["group_reason"] != "rule_changed" || old["groups"] != nil {
		t.Fatal(old)
	}
	scoped := group("kind", map[string]string{"channel": "2"}, 200)
	if scoped["previous"].(map[string]any)["count"] != nil {
		t.Fatal(scoped)
	}
	if old["reason"] != "rule_changed" || old["change_percent"] != nil || old["previous"].(map[string]any)["count"] != float64(1) {
		t.Fatal(old)
	}
	exec(`UPDATE slice_summary SET rule_version='   '`)
	group("channel", nil, 502)
	exec(`UPDATE slice_summary SET rule_version='http-only'`)
	if recovered := run(); recovered["reason"] != "rule_changed" || recovered["delta"] != nil {
		t.Fatal(recovered)
	}
}

func checkAlignedTrend(t *testing.T, aligned map[string]any) {
	t.Helper()
	a, b := aligned["previous"].(map[string]any), aligned["current"].(map[string]any)
	for _, point := range []map[string]any{a, b} {
		bins := point["half_hour_counts"].([]any)
		if len(bins) != 21 || bins[0] != float64(2) || bins[20] != float64(0) {
			t.Fatal(point)
		}
	}
	if aligned["change_percent"] != "0.00" || a["count"] != float64(2) || b["count"] != float64(2) ||
		a["end_us"] != float64(95400000000) || b["end_us"] != float64(181800000000) {
		t.Fatal(aligned)
	}
}

func TestTrendProgressCutoff(t *testing.T) {
	withCatalog(t, func(t *testing.T, db *sql.DB, store postgres.Store) {
		h, path, token := sliceRouter(t, db, store)
		_, err := db.ExecContext(t.Context(), `INSERT INTO slice_progress
  SELECT project_id, lo, hi, 259200000000+rev, watermark, required::text[], ready::text[]
  FROM (VALUES
  ('P',86400000000,172800000000,1,172800000000,'{a}','{a}'),
  ('P',86400000000,172800000000,2,172800000000,'{a}','{a}'),
  ('P',86400000000,172800000000,2,100000000000,'{a}','{a}'),
  ('P',86400000000,172800000000,3,172800000000,'{a}','{a}'),
  ('P',172800000000,259200000000,1,259200000000,'{a}','{a}'),
  ('P',172800000000,259200000000,4,259200000000,'{a}','{}'),
  ('P',172800000000,259200000000,5,259200000000,'{a}','{a}'),
  ('P',172800000000,259200000000,5,259200000000,'{a}','{}')) AS p(project_id,lo,hi,rev,watermark,required,ready);`)
		requireDirectorySQL(t, err)
		run := func(at, status int) map[string]any {
			return h.call(t, token, "POST", path+"requests/trend", map[string]any{
				"day": "1970-01-03", "time_zone": "UTC", "as_of_us": 259200000000 + at,
			}, status)
		}
		// At a single cutoff there must be one latest declaration per day.
		for _, at := range []int{1, 3} {
			got := run(at, 200)
			if got["reason"] != "zero_baseline" || got["delta"] != float64(0) || got["change_percent"] != nil {
				t.Fatal(got)
			}
		}
		run(2, 502)
		run(5, 502)
		gap := run(4, 200)
		if gap["reason"] != "coverage_unconfirmed" || gap["current"].(map[string]any)["count"] != nil ||
			gap["previous"].(map[string]any)["count"] != float64(0) || gap["delta"] != nil {
			t.Fatal(gap)
		}
	})
}

func TestTrendGroupUnionLimit(t *testing.T) {
	withCatalog(t, func(t *testing.T, db *sql.DB, store postgres.Store) {
		h, path, token := sliceRouter(t, db, store)
		// 100 distinct labels on each day, including a single NULL label.
		// A further visible label takes the union over the limit, not either day.
		_, err := db.ExecContext(t.Context(), `INSERT INTO slice_progress VALUES
  ('P',86400000000,172800000000,1,172800000000,'{a}','{a}'),
  ('P',172800000000,259200000000,1,259200000000,'{a}','{a}');
INSERT INTO stats_slice
  SELECT 'P','item'||n,CASE WHEN n<=100 THEN 86400000000 ELSE 172800000000 END,
         CASE WHEN n=201 THEN 259200000001 ELSE 259200000000 END,
         NULLIF(n,200),101,true,false,100
  FROM generate_series(1,201) n;`)
		requireDirectorySQL(t, err)
		run := func(at int64, slice map[string]*string) map[string]any {
			req := map[string]any{"day": "1970-01-03", "time_zone": "UTC", "as_of_us": at, "group_by": "channel"}
			if slice != nil {
				req["slice"] = slice
			}
			return h.call(t, token, "POST", path+"requests/trend", req, 200)
		}
		const cutoff = 259200000000
		exact := run(cutoff, nil)
		rows, ok := exact["groups"].([]any)
		if !ok || len(rows) != 200 || exact["group_reason"] != nil || exact["delta"] != float64(0) {
			t.Fatalf("groups=%d reason=%v delta=%v", len(rows), exact["group_reason"], exact["delta"])
		}
		first, last := rows[0].(map[string]any), rows[199].(map[string]any)
		if first["value"] != "1" || first["delta"] != float64(-1) || last["value"] != nil || last["delta"] != float64(1) {
			t.Fatal(first, last)
		}
		limited := run(cutoff+1, nil)
		if limited["groups"] != nil || limited["group_reason"] != "group_limit" || limited["delta"] != float64(1) ||
			limited["change_percent"] != "1.00" {
			t.Fatal(limited)
		}
		empty := run(cutoff, map[string]*string{"kind": nil})
		if empty["reason"] != "zero_baseline" || empty["delta"] != float64(0) || empty["groups"] != nil || empty["group_reason"] != nil {
			t.Fatal(empty)
		}
	})
}

func TestTrendCalendarBoundaries(t *testing.T) {
	withCatalog(t, func(t *testing.T, db *sql.DB, store postgres.Store) {
		h, path, token := sliceRouter(t, db, store)
		for _, tc := range []struct {
			day, zone string
			status    int
		}{
			{"2026-03-09", "America/Havana", 400}, // Previous midnight skipped.
			{"2011-12-31", "Pacific/Apia", 400},   // Previous date skipped.
			{"2026-11-02", "America/Havana", 200}, // Previous midnight repeated.
		} {
			result := h.call(t, token, "POST", path+"requests/trend", map[string]any{"day": tc.day, "time_zone": tc.zone}, tc.status)
			if tc.status == 200 {
				prev := result["previous"].(map[string]any)
				cur := result["current"].(map[string]any)
				if prev["end_us"] != cur["start_us"] || prev["end_us"].(float64)-prev["start_us"].(float64) != 25*3600000000 || result["delta"] != nil {
					t.Fatal(result)
				}
			}
		}
	})
}
