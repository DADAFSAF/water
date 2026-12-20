package transport

import (
	"encoding/json"
	"os"
	"slices"
	"strconv"
	"testing"

	"github.com/DADAFSAF/water/internal/core/observation"
)

// This check sums only the visible movements against the supplied opening balance.
// The HTTP API returns facts, never an inferred balance.
func checkStock(t *testing.T, rows []observation.Fact, want []string, balance int) {
	t.Helper()
	var got []string
	total := 0
	for i, row := range rows {
		name := "quantity_delta"
		if i == 0 {
			name = "opening_balance"
		}
		if row.Name != name || row.Value == nil || row.Value.Null || row.Value.TypeCode != "pieces" {
			t.Fatalf("unexpected stock fact %d: %+v", i, row)
		}
		n, err := strconv.Atoi(row.Value.Text)
		if err != nil {
			t.Fatal(err)
		}
		total += n
		got = append(got, row.Evidence+"="+row.Value.Text)
	}
	if !slices.Equal(got, want) || total != balance {
		t.Fatalf("got %v (%d), want %v (%d)", got, total, want, balance)
	}
}

func TestStockAsOf(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile("../../testdata/lifecycle/stock-observations.json")
	if err != nil {
		t.Fatal(err)
	}
	var q observationQuery
	if err := json.Unmarshal(raw, &q); err != nil {
		t.Fatal(err)
	}
	const opening = "ledger/opening/v1=100"
	const ship = "ledger/ship/v1=-10"
	const loss = "ledger/loss/v1=-5"
	const receive = "ledger/receive/v1=20"
	early := q.query(t, "10:39:59.999999", 200)
	checkStock(t, early, []string{opening, ship, receive}, 110)
	checkStock(t, q.query(t, "10:40:00", 200), []string{opening, ship, loss, receive}, 105)
	checkStock(t, q.query(t, "10:50:00", 200), []string{opening, "ledger/ship/v2=-8", loss, receive}, 107)
	slices.Reverse(q.Facts)
	checkStock(t, q.query(t, "10:39:59.999999", 200), []string{opening, ship, receive}, 110)
	for i, row := range q.Facts {
		if row.ID == "ship" && row.Revision == 1 {
			// A second shipment with its own ID counts even with the same quantity and time.
			other := row
			other.ID, other.Evidence = "ship-2", "ledger/ship-2/v1"
			separate := q
			separate.Facts = append(slices.Clone(q.Facts), other)
			checkStock(t, separate.query(t, "10:40:00", 200), []string{opening, ship, "ledger/ship-2/v1=-10", loss, receive}, 95)
			q.Facts[i].Value.Text = "-11"
			break
		}
	}
	q.query(t, "10:40:00", 422)
}
