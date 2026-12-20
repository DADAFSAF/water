package metric

import (
	"errors"
	"math/big"
)

// OutcomeCounts contains additive values measured at a single grain and scope.
type OutcomeCounts struct {
	Total, Known, Failed int64
}

// OutcomeRate reports exact ratios where the relevant denominators are available.
type OutcomeRate struct {
	OutcomeCounts
	Unknown     int64
	Coverage    *big.Rat
	FailureRate *big.Rat
}

// Rate derives failure rate using known outcomes only.
func (c OutcomeCounts) Rate(requireComplete bool) (OutcomeRate, error) {
	if c.Failed < 0 || c.Known < c.Failed || c.Total < c.Known {
		return OutcomeRate{}, errors.New("invalid outcome counts")
	}
	result := OutcomeRate{OutcomeCounts: c, Unknown: c.Total - c.Known}
	if c.Total > 0 {
		result.Coverage = big.NewRat(c.Known, c.Total)
	}
	if c.Known > 0 && (!requireComplete || result.Unknown == 0) {
		result.FailureRate = big.NewRat(c.Failed, c.Known)
	}
	return result, nil
}
