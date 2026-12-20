package temporal

import (
	"errors"
	"math"
	"time"
)

// WindowUS is a half-open effective interval. A nil end leaves it open.
// Use NewWindowUS or DayWindowUS to construct a window.
type WindowUS struct {
	start   int64
	end     int64
	bounded bool
}

// NewWindowUS checks the interval and copies the optional end.
func NewWindowUS(start int64, end *int64) (WindowUS, error) {
	if end == nil {
		return WindowUS{start: start}, nil
	}
	if *end <= start {
		return WindowUS{}, errors.New("invalid time window")
	}
	return WindowUS{start: start, end: *end, bounded: true}, nil
}

// Contains reports membership of an effective timestamp.
func (w WindowUS) Contains(at int64) bool {
	return at >= w.start && (!w.bounded || at < w.end)
}

// Bounds returns the inclusive start and the optional exclusive end.
func (w WindowUS) Bounds() (start, end int64, bounded bool) {
	return w.start, w.end, w.bounded
}

// DayWindowUS resolves consecutive local midnights before converting to Unix microseconds.
func DayWindowUS(day string, zone *time.Location) (WindowUS, error) {
	if zone == nil {
		return WindowUS{}, errors.New("missing business time zone")
	}
	date, err := time.Parse(time.DateOnly, day)
	if err != nil {
		return WindowUS{}, err
	}
	start, startOK := localMidnight(date, zone)
	end, endOK := localMidnight(date.AddDate(0, 0, 1), zone)
	if !startOK || !endOK {
		return WindowUS{}, errors.New("local midnight is unavailable")
	}
	endUS := end.UnixMicro()
	return NewWindowUS(start.UnixMicro(), &endUS)
}

// localMidnight picks the first occurrence if the clock repeats midnight.
func localMidnight(date time.Time, zone *time.Location) (time.Time, bool) {
	local := time.Date(date.Year(), date.Month(), date.Day(), 0, 0, 0, 0, zone)
	_, offset := local.Zone()
	if !local.Add(time.Duration(offset) * time.Second).Equal(date) {
		return time.Time{}, false
	}
	start, _ := local.ZoneBounds()
	if !start.IsZero() {
		_, previous := start.Add(-time.Second).Zone()
		earlier := date.Add(-time.Duration(previous) * time.Second).In(zone)
		_, actual := earlier.Zone()
		if earlier.Before(local) && actual == previous {
			return earlier, true
		}
	}
	return local, true
}

// UnixMicro converts a declared source unit without guessing precision.
func UnixMicro(value int64, unit string) (int64, error) {
	var scale int64
	switch unit {
	case "ns":
		if value%1000 == 0 {
			return value / 1000, nil
		}
		return 0, errors.New("timestamp loses sub-microsecond precision")
	case "us":
		return value, nil
	case "ms":
		scale = 1000
	case "s":
		scale = 1000000
	default:
		return 0, errors.New("unsupported timestamp unit")
	}
	if value > math.MaxInt64/scale || value < math.MinInt64/scale {
		return 0, errors.New("timestamp overflows microseconds")
	}
	return value * scale, nil
}
