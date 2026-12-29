// Package task prepares a single authorized state track for evolution.
package task

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/DADAFSAF/water/internal/core/model"
	"github.com/DADAFSAF/water/internal/core/semantic"
)

// Request describes confirmed transitions for one subject and axis.
type Request struct {
	Values  []string `json:"values"`
	Initial string   `json:"initial_state"`
	Start   *int64   `json:"window_start_us"`
	End     *int64   `json:"window_end_us"`
	Cutoff  *int64   `json:"as_of_us"`
	Changes []Change `json:"changes"`
}

// Change is a complete replacement revision. A withdrawal needs no transition.
type Change struct {
	ID        string `json:"id"`
	Revision  int64  `json:"revision"`
	Available *int64 `json:"available_at_us"`
	Occurred  *int64 `json:"occurred_at_us,omitempty"`
	From      string `json:"from,omitempty"`
	To        string `json:"to,omitempty"`
	Scope     string `json:"order_scope,omitempty"`
	Position  *int64 `json:"position,omitempty"`
	Retracted bool   `json:"retracted,omitempty"`
}

// Exclusion accounts for a known revision not used in the trajectory.
type Exclusion struct {
	ID       string `json:"id"`
	Revision int64  `json:"revision"`
	Reason   string `json:"reason"`
}

// Result records the selected steps and their calculation boundary.
type Result struct {
	IntervalStates *IntervalStates  `json:"interval_states,omitempty"`
	Provenance     *Provenance      `json:"provenance,omitempty"`
	Object         string           `json:"object_id"`
	Axis           string           `json:"axis"`
	Initial        string           `json:"initial_state"`
	Final          string           `json:"final_state"`
	Applied        []Change         `json:"applied"`
	Excluded       []Exclusion      `json:"excluded"`
	Start          int64            `json:"window_start_us"`
	End            int64            `json:"window_end_us"`
	Cutoff         int64            `json:"as_of_us"`
	Coverage       *TrackCoverage   `json:"coverage,omitempty"`
	Intervals      []ClosedInterval `json:"closed_intervals,omitempty"`
}

// Problem identifies an unsuccessful calculation without exposing partial output.
type Problem struct {
	Code string   `json:"code"`
	IDs  []string `json:"ids,omitempty"`
}

// Engine applies visible revisions under the query or accepted run's deadline.
type Engine func(ctx context.Context, object, axis string, input Request) (Result, *Problem)

// ErrHistoryLimit means the reader cannot supply all visible revisions within its budget.
var ErrHistoryLimit = errors.New("source history exceeds limit")

// ErrInvalidTrackCoverage means the latest source witness is incomplete or ambiguous.
var ErrInvalidTrackCoverage = errors.New("invalid or ambiguous track coverage")

// History binds a trusted reader to one client, publication and project.
type History struct {
	CheckAccess                                        func(context.Context) error
	Client, Scope, Publication, Dataset, BindingDigest string
	Read                                               func(context.Context, []string, []string, int64) ([]Change, error)
	ReadSnapshot                                       func(context.Context, []string, Request) ([]Change, *TrackCoverage, error)
}

// Run selects revisions before window filtering, so a correction can move a step out of scope.
func Run(ctx context.Context, src Source, in Request, apply Engine) (Result, *Problem) {
	if ctx.Err() != nil {
		return Result{}, &Problem{Code: "cancelled"}
	}
	object, valid := validateRequest(src, in)
	if !valid {
		return Result{}, &Problem{Code: "invalid_input"}
	}
	var coverage *TrackCoverage
	if src.History != nil {
		var problem *Problem
		in.Changes, coverage, problem = src.load(ctx, in)
		if ctx.Err() != nil {
			return Result{}, &Problem{Code: "cancelled"}
		}
		if problem != nil {
			return Result{}, problem
		}
		if coverage != nil {
			if !state(src.Definition, coverage.Initial) || (in.Initial != "" && in.Initial != coverage.Initial) {
				return Result{}, &Problem{Code: "missing_or_conflicting_initial_evidence"}
			}
			coverage = new(*coverage)
			in.Initial = coverage.Initial
		}
	}
	return evolve(ctx, src, in, object, apply, coverage)
}

func validateRequest(src Source, in Request) (string, bool) {
	d := src.Definition
	object, err := identity(d, in.Values)
	valid := d.HasAxis() && err == nil && in.Start != nil && in.End != nil && *in.Start < *in.End && in.Cutoff != nil &&
		(in.Changes == nil) == (src.History != nil) && (state(d, in.Initial) || (in.Initial == "" && src.History != nil && src.History.ReadSnapshot != nil))
	return object, valid
}

func (src Source) load(ctx context.Context, in Request) ([]Change, *TrackCoverage, *Problem) {
	h := src.History
	if h.Scope != src.Scope || h.Publication != src.Publication || src.Publication == "" || h.BindingDigest == "" || (h.Read == nil && h.ReadSnapshot == nil) {
		return nil, nil, &Problem{Code: "invalid_input"}
	}
	if h.ReadSnapshot != nil {
		changes, coverage, err := h.ReadSnapshot(ctx, src.Definition.Identity, in)
		if err == nil && coverage == nil {
			return nil, nil, &Problem{Code: "missing_initial_evidence"}
		}
		return checkedHistory(changes, coverage, err)
	}
	changes, err := h.Read(ctx, src.Definition.Identity, in.Values, *in.Cutoff)
	return checkedHistory(changes, nil, err)
}

