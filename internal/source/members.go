package source

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
)

// MemberSnapshot contains one relation history and a single resolved sample set.
type MemberSnapshot struct {
	MemberScope
	Links   []MemberLink   `json:"links"`
	Samples []MemberSample `json:"samples"`
}

// MemberScope identifies the batch, quantity, clocks and declared relationship coverage.
type MemberScope struct {
	Snapshot string `json:"snapshot_id"`
	Group    string `json:"group_id"`
	Measure  string `json:"measure"`
	Unit     string `json:"unit"`
	At       *int64 `json:"membership_at_us"`
	ValueAt  *int64 `json:"sample_at_us"`
	Cutoff   *int64 `json:"as_of_us"`
	Complete *bool  `json:"relations_complete"`
}

// MemberLink is a versioned membership assertion or withdrawal.
type MemberLink struct {
	Member    string `json:"member_id"`
	Group     string `json:"group_id,omitempty"`
	ID        string `json:"record_id"`
	Revision  int    `json:"revision"`
	From      *int64 `json:"from_us"`
	Until     *int64 `json:"until_us,omitempty"`
	Available *int64 `json:"available_at_us"`
	Evidence  string `json:"evidence_ref"`
	Retracted bool   `json:"retracted,omitempty"`
}

// Optional membership fields may be omitted, but null must not turn an
// unknown expiry or withdrawal into an active, open-ended relationship.
type memberField[T any] struct {
	value *T
}

// UnmarshalJSON distinguishes an absent field from an explicit null.
func (f *memberField[T]) UnmarshalJSON(data []byte) error {
	if err := json.Unmarshal(data, &f.value); err != nil {
		return err
	}
	if f.value == nil {
		return errors.New("null membership field")
	}
	return nil
}

// UnmarshalJSON applies the same field rules to caller and upstream snapshots.
func (l *MemberLink) UnmarshalJSON(data []byte) error {
	type link MemberLink
	var wire struct {
		link
		Group     memberField[string] `json:"group_id"`
		Until     memberField[int64]  `json:"until_us"`
		Retracted memberField[bool]   `json:"retracted"`
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&wire); err != nil {
		return err
	}
	row := MemberLink(wire.link)
	row.Until = wire.Until.value
	if wire.Retracted.value != nil {
		row.Retracted = *wire.Retracted.value
	}
	if wire.Group.value != nil {
		if *wire.Group.value == "" {
			return errors.New("empty membership group")
		}
		row.Group = *wire.Group.value
	}
	*l = row
	return nil
}

// MemberSample is a resolved decimal value with its own availability and evidence.
type MemberSample struct {
	Member    string `json:"member_id"`
	Value     string `json:"value"`
	Unit      string `json:"unit"`
	Available *int64 `json:"available_at_us"`
	Evidence  string `json:"evidence_ref"`
}

// MemberQuery fixes the published resource and independent selection clocks.
type MemberQuery struct {
	Path                                             []string
	Project, Dataset, Contract, Group, Measure, Unit string
	At, ValueAt, Cutoff                              int64
}

// MemberReader reads one bounded snapshot without a request per member.
type MemberReader interface {
	ReadMembers(context.Context, MemberQuery) (MemberSnapshot, error)
}
