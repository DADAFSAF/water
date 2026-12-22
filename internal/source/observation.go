// Package source defines the read capabilities exposed by data adapters.
package source

import (
	"context"
	"errors"
	"strings"
)

// ErrInvalidCursor indicates a cursor outside the requested observation scope.
var ErrInvalidCursor = errors.New("invalid observation cursor")

// ObservationReader reads source evidence within a previously authorized binding.
type ObservationReader interface {
	Read(context.Context, Query) (Page, error)
}

// Query selects one object in [StartUS, EndUS) at an inclusive visibility cutoff.
type Query struct {
	ObjectID               string
	StartUS, EndUS, AsOfUS int64
	Cursor                 string
	RefreshVisibility      bool // public cursors keep position while the next request refreshes visibility
	Limit                  int
}

// Record contains a source revision. Both clocks use Unix microseconds.
type Record struct {
	ID           string `json:"record_id"`
	ObjectID     string `json:"object_id"`
	Revision     int    `json:"revision"`
	Occurred     *int64 `json:"occurred_at_us"`
	Available    *int64 `json:"available_at_us"`
	Retracted    bool   `json:"retracted"`
	State        string `json:"state,omitempty"`
	Message      string `json:"message,omitempty"`
	ModuleID     string `json:"module_id,omitempty"`
	EndpointID   string `json:"endpoint_id,omitempty"`
	EndpointName string `json:"endpoint_name,omitempty"`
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
	ObjectID  string   `json:"object_id"`
	Existence string   `json:"existence"`
	Items     []Record `json:"items"`
	Coverage  Coverage `json:"coverage"`
	Next      string   `json:"next_cursor,omitempty"`
	Snapshot  string   `json:"snapshot_ref,omitempty"`
}

// Valid checks bounded object and pagination inputs.
func (q Query) Valid() bool {
	return strings.TrimSpace(q.ObjectID) != "" && len(q.ObjectID) <= 512 && q.StartUS < q.EndUS &&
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
	if p.Existence == "absent" && (!authoritative || len(p.Items) > 0 || p.Next != "" || q.Cursor != "" || !*p.Coverage.Complete) {
		return errors.New("unsupported absence claim")
	}
	for _, item := range p.Items {
		if err := item.Validate(q); err != nil {
			return err
		}
	}
	return nil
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