func checkedHistory(changes []Change, coverage *TrackCoverage, err error) ([]Change, *TrackCoverage, *Problem) {
	if errors.Is(err, ErrHistoryLimit) {
		return nil, nil, &Problem{Code: "history_limit_exceeded"}
	}
	if errors.Is(err, ErrInvalidTrackCoverage) {
		return nil, nil, &Problem{Code: "invalid_track_coverage"}
	}
	if err != nil || changes == nil {
		return nil, nil, &Problem{Code: "source_unavailable"}
	}
	if len(changes) == 0 && coverage == nil {
		return nil, nil, &Problem{Code: "missing_source_evidence"}
	}
	return changes, coverage, nil
}

// IntervalStates names the two boundaries of a round on a multi-state axis.
type IntervalStates struct {
	Start  string `json:"start"`
	Target string `json:"target"`
}

func evolve(ctx context.Context, src Source, in Request, object string, apply Engine, coverage *TrackCoverage) (Result, *Problem) {
	d := src.Definition
	seen := map[revisionKey]Change{}
	selected, excluded, problem := selectChanges(ctx, d, in.Changes, *in.Cutoff, seen)
	if problem != nil {
		return Result{}, problem
	}
	if ctx.Err() != nil {
		return Result{}, &Problem{Code: "cancelled"}
	}
	in.Changes = selected
	result, problem := apply(ctx, object, d.Axis, in)
	if problem != nil {
		return Result{}, problem
	}
	if ctx.Err() != nil {
		return Result{}, &Problem{Code: "cancelled"}
	}
	result.Excluded = append(result.Excluded, excluded...)
	// Only the selected source can attest coverage, including its absence.
	result.Coverage = coverage
	if len(d.States) > 2 {
		result.IntervalStates = &IntervalStates{Start: d.Start, Target: d.Target}
	}
	result.Intervals = closedIntervals(result.Applied, d.Start, d.Target, coverage)
	return withProvenance(src, seen, result)
}

func withProvenance(src Source, seen map[revisionKey]Change, result Result) (Result, *Problem) {
	var err error
	result.Provenance, err = provenance(src, seen, result)
	if err != nil {
		return Result{}, &Problem{Code: "internal"}
	}
	return result, nil
}

func identity(d semantic.Definition, values []string) (string, error) {
	ref := model.ObjectRef{Namespace: d.Namespace, TypeCode: d.Subject}
	if len(values) == len(d.Identity) {
		for i, k := range d.Identity {
			ref.Key = append(ref.Key, model.KeyPart{Name: k, Value: values[i]})
		}
	}
	return ref.Index()
}

func state(d semantic.Definition, s string) bool {
	return d.AllowsState(s)
}

type revisionKey struct {
	id       string
	revision int64
}

func selectChanges(ctx context.Context, d semantic.Definition, changes []Change, cutoff int64, seen map[revisionKey]Change) ([]Change, []Exclusion, *Problem) {
	latest := map[string]Change{}
	invalid := false
	var conflict string
	for _, c := range changes {
		if ctx.Err() != nil {
			return nil, nil, &Problem{Code: "cancelled"}
		}
		if c.Available == nil {
			return nil, nil, &Problem{Code: "missing_time_evidence"}
		}
		if *c.Available > cutoff {
			continue
		}
		if strings.TrimSpace(c.ID) == "" || c.Revision < 1 {
			invalid = true
			continue
		}
		key := revisionKey{c.ID, c.Revision}
		if old, ok := seen[key]; ok && !sameRevision(old, c) {
			if conflict == "" || c.ID < conflict {
				conflict = c.ID
			}
			continue
		}
		seen[key] = c
		if latest[c.ID].Revision < c.Revision {
			latest[c.ID] = c
		}
	}
	if invalid {
		return nil, nil, &Problem{Code: "invalid_input"}
	}
	if conflict != "" {
		return nil, nil, &Problem{Code: "duplicate_change_conflict", IDs: []string{conflict}}
	}
	return selectedChanges(ctx, d, latest)
}

func sameRevision(a, b Change) bool {
	return a.From == b.From && a.To == b.To && a.Scope == b.Scope && a.Retracted == b.Retracted &&
		*a.Available == *b.Available && equalNumber(a.Occurred, b.Occurred) && equalNumber(a.Position, b.Position)
}

func equalNumber(a, b *int64) bool {
	return a == b || a != nil && b != nil && *a == *b
}

func selectedChanges(ctx context.Context, d semantic.Definition, latest map[string]Change) ([]Change, []Exclusion, *Problem) {
	ids := make([]string, 0, len(latest))
	for id := range latest {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	var selected []Change
	var excluded []Exclusion
	for _, id := range ids {
		if ctx.Err() != nil {
			return nil, nil, &Problem{Code: "cancelled"}
		}
		c := latest[id]
		if c.Retracted {
			excluded = append(excluded, Exclusion{ID: id, Revision: c.Revision, Reason: "retracted"})
			continue
		}
		if c.Occurred == nil {
			return nil, nil, &Problem{Code: "missing_time_evidence", IDs: []string{id}}
		}
		if !state(d, c.From) || !state(d, c.To) || c.From == c.To || (c.Position == nil) != (c.Scope == "") ||
			c.Position != nil && strings.TrimSpace(c.Scope) == "" {
			return nil, nil, &Problem{Code: "invalid_input", IDs: []string{id}}
		}
		// The engine returns applied changes as evidence. A reader may reuse
		// its snapshot on a later replay, so detach the selected timestamps.
		c.Occurred = new(*c.Occurred)
		c.Available = new(*c.Available)
		if c.Position != nil {
			c.Position = new(*c.Position)
		}
		selected = append(selected, c)
	}
	return selected, excluded, nil
}
