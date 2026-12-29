// Package source defines the read capabilities exposed by data adapters.
package source

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/DADAFSAF/water/internal/core/model"
)

// ErrElapsedConflict indicates contradictory revisions before source window selection.
var ErrElapsedConflict = errors.New("conflicting elapsed revision")

// ErrInvalidCursor indicates a cursor outside the requested observation scope.
var ErrInvalidCursor = errors.New("invalid observation cursor")

// ObservationReader reads source evidence within a previously authorized binding.
type ObservationReader interface {
	Read(context.Context, Query) (Page, error)
}

// Query selects one object in [StartUS, EndUS) at an inclusive visibility cutoff.
type Query struct {
	SinglePage             bool   `json:"-"` // Do not retain a server-side paging session for a sample.
	ImplicitLimit          bool   `json:"-"` // A continuation can inherit the original page size.
	BindingScope           string `json:",omitempty"`
	ObjectID               string
	StartUS, EndUS, AsOfUS int64
	Cursor                 string
	RefreshVisibility      bool // public cursors keep position while the next request refreshes visibility
	Limit                  int
}

// Record contains a source revision. Both clocks use Unix microseconds.
type Record struct {
	ID                string           `json:"record_id"`
	ObjectID          string           `json:"object_id"`
	Revision          int              `json:"revision"`
	Occurred          *int64           `json:"occurred_at_us"`
	Available         *int64           `json:"available_at_us"`
	RetractionUnknown bool             `json:"retraction_unknown,omitempty"`
	SourceModuleID    *json.RawMessage `json:"source_module_id,omitempty"`
	SourceEndpointID  *json.RawMessage `json:"source_endpoint_id,omitempty"`
	Retracted         bool             `json:"retracted"`
	State             string           `json:"state,omitempty"`
	Message           string           `json:"message,omitempty"`
	ModuleID          string           `json:"module_id,omitempty"`
	EndpointID        string           `json:"endpoint_id,omitempty"`
	EndpointName      string           `json:"endpoint_name,omitempty"`
}

// Coverage reports completeness of the requested interval, independently of pagination.
type Coverage struct {
	Complete          *bool    `json:"complete"`
	Reason            string   `json:"reason,omitempty"`
	WatermarkUS       *int64   `json:"watermark_us,omitempty"`
	MissingPartitions []string `json:"missing_partitions,omitempty"`
}

// Page is source evidence, including records even when coverage is incomplete.
type Page struct {
	SnapshotAsOf *int64   `json:"snapshot_as_of_us,omitempty"`
	ObservedMax  *int64   `json:"observed_max_available_us,omitempty"`
	ObjectID     string   `json:"object_id"`
	Existence    string   `json:"existence"`
	Items        []Record `json:"items"`
	Coverage     Coverage `json:"coverage"`
	Next         string   `json:"next_cursor,omitempty"`
	Snapshot     string   `json:"snapshot_ref,omitempty"`
}

// Valid checks bounded object and pagination inputs.
func (q Query) Valid() bool {
	return model.ValidIdentityText(q.ObjectID) && len(q.ObjectID) <= 512 && q.StartUS < q.EndUS &&
		q.Limit >= 1 && q.Limit <= 200 && len(q.Cursor) <= 4096
}

// Validate checks the page scope, limits and coverage declared by the source.
func (p Page) Validate(q Query, authoritative bool) error {
	if err := p.validateEnvelope(); err != nil {
		return err
	}
	if p.ObjectID != q.ObjectID || len(p.Items) > q.Limit || (p.Next != "" && p.Next == q.Cursor) ||
		len(p.Next) > 4096 || len(p.Snapshot) > 512 || (p.Snapshot != "" && strings.TrimSpace(p.Snapshot) != p.Snapshot) {
		return errors.New("invalid observation page scope")
	}
	if !p.validSnapshot(q.AsOfUS) {
		return errors.New("inconsistent observation snapshot clocks")
	}
	if p.Existence == "absent" && (!authoritative || len(p.Items) > 0 || p.Next != "" || q.Cursor != "" || !*p.Coverage.Complete) {
		return errors.New("unsupported absence claim")
	}
	return p.validateItems(q)
}

func (p Page) validateItems(q Query) error {
	for _, item := range p.Items {
		if err := item.Validate(q); err != nil {
			return err
		}
		if p.ObservedMax != nil && *item.Available > *p.ObservedMax {
			return errors.New("observation exceeds snapshot progress")
		}
	}
	return nil
}

