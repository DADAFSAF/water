package workflow

import (
	"context"
	"errors"
	"reflect"
	"sort"
	"time"

	"github.com/DADAFSAF/water/internal/core/analysis"

	"github.com/DADAFSAF/water/internal/core/metric"
	"github.com/DADAFSAF/water/internal/core/model"
	"github.com/DADAFSAF/water/internal/core/observation"
	"github.com/DADAFSAF/water/internal/core/semantic"
	"github.com/DADAFSAF/water/internal/core/temporal"
	"github.com/DADAFSAF/water/internal/source"
)

// Request fixes the population, event window, effective instant and knowledge cutoff.
type Request struct {
	Key    []model.KeyPart `json:"object_key,omitempty"`
	Object string          `json:"object_id,omitempty"`
	Start  *int64          `json:"start_us"`
	End    *int64          `json:"end_us"`
	At     *int64          `json:"at_us"`
	Cutoff *int64          `json:"as_of_us"`
	Role   string          `json:"time_role,omitempty"`
	Strict bool            `json:"require_complete,omitempty"`
}

// Snapshot is the bounded history supplied by one registered read-only endpoint.
type Snapshot struct {
	Periods             map[string]analysis.Period `json:"periods,omitempty"`
	PrimaryFactsMissing bool                       `json:"-"`
	StateGap            bool                       `json:"-"`
	Complete            *bool                      `json:"complete"`
	Rows                []Row                      `json:"rows"`
	Facts               []observation.Fact         `json:"facts"`
	Links               []observation.Link         `json:"links"`
	Events              []observation.Event        `json:"events"`
}

// Row identifies a revision independently of its grouping or time role.
type Row struct {
	Key         []model.KeyPart `json:"object_key,omitempty"`
	EntityKey   []model.KeyPart `json:"entity_key,omitempty"`
	entityIndex string
	// Keep malformed clocks distinguishable for same-revision conflict checks.
	// Only the selected, non-retracted revision must supply usable timestamps.
	MalformedTimes string                 `json:"-"`
	Source         string                 `json:"source"`
	ID             string                 `json:"record_id"`
	Revision       int                    `json:"revision"`
	Available      *int64                 `json:"available_at_us"`
	Times          map[string]*int64      `json:"times_us"`
	Entity         string                 `json:"entity_id,omitempty"`
	Group          string                 `json:"group,omitempty"`
	Total          *string                `json:"total_for,omitempty"`
	Retracted      bool                   `json:"retracted,omitempty"`
	Values         map[string]model.Value `json:"values"`
}

// Only omission identifies an ordinary row. Validate the scope after
// the visibility cutoff, before indexing any revision of this record.
func (r Row) totalScope() string {
	if r.Total == nil {
		return ""
	}
	return *r.Total
}

type identity struct{ source, id, entity string }
type revision struct {
	identity
	n int
}

// ErrStateValue indicates that selected evidence violates the published state type or unit.
var ErrStateValue = errors.New("invalid state value")

var errSnapshot = errors.New("invalid analysis snapshot")

func (r Row) validateVisiblePayload() error {
	switch {
	case !model.ValidIdentityText(r.Source):
		return source.MissingField("rows.source", "nonblank identifier without surrounding whitespace")
	case !model.ValidIdentityText(r.ID):
		return source.MissingField("rows.record_id", "nonblank identifier without surrounding whitespace")
	case r.Total != nil && !model.ValidIdentityText(*r.Total):
		return source.MissingField("total_for", "scope identifier without surrounding whitespace")
	case r.Revision < 1:
		return source.MissingField("rows.revision", "positive integer")
	}
	for _, value := range r.Values {
		if len(value.Text) > 512 {
			return source.MissingField("rows.values.text", "at most 512 bytes")
		}
	}
	return nil
}

func (e *execution) latest(ctx context.Context, rows []Row, cutoff int64) ([]Row, error) {
	seen := map[revision]Row{}
	chosen := map[identity]Row{}
	for _, r := range rows {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if r.Available == nil {
			return nil, source.MissingField("rows.available_at_us", "integer")
		}
		if *r.Available > cutoff {
			continue
		}
		if err := r.validateVisiblePayload(); err != nil {
			return nil, err
		}
		entity, err := e.rowIdentity(r)
		if err != nil {
			return nil, err
		}
		r.entityIndex = entity
		key := identity{r.Source, r.ID, entity}
		rev := revision{key, r.Revision}
		if prior, ok := seen[rev]; ok && !reflect.DeepEqual(prior, r) {
			return nil, errSnapshot
		}
		seen[rev] = r
		if chosen[key].Revision < r.Revision {
			chosen[key] = r
		}
	}
	return orderedActiveRows(chosen)
}

func orderedActiveRows(chosen map[identity]Row) ([]Row, error) {
	var out []Row
	for _, row := range chosen {
		if row.Retracted {
			continue
		}
		if row.MalformedTimes != "" {
			return nil, source.MissingField("rows.times_us", "object of integer or null timestamps")
		}
		out = append(out, row)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Source == out[j].Source {
			if out[i].ID == out[j].ID {
				return out[i].entityIndex < out[j].entityIndex
			}
			return out[i].ID < out[j].ID
		}
		return out[i].Source < out[j].Source
	})
	return out, nil
}

type execution struct {
	missingClock map[string]bool
	visibleFacts []observation.Fact
	aligned      int64
	plan         Plan
	def          semantic.Definition
	req          Request
	subject      model.ObjectRef
	at, cutoff   time.Time
	data         Snapshot
	report       Report
}

func (e *execution) selectRows(ctx context.Context) error {
	rows, err := e.latest(ctx, e.data.Rows, *e.req.Cutoff)
	if err != nil {
		return err
	}
	window, err := temporal.NewWindowUS(*e.req.Start, e.req.End)
	if err != nil {
		return err
	}
	timed := make([]metric.TimedSample, len(rows))
	for i, r := range rows {
		timed[i] = metric.TimedSample{AvailableUS: r.Available, TimesUS: r.Times}
	}
	selected, err := metric.SelectTime(e.plan.roles(), e.req.Role, window, *e.req.Cutoff, timed)
	if err != nil {
		return err
	}
	e.report.Request.Role = selected.Role
	e.report.MissingTime = selected.MissingRoleTime
	if selected.MissingRoleTime > 0 {
		e.missingClock = missingScopes(rows, selected.Role, e.scope())
	}
	for _, i := range selected.Positions {
		r := rows[i].copyEvidence()
		r.Values = e.declaredValues(r.Values)
		if r.Total == nil && r.Entity == "" && r.entityIndex == "" {
			return source.MissingField("rows.entity_id", "string")
		}
		e.report.Records = append(e.report.Records, r)
	}
	return nil
}

func (e *execution) declaredValues(values map[string]model.Value) map[string]model.Value {
	out := map[string]model.Value{}
	for _, s := range e.plan.Steps {
		if s.Op == "sum" || s.Op == "average" || s.Op == "scope_total" {
			if v, ok := values[s.Property]; ok {
				out[s.Property] = v
			}
		}
	}
	return out
}
