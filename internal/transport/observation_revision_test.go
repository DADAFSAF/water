package transport

import (
	"testing"
	"time"

	"github.com/DADAFSAF/water/internal/core/model"
	"github.com/DADAFSAF/water/internal/core/observation"
)

func revisionTime(t *testing.T, clock string) time.Time {
	t.Helper()
	v, err := time.Parse(time.RFC3339, "2026-01-01T"+clock+"Z")
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestObservationCorrectionAndRetraction(t *testing.T) {
	ref := model.ObjectRef{Namespace: "demo", TypeCode: "request", Key: []model.KeyPart{{Name: "id", Value: "R"}}}
	v1 := observation.Fact{Source: "ES", ID: "R", Subject: ref, Name: "state", Revision: 1, Evidence: "es-1",
		Occurred: revisionTime(t, "09:58:00"), Available: revisionTime(t, "10:05:00"), Value: &model.Value{TypeCode: "status", Text: "failed"}}
	v2 := v1
	v2.Revision, v2.Evidence = 2, "es-2"
	v2.Available, v2.Value = revisionTime(t, "10:10:00"), &model.Value{TypeCode: "status", Text: "success"}
	withdrawn := v2
	withdrawn.Revision, withdrawn.Evidence = 3, "es-3"
	withdrawn.Available, withdrawn.Retracted, withdrawn.Value = revisionTime(t, "10:15:00"), true, nil
	replay := v1
	q := observationQuery{Mode: "observations", Subject: ref, Facts: []observation.Fact{withdrawn, replay, v2, v1, v1}}
	for _, tc := range []struct {
		cut, want string
		revision  int
	}{
		{"10:00:00", "", 0}, {"10:05:00", "failed", 1}, {"10:10:00", "success", 2}, {"10:15:00", "", 0}, {"10:16:00", "", 0},
	} {
		t.Run(tc.cut, func(t *testing.T) {
			got := q.query(t, tc.cut, 200)
			if tc.revision == 0 {
				if len(got) != 0 {
					t.Fatal(got)
				}
			} else if len(got) != 1 || got[0].Revision != tc.revision || got[0].Value.Text != tc.want {
				t.Fatal(got)
			}
		})
	}
	pg := v1
	pg.Source, pg.Evidence, pg.Value = "PG", "pg-1", &model.Value{TypeCode: "status", Text: "cancelled"}
	got := (observationQuery{Mode: "observations", Subject: ref, Facts: []observation.Fact{withdrawn, v2, v1, pg}}).query(t, "10:16:00", 200)
	if len(got) != 1 || got[0].Source != "PG" || got[0].Value.Text != "cancelled" {
		t.Fatal(got)
	}
}
