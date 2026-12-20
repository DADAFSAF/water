package model

import (
	"math"
	"testing"
)

func TestScalarFormats(t *testing.T) {
	for _, tc := range []struct {
		kind      Kind
		good, bad string
	}{
		{Boolean, "false", "0"}, {Integer, "0", "9223372036854775808"},
		{Text, "", "\xff"}, {Date, "2024-02-29", "2025-02-29"},
		{Instant, "0", "1.5"}, {Decimal, "-0.20", "1/5"}, {Duration, "0.2", "NaN"},
	} {
		t.Run(string(tc.kind), func(t *testing.T) {
			s := Scalar{Code: "value", Kind: tc.kind}
			if tc.kind == Duration {
				s.Unit = "ms"
			}
			if err := s.Validate(); err != nil {
				t.Fatal(err)
			}
			v := Value{TypeCode: s.Code, Text: tc.good, Unit: s.Unit}
			if _, gap := s.Parse(v, ""); gap != "" {
				t.Fatal(gap)
			}
			v.Text = tc.bad
			if _, gap := s.Parse(v, ""); gap != InvalidFormat {
				t.Fatalf("format gap: %q", gap)
			}
			v.Null = true
			if _, gap := s.Parse(v, ""); gap != InvalidFormat {
				t.Fatal("accepted null with payload")
			}
		})
	}
}

func TestElapsedUS(t *testing.T) {
	for _, tc := range []struct {
		start, end int64
		unit, want string
	}{
		{0, 200000, "ms", "200"}, {0, 3600000000, "h", "1"}, {1, 0, "min", "-1/60000000"},
		{math.MinInt64, math.MaxInt64, "us", "18446744073709551615"},
	} {
		n, err := ElapsedUS(tc.start, tc.end, tc.unit)
		if err != nil || n.RatString() != tc.want {
			t.Fatalf("%+v: %v %v", tc, n, err)
		}
	}
	if _, err := ElapsedUS(0, 1, "money"); err == nil {
		t.Fatal("accepted non-duration unit")
	}
}
