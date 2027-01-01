package httpobs

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/DADAFSAF/water/internal/catalog"
	"github.com/DADAFSAF/water/internal/core/analysis"
	"github.com/DADAFSAF/water/internal/core/model"
	"github.com/DADAFSAF/water/internal/core/observation"
	"github.com/DADAFSAF/water/internal/jsoncheck"
	"github.com/DADAFSAF/water/internal/source"
	"github.com/DADAFSAF/water/internal/workflow"
)

// SupportsAnalysis checks the opt-in capability of an additional state source.
func (r *Registry) SupportsAnalysis(project string, b catalog.HTTPBinding) bool {
	return r.analysisReader(project, b) != nil
}

func (r *Registry) analysisReader(project string, b catalog.HTTPBinding) *Reader {
	r = r.resolved()
	if r == nil || b.Projection != nil {
		return nil
	}
	reader := r.readers[sourceKey{project, b.Service, b.Path, b.Contract}]
	if reader == nil || !reader.analysis {
		return nil
	}
	return reader
}

// ReadAnalysis fetches one bounded history and verifies the complete request echo.
func (r *Registry) ReadAnalysis(ctx context.Context, project string, b catalog.PublishedHTTPBinding, q workflow.Request) (workflow.Snapshot, error) {
	reader := r.analysisReader(project, b.HTTPBinding)
	if reader == nil {
		return workflow.Snapshot{}, ErrUnconfigured
	}
	args := url.Values{"view": {"analysis"}, "project_id": {project}, "dataset": {b.Dataset}, "contract": {b.Contract},
		"object_id": {q.Object}, "time_role": {q.Role}, "binding_digest": {b.Digest}}
	if q.Key != nil {
		raw, err := json.Marshal(q.Key)
		if err != nil {
			return workflow.Snapshot{}, err
		}
		args.Del("object_id")
		args.Set("object_key", string(raw))
	}
	for k, n := range map[string]*int64{"start_us": q.Start, "end_us": q.End, "at_us": q.At, "as_of_us": q.Cutoff} {
		if n == nil {
			return workflow.Snapshot{}, errors.New("missing analysis time")
		}
		args.Set(k, strconv.FormatInt(*n, 10))
	}
	wire := analysisWire{plan: b.Analysis}
	if err := reader.readJSON(ctx, args, &wire); err != nil {
		// The embedded Go type is not a JSON path component.
		var drift *source.FieldDrift
		if errors.As(err, &drift) {
			detail := *drift
			detail.Field = analysisPath(detail.Field)
			detail.Column = analysisPath(detail.Column)
			err = &detail
		}
		return workflow.Snapshot{}, err
	}
	if wire.Project != project || wire.Dataset != b.Dataset || wire.Contract != b.Contract || wire.Digest != b.Digest || !sameWindow(q, wire.Request) {
		return workflow.Snapshot{}, errors.New("analysis snapshot scope mismatch")
	}
	return wire.snapshot(time.UnixMicro(*q.Cutoff))
}

func analysisPath(field string) string {
	field = strings.TrimPrefix(field, "Snapshot.")
	return strings.Replace(field, "rows.Row.", "rows.", 1)
}

func sameWindow(q, r workflow.Request) bool {
	return r.Object == q.Object && q.MatchesKey(r.Key) && r.Role == q.Role && r.Start != nil && r.End != nil && r.At != nil && r.Cutoff != nil &&
		*r.Start == *q.Start && *r.End == *q.End && *r.At == *q.At && *r.Cutoff == *q.Cutoff
}

// Defer period decoding until the published plan selects its inputs.
// Supplemental state bindings never consume the source's numeric periods.
type analysisWire struct {
	Project  string           `json:"project_id"`
	Dataset  string           `json:"dataset"`
	Contract string           `json:"contract"`
	Digest   string           `json:"binding_digest"`
	Request  workflow.Request `json:"request"`
	workflow.Snapshot
	Rows    []analysisRow              `json:"rows"`
	Facts   []json.RawMessage          `json:"facts"`
	Periods map[string]json.RawMessage `json:"periods"`
	plan    *workflow.Plan
}

// Keep time decoding local to the source adapter. A bad clock must only
// block the query if this revision survives selection in the workflow.
type analysisRow struct {
	workflow.Row
	Times json.RawMessage `json:"times_us"`
}

func (w analysisWire) rowsWithClocks() []workflow.Row {
	if w.Rows == nil {
		return nil
	}
	rows := make([]workflow.Row, 0, len(w.Rows))
	for _, item := range w.Rows {
		row := item.Row
		if len(item.Times) > 0 {
			if err := json.Unmarshal(item.Times, &row.Times); err != nil {
				row.Times = nil
				row.MalformedTimes = string(item.Times)
			}
		}
		rows = append(rows, row)
	}
	return rows
}

