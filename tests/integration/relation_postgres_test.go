//go:build integration

package integration

import (
	"math/big"
	"testing"

	"github.com/DADAFSAF/water/internal/core/analysis"
	"github.com/DADAFSAF/water/internal/core/hierarchy"
	"github.com/DADAFSAF/water/internal/core/metric"
)

// The project grain is requests, independently of the many-to-many detail join.
const relationTotalsSQL = `
WITH requests(id,ms) AS (VALUES ('R',100)),
hits(id,rule) AS (VALUES ('R','A'),('R','B')),
detail AS (SELECT rule,id,ms FROM requests JOIN hits USING (id))
SELECT count(*), count(DISTINCT id),
       sum(ms) FILTER (WHERE rule='A'), sum(ms) FILTER (WHERE rule='B'),
       (SELECT sum(ms) FROM requests WHERE EXISTS (SELECT 1 FROM hits WHERE hits.id=requests.id))
FROM detail`

func TestRelationPostgres(t *testing.T) {
	db := attributionDB(t)
	var hits, requests, a, b, project int64
	if err := db.QueryRowContext(t.Context(), relationTotalsSQL).Scan(&hits, &requests, &a, &b, &project); err != nil {
		t.Fatal(err)
	}
	if hits != 2 || requests != 1 || a != 100 || b != 100 || project != 100 {
		t.Fatalf("hits=%d requests=%d A=%d B=%d project=%d", hits, requests, a, b, project)
	}
	checks := []hierarchy.Match{ruleMatches(t)}
	var results []metric.Result
	for scope, n := range map[string]int64{"A": a, "B": b, "project": project} {
		results = append(results, metric.Result{Scope: scope, Unit: "ms", Operation: metric.Sum, Value: big.NewRat(n, 1)})
	}
	got, err := analysis.ScopeTotal("project", checks, results)
	if err != nil || got.Value.RatString() != "100" {
		t.Fatal(got, err)
	}
}
