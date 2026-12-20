package postgres

import (
	"errors"
	"testing"
	"time"

	"github.com/DADAFSAF/water/internal/source"
)

func TestUnsupportedTrendSelectionStopsBeforeRead(t *testing.T) {
	for _, q := range []source.AggregateQuery{{Role: "available_at_us"}, {Group: "other"}, {UnknownOnly: true}, {RequireComplete: true}} {
		q.Project = "P"
		_, err := ReadTrend(t.Context(), countReader{project: "P"}, q, "v1", time.UTC, Breakdown{})
		if !errors.Is(err, source.ErrAggregateFilterUnsupported) {
			t.Fatal(q, err)
		}
	}
}

func TestTrendBlocksUnconfirmedComparisons(t *testing.T) {
	yes := true
	count := int64(10)
	day := int64(24 * time.Hour / time.Microsecond)
	p := TrendPoint{End: day, Count: &count, Version: "v1", Coverage: source.Coverage{Complete: &yes}}
	for _, tc := range []struct {
		reason string
		alter  func(*TrendPoint)
	}{
		{"rule_changed", func(p *TrendPoint) { p.Version = "v2" }},
		{"daily_summary_only", func(p *TrendPoint) { p.Summary = true }},
		{"coverage_unconfirmed", func(p *TrendPoint) { p.Coverage = source.Coverage{} }},
		{"day_length_changed", func(p *TrendPoint) { p.End-- }},
		{"coverage_unconfirmed", func(p *TrendPoint) { p.Count = nil }},
	} {
		trend := Trend{Zone: "UTC", Previous: p, Current: p}
		trend.Current.Start, trend.Current.End = day, 2*day
		tc.alter(&trend.Previous)
		trend.align()
		trend.compare("requests")
		if trend.Reason != tc.reason || trend.Delta != nil || trend.Change != nil || *trend.Current.Count != 10 {
			t.Fatal(tc.reason, trend)
		}
	}
}