// A missing Text must not be decoded as a supplied empty string. Keep the
// distinction until the request echo and the fact's visibility are known.
type analysisFact struct {
	observation.Fact
	Occurred json.RawMessage `json:"occurred_at"`
	Value    *struct {
		model.Value
		Text *string
	} `json:"value"`
}

func (w analysisWire) factsAtCutoff(cutoff time.Time) ([]observation.Fact, error) {
	if w.Facts == nil {
		return nil, nil
	}
	facts := make([]observation.Fact, 0, len(w.Facts))
	for _, raw := range w.Facts {
		var header struct {
			Available time.Time `json:"available_at"`
		}
		if err := json.Unmarshal(raw, &header); err != nil || header.Available.IsZero() {
			return nil, source.MissingField("facts.available_at", "RFC3339 timestamp")
		}
		if header.Available.After(cutoff) {
			continue
		}
		fact, err := decodeVisibleFact(raw)
		if err != nil {
			return nil, err
		}
		facts = append(facts, fact)
	}
	return facts, nil
}

// The full envelope has already passed duplicate-key checks. Apply null and
// type rules only to revisions visible at this request's knowledge cutoff.
func decodeVisibleFact(raw json.RawMessage) (observation.Fact, error) {
	var row analysisFact
	var drift error
	valid := jsoncheck.Check(raw, func(path []string) bool {
		kind := source.RequiredFieldKind(path)
		if kind == "" {
			return true
		}
		drift = source.MissingField("facts."+strings.ToLower(path[0]), kind)
		return false
	})
	if drift != nil {
		return observation.Fact{}, drift
	}
	if !valid {
		return observation.Fact{}, errors.New("invalid analysis fact")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&row); err != nil {
		return observation.Fact{}, factDecodeError(err)
	}
	if err := json.Unmarshal(row.Occurred, &row.Fact.Occurred); err != nil || row.Fact.Occurred.IsZero() {
		return observation.Fact{}, source.MissingField("facts.occurred_at", "RFC3339 timestamp")
	}
	if v := row.Value; v != nil {
		if v.Text != nil {
			v.Value.Text = *v.Text
		} else if !v.Null {
			return observation.Fact{}, source.MissingField("facts.value", "Text string or explicit Null")
		}
		row.Fact.Value = &v.Value
	}
	return row.Fact, nil
}

func factDecodeError(err error) error {
	var bad *json.UnmarshalTypeError
	if errors.As(err, &bad) && bad.Field != "" {
		column := strings.TrimPrefix(bad.Field, "Fact.")
		field, _, _ := strings.Cut(column, ".")
		kind, _, _ := strings.Cut(bad.Value, " ")
		return &source.FieldDrift{Field: "facts." + field, Column: "facts." + column, Expected: bad.Type.Kind().String(), Actual: kind}
	}
	return errors.New("invalid analysis fact")
}

func (w analysisWire) snapshot(cutoff time.Time) (workflow.Snapshot, error) {
	facts, err := w.factsAtCutoff(cutoff)
	if err != nil {
		return workflow.Snapshot{}, err
	}
	w.Snapshot.Facts = facts
	w.Snapshot.Rows = w.rowsWithClocks()
	for _, name := range []string{"previous", "current"} {
		raw, ok := w.Periods[name]
		if !ok || !w.plan.ReferencesPeriod(name) {
			continue
		}
		var basis analysis.Period
		if err := json.Unmarshal(raw, &basis); err != nil {
			if errors.Is(err, analysis.ErrPeriodCompleteness) {
				return workflow.Snapshot{}, source.MissingField("periods."+name+".complete", "boolean")
			}
			var bad *json.UnmarshalTypeError
			if errors.As(err, &bad) && bad.Field != "" {
				field := "periods." + name + "." + strings.TrimPrefix(bad.Field, "period.")
				kind, _, _ := strings.Cut(bad.Value, " ")
				return workflow.Snapshot{}, &source.FieldDrift{Field: field, Column: field, Expected: bad.Type.Kind().String(), Actual: kind}
			}
			return workflow.Snapshot{}, errors.New("invalid period basis")
		}
		if w.Snapshot.Periods == nil {
			w.Snapshot.Periods = make(map[string]analysis.Period, 2)
		}
		w.Snapshot.Periods[name] = basis
	}
	return w.Snapshot, nil
}
