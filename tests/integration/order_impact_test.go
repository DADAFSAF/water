package integration

import (
	"encoding/json"
	"os"
	"slices"
	"testing"
	"time"
)

func orderFixture(t *testing.T) []byte {
	t.Helper()
	data, err := os.ReadFile("../../testdata/lifecycle/attribution-orders.json")
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestOrderEvidenceImpact(t *testing.T) {
	var orders []struct {
		ID      string
		SKU     string
		Ordered int64 `json:"ordered_at_us"`
	}
	if err := json.Unmarshal(orderFixture(t), &orders); err != nil {
		t.Fatal(err)
	}
	rows := hierarchyRows(t)
	const b = "B:catalog/middle/v1"
	const old = b + "|C:catalog/extra/v1"
	const updated = b + "|C:catalog/extra/v2"
	first := []string{b, "D1:org/b1/v1", "G2:org/g2/v1"}
	second := []string{b, "D2:org/b2/v1", "G3:org/g3/v1"}
	expected := map[string][2][]string{
		"O18": {first, first},
		"O20": {{old}, first},
		"O22": {{old}, {updated}},
		"O25": {second, second},
	}
	for _, order := range orders {
		want, ok := expected[order.ID]
		if !ok || order.SKU != "SKU-17" {
			t.Fatalf("unexpected order %+v", order)
		}
		delete(expected, order.ID)
		t.Run(order.ID, func(t *testing.T) {
			for i, minute := range []int{50, 55, 50} {
				tc := attributionCase{anchor: time.UnixMicro(order.Ordered), cut: time.Date(2026, 1, 1, 10, minute, 0, 0, time.UTC)}
				got := hierarchyPath(t, rows, tc)
				if !slices.Equal(got, want[i%2]) {
					t.Fatalf("cut 10:%d: got %q, want %q", minute, got, want[i%2])
				}
			}
		})
	}
	if len(expected) != 0 {
		t.Fatal("missing orders", expected)
	}
}
