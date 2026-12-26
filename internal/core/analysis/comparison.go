package analysis

import (
	"math/big"
	"strings"
)

// CountBasis describes the semantics of an already aligned count.
// Members identifies the population selection, not the resulting count.
// DedupKey names the declared rule, including an explicit row-count rule.
type CountBasis struct {
	Metric, Version, Unit, Grain           string
	Members, Identity, DedupKey, Dimension string
	Anchor, Zone                           string
	SpanUS                                 int64
	Covered                                bool
}

// CountPoint preserves missing counts separately from a confirmed zero.
type CountPoint struct {
	Basis CountBasis
	Value *int64
}

// CountChange identifies the first blocking condition, if any. Only a
// confirmed zero baseline permits a delta without a percentage.
type CountChange struct {
	BlockedBy string
	Delta     *int64
	Percent   *string
}

// CompareCounts requires an exact semantic match. Callers must independently
// align both windows and apply any published conversions before comparing.
func CompareCounts(previous, current CountPoint) CountChange {
	if reason := previous.Basis.difference(current.Basis); reason != "" {
		return CountChange{BlockedBy: reason}
	}
	if previous.Value == nil || current.Value == nil || *previous.Value < 0 || *current.Value < 0 {
		return CountChange{BlockedBy: "count"}
	}
	delta := *current.Value - *previous.Value
	if *previous.Value == 0 {
		return CountChange{BlockedBy: "zero_baseline", Delta: &delta}
	}
	percent := new(big.Rat).Mul(big.NewRat(delta, *previous.Value), big.NewRat(100, 1)).FloatString(2)
	return CountChange{Delta: &delta, Percent: &percent}
}

func (a CountBasis) difference(b CountBasis) string {
	for _, item := range []struct{ name, left, right string }{
		{"metric", a.Metric, b.Metric}, {"version", a.Version, b.Version}, {"unit", a.Unit, b.Unit},
		{"grain", a.Grain, b.Grain}, {"members", a.Members, b.Members}, {"identity", a.Identity, b.Identity},
		{"dedup_key", a.DedupKey, b.DedupKey}, {"dimension", a.Dimension, b.Dimension},
		{"time_anchor", a.Anchor, b.Anchor}, {"time_zone", a.Zone, b.Zone},
	} {
		if item.name == "unit" && item.left == "" && item.right == "" {
			continue
		}
		if strings.TrimSpace(item.left) == "" || item.left != item.right {
			return item.name
		}
	}
	if a.SpanUS <= 0 || a.SpanUS != b.SpanUS {
		return "window"
	}
	if !a.Covered || !b.Covered {
		return "coverage"
	}
	return ""
}

// CommonSpan bounds two confirmed contiguous prefixes by their requested windows.
// Gaps are represented by a zero prefix, never by the last observed row.
func CommonSpan(previous, current, previousCovered, currentCovered int64) int64 {
	return max(0, min(previous, current, previousCovered, currentCovered))
}
