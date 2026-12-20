package httpobs

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"strconv"
	"strings"

	"github.com/DADAFSAF/water/internal/source"
)

var _ source.SnapshotReader = (*Reader)(nil)

type snapshotEnvelope struct {
	Object      string          `json:"object_id"`
	Observation json.RawMessage `json:"observation"`
}

// ReadSnapshot uses the same registered read-only address as raw observations.
func (r *Reader) ReadSnapshot(ctx context.Context, q source.SnapshotQuery) (source.Snapshot, error) {
	switch {
	case r.snapshots == "":
		return source.Snapshot{}, source.ErrSnapshotUnsupported
	case r.snapshots == "current" && q.AtUS != nil:
		return source.Snapshot{}, source.ErrSnapshotHistoryUnsupported
	}
	args := url.Values{"view": {"snapshot"}, "object_id": {q.ObjectID}, "as_of_us": {strconv.FormatInt(q.AsOfUS, 10)}}
	if q.AtUS != nil {
		args.Set("at_us", strconv.FormatInt(*q.AtUS, 10))
	}
	var wire snapshotEnvelope
	if err := r.readJSON(ctx, args, &wire); err != nil {
		return source.Snapshot{}, err
	}
	return wire.decode(q, r.snapshots == "history")
}

func (wire snapshotEnvelope) decode(q source.SnapshotQuery, history bool) (source.Snapshot, error) {
	if wire.Object == "" {
		return source.Snapshot{}, source.MissingField("object_id", "string")
	}
	if len(wire.Observation) == 0 {
		return source.Snapshot{}, source.MissingField("observation", "object or null")
	}
	got := source.Snapshot{ObjectID: wire.Object, History: history}
	if err := decodeObservation(bytes.NewReader(wire.Observation), &got.Observation); err != nil {
		return source.Snapshot{}, err
	}
	if err := validateSnapshot(q, got); err != nil {
		return source.Snapshot{}, err
	}
	return got, nil
}

func validateSnapshot(q source.SnapshotQuery, got source.Snapshot) error {
	if got.ObjectID != q.ObjectID {
		return errors.New("snapshot object mismatch")
	}
	o := got.Observation
	if o == nil {
		return nil
	}
	if err := snapshotFields(o); err != nil {
		return err
	}
	if *o.Available > q.AsOfUS {
		return errors.New("invalid snapshot evidence")
	}
	return validateSnapshotTime(q, o.Observed)
}

func snapshotFields(o *source.SnapshotObservation) error {
	switch {
	case strings.TrimSpace(o.ID) == "":
		return source.MissingField("record_id", "string")
	case o.Revision < 1:
		return source.MissingField("revision", "positive integer")
	case strings.TrimSpace(o.State) == "":
		return source.MissingField("state", "string")
	case o.Available == nil:
		return source.MissingField("available_at_us", "integer")
	}
	return nil
}

func validateSnapshotTime(q source.SnapshotQuery, observed *int64) error {
	cutoff := q.AsOfUS
	if q.AtUS != nil {
		if observed == nil {
			return source.MissingField("observed_at_us", "integer")
		}
		cutoff = *q.AtUS
	}
	if observed != nil && *observed > cutoff {
		return errors.New("snapshot exceeds historical time")
	}
	return nil
}
