// Package query coordinates read-only Water queries.
package query

import (
	"context"
	"errors"
	"time"

	"github.com/DADAFSAF/water/internal/core/semantic"
	"github.com/DADAFSAF/water/internal/core/temporal"
)

// DayRequest fixes the requested business day and the start of this query.
// An empty Day means yesterday in Zone. A nil AsOfUS uses Started.
type DayRequest struct {
	Project, Measure, Day, Role string
	Zone                        *time.Location
	Started                     time.Time
	AsOfUS                      *int64
}

// Publication is the active definition snapshot resolved at query start.
type Publication struct {
	ID    string
	Roles semantic.TimeRoles
}

// DayPlan is the exact context that the source must use for statistics and details.
type DayPlan struct {
	Project, Measure, Publication, Role string
	Window                              temporal.WindowUS
	AsOfUS                              int64
}

// DailySource resolves a publication and reads the selected population.
type DailySource interface {
	Active(ctx context.Context, project, measure string, at time.Time) (Publication, error)
	ReadDay(context.Context, DayPlan) (DailyData, error)
}

// DailyData reports statistics at the requested grain and details at their own grain.
// A nil Count means the source did not provide a count. A nil WatermarkUS is unknown.
type DailyData struct {
	Count       *int64
	DetailRefs  []string
	Complete    bool
	WatermarkUS *int64
}

// DayResult records the plan actually used and the data returned by the source.
type DayResult struct {
	Plan DayPlan
	Data DailyData
}

// ReadDay resolves once per request. The next request reads a fresh source snapshot.
func ReadDay(ctx context.Context, q DayRequest, source DailySource) (DayResult, error) {
	plan, err := prepareDay(ctx, q, source)
	if err != nil {
		return DayResult{}, err
	}
	data, err := source.ReadDay(ctx, plan)
	if err != nil {
		return DayResult{}, err
	}
	return DayResult{Plan: plan, Data: data}, nil
}

func prepareDay(ctx context.Context, q DayRequest, source DailySource) (DayPlan, error) {
	if q.Zone == nil || q.Started.IsZero() || q.Project == "" || q.Measure == "" || source == nil {
		return DayPlan{}, errors.New("missing daily query context")
	}
	day := q.Day
	if day == "" {
		day = "yesterday"
	}
	window, err := BusinessWindow(day, q.Zone, q.Started)
	if err != nil {
		return DayPlan{}, err
	}
	cutoff := q.Started.UnixMicro()
	if q.AsOfUS != nil {
		cutoff = *q.AsOfUS
	}
	pub, err := source.Active(ctx, q.Project, q.Measure, q.Started)
	if err != nil {
		return DayPlan{}, err
	}
	if pub.ID == "" {
		return DayPlan{}, errors.New("missing active publication")
	}
	role, err := pub.Roles.Resolve(q.Role)
	if err != nil {
		return DayPlan{}, err
	}
	return DayPlan{Project: q.Project, Measure: q.Measure, Publication: pub.ID, Role: role, Window: window, AsOfUS: cutoff}, nil
}

// BusinessWindow resolves a relative or explicit date using one request start.
func BusinessWindow(day string, zone *time.Location, started time.Time) (temporal.WindowUS, error) {
	if zone == nil || started.IsZero() {
		return temporal.WindowUS{}, errors.New("missing business time context")
	}
	if day == "today" || day == "yesterday" {
		y, m, d := started.In(zone).Date()
		if day == "yesterday" {
			d--
		}
		day = time.Date(y, m, d, 0, 0, 0, 0, time.UTC).Format(time.DateOnly)
	}
	return temporal.DayWindowUS(day, zone)
}
