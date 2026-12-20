//go:build integration

package integration

import (
	"database/sql"
	"testing"
	"time"

	"github.com/DADAFSAF/water/internal/core/hierarchy"
	"github.com/DADAFSAF/water/internal/core/semantic"
	"github.com/DADAFSAF/water/internal/storage/postgres"
)

// One original identity has facts before, at (twice), and after the handoff.
// A late correction shortens the effective interval up to the final fact.
func TestEventAssignment(t *testing.T) {
	withCatalog(t, func(t *testing.T, db *sql.DB, store postgres.Store) {
		h, prefix, token := sliceRouter(t, db, store)
		path := prefix + "requests"
		_, err := db.ExecContext(t.Context(), assignmentRows+`
 UPDATE assignments SET project_id='P' WHERE project_id='demo';
 INSERT INTO stats_slice VALUES
 ('P','before',295199999999,295199999999,1,101,true,true,70),
 ('P','at-a',295200000000,295200000000,1,101,true,false,60),
 ('P','at-b',295200000000,295200000000,1,101,true,true,90),
 ('P','end',295380000000,295380000000,1,101,true,true,40),
 ('Q','foreign-event',295200000000,295200000000,1,101,true,true,70);`)
		requireDirectorySQL(t, err)
		invalid := map[string]any{"assignment_at_event": true, "day": "1970-01-04", "time_zone": "UTC"}
		h.call(t, token, "POST", path, invalid, 400)
		h.call(t, token, "POST", path+"/trend", invalid, 400)
		invalid["as_of_us"] = 295500000000
		h.call(t, token, "POST", prefix+"aggregate-only", invalid, 422)
		invalid["structure_at_us"] = 0
		h.call(t, token, "POST", path, invalid, 400)
		for _, tc := range []eventCase{
			{295499999999, 3, 0, 0, "", ""},
			{295500000000, 0, 0, 3, "handoff", "handoff"},
			{295560000000, 1, 0, 2, "shortened", ""},
			{295620000000, 3, 0, 0, "", ""},
			{295499999999, 3, 0, 0, "", ""},
			{295680000000, 0, 3, 0, "", ""},
		} {
			verifyEventAssignment(t, h, path, token, tc)
		}
		verifyEventFilters(t, h, path, token)
	})
}

type eventCase struct {
	cutoff                    int64
	missing, conflicts, moved int
	at, end                   string
}

func eventInput(cut int64) map[string]any {
	return map[string]any{"start_us": 295140000000, "end_us": 295440000000, "assignment_at_event": true, "as_of_us": cut}
}

func verifyEventAssignment(t *testing.T, h datasetHTTP, path, token string, tc eventCase) {
	t.Helper()
	req := eventInput(tc.cutoff)
	got := h.call(t, token, "POST", path, req, 200)
	a := got["assignment"].(map[string]any)
	if got["count"] != float64(4) || a["assignment_at_event"] != true || a["structure_at_us"] != nil ||
		a["missing"] != float64(tc.missing) || a["conflicts"] != float64(tc.conflicts) {
		t.Fatal(tc, got)
	}
	req["module_id"] = "2"
	if tc.conflicts > 0 {
		h.call(t, token, "POST", path, req, 422)
	} else if group := h.call(t, token, "POST", path, req, 200); group["count"] != float64(tc.moved) {
		t.Fatal(tc, group)
	}
	delete(req, "module_id")
	req["page"], req["page_size"] = 1, 10
	detail := h.call(t, token, "POST", path+"/details", req, 200)
	rows := detail["rows"].([]any)
	if len(rows) != 4 || detail["assignment_at_event"] != true || detail["structure_at_us"] != nil || detail["as_of_us"] != float64(tc.cutoff) {
		t.Fatal(detail)
	}
	for i, id := range []string{"end", "at-b", "at-a", "before"} {
		row := rows[i].(map[string]any)
		expected := []string{tc.end, tc.at, tc.at, "e101"}[i]
		link := row["assignment"].(map[string]any)
		evidence, _ := link["evidence_ref"].(string)
		if row["record_id"] != id || evidence != expected {
			t.Fatal(tc, row)
		}
		if tc.conflicts > 0 {
			if i < 3 && link["status"] != "conflict" {
				t.Fatal(row)
			}
			continue
		}
		compareEventLink(t, int64(row["occurred_at_us"].(float64)), tc.cutoff, expected, link)
	}
}

func compareEventLink(t *testing.T, at, cut int64, expected string, link map[string]any) {
	t.Helper()
	one := 1
	relation := semantic.Relation{
		Forward: semantic.Direction{Name: "assigned", Namespace: "P", TypeCode: "endpoint", Min: 1, Max: &one},
		Inverse: semantic.Direction{Name: "original", Namespace: "P", TypeCode: "endpoint"},
	}
	links := handoffLinks()
	index, err := hierarchy.Build(relation, time.UnixMicro(at), time.UnixMicro(cut), links)
	requireDirectorySQL(t, err)
	match, err := index.Lookup("assigned", links[0].Subject)
	requireDirectorySQL(t, err)
	if expected == "" {
		if match.Status != hierarchy.Missing || link["status"] != "missing" {
			t.Fatal(at, cut, link, match)
		}
		return
	}
	if !match.Usable() || len(match.Links) != 1 || match.Links[0].Evidence != expected || link["status"] != "matched" ||
		link["revision"] != float64(match.Links[0].Revision) || link["available_at_us"] != float64(match.Links[0].Available.UnixMicro()) {
		t.Fatal(at, cut, link, match)
	}
}

func verifyEventFilters(t *testing.T, h datasetHTTP, path, token string) {
	t.Helper()
	req := eventInput(295500000000)
	req["module_id"], req["endpoint_id"], req["min_duration_us"], req["outcome"] = "2", "102", 50, "failed"
	if got := h.call(t, token, "POST", path, req, 200); got["count"] != float64(1) {
		t.Fatal(got)
	}
	req["page"], req["page_size"] = 1, 1
	got := h.call(t, token, "POST", path+"/details", req, 200)
	if got["has_more"] != false || got["rows"].([]any)[0].(map[string]any)["record_id"] != "at-b" {
		t.Fatal(got)
	}
	delete(req, "outcome")
	req["page"] = 2
	got = h.call(t, token, "POST", path+"/details", req, 200)
	if got["has_more"] != false || got["rows"].([]any)[0].(map[string]any)["record_id"] != "at-a" {
		t.Fatal(got)
	}
}
