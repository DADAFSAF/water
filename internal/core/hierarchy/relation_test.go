package hierarchy_test

import (
	"math/big"
	"testing"
	"time"

	"github.com/DADAFSAF/water/internal/core/analysis"
	"github.com/DADAFSAF/water/internal/core/hierarchy"
	"github.com/DADAFSAF/water/internal/core/metric"
	"github.com/DADAFSAF/water/internal/core/model"
	"github.com/DADAFSAF/water/internal/core/observation"
	"github.com/DADAFSAF/water/internal/core/semantic"
)

func object(kind, id string) model.ObjectRef {
	return model.ObjectRef{Namespace: "demo", TypeCode: kind, Key: []model.KeyPart{{Name: "id", Value: id}}}
}
func ownership() semantic.Relation {
	one := 1
	return semantic.Relation{
		Forward: semantic.Direction{Name: "parent", Namespace: "demo", TypeCode: "node", Min: 1, Max: &one},
		Inverse: semantic.Direction{Name: "children", Namespace: "demo", TypeCode: "group"},
	}
}
func link(id string) observation.Link {
	target := object("group", "g")
	return observation.Link{Fact: observation.Fact{
		Subject: object("node", id), Target: &target, Name: "parent", Source: "s", ID: "same", Revision: 1,
		Occurred: time.UnixMicro(1), Available: time.UnixMicro(2), Evidence: "ref",
	}}
}

func TestInverseBounds(t *testing.T) {
	a, b := link("1"), link("2")
	rule := ownership()
	one := 1
	rule.Inverse.Max = &one
	now := time.UnixMicro(2)
	idx, err := hierarchy.Build(rule, now, now, []observation.Link{b, a, a})
	if err != nil {
		t.Fatal(err)
	}
	one = 2
	back, err := idx.Lookup("children", *a.Target)
	if err != nil || back.Status != hierarchy.Conflict || len(back.Links) != 2 || back.Links[0].Subject.Key[0].Value != "1" {
		t.Fatal(back, err)
	}
	forward, err := idx.Lookup("parent", a.Subject)
	if err != nil || forward.Usable() || forward.Opposite[0] != hierarchy.Conflict {
		t.Fatal(forward, err)
	}
	rows := []metric.Result{{Scope: "all", Operation: metric.Sum, Value: big.NewRat(100, 1)}}
	if v, err := analysis.ScopeTotal("all", []hierarchy.Match{forward}, rows); v != nil || err == nil {
		t.Fatal("ignored inverse conflict")
	}
	back.Links[0].Target.Key[0].Value = "mutated"
	again, err := idx.Lookup("parent", a.Subject)
	if err != nil || again.Links[0].Target.Key[0].Value != "g" {
		t.Fatal("mutable index")
	}
	if _, err = idx.Lookup("parent", *a.Target); err == nil {
		t.Fatal("wrong endpoint")
	}
	if _, err = idx.Lookup("other", a.Subject); err == nil {
		t.Fatal("undeclared direction")
	}
}

func TestRelationRevisions(t *testing.T) {
	a := link("1")
	now := time.UnixMicro(4)
	fix := a
	fix.Revision = 2
	fix.Available = now
	fix.Retracted = true
	fix.Target = nil
	for _, tc := range []struct {
		cut  int64
		want hierarchy.Status
	}{{3, hierarchy.Valid}, {4, hierarchy.Missing}} {
		idx, err := hierarchy.Build(ownership(), now, time.UnixMicro(tc.cut), []observation.Link{fix, a})
		if err != nil {
			t.Fatal(err)
		}
		m, err := idx.Lookup("parent", a.Subject)
		if err != nil || m.Status != tc.want {
			t.Fatal(m, err)
		}
	}
	conflict := a
	conflict.Until = now
	if _, err := hierarchy.Build(ownership(), now, now, []observation.Link{a, conflict}); err == nil {
		t.Fatal("conflicting interval for same revision")
	}
	conflict.Until = a.Occurred
	if _, err := hierarchy.Build(ownership(), now, now, []observation.Link{conflict}); err == nil {
		t.Fatal("empty interval")
	}
}

func TestRelationDeclarations(t *testing.T) {
	rule := ownership()
	zero := 0
	rule.Forward.Max = &zero
	if rule.Validate() == nil {
		t.Fatal("max below min")
	}
	rule.Forward.Min = 0
	if err := rule.Validate(); err != nil {
		t.Fatal(err)
	}
	rule.Inverse.Name = rule.Forward.Name
	if rule.Validate() == nil {
		t.Fatal("ambiguous traversal")
	}
}
