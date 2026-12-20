package transport

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/DADAFSAF/water/internal/task"
)

func TestPriceAsOf(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile("../../testdata/lifecycle/price-observations.json")
	if err != nil {
		t.Fatal(err)
	}
	var request observationQuery
	if err := json.Unmarshal(raw, &request); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		cut, fen, ref string
		revision      int
	}{
		{"10:44:59.999999", "8000", "catalog/sale/v1", 1},
		{"10:45:00", "7999", "catalog/sale/v2", 2},
		{"10:44:59.999999", "8000", "catalog/sale/v1", 1},
	} {
		rows := request.query(t, tc.cut, 200)
		if len(rows) != 3 {
			t.Fatalf("%s: expected three observations, got %d", tc.cut, len(rows))
		}
		for i, id := range []string{"base", "sale", "restore"} {
			row := rows[i]
			want := []string{"10000", tc.fen, "10000"}[i]
			if row.ID != id || row.Name != "price" || row.Value == nil || row.Value.Null ||
				row.Value.TypeCode != "cny_fen" || row.Value.Text != want {
				t.Fatalf("%s: unexpected price observation %d: %+v", tc.cut, i, row)
			}
		}
		sale := rows[1]
		if sale.Revision != tc.revision || sale.Evidence != tc.ref || sale.Occurred.UnixMicro() != 1767262200000000 {
			t.Fatalf("%s: correction changed the event or lost its source: %+v", tc.cut, sale)
		}
	}
}

func TestPriceAxisBoundary(t *testing.T) {
	t.Parallel()
	const body = `{"definition":"namespace: demo\nsubject: product\nidentity: [sku]\naxis: price\nstart: '10000'\ntarget: '8000'",
        "values":["SKU-17"],"initial_state":"10000","as_of_us":40,"window_start_us":0,"window_end_us":40,
        "changes":[{"id":"sale","revision":1,"occurred_at_us":10,"available_at_us":11,"from":"10000","to":"8000"},
                   {"id":"adjust","revision":1,"occurred_at_us":20,"available_at_us":21,"from":"8000","to":"7999"}]}`
	out := runEvolution(t, body, strings.Repeat("x", 32), 422)
	var problem task.Problem
	if json.Unmarshal([]byte(out), &problem) != nil || problem.Code != "invalid_input" ||
		!slices.Equal(problem.IDs, []string{"adjust"}) || strings.Contains(out, "applied") {
		t.Fatal(out)
	}
}
