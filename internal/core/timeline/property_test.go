package timeline_test

import (
	"testing"
	"time"

	"github.com/DADAFSAF/water/internal/core/model"
	"github.com/DADAFSAF/water/internal/core/observation"
	"github.com/DADAFSAF/water/internal/core/semantic"
	"github.com/DADAFSAF/water/internal/core/timeline"
)

func endpoint(id string) model.ObjectRef {
	return model.ObjectRef{Namespace: "lab", TypeCode: "interface", Key: []model.KeyPart{
		{Name: "project", Value: "P"}, {Name: "module", Value: "M"}, {Name: "endpoint", Value: id},
	}}
}

func atHour(hour int) time.Time { return time.Date(2026, 12, 1, hour, 0, 0, 0, time.UTC) }

func snapshot(id, value string, hour int) observation.PropertyRecord {
	return observation.PropertyRecord{Fact: observation.Fact{
		Source: "settings", ID: id, Revision: 1, Subject: endpoint("1"), Name: "timeout",
		Value:    &model.Value{TypeCode: "wait", Text: value, Unit: "s"},
		Occurred: atHour(hour), Available: atHour(hour), Evidence: "e-" + id,
	}}
}

func timeoutProperty() semantic.Property {
	return semantic.Property{Name: "timeout", Type: model.Scalar{Code: "wait", Kind: model.Duration, Unit: "s"}, Mutability: model.Mutable}
}

func inspect(t *testing.T, p semantic.Property, at, cutoff int, rows ...observation.PropertyRecord) timeline.PropertyHistory {
	t.Helper()
	h, err := timeline.InspectProperty(p, endpoint("1"), atHour(at), atHour(cutoff), rows)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func TestPropertyChangeAndCorrection(t *testing.T) {
	p := timeoutProperty()
	a, b := snapshot("a", "3", 9), snapshot("b", "5", 10)
	b.Change = true
	early := inspect(t, p, 9, 10, b, a)
	if len(early.Observations) != 1 || early.Observations[0].Value.Text != "3" {
		t.Fatal(early)
	}
	h := inspect(t, p, 10, 10, b, a, b)
	if len(h.Observations) != 2 || h.Observations[1].Value.Text != "5" || h.ConfirmedChanges == nil || *h.ConfirmedChanges != 1 {
		t.Fatal(h)
	}
	corrected := snapshot("a", "5", 9)
	corrected.Available = atHour(10)
	corrected.Revision = 2
	corrected.Evidence = "revision-2"
	for cut, want := range map[int]string{9: "3", 10: "5"} {
		h = inspect(t, p, 9, cut, corrected, a)
		if len(h.Observations) != 1 || h.Observations[0].Value.Text != want || h.ConfirmedChanges != nil {
			t.Fatalf("cutoff %d: %+v", cut, h)
		}
		if cut == 10 && h.Observations[0].Evidence != "revision-2" {
			t.Fatal("lost correction evidence")
		}
	}
	corrected.Occurred = atHour(11)
	if len(inspect(t, p, 9, 10, a, corrected).Observations) != 0 {
		t.Fatal("old revision revived")
	}
}

func TestPropertySnapshotsAndRules(t *testing.T) {
	a, b := snapshot("a", "3", 9), snapshot("b", "5", 10)
	p := timeoutProperty()
	h := inspect(t, p, 10, 10, b, a)
	if len(h.Observations) != 2 || h.ConfirmedChanges != nil || h.FixedConflict != nil {
		t.Fatal(h)
	}
	p.Mutability = model.Fixed
	b.Value = &model.Value{TypeCode: "wait", Text: "3000", Unit: "ms"}
	h = inspect(t, p, 10, 10, b, a)
	if h.FixedConflict == nil || *h.FixedConflict {
		t.Fatal("equivalent duration conflict")
	}
	h.Observations[0].Value.Text = "99"
	h.Observations[0].Subject.Key[0].Value = "other"
	if a.Value.Text != "3" || a.Subject.Key[0].Value != "P" {
		t.Fatal("aliased input")
	}
}

func TestFixedAndUndeclared(t *testing.T) {
	a, b := snapshot("a", "3", 9), snapshot("b", "5", 10)
	p := semantic.Property{Name: "created", Mutability: model.Fixed, Type: model.Scalar{Kind: model.Instant, Code: "timestamp"}}
	for _, row := range []*observation.PropertyRecord{&a, &b} {
		row.Name = "created"
		row.Value.TypeCode = "timestamp"
		row.Value.Unit = ""
	}
	h := inspect(t, p, 10, 10, a, b)
	if h.FixedConflict == nil || !*h.FixedConflict || len(h.Observations) != 2 ||
		h.Observations[0].Evidence != "e-a" || h.Observations[1].Evidence != "e-b" {
		t.Fatal(h)
	}
	fix := b
	fix.Revision = 2
	fix.Value = a.Value
	h = inspect(t, p, 10, 10, a, b, fix)
	if h.FixedConflict == nil || *h.FixedConflict {
		t.Fatal("corrected revision left a conflict")
	}
	p.Mutability = model.Unspecified
	h = inspect(t, p, 10, 10, a, b)
	if h.FixedConflict != nil || h.ConfirmedChanges != nil || len(h.Observations) != 2 {
		t.Fatal(h)
	}
}

func TestOwnershipCorrection(t *testing.T) {
	a, b := snapshot("a", "3", 9), snapshot("b", "5", 9)
	other := snapshot("a", "7", 9)
	other.Subject = endpoint("2")
	original := []observation.PropertyRecord{a, b, other}
	c := observation.Reassignment{From: a.Subject, To: other.Subject, Source: a.Source, ID: "a", NewID: "moved", Revision: 1, Available: atHour(10), Evidence: "fix-1"}
	rows, err := c.Apply(original)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 5 || !rows[3].Retracted || rows[3].Evidence != "fix-1" || rows[4].Evidence != "fix-1" {
		t.Fatal(rows)
	}
	for _, tc := range []struct {
		owner string
		cut   int
		want  string
	}{
		{"1", 9, "ab"}, {"1", 10, "b"}, {"2", 9, "a"}, {"2", 10, "amoved"},
	} {
		h, err := timeline.InspectProperty(timeoutProperty(), endpoint(tc.owner), atHour(9), atHour(tc.cut), rows)
		if err != nil {
			t.Fatal(err)
		}
		var ids string
		for _, row := range h.Observations {
			ids += row.ID
		}
		if ids != tc.want || h.ConfirmedChanges != nil {
			t.Fatalf("%+v got %q", tc, ids)
		}
	}
	rows[4].Value.Text = "99"
	if a.Value.Text != "3" || rows[0].Value.Text != "3" {
		t.Fatal("correction mutated original")
	}
}

func TestIdentityProperty(t *testing.T) {
	p := semantic.Property{Name: "endpoint", Mutability: model.Identity, Type: model.Scalar{Code: "id", Kind: model.Text, Identifier: true}}
	row := snapshot("a", "3", 9)
	row.Name = p.Name
	row.Value = &model.Value{TypeCode: "id", Text: "1"}
	inspect(t, p, 9, 9, row)
	row.Value.Text = "2"
	if _, err := timeline.InspectProperty(p, row.Subject, atHour(9), atHour(9), []observation.PropertyRecord{row}); err == nil {
		t.Fatal("implicit owner change")
	}
}
