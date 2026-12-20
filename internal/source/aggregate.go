package source

import (
	"context"
	"errors"

	"github.com/DADAFSAF/water/internal/core/metric"
)

// ErrObservationUnsupported indicates that the binding cannot provide observations.
var ErrObservationUnsupported = errors.New("source does not support observation reads")

// ErrAggregateFilterUnsupported means the view cannot apply the requested filter.
var ErrAggregateFilterUnsupported = errors.New("invalid or unsupported aggregate filter")

// AggregateReader performs a source-owned aggregation on the bound dataset.
type AggregateReader interface {
	Aggregate(context.Context, AggregateQuery) (AggregatePage, error)
}

// AggregateQuery specifies the requested scope, window and grouping.
// A successful read does not establish window completeness.
type AggregateQuery struct {
	StructureAtUS                       *int64 // Optional fixed relationship anchor.
	AssignmentAtEvent                   bool   // Use each fact's occurrence instead of a fixed anchor.
	Project, Role, Group                string
	StartUS, EndUS, AsOfUS, QueriedAtUS int64
	Filters                             map[string]string
	UnknownOnly, RequireComplete        bool
}

// Reassign reports whether to resolve relationships instead of using the recorded directory.
func (q AggregateQuery) Reassign() bool {
	return q.AssignmentAtEvent || q.StructureAtUS != nil
}

// AggregateGroup preserves separate additive totals and an optional group key.
type AggregateGroup struct {
	Key        *string
	Count      *int64
	Rate       metric.OutcomeRate
	Statistics *Statistics
}

// AggregatePage includes source results and window coverage.
// It is possible to have known outcome coverage on an incomplete time window.
type AggregatePage struct {
	Assignment  *AssignmentSummary
	Role, Group string
	Groups      []AggregateGroup
	Coverage    Coverage
}
