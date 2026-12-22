package observation

import (
	"testing"
	"time"

	"github.com/DADAFSAF/water/internal/core/model"
)

func TestRejectUnsafeReassignment(t *testing.T) {
	before := model.ObjectRef{Namespace: "P", TypeCode: "item", Key: []model.KeyPart{{Name: "id", Value: "a"}}}
	after := model.ObjectRef{Namespace: "P", TypeCode: "item", Key: []model.KeyPart{{Name: "id", Value: "b"}}}
	at := time.Unix(1, 0)
	row := PropertyRecord{Fact: Fact{Subject: before, Name: "n", Source: "s", ID: "r", Revision: 1, Occurred: at, Available: at, Evidence: "original", Value: &model.Value{TypeCode: "text"}}}
	c := Reassignment{From: before, To: after, Source: "s", ID: "r", NewID: "new", Revision: 1, Available: at, Evidence: "fix"}
	stale, conflict, collision := row, row, row
	stale.Revision = 2
	conflict.Change = true
	collision.Subject = after
	collision.ID = "new"
	for name, rows := range map[string][]PropertyRecord{
		"missing": nil, "stale": {row, stale}, "conflict": {row, conflict}, "collision": {row, collision},
	} {
		if out, err := c.Apply(rows); err == nil || out != nil {
			t.Fatalf("accepted %s", name)
		}
	}
	if _, err := PropertyAt(before, "n", at, at, []PropertyRecord{row, conflict}); err == nil {
		t.Fatal("conflicting event kind")
	}
	c.To.Namespace = "other"
	if _, err := c.Apply([]PropertyRecord{row}); err == nil {
		t.Fatal("crossed namespace")
	}
}

func TestReassignEquivalentInstants(t *testing.T) {
	before := model.ObjectRef{Namespace: "P", TypeCode: "item", Key: []model.KeyPart{{Name: "id", Value: "a"}}}
	after := model.ObjectRef{Namespace: "P", TypeCode: "item", Key: []model.KeyPart{{Name: "id", Value: "b"}}}
	at := time.Unix(1, 0).UTC()
	row := PropertyRecord{Fact: Fact{Subject: before, Name: "n", Source: "s", ID: "r", Revision: 1, Occurred: at, Available: at, Evidence: "original", Value: &model.Value{TypeCode: "text"}}}
	copyRow := row
	copyRow.Occurred = at.In(time.FixedZone("east", 8*3600))
	copyRow.Available = copyRow.Occurred
	correction := Reassignment{From: before, To: after, Source: "s", ID: "r", NewID: "new", Revision: 1, Available: at, Evidence: "fix"}
	rows := []PropertyRecord{row, copyRow}
	if visible, err := PropertyAt(before, "n", at, at, rows); err != nil || len(visible) != 1 {
		t.Fatal(visible, err)
	}
	out, err := correction.Apply(rows)
	if err != nil || len(out) != 4 || !out[2].Retracted || out[3].ID != "new" {
		t.Fatal(out, err)
	}
	copyRow.Available = copyRow.Available.Add(time.Microsecond)
	if _, err := correction.Apply([]PropertyRecord{row, copyRow}); err == nil {
		t.Fatal("different availability accepted")
	}
}
