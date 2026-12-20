//go:build integration

package integration

import (
	"testing"
	"time"
)

// Group each order once before summing. The total includes unresolved orders.
// Only single-category orders may contribute to the B subtotal.
const orderImpactSQL = `
WITH visible AS (
    SELECT DISTINCT ON (sku,source,id) *
    FROM jsonb_to_recordset($1::jsonb) AS r(
        sku text, source text, id text, revision int, category text,
        valid_from_us bigint, valid_to_us bigint, available_at_us bigint)
    WHERE available_at_us <= $3
    ORDER BY sku,source,id,revision DESC
), classified AS (
    SELECT o.id,o.amount_fen,count(v.id) AS hits,min(v.category) AS category
    FROM jsonb_to_recordset($2::jsonb) AS o(
        id text,sku text,ordered_at_us bigint,amount_fen bigint)
    LEFT JOIN visible v ON v.sku=o.sku AND v.valid_from_us<=o.ordered_at_us
        AND o.ordered_at_us<v.valid_to_us
    GROUP BY o.id,o.amount_fen
)
SELECT count(*),sum(amount_fen),
    sum(amount_fen) FILTER (WHERE hits=1 AND category='B'),
    sum(amount_fen) FILTER (WHERE hits>1),
    count(*) FILTER (WHERE hits=0)
FROM classified`

func TestOrderTotalsPostgres(t *testing.T) {
	db := attributionDB(t)
	facts, orders := string(attributionFixture(t)), string(orderFixture(t))
	for _, tc := range []struct {
		minute int
		want   [5]int64
	}{
		{50, [5]int64{4, 50000, 25000, 25000, 0}},
		{55, [5]int64{4, 50000, 35000, 15000, 0}},
		{50, [5]int64{4, 50000, 25000, 25000, 0}},
	} {
		cut := time.Date(2026, 1, 1, 10, tc.minute, 0, 0, time.UTC).UnixMicro()
		var got [5]int64
		row := db.QueryRowContext(t.Context(), orderImpactSQL, facts, orders, cut)
		if err := row.Scan(&got[0], &got[1], &got[2], &got[3], &got[4]); err != nil {
			t.Fatal(err)
		}
		if got != tc.want {
			t.Fatalf("cut 10:%d: got %v, want %v", tc.minute, got, tc.want)
		}
	}
}
