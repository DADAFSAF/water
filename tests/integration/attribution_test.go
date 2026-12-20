package integration

import (
	"encoding/json"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/DADAFSAF/water/internal/core/model"
	"github.com/DADAFSAF/water/internal/core/observation"
	"github.com/DADAFSAF/yi/temporal"
)

type membership struct {
	SKU       string
	Source    string
	ID        string
	Revision  int
	Category  string
	Start     int64  `json:"valid_from_us"`
	End       int64  `json:"valid_to_us"`
	Available int64  `json:"available_at_us"`
	Ref       string `json:"evidence_ref"`
}

type attributionCase struct {
	name        string
	anchor, cut time.Time
	want        []string
}

func attributionCases() []attributionCase {
	at := func(m int) time.Time { return time.Date(2026, 1, 1, 10, m, 0, 0, time.UTC) }
	order := at(20)
	before := []string{"A:catalog/before/v1"}
	middle := []string{"B:catalog/middle/v1"}
	after := []string{"A:catalog/after/v1"}
	return []attributionCase{
		{"missing_before_delivery", order, at(40).Add(-time.Microsecond), nil},
		{"at_delivery", order, at(40), middle},
		{"before_switch", at(10).Add(-time.Microsecond), at(40), before},
		{"switch_to_B", at(10), at(40), middle},
		{"switch_back_to_A", at(30), at(40), after},
		{"explicit_structure_time", at(35), at(40), after},
		{"overlap", order, at(50), []string{"B:catalog/middle/v1", "C:catalog/extra/v1"}},
		{"correction_moves_start", order, at(55), middle},
		{"corrected_overlap", at(21), at(55), []string{"B:catalog/middle/v1", "C:catalog/extra/v2"}},
		{"old_cutoff", order, at(40).Add(-time.Microsecond), nil},
	}
}

func attributionFixture(t *testing.T) []byte {
	t.Helper()
	b, err := os.ReadFile("../../testdata/lifecycle/category-validity.json")
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func refFor(kind, key, value string) model.ObjectRef {
	return model.ObjectRef{Namespace: "demo", TypeCode: kind, Key: []model.KeyPart{{Name: key, Value: value}}}
}

// In this fixture each relationship is reported at its effective start.
// Its upper bound is attached to that exact revision, not to the latest category.
func attributionMatches(t *testing.T, rows []membership, tc attributionCase) []string {
	t.Helper()
	var facts []observation.Fact
	ends := map[string]time.Time{}
	for _, row := range rows {
		target := refFor("category", "category_id", row.Category)
		facts = append(facts, observation.Fact{
			Subject: refFor("product", "sku", row.SKU), Name: "primary_category", Target: &target,
			Source: row.Source, ID: row.ID, Revision: row.Revision, Evidence: row.Ref,
			Occurred: time.UnixMicro(row.Start), Available: time.UnixMicro(row.Available),
		})
		ends[row.Ref] = time.UnixMicro(row.End)
	}
	selected := effectiveFacts(t, refFor("product", "sku", "SKU-17"), facts, ends, tc)
	var hits []string
	for _, f := range selected {
		hits = append(hits, f.Target.Key[0].Value+":"+f.Evidence)
	}
	slices.Sort(hits)
	return hits
}

func effectiveFacts(t *testing.T, subject model.ObjectRef, facts []observation.Fact, ends map[string]time.Time, tc attributionCase) []observation.Fact {
	t.Helper()
	selected, err := observation.AsOf(subject, tc.cut, facts)
	if err != nil {
		t.Fatal(err)
	}
	var hits []observation.Fact
	for _, f := range selected {
		w, err := temporal.Interval(f.Occurred, ends[f.Evidence])
		if err != nil {
			t.Fatal(err)
		}
		result, err := temporal.Contains(w, tc.anchor)
		if err != nil {
			t.Fatal(err)
		}
		if result.Verdict == temporal.Hit {
			hits = append(hits, f)
		}
	}
	return hits
}

func TestHistoricalAttribution(t *testing.T) {
	var rows []membership
	if err := json.Unmarshal(attributionFixture(t), &rows); err != nil {
		t.Fatal(err)
	}
	for _, tc := range attributionCases() {
		t.Run(tc.name, func(t *testing.T) {
			got := attributionMatches(t, rows, tc)
			if !slices.Equal(got, tc.want) {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
			slices.Reverse(rows)
			if !slices.Equal(attributionMatches(t, rows, tc), tc.want) {
				t.Fatal("delivery order changed attribution")
			}
		})
	}
}
