//go:build integration

package integration

import (
	"testing"
	"time"

	"github.com/DADAFSAF/water/internal/core/hierarchy"
	"github.com/DADAFSAF/water/internal/core/model"
	"github.com/DADAFSAF/water/internal/core/observation"
	"github.com/DADAFSAF/water/internal/core/semantic"
)

// Cross-check the independent Go selector and the PG endpoint on the moving
// member. The expected evidence is hand-written, never obtained from either path.
func verifyAssignmentClocks(t *testing.T, h datasetHTTP, path, token string) {
	t.Helper()
	one := 1
	relation := semantic.Relation{
		Forward: semantic.Direction{Name: "assigned", Namespace: "P", TypeCode: "endpoint", Min: 1, Max: &one},
		Inverse: semantic.Direction{Name: "original", Namespace: "P", TypeCode: "endpoint"},
	}
	links := handoffLinks()
	for _, tc := range []struct {
		anchor, cut int64
		status      hierarchy.Status
		evidence    string
	}{
		{295199999999, 295500000000, hierarchy.Valid, "e101"},
		{295200000000, 295500000000, hierarchy.Valid, "handoff"},
		{295380000000, 295440000000, hierarchy.Missing, ""},
		{295380000000, 295500000000, hierarchy.Valid, "handoff"},
		{295380000000, 295440000000, hierarchy.Missing, ""},
		{295379999999, 295560000000, hierarchy.Valid, "shortened"},
		{295380000000, 295560000000, hierarchy.Missing, ""},
		{295379999999, 295620000000, hierarchy.Missing, ""},
	} {
		index, err := hierarchy.Build(relation, time.UnixMicro(tc.anchor), time.UnixMicro(tc.cut), links)
		requireDirectorySQL(t, err)
		got, err := index.Lookup("assigned", links[0].Subject)
		requireDirectorySQL(t, err)
		if got.Status != tc.status || got.Usable() != (tc.status == hierarchy.Valid) {
			t.Fatal(tc, got)
		}
		if got.Usable() && (len(got.Links) != 1 || got.Links[0].Evidence != tc.evidence) {
			t.Fatal(tc, got)
		}
		req := map[string]any{"start_us": 295140000000, "end_us": 295200000000, "structure_at_us": tc.anchor, "as_of_us": tc.cut, "page": 1, "page_size": 2}
		data := h.call(t, token, "POST", path+"/details", req, 200)
		rows := data["rows"].([]any)
		if len(rows) != 1 || rows[0].(map[string]any)["record_id"] != "r1" {
			t.Fatal(tc, data)
		}
		a := rows[0].(map[string]any)["assignment"].(map[string]any)
		ref, _ := a["evidence_ref"].(string)
		if ref != tc.evidence || (tc.status == hierarchy.Missing && a["status"] != "missing") || (got.Usable() && a["status"] != "matched") {
			t.Fatal(tc, a)
		}
	}
}

func handoffLinks() []observation.Link {
	old := model.ObjectRef{Namespace: "P", TypeCode: "endpoint", Key: []model.KeyPart{{Name: "module", Value: "1"}, {Name: "endpoint", Value: "101"}}}
	next := model.ObjectRef{Namespace: "P", TypeCode: "endpoint", Key: []model.KeyPart{{Name: "module", Value: "2"}, {Name: "endpoint", Value: "102"}}}
	from := time.UnixMicro(295200000000)
	base := observation.Link{Fact: observation.Fact{Subject: old, Name: "assigned", Source: "assignment", ID: "old", Revision: 1, Target: &old, Occurred: time.UnixMicro(0), Available: time.UnixMicro(0), Evidence: "e101"}, Until: from}
	move := observation.Link{Fact: observation.Fact{Subject: old, Name: "assigned", Source: "assignment", ID: "move", Revision: 1, Target: &next, Occurred: from, Available: time.UnixMicro(295500000000), Evidence: "handoff"}}
	shortened := move
	shortened.Revision, shortened.Available, shortened.Evidence, shortened.Until = 2, time.UnixMicro(295560000000), "shortened", time.UnixMicro(295380000000)
	withdrawn := move
	withdrawn.Revision, withdrawn.Available, withdrawn.Evidence = 3, time.UnixMicro(295620000000), "withdrawn"
	withdrawn.Retracted, withdrawn.Target = true, nil
	return []observation.Link{base, withdrawn, move, shortened, move}
}
