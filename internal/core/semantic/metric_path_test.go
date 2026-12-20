package semantic

import (
	"errors"
	"reflect"
	"testing"
)

func TestBoundRoleSelection(t *testing.T) {
	spec := testOntology()
	spec.Relations = append(spec.Relations, Relation{
		Forward: Direction{Name: "retry", Namespace: "demo", TypeCode: "request"},
		Inverse: Direction{Name: "retried_request", Namespace: "demo", TypeCode: "attempt"},
	})
	o, err := CompileOntology(spec)
	if err != nil {
		t.Fatal(err)
	}
	m := MetricRef{Code: "total", FactType: "request", Schema: spec.Ref, FactKeys: []string{"id"}}
	choices := [][]string{{"retry"}, {"attempts"}, {"retry"}}
	var required *PathRequired
	stale := m
	stale.Schema.Version = "obsolete"
	if _, err := o.BindRelatedMetric(stale, "attempt", choices); err == nil {
		t.Fatal("stale schema accepted")
	} else if errors.As(err, &required) {
		t.Fatal("returned candidates from wrong schema")
	}
	_, err = o.BindRelatedMetric(m, "attempt", choices)
	if !errors.As(err, &required) || !reflect.DeepEqual(required.Choices, [][]string{{"attempts"}, {"retry"}}) {
		t.Fatal(err, required)
	}
	required.Choices[0][0] = "mutated"
	m.Path = []string{"attempts"}
	bound, err := o.BindRelatedMetric(m, "attempt", choices)
	if err != nil {
		t.Fatal(err)
	}
	m.Path[0] = "retry"
	if bound.Definition().Path[0] != "attempts" {
		t.Fatal("selection changed")
	}
	if _, err = o.BindRelatedMetric(m, "attempt", choices[1:2]); err == nil {
		t.Fatal("unbound role accepted")
	}
	m.Path = nil
	for _, bad := range [][][]string{nil, {{}}, {{"request"}}, {{"unknown", "retry"}}} {
		if _, err = o.BindRelatedMetric(m, "attempt", bad); err == nil {
			t.Fatal(bad)
		}
	}
	one, err := o.BindRelatedMetric(m, "attempt", choices[:1])
	if err != nil || one.Definition().Path[0] != "retry" {
		t.Fatal(one, err)
	}
	direct, err := o.BindMetric(m)
	if err != nil || len(direct.Definition().Path) != 0 {
		t.Fatal("direct metric should stay local")
	}
}

func TestDifferentPathLengthsNeedSelection(t *testing.T) {
	spec := testOntology()
	spec.Relations = append(spec.Relations, Relation{
		Forward: Direction{Name: "parent", Namespace: "demo", TypeCode: "request"},
		Inverse: Direction{Name: "children", Namespace: "demo", TypeCode: "request"},
	})
	o, err := CompileOntology(spec)
	if err != nil {
		t.Fatal(err)
	}
	m := MetricRef{Code: "total", Schema: spec.Ref, FactType: "request", FactKeys: []string{"id"}}
	_, err = o.BindRelatedMetric(m, "attempt", [][]string{{"attempts"}, {"parent", "attempts"}})
	var required *PathRequired
	if !errors.As(err, &required) || len(required.Choices) != 2 {
		t.Fatal("shortest path chosen or missing options", err)
	}
}
