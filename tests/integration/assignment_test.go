//go:build integration

package integration

import (
	"database/sql"
	"testing"

	"github.com/DADAFSAF/water/internal/storage/postgres"
)

// January 4 UTC. The transfer is effective at 10:00 but first known at 10:05.
// The repeated link and the other project must not change the number of facts.
const assignmentRows = `
CREATE TABLE assignments(
 project_id text,original_module_id bigint, original_endpoint_id bigint,
 link_id text,revision bigint,available_at_us bigint,valid_from_us bigint,valid_to_us bigint,
 retracted boolean,module_id bigint,endpoint_id bigint,evidence_ref text);
INSERT INTO assignments VALUES
 ('demo',1,100,'stable',1,0,0,NULL,false,1,100,'e100'),
 ('demo',1,101,'old',1,0,0,295200000000,false,1,101,'e101'),
 ('demo',2,102,'new',1,0,295200000000,NULL,false,2,102,'e102'),
 ('demo',1,101,'move',1,295500000000,295200000000,NULL,false,2,102,'handoff'),
 ('demo',1,101,'move',1,295500000000,295200000000,NULL,false,2,102,'handoff'),
 ('other',1,101,'other',1,0,0,NULL,false,1,100,'foreign'),
 ('demo',1,101,'move',2,295560000000,295200000000,295380000000,false,2,102,'shortened'),
 ('demo',1,101,'move',3,295620000000,295200000000,NULL,true,NULL,NULL,'withdrawn'),
 ('demo',1,101,'move',4,295680000000,295200000000,NULL,false,2,102,'restored'),
 ('demo',1,101,'second',1,295680000000,295200000000,NULL,false,1,100,'overlap');`

func TestFixedAssignment(t *testing.T) {
	withCatalog(t, func(t *testing.T, db *sql.DB, store postgres.Store) {
		h, path, token := sliceRouter(t, db, store)
		unsupported := path + "aggregate-only"
		path += "requests"
		req := map[string]any{"start_us": 0, "end_us": 10, "structure_at_us": 0}
		h.call(t, token, "POST", path, req, 400)
		req["as_of_us"] = 0
		h.call(t, token, "POST", unsupported, req, 422)
		h.call(t, token, "POST", path+"/trend", map[string]any{"structure_at_us": 0, "day": "1970-01-02", "time_zone": "UTC"}, 400)
		_, err := db.ExecContext(t.Context(), assignmentRows+`
UPDATE assignments SET project_id='P' WHERE project_id='demo';
INSERT INTO assignments VALUES ('P',1,101,'move',4,295740000000,295200000000,NULL,false,2,102,'collision');
DELETE FROM stats_slice;
INSERT INTO stats_slice VALUES
('P','r1',295140000000,295140000000,1,101,true,true,80),
('P','r2',295200000000,295200000000,2,102,true,false,60),
('P','r3',295260000000,295260000000,2,102,true,false,40),
('P','r4',295320000000,295320000000,1,100,true,true,20);`)
		requireDirectorySQL(t, err)
		verifyAssignmentHistory(t, h, path, token)
		verifyAssignmentClocks(t, h, path, token)
		verifyLinkCollision(t, db, h, path, token)
	})
}

func verifyAssignmentHistory(t *testing.T, h datasetHTTP, path, token string) {
	t.Helper()
	req := map[string]any{"start_us": 295080000000, "end_us": 295380000000, "structure_at_us": 295380000000}
	for _, tc := range []struct {
		cut                      int64
		missing, conflict, group int
	}{
		{295440000000, 1, 0, 2}, {295499999999, 1, 0, 2}, {295500000000, 0, 0, 3},
		{295440000000, 1, 0, 2}, {295560000000, 1, 0, 2}, {295620000000, 1, 0, 2}, {295680000000, 0, 1, 0},
	} {
		req["as_of_us"] = tc.cut
		project := h.call(t, token, "POST", path, req, 200)
		report := project["assignment"].(map[string]any)
		if project["count"] != float64(4) || report["missing"] != float64(tc.missing) || report["conflicts"] != float64(tc.conflict) {
			t.Fatal(tc, project)
		}
		req["module_id"] = "2"
		if tc.conflict > 0 {
			h.call(t, token, "POST", path, req, 422)
		} else if group := h.call(t, token, "POST", path, req, 200); group["count"] != float64(tc.group) {
			t.Fatal(tc, group)
		}
		delete(req, "module_id")
	}
	req["as_of_us"] = 295500000000
	req["module_id"], req["endpoint_id"], req["outcome"], req["min_duration_us"] = "2", "102", "failed", 80
	if got := h.call(t, token, "POST", path, req, 200); got["count"] != float64(1) {
		t.Fatal(got)
	}
	req["page"], req["page_size"] = 1, 1
	page := h.call(t, token, "POST", path+"/details", req, 200)
	row := page["rows"].([]any)[0].(map[string]any)
	link := row["assignment"].(map[string]any)
	if row["record_id"] != "r1" || link["original_endpoint_id"] != "101" || link["endpoint_id"] != "102" || link["evidence_ref"] != "handoff" {
		t.Fatal(row)
	}
}

func verifyLinkCollision(t *testing.T, db *sql.DB, h datasetHTTP, path, token string) {
	t.Helper()
	// Isolate conflicting payloads for a single revision from overlaps of two distinct links.
	_, err := db.ExecContext(t.Context(), "DELETE FROM assignments WHERE link_id='second'")
	requireDirectorySQL(t, err)
	req := map[string]any{"start_us": 295080000000, "end_us": 295380000000, "structure_at_us": 295380000000, "as_of_us": 295740000000}
	got := h.call(t, token, "POST", path, req, 200)
	if got["assignment"].(map[string]any)["conflicts"] != float64(1) {
		t.Fatal(got)
	}
	req["module_id"] = "2"
	h.call(t, token, "POST", path, req, 422)
	req["as_of_us"] = 295739999999
	if before := h.call(t, token, "POST", path, req, 200); before["count"] != float64(3) {
		t.Fatal(before)
	}
}
