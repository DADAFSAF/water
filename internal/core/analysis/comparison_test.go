package analysis

import "testing"

func TestEqualCountsStillRequireComparableInputs(t *testing.T) {
	v := int64(8)
	base := CountPoint{Value: &v, Basis: CountBasis{
		Metric: "total", Version: "v1", Unit: "count", Grain: "event", Members: "opening",
		Identity: "event_id", DedupKey: "event_id", Dimension: "region", Anchor: "occurred",
		Zone: "UTC", SpanUS: 3600000000, Covered: true,
	}}
	for _, tc := range []struct {
		field  string
		change func(*CountBasis)
	}{
		{"metric", func(b *CountBasis) { b.Metric = "other" }},
		{"version", func(b *CountBasis) { b.Version = "v2" }},
		{"unit", func(b *CountBasis) { b.Unit = "ms" }},
		{"grain", func(b *CountBasis) { b.Grain = "subject" }},
		{"members", func(b *CountBasis) { b.Members = "closing" }},
		{"identity", func(b *CountBasis) { b.Identity = "external_id" }},
		{"dedup_key", func(b *CountBasis) { b.DedupKey = "request_id" }},
		{"dimension", func(b *CountBasis) { b.Dimension = "city" }},
		{"time_anchor", func(b *CountBasis) { b.Anchor = "available" }},
		{"time_zone", func(b *CountBasis) { b.Zone = "Asia/Shanghai" }},
		{"window", func(b *CountBasis) { b.SpanUS-- }},
		{"coverage", func(b *CountBasis) { b.Covered = false }},
	} {
		t.Run(tc.field, func(t *testing.T) {
			other := base
			tc.change(&other.Basis)
			got := CompareCounts(base, other)
			if got.BlockedBy != tc.field || got.Delta != nil || got.Percent != nil || *other.Value != 8 {
				t.Fatal(got)
			}
		})
	}
	got := CompareCounts(base, base)
	if got.BlockedBy != "" || got.Delta == nil || *got.Delta != 0 || got.Percent == nil || *got.Percent != "0.00" {
		t.Fatal(got)
	}
	base.Basis.DedupKey = ""
	if got := CompareCounts(base, base); got.BlockedBy != "dedup_key" || got.Delta != nil {
		t.Fatal(got)
	}
}
