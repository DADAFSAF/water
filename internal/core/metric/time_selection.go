package metric

import (
	"github.com/DADAFSAF/water/internal/core/model"
	"github.com/DADAFSAF/water/internal/core/semantic"
	"github.com/DADAFSAF/water/internal/core/temporal"
)

// TimedSample carries the original subject and the timestamps reported by the source.
// An omitted or null role timestamp is missing. A pointer to zero denotes the Unix epoch.
// AvailableUS is nil when the time at which the sample became known is missing.
type TimedSample struct {
	Thing       model.Thing
	AvailableUS *int64
	TimesUS     map[string]*int64
}

// TimeSelection records the chosen role and positions in the input sample.
// Ineligible records are separate from missing timestamps on visible records.
type TimeSelection struct {
	Role                string
	Positions           []int
	NotYetVisible       int
	MissingAvailability int
	MissingRoleTime     int
}

// SelectTime filters a population before metric calculation. The caller supplies
// resolved revisions and its own expected count or coverage for the chosen window.
func SelectTime(roles semantic.TimeRoles, request string, window temporal.WindowUS, cutoff int64, rows []TimedSample) (TimeSelection, error) {
	role, err := roles.Resolve(request)
	if err != nil {
		return TimeSelection{}, err
	}
	result := TimeSelection{Role: role}
	for i, row := range rows {
		if row.AvailableUS == nil {
			result.MissingAvailability++
			continue
		}
		if *row.AvailableUS > cutoff {
			result.NotYetVisible++
			continue
		}
		at := row.TimesUS[role]
		if at == nil {
			result.MissingRoleTime++
			continue
		}
		if window.Contains(*at) {
			result.Positions = append(result.Positions, i)
		}
	}
	return result, nil
}
