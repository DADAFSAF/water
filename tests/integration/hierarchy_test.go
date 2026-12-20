package integration

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/DADAFSAF/water/internal/core/observation"
)

type hierarchyEdge struct {
	Depth     int    `json:"depth"`
	Child     string `json:"child"`
	Parent    string `json:"parent"`
	Source    string `json:"source"`
	ID        string `json:"id"`
	Revision  int    `json:"revision"`
	From      int64  `json:"valid_from_us"`
	To        int64  `json:"valid_to_us"`
	Available int64  `json:"available_at_us"`
	Ref       string `json:"evidence_ref"`
}

func hierarchyRows(t *testing.T) []hierarchyEdge {
	t.Helper()
	b, err := os.ReadFile("../../testdata/lifecycle/organization-validity.json")
	if err != nil {
		t.Fatal(err)
	}
	var edges []hierarchyEdge
	if err := json.Unmarshal(b, &edges); err != nil {
		t.Fatal(err)
	}
	var categories []membership
	if err := json.Unmarshal(attributionFixture(t), &categories); err != nil {
		t.Fatal(err)
	}
	for _, c := range categories {
		edges = append(edges, hierarchyEdge{Depth: 1, Child: c.SKU, Parent: c.Category, Source: c.Source,
			ID: c.ID, Revision: c.Revision, From: c.Start, To: c.End, Available: c.Available, Ref: c.Ref})
	}
	return edges
}

func hierarchyCases() []attributionCase {
	at := func(m int) time.Time { return time.Date(2026, 1, 1, 10, m, 0, 0, time.UTC) }
	order := at(20)
	const b = "B:catalog/middle/v1"
	const d = "D1:org/b1/v1"
	const g = "G2:org/g2/v1"
	return []attributionCase{
		{"missing_category", order, at(39), []string{""}},
		{"missing_division", order, at(40), []string{b, ""}},
		{"missing_group", order, at(42), []string{b, d, ""}},
		{"complete", order, at(45), []string{b, d, g}},
		{"division_conflict_same_group", order, at(46), []string{b, d + "|D3:org/alt/v1"}},
		{"division_corrected", order, at(48), []string{b, d, g}},
		{"category_conflict", order, at(50), []string{b + "|C:catalog/extra/v1"}},
		{"category_corrected", order, at(55), []string{b, d, g}},
		{"before_group_switch", at(18).Add(-time.Microsecond), at(45), []string{b, d, "G1:org/g1/v1"}},
		{"group_switch", at(18), at(45), []string{b, d, g}},
		{"division_switch", at(25), at(45), []string{b, "D2:org/b2/v1", "G3:org/g3/v1"}},
		{"category_switch", at(30), at(45), []string{"A:catalog/after/v1", "D0:org/a/v1", "G0:org/root-a/v1"}},
		{"replay_missing_group", order, at(42), []string{b, d, ""}},
	}
}

// Return the evidence at each visited level. Never follow an ambiguous parent.
func hierarchyPath(t *testing.T, edges []hierarchyEdge, tc attributionCase) []string {
	t.Helper()
	node := refFor("product", "sku", "SKU-17")
	var path []string
	for i, kind := range []string{"category", "division", "group"} {
		var facts []observation.Fact
		ends := map[string]time.Time{}
		for _, r := range edges {
			if r.Depth != i+1 || r.Child != node.Key[0].Value {
				continue
			}
			target := refFor(kind, kind+"_id", r.Parent)
			facts = append(facts, observation.Fact{Subject: node, Target: &target, Name: kind, Source: r.Source,
				ID: r.ID, Revision: r.Revision, Occurred: time.UnixMicro(r.From),
				Available: time.UnixMicro(r.Available), Evidence: r.Ref})
			ends[r.Ref] = time.UnixMicro(r.To)
		}
		hits := effectiveFacts(t, node, facts, ends, tc)
		var refs []string
		for _, f := range hits {
			refs = append(refs, f.Target.Key[0].Value+":"+f.Evidence)
		}
		slices.Sort(refs)
		path = append(path, strings.Join(refs, "|"))
		if len(hits) != 1 {
			break
		}
		node = *hits[0].Target
	}
	return path
}

func TestHierarchy(t *testing.T) {
	rows := hierarchyRows(t)
	for _, tc := range hierarchyCases() {
		t.Run(tc.name, func(t *testing.T) {
			for range 2 {
				got := hierarchyPath(t, rows, tc)
				if !slices.Equal(got, tc.want) {
					t.Fatalf("got %q, want %q", got, tc.want)
				}
				slices.Reverse(rows)
			}
		})
	}
}
