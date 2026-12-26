package workflow

import (
	"context"
	"slices"

	"github.com/DADAFSAF/water/internal/core/model"
	"github.com/DADAFSAF/water/internal/core/observation"
	"github.com/DADAFSAF/water/internal/core/semantic"
	"github.com/DADAFSAF/water/internal/source"
)

// StateQuery belongs to one request. Only validated, disjoint sources can
// extend the primary snapshot. Missing sources leave the state unresolved.
type StateQuery struct {
	primary  *execution
	accepted map[string]bool
}

// PrepareStates checks the primary snapshot before loading any optional source.
func (p Plan) PrepareStates(ctx context.Context, d semantic.Definition, q Request, data Snapshot, dataset string) (*StateQuery, error) {
	if dataset == "" || slices.Contains(p.StateSources, dataset) {
		return nil, errSnapshot
	}
	e, err := p.start(ctx, d, q, data, dataset)
	if err != nil {
		return nil, err
	}
	if err = e.validateStates(ctx); err != nil {
		return nil, err
	}
	e.data.PrimaryFactsMissing = data.Facts == nil
	return &StateQuery{primary: e, accepted: make(map[string]bool)}, nil
}

func (e *execution) validateStates(ctx context.Context) error {
	for _, s := range e.plan.Steps {
		if err := ctx.Err(); err != nil {
			return err
		}
		if s.Op == "state" {
			if _, err := e.readState(s); err != nil {
				return err
			}
		}
	}
	return ctx.Err()
}

// Add validates a whole dataset before exposing any of its evidence.
func (q *StateQuery) Add(ctx context.Context, id string, data Snapshot) error {
	main := q.primary
	if _, seen := q.accepted[id]; seen || !slices.Contains(main.plan.StateSources, id) {
		return errSnapshot
	}
	if data.Complete == nil {
		return source.MissingField("complete", "boolean")
	}
	if data.Facts == nil {
		return source.MissingField("facts", "array")
	}
	other := execution{subject: main.subject, plan: main.plan, at: main.at, cutoff: main.cutoff, data: data}
	if err := other.validateSupplement(ctx, id); err != nil {
		return err
	}
	merged := observation.MergeVisible(main.visibleFacts, other.visibleFacts)
	if err := ctx.Err(); err != nil {
		return err
	}
	main.visibleFacts = merged
	q.accepted[id] = *data.Complete
	return nil
}

func (e *execution) validateSupplement(ctx context.Context, id string) error {
	if err := e.checkFactSubjects(ctx, id); err != nil {
		return err
	}
	return e.validateStates(ctx)
}

// Run keeps partial evidence but never infers a state across a missing source.
func (q *StateQuery) Run(ctx context.Context) (Report, error) {
	if err := ctx.Err(); err != nil {
		return Report{}, err
	}
	e := *q.primary
	e.report = e.report.copyPrepared()
	for _, id := range e.plan.StateSources {
		if !q.accepted[id] {
			e.data.StateGap = true
		}
	}
	return e.runSteps(ctx)
}

func validateFactPayload(f observation.Fact) error {
	switch {
	case !model.ValidIdentityText(f.Name):
		return source.MissingField("facts.name", "property or relation name without surrounding whitespace")
	case f.Revision < 1:
		return source.MissingField("facts.revision", "positive integer")
	case f.Occurred.IsZero():
		return source.MissingField("facts.occurred_at", "RFC3339 timestamp")
	case f.Retracted && (f.Value != nil || f.Target != nil):
		return source.MissingField("facts.retracted", "withdrawal without value or target")
	case !f.Retracted && invalidFactValue(f):
		return ErrStateValue
	}
	return nil
}

func invalidFactValue(f observation.Fact) bool {
	if f.Target != nil {
		return f.Value != nil
	}
	return f.Value == nil || f.Value.TypeCode == "" || (f.Value.Null && f.Value.Text != "")
}
