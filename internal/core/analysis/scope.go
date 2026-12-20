// Package analysis checks whether supplied measures can answer a scoped query.
package analysis

import (
	"errors"
	"maps"
	"math/big"

	"github.com/DADAFSAF/water/internal/core/hierarchy"
	"github.com/DADAFSAF/water/internal/core/metric"
)

// ScopeTotal selects the source total for one measure and one exact scope.
// Groups remain available to the caller. They cannot substitute for a missing
// total, even if they are the only available rows.
func ScopeTotal(scope string, checks []hierarchy.Match, results []metric.Result) (*metric.Result, error) {
	if scope == "" || len(checks) == 0 {
		return nil, errors.New("missing scope or relationship checks")
	}
	for _, m := range checks {
		if !m.Usable() {
			return nil, errors.New("unresolved relationship in requested scope")
		}
	}
	var total *metric.Result
	for _, r := range results {
		if r.Scope != scope {
			continue
		}
		if total != nil || r.Operation != metric.Sum || r.Value == nil {
			return nil, errors.New("ambiguous or unavailable source total")
		}
		total = &r
		total.Value = new(big.Rat).Set(r.Value)
		total.Gaps = maps.Clone(r.Gaps)
		if r.Expected != nil {
			n := *r.Expected
			total.Expected = &n
		}
	}
	if total == nil {
		return nil, errors.New("missing source total for requested scope")
	}
	return total, nil
}
