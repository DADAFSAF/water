package timeline

import (
	"time"

	"github.com/DADAFSAF/water/internal/core/temporal"
)

// Elapsed returns the observed interval only when both boundaries and
// all intervening events are covered at the requested cutoff.
func (h History) Elapsed(index int) (time.Duration, bool) {
	if index < 0 || index >= len(h.Rounds) {
		return 0, false
	}
	r := h.Rounds[index]
	c := h.Coverage
	cutoff := h.At
	if h.AsOfUS != nil {
		cutoff = time.UnixMicro(*h.AsOfUS)
	}
	if r.Start.IsZero() || r.End.IsZero() || c.Available.IsZero() || c.Available.After(cutoff) || r.End.After(h.At) || !temporal.Covers(c.Start, c.End, r.Start, r.End) {
		return 0, false
	}
	elapsed := r.End.Sub(r.Start)
	// Time.Sub saturates when the interval exceeds time.Duration.
	if !r.Start.Add(elapsed).Equal(r.End) {
		return 0, false
	}
	return elapsed, true
}
