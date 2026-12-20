package temporal

import (
	"math"
	"testing"
	"time"
	_ "time/tzdata"
)

func TestDayWindowDST(t *testing.T) {
	zone, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		date  string
		hours int
	}{
		{"2026-03-08", 23}, {"2026-11-01", 25},
	} {
		w, err := DayWindowUS(tc.date, zone)
		if err != nil {
			t.Fatal(err)
		}
		if got := w.end - w.start; got != int64(tc.hours)*3600000000 {
			t.Fatal(tc, got)
		}
		if w.Contains(w.start-1) || !w.Contains(w.start) || !w.Contains(w.end-1) || w.Contains(w.end) {
			t.Fatal("unexpected endpoint inclusion")
		}
	}
}

func TestUnixMicroConversion(t *testing.T) {
	for _, tc := range []struct {
		value int64
		unit  string
		want  int64
		fails bool
	}{
		{0, "us", 0, false}, {-1, "s", -1000000, false}, {2, "ms", 2000, false}, {-1000, "ns", -1, false},
		{1001, "ns", 0, true}, {math.MaxInt64, "ms", 0, true}, {math.MinInt64, "s", 0, true}, {1, "", 0, true},
	} {
		got, err := UnixMicro(tc.value, tc.unit)
		if (err != nil) != tc.fails || got != tc.want {
			t.Fatalf("%+v: %d %v", tc, got, err)
		}
	}
	end := int64(0)
	if _, err := NewWindowUS(0, &end); err == nil {
		t.Fatal("accepted an empty window")
	}
}

func TestRepeatedLocalMidnight(t *testing.T) {
	zone, err := time.LoadLocation("America/Havana")
	if err != nil {
		t.Fatal(err)
	}
	day, err := DayWindowUS("2026-11-01", zone)
	if err != nil {
		t.Fatal(err)
	}
	first := time.Date(2026, 11, 1, 4, 0, 0, 0, time.UTC).UnixMicro()
	if day.start != first || day.end-day.start != 25*3600000000 {
		t.Fatalf("unexpected day: %+v", day)
	}
	if _, err = DayWindowUS("2026-03-08", zone); err == nil {
		t.Fatal("accepted a skipped midnight")
	}
}
