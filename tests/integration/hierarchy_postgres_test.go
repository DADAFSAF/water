//go:build integration

package integration

import (
	"encoding/json"
	"slices"
	"testing"
)

// Aggregate matches before walking the declared levels. Count rows even when
// conflicting paths would converge on the same group.
const hierarchySQL = `
WITH RECURSIVE visible AS (
    SELECT DISTINCT ON (depth,child,source,id) *
    FROM jsonb_to_recordset($1::jsonb) AS r(
        depth int, child text, parent text, source text, id text, revision int,
        valid_from_us bigint, valid_to_us bigint, available_at_us bigint, evidence_ref text)
    WHERE available_at_us <= $3
    ORDER BY depth,child,source,id,revision DESC
), matches AS (
    SELECT depth,child,
        CASE WHEN count(*)=1 THEN min(parent) END AS next_node,
        string_agg(parent || ':' || evidence_ref,'|' ORDER BY parent,evidence_ref) AS refs
    FROM visible
    WHERE valid_from_us <= $4 AND $4 < valid_to_us
    GROUP BY depth,child
), path(level_no,node,refs) AS (
    SELECT 0, $2::text, ''::text
    UNION ALL
    SELECT p.level_no+1,m.next_node,coalesce(m.refs,'')
    FROM path p
    LEFT JOIN matches m ON m.depth=p.level_no+1 AND m.child=p.node
    WHERE p.level_no<3 AND p.node IS NOT NULL
)
SELECT json_agg(refs ORDER BY level_no) FROM path WHERE level_no>0`

func TestHierarchyPostgres(t *testing.T) {
	db := attributionDB(t)
	data, err := json.Marshal(hierarchyRows(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range hierarchyCases() {
		t.Run(tc.name, func(t *testing.T) {
			var raw []byte
			err := db.QueryRowContext(t.Context(), hierarchySQL, string(data), "SKU-17", tc.cut.UnixMicro(), tc.anchor.UnixMicro()).Scan(&raw)
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			if err := json.Unmarshal(raw, &got); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(got, tc.want) {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}
