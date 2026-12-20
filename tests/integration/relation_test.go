package integration

import (
	"math/big"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/DADAFSAF/water/internal/core/analysis"
	"github.com/DADAFSAF/water/internal/core/hierarchy"
	"github.com/DADAFSAF/water/internal/core/metric"
	"github.com/DADAFSAF/water/internal/core/model"
	"github.com/DADAFSAF/water/internal/core/observation"
	"github.com/DADAFSAF/water/internal/core/semantic"
)

func relationRule(child, parent string) semantic.Relation {
	return semantic.Relation{
		Forward: semantic.Direction{Namespace: "demo", TypeCode: child, Name: "to_" + parent},
		Inverse: semantic.Direction{Namespace: "demo", TypeCode: parent, Name: "from_" + child},
	}
}

func relationRow(from, to model.ObjectRef, id string) observation.Link {
	return observation.Link{Fact: observation.Fact{
		Subject: from, Target: &to, Name: "to_" + to.TypeCode, Source: "sample", ID: id, Revision: 1,
		Occurred: time.UnixMicro(1), Available: time.UnixMicro(1), Evidence: "ref-" + id,
	}}
}

func lookupRelation(t *testing.T, idx hierarchy.Index, name string, node model.ObjectRef) hierarchy.Match {
	t.Helper()
	m, err := idx.Lookup(name, node)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func ruleMatches(t *testing.T) hierarchy.Match {
	t.Helper()
	r := refFor("request", "id", "R")
	a, b := refFor("rule", "id", "A"), refFor("rule", "id", "B")
	rule := relationRule("request", "rule")
	now := time.UnixMicro(1)
	rows := []observation.Link{relationRow(r, a, "1"), relationRow(r, b, "2")}
	idx, err := hierarchy.Build(rule, now, now, rows)
	if err != nil {
		t.Fatal(err)
	}
	for _, target := range []model.ObjectRef{a, b} {
		m := lookupRelation(t, idx, rule.Inverse.Name, target)
		if !m.Usable() || len(m.Links) != 1 || m.Links[0].Subject.Key[0].Value != "R" {
			t.Fatal(m)
		}
	}
	m := lookupRelation(t, idx, rule.Forward.Name, r)
	if !m.Usable() || len(m.Links) != 2 {
		t.Fatal(m)
	}
	return m
}

func TestRelationTotals(t *testing.T) {
	m := ruleMatches(t)
	checks := []hierarchy.Match{m}
	rows := []metric.Result{{Scope: "A", Operation: metric.Sum, Unit: "ms", Value: big.NewRat(100, 1)},
		{Scope: "B", Operation: metric.Sum, Unit: "ms", Value: big.NewRat(100, 1)}}
	if v, err := analysis.ScopeTotal("project", checks, rows); v != nil || err == nil {
		t.Fatal("summed overlapping groups")
	}
	rows = append(rows, metric.Result{Scope: "project", Operation: metric.Sum, Unit: "ms", Value: big.NewRat(100, 1)})
	v, err := analysis.ScopeTotal("project", checks, rows)
	if err != nil || v.Value.RatString() != "100" || v.Unit != "ms" {
		t.Fatal(v, err)
	}
	if _, err = analysis.ScopeTotal("project", checks, append(rows, rows[2])); err == nil {
		t.Fatal("accepted two totals")
	}
}

func TestRelationHierarchy(t *testing.T) {
	levels := []string{"product", "category", "division", "group"}
	rows := make([][]observation.Link, 3)
	for _, e := range hierarchyRows(t) {
		kind, parent := levels[e.Depth-1], levels[e.Depth]
		key := kind + "_id"
		if kind == "product" {
			key = "sku"
		}
		l := relationRow(refFor(kind, key, e.Child), refFor(parent, parent+"_id", e.Parent), e.ID)
		l.Source, l.Revision, l.Evidence = e.Source, e.Revision, e.Ref
		l.Occurred, l.Until, l.Available = time.UnixMicro(e.From), time.UnixMicro(e.To), time.UnixMicro(e.Available)
		rows[e.Depth-1] = append(rows[e.Depth-1], l)
	}
	for _, tc := range hierarchyCases() {
		t.Run(tc.name, func(t *testing.T) {
			node := refFor("product", "sku", "SKU-17")
			var path []string
			one := 1
			for i, batch := range rows {
				rule := relationRule(levels[i], levels[i+1])
				rule.Forward.Min, rule.Forward.Max = 1, &one
				idx, err := hierarchy.Build(rule, tc.anchor, tc.cut, batch)
				if err != nil {
					t.Fatal(err)
				}
				m := lookupRelation(t, idx, rule.Forward.Name, node)
				var refs []string
				for _, l := range m.Links {
					refs = append(refs, l.Target.Key[0].Value+":"+l.Evidence)
				}
				slices.Sort(refs)
				path = append(path, strings.Join(refs, "|"))
				if !m.Usable() {
					want := hierarchy.Conflict
					if len(refs) == 0 {
						want = hierarchy.Missing
					}
					if m.Status != want {
						t.Fatal(m)
					}
					break
				}
				node = *m.Links[0].Target
			}
			if !slices.Equal(path, tc.want) {
				t.Fatalf("got %q want %q", path, tc.want)
			}
		})
	}
}
