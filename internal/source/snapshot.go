package source

import (
	"context"
	"errors"
)

// ErrSnapshotUnsupported indicates the binding has no snapshot capability.
var ErrSnapshotUnsupported = errors.New("snapshot reading is unsupported")

// ErrSnapshotHistoryUnsupported indicates a source only exposes its current value.
var ErrSnapshotHistoryUnsupported = errors.New("historical snapshots are unsupported")

// SnapshotQuery identifies one observation subject and two independent clocks.
type SnapshotQuery struct {
	ObjectID string
	AtUS     *int64
	AsOfUS   int64
}

// SnapshotReader reads one latest or historical state from a trusted source.
type SnapshotReader interface {
	ReadSnapshot(context.Context, SnapshotQuery) (Snapshot, error)
}

// Snapshot holds the last reported state or a nil observation if none was available.
type Snapshot struct {
	ObjectID    string               `json:"object_id"`
	Observation *SnapshotObservation `json:"observation"`
	History     bool                 `json:"history_supported"`
}

// SnapshotObservation reports a sampled state. An absent observed time stays unknown.
type SnapshotObservation struct {
	ID        string `json:"record_id"`
	Revision  int    `json:"revision"`
	State     string `json:"state"`
	Observed  *int64 `json:"observed_at_us"`
	Available *int64 `json:"available_at_us"`
}
