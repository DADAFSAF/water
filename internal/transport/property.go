package transport

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/DADAFSAF/water/internal/core/model"
	"github.com/DADAFSAF/water/internal/core/observation"
	"github.com/DADAFSAF/water/internal/core/semantic"
	"github.com/DADAFSAF/water/internal/core/timeline"
)

const propertyPattern = "POST /v1/queries/property-history"

type propertyInput struct {
	Subject   model.ObjectRef   `json:"subject"`
	Property  semantic.Property `json:"property"`
	At        *int64            `json:"at_us"`
	AsOf      *int64            `json:"as_of_us"`
	Authority string            `json:"authority,omitempty"`
	Records   []propertyRow     `json:"records"`
}

type propertyRow struct {
	Source    string  `json:"source"`
	ID        string  `json:"id"`
	Revision  int     `json:"revision"`
	Occurred  *int64  `json:"occurred_at_us"`
	Available *int64  `json:"available_at_us"`
	Evidence  string  `json:"evidence_ref"`
	Text      *string `json:"text,omitempty"`
	Null      bool    `json:"null,omitempty"`
	Retracted bool    `json:"retracted,omitempty"`
	Change    bool    `json:"change,omitempty"`
}

// UnmarshalJSON distinguishes an explicit null observation from missing or
// malformed fields. In particular a null withdrawal flag cannot assert a value.
func (row *propertyRow) UnmarshalJSON(data []byte) error {
	type fields propertyRow
	var wire struct {
		fields
		Text      queryOption[*string] `json:"text"`
		Null      queryOption[bool]    `json:"null"`
		Retracted queryOption[bool]    `json:"retracted"`
		Change    queryOption[bool]    `json:"change"`
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&wire); err != nil {
		return err
	}
	*row = propertyRow(wire.fields)
	row.Text, row.Null = wire.Text.value, wire.Null.value
	row.Retracted, row.Change = wire.Retracted.value, wire.Change.value
	return nil
}

type propertyOutput struct {
	propertyInput
	Origin        string   `json:"origin"`
	Changes       *int     `json:"confirmed_changes"`
	Fixed         *bool    `json:"fixed_conflict"`
	Conflict      bool     `json:"conflict"`
	AuthorityUsed string   `json:"authority_used,omitempty"`
	Current       *string  `json:"current"`
	ExplicitNull  bool     `json:"explicit_null"`
	Evidence      []string `json:"state_evidence"`
}

// Keep omitted declaration options distinct from explicit JSON nulls.
// In particular, a null Identifier must not enable numeric comparison.
type propertyRequest struct {
	propertyInput
	Authority queryLabel `json:"authority"`
	Property  struct {
		Name       string
		Mutability queryOption[model.Mutability]
		Type       struct {
			Code       string
			Kind       model.Kind
			Identifier queryOption[bool]
			Unit       queryOption[string]
		}
	} `json:"property"`
}

func (r *propertyRequest) input() propertyInput {
	q := r.propertyInput
	t := r.Property.Type
	q.Authority = string(r.Authority)
	q.Property = semantic.Property{
		Name: r.Property.Name, Mutability: r.Property.Mutability.value,
		Type: model.Scalar{Code: t.Code, Kind: t.Kind, Identifier: t.Identifier.value, Unit: t.Unit.value},
	}
	return q
}

func readProperty(w http.ResponseWriter, r *http.Request) {
	var req propertyRequest
	if !decode(w, r, &req) || !memberTime(req.At) || !memberTime(req.AsOf) || req.Records == nil || len(req.Records) > 5000 ||
		(req.Authority != "" && !memberText(string(req.Authority))) {
		fail(w, r, "invalid property request", 400)
		return
	}
	out, err := req.input().inspect()
	if err != nil {
		fail(w, r, "invalid property history", 422)
		return
	}
	writeRun(w, 200, out)
}

func (q propertyInput) record(row propertyRow) (observation.PropertyRecord, error) {
	var record observation.PropertyRecord
	if !memberTime(row.Occurred) || !memberTime(row.Available) ||
		!memberText(row.Source) || !memberText(row.ID) || !memberText(row.Evidence) ||
		row.Revision < 1 || int64(row.Revision) > 9007199254740991 ||
		(row.Retracted && (row.Null || row.Change || row.Text != nil)) || (!row.Retracted && row.Null == (row.Text != nil)) ||
		(row.Change && (row.Null || q.Property.Mutability != model.Mutable)) {
		return record, errors.New("invalid property row")
	}
	record.Fact = observation.Fact{
		Subject:   q.Subject,
		Name:      q.Property.Name,
		Source:    row.Source,
		ID:        row.ID,
		Revision:  row.Revision,
		Occurred:  time.UnixMicro(*row.Occurred),
		Available: time.UnixMicro(*row.Available),
		Evidence:  row.Evidence,
		Retracted: row.Retracted,
	}
	record.Change = row.Change
	if !row.Retracted {
		record.Value = &model.Value{TypeCode: q.Property.Type.Code, Unit: q.Property.Type.Unit, Null: row.Null}
		if row.Text != nil {
			if len(*row.Text) > 4096 {
				return record, errors.New("property text too long")
			}
			record.Value.Text = *row.Text
		}
	}
	return record, nil
}

func (q propertyInput) inspect() (propertyOutput, error) {
	var out propertyOutput
	rows := make([]observation.PropertyRecord, 0, len(q.Records))
	for _, row := range q.Records {
		if memberTime(row.Available) && *row.Available > *q.AsOf {
			continue
		}
		r, err := q.record(row)
		if err != nil {
			return out, err
		}
		rows = append(rows, r)
	}
	at, cutoff := time.UnixMicro(*q.At), time.UnixMicro(*q.AsOf)
	h, err := timeline.InspectProperty(q.Property, q.Subject, at, cutoff, rows)
	if err != nil {
		return out, err
	}
	q.Records = make([]propertyRow, 0, len(h.Observations))
	facts := make([]observation.Fact, 0, len(h.Observations))
	for _, row := range h.Observations {
		occurred, available := row.Occurred.UnixMicro(), row.Available.UnixMicro()
		item := propertyRow{
			Source:    row.Source,
			ID:        row.ID,
			Revision:  row.Revision,
			Occurred:  &occurred,
			Available: &available,
			Evidence:  row.Evidence,
			Change:    row.Change,
			Null:      row.Value.Null,
		}
		if !item.Null {
			item.Text = &row.Value.Text
		}
		q.Records = append(q.Records, item)
		facts = append(facts, row.Fact)
	}
	rule := observation.StateRule{Property: q.Property.Name, Authority: q.Authority, Type: q.Property.Type}
	// InspectProperty already selected and ordered visible revisions.
	state, err := rule.FromVisible(facts)
	if err != nil {
		return out, err
	}
	out = propertyOutput{
		propertyInput: q,
		Origin:        "caller",
		Changes:       h.ConfirmedChanges,
		Fixed:         h.FixedConflict,
		Conflict:      state.Conflict,
		AuthorityUsed: state.AuthorityUsed,
		Evidence:      []string{},
	}
	for _, f := range state.Evidence {
		out.Evidence = append(out.Evidence, f.Evidence)
	}
	if state.Value != nil {
		out.ExplicitNull = state.Value.Null
		if !state.Value.Null {
			out.Current = &state.Value.Text
		}
	}
	return out, nil
}
