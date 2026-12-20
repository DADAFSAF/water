package observation

import (
	"testing"
	"time"

	"github.com/DADAFSAF/water/internal/core/model"
)

func stateFacts() (model.ObjectRef, []Fact) {
	ref := model.ObjectRef{Namespace: "demo", TypeCode: "request", Key: []model.KeyPart{{Name: "id", Value: "R"}}}
	at := time.UnixMicro(1)
	pg := Fact{Source: "PG", ID: "R", Revision: 1, Subject: ref, Name: "state", Occurred: at, Available: at, Evidence: "pg", Value: &model.Value{TypeCode: "status", Text: "success"}}
	es := pg
	es.Source, es.Evidence, es.Value = "ES", "es", &model.Value{TypeCode: "status", Text: "failed"}
	return ref, []Fact{pg, es}
}

func TestStateAuthority(t *testing.T) {
	ref, rows := stateFacts()
	now := time.UnixMicro(1)
	for _, tc := range []struct{ authority, want string }{{"", ""}, {"PG", "success"}, {"ES", "failed"}, {"missing", ""}} {
		s, err := (StateRule{Property: "state", Authority: tc.authority}).At(ref, now, now, rows)
		if err != nil || s.Evidence == nil || len(s.Evidence) != 2 || !s.Conflict {
			t.Fatal(s, err)
		}
		if tc.want == "" {
			if s.Value != nil || s.AuthorityUsed != "" {
				t.Fatal(s)
			}
		} else if s.Value == nil || s.Value.Text != tc.want || s.AuthorityUsed != tc.authority {
			t.Fatal(s)
		}
	}
}

func TestStateSameTimeAndLaterRevision(t *testing.T) {
	ref, rows := stateFacts()
	now := time.UnixMicro(1)
	cutoff := time.UnixMicro(2)
	tie := rows[1]
	tie.Source, tie.ID = "PG", "other"
	s, err := (StateRule{Property: "state", Authority: "PG"}).At(ref, now, now, append(rows, tie))
	if err != nil || !s.Conflict || s.Value != nil || len(s.Evidence) != 3 {
		t.Fatal(s, err)
	}
	correction := rows[1]
	correction.Revision, correction.Available, correction.Retracted, correction.Value = 2, cutoff, true, nil
	s, err = (StateRule{Property: "state"}).At(ref, now, cutoff, append(rows, correction))
	if err != nil || s.Conflict || s.Value == nil || s.Value.Text != "success" || len(s.Evidence) != 1 {
		t.Fatal(s, err)
	}
	s.Value.Text = "changed"
	if s.Evidence[0].Value.Text != "success" {
		t.Fatal("result aliases evidence")
	}
	s.Evidence[0].Value.Text = "changed"
	if rows[0].Value.Text != "success" {
		t.Fatal("result aliases source")
	}
}
