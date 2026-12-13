package temporal

import "time"

// Covers checks a closed observation span against a half-open coverage window.
func Covers(start, end, from, through time.Time) bool {
	return !start.IsZero() && !from.Before(start) && !through.Before(from) && through.Before(end)
}
