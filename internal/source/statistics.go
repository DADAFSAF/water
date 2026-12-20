package source

import (
	"context"
	"errors"
)

// Statistics holds optional measures computed by the source for the whole scope.
// Decimal values are transmitted as strings to preserve PostgreSQL precision.
type Statistics struct {
	Unknown           *int64  `json:"unknown,omitempty"`
	ResultCoverage    *string `json:"result_coverage,omitempty"`
	Known             *int64  `json:"known,omitempty"`
	Failed            *int64  `json:"failed,omitempty"`
	FailureRate       *string `json:"failure_rate,omitempty"`
	AverageDurationUS *string `json:"average_duration_us,omitempty"`
}

// ErrAssignmentConflict prevents ambiguous membership from producing a subtotal.
var ErrAssignmentConflict = errors.New("conflicting assignments in statistics scope")

// ErrStatisticsDetailsUnsupported means the source is not configured for fact pages.
var ErrStatisticsDetailsUnsupported = errors.New("source does not support statistics details")

// StatisticsDetailReader reads one bounded fact page using the statistics scope.
type StatisticsDetailReader interface {
	SupportsDetails() bool
	StatisticsDetails(context.Context, AggregateQuery, int, int) (StatisticsDetailPage, error)
}

// AssignmentSummary counts gaps before filtering by the target directory.
type AssignmentSummary struct {
	AtUS      *int64 `json:"structure_at_us,omitempty"`
	AtEvent   bool   `json:"assignment_at_event,omitempty"`
	Missing   int64  `json:"missing"`
	Conflicts int64  `json:"conflicts"`
}

// Assignment preserves the original identity even when the grouping changes.
type Assignment struct {
	Status           string `json:"status"`
	OriginalModule   string `json:"original_module_id"`
	OriginalEndpoint string `json:"original_endpoint_id"`
	Module           string `json:"module_id,omitempty"`
	Endpoint         string `json:"endpoint_id,omitempty"`
	Evidence         string `json:"evidence_ref,omitempty"`
	Revision         int64  `json:"revision,omitempty"`
	Available        *int64 `json:"available_at_us,omitempty"`
}

// StatisticsDetail preserves a source row in the requested statistical slice.
type StatisticsDetail struct {
	Assignment *Assignment `json:"assignment,omitempty"`
	Raw        *string     `json:"outcome_raw,omitempty"`
	ID         string      `json:"record_id"`
	Occurred   int64       `json:"occurred_at_us"`
	Available  int64       `json:"available_at_us"`
	Outcome    string      `json:"outcome"`
	Duration   *int64      `json:"duration_us"`
}

// StatisticsDetailPage indicates if the source returned another record past the requested page.
type StatisticsDetailPage struct {
	Rows    []StatisticsDetail `json:"rows"`
	HasMore bool               `json:"has_more"`
}