// An opaque reference alone is valid for legacy pages. Clocked snapshots
// must match the requested cutoff and bound every returned record.
func (p Page) validSnapshot(cutoff int64) bool {
	if p.SnapshotAsOf == nil {
		return p.ObservedMax == nil
	}
	if p.Snapshot == "" || *p.SnapshotAsOf != cutoff {
		return false
	}
	if p.ObservedMax == nil {
		return len(p.Items) == 0
	}
	return *p.ObservedMax <= cutoff
}

func (p Page) validateEnvelope() error {
	if p.ObjectID == "" {
		return MissingField("object_id", "string")
	}
	if p.Items == nil {
		return MissingField("items", "array")
	}
	if err := p.Coverage.validateObservation(); err != nil {
		return err
	}
	if p.Existence != "present" && p.Existence != "unknown" && p.Existence != "absent" {
		return MissingField("existence", "present, absent or unknown")
	}
	return nil
}

func (c Coverage) validateObservation() error {
	if c.Complete == nil {
		return MissingField("coverage.complete", "boolean")
	}
	if *c.Complete && len(c.MissingPartitions) != 0 {
		return errors.New("complete observation coverage has missing partitions")
	}
	if !*c.Complete && strings.TrimSpace(c.Reason) == "" {
		return MissingField("coverage.reason", "string")
	}
	return nil
}

// Validate checks the identity, revision and time boundaries of one observation.
func (item Record) Validate(q Query) error {
	switch {
	case item.ObjectID == "":
		return MissingField("object_id", "string")
	case strings.TrimSpace(item.ID) == "":
		return MissingField("record_id", "string")
	case item.Revision < 1:
		return MissingField("revision", "positive integer")
	case item.Occurred == nil:
		return MissingField("occurred_at_us", "integer")
	case item.Available == nil:
		return MissingField("available_at_us", "integer")
	}
	return item.validateScope(q)
}

func (item Record) validateScope(q Query) error {
	if item.ObjectID != q.ObjectID || *item.Occurred < q.StartUS || *item.Occurred >= q.EndUS || *item.Available > q.AsOfUS {
		return errors.New("invalid observation record")
	}
	return nil
}

// RequiredFieldKind returns the expected type for a field where null would
// silently select a default. Dynamic time roles may share these names.
func RequiredFieldKind(path []string) string {
	n := len(path)
	if n == 0 || n == 4 && path[0] == "ROWS" && path[2] == "TIMES_US" {
		return ""
	}
	if n == 3 && path[0] == "PERIODS" && path[2] == "COVERED_UNTIL_US" {
		return "integer"
	}
	if kind := historyFieldKind(path); kind != "" {
		return kind
	}
	if n > 1 && path[n-1] == "[]" && path[n-2] == "MISSING_PARTITIONS" {
		return "string"
	}
	var kind string
	switch path[n-1] {
	case "RETRACTED", "SNAPSHOT", "NULL", "ADDITIVE", "REQUIRE_COMPLETE":
		kind = "boolean"
	case "OBJECT_KEY", "ENTITY_KEY", "MEMBER_KEY", "GROUP_KEY", "MEMBER_KEYS", "GROUP_KEYS", "MISSING_PARTITIONS":
		kind = "array"
	case "SNAPSHOT_AS_OF_US", "OBSERVED_MAX_AVAILABLE_US", "WATERMARK_US":
		kind = "integer"
	case "GROUP_ID", "MEMBER_ID", "TOTAL_FOR":
		kind = "string"
	case "COMPLETE":
		if n == 3 && path[0] == "PERIODS" {
			kind = "boolean"
		}
	case "UNIT", "NEXT_CURSOR", "SNAPSHOT_REF", "TEXT":
		// A period may report an unknown unit. A measurement must not
		// silently inherit a binding default when its unit was null.
		if n != 3 || path[0] != "PERIODS" {
			kind = "string"
		}
	}
	return kind
}

// Null must not turn a bounded link into a permanent one or
// turn an unknown ordering into sequence zero.
func historyFieldKind(path []string) string {
	if len(path) != 3 || path[1] != "[]" {
		return ""
	}
	switch {
	case path[0] == "LINKS" && path[2] == "UNTIL":
		return "RFC3339 timestamp"
	case path[0] == "EVENTS" && path[2] == "SEQUENCE":
		return "integer"
	}
	return ""
}
