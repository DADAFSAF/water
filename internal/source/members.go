package source

import "context"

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
