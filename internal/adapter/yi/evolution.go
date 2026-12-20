// Package yi adapts Water's confirmed transitions to the Yi module.
package yi

import (
	"context"
	"errors"
	"time"

	"github.com/DADAFSAF/water/internal/task"
	"github.com/DADAFSAF/yi/evolution"
	"github.com/DADAFSAF/yi/temporal"
)

// ApplyContext propagates request or task cancellation through Yi's batch processing.
func ApplyContext(ctx context.Context, object, axis string, in task.Request) (task.Result, *task.Problem) {
	input := evolution.Input{
		Key: evolution.TrackKey{ObjectID: object, Track: axis}, InitialState: evolution.StateID(in.Initial),
		Time:    temporal.BatchOptions{WindowStart: instant(*in.Start), WindowEnd: instant(*in.End), AsOf: instant(*in.Cutoff)},
		Changes: make([]evolution.Change, len(in.Changes)),
	}
	byID := make(map[string]int, len(in.Changes))
	for i, c := range in.Changes {
		if ctx.Err() != nil {
			return task.Result{}, &task.Problem{Code: "cancelled"}
		}
		byID[c.ID] = i
		timing := temporal.Record{ID: c.ID, OccurredAt: *instant(*c.Occurred), AvailableAt: instant(*c.Available)}
		if c.Position != nil {
			timing.Order = &temporal.SourceOrder{Scope: c.Scope, Position: *c.Position}
		}
		input.Changes[i] = evolution.Change{Timing: timing, From: evolution.StateID(c.From), To: evolution.StateID(c.To)}
	}
	if ctx.Err() != nil {
		return task.Result{}, &task.Problem{Code: "cancelled"}
	}
	got, err := evolution.EvolveContext(ctx, input)
	if ctx.Err() != nil {
		return task.Result{}, &task.Problem{Code: "cancelled"}
	}
	if err != nil {
		return task.Result{}, failure(err)
	}
	result := task.Result{Object: object, Axis: axis, Initial: in.Initial, Final: string(got.FinalState),
		Start: *in.Start, End: *in.End, Cutoff: *in.Cutoff,
		Applied: make([]task.Change, len(got.Applied)), Excluded: make([]task.Exclusion, len(got.Excluded))}
	for i, c := range got.Applied {
		result.Applied[i] = in.Changes[byID[c.Timing.ID]]
	}
	for i, x := range got.Excluded {
		result.Excluded[i] = task.Exclusion{ID: x.ID, Revision: in.Changes[byID[x.ID]].Revision, Reason: string(x.Reason)}
	}
	return result, nil
}

func instant(us int64) *time.Time {
	at := time.UnixMicro(us).UTC()
	return &at
}

func failure(err error) *task.Problem {
	var chain *evolution.Error
	var timing *temporal.BatchError
	switch {
	case errors.As(err, &chain):
		problem := &task.Problem{Code: string(chain.Code)}
		if chain.ChangeID != "" {
			problem.IDs = []string{chain.ChangeID}
		}
		return problem
	case errors.As(err, &timing):
		return &task.Problem{Code: string(timing.Code), IDs: timing.IDs}
	default:
		return &task.Problem{Code: "internal"}
	}
}
