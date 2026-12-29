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

var (
	_                     source.SnapshotReader = (*Reader)(nil)
	errSnapshotObject                           = errors.New("snapshot object mismatch")
	errSnapshotVisibility                       = errors.New("invalid snapshot evidence")
	errSnapshotTime                             = errors.New("snapshot exceeds historical time")
)

type snapshotEnvelope struct {
	Object      string          `json:"object_id"`
	Observation json.RawMessage `json:"observation"`
}

// CheckSnapshot inspects the deployed contract without reading the object.
func (r *Reader) CheckSnapshot(history bool) error {
	if r.snapshots == "" || (r.projection != nil && r.projection.Operation != "snapshot") {
		return source.ErrSnapshotUnsupported
	}
	if history && !r.supportsHistory() {
		return source.ErrSnapshotHistoryUnsupported
	}
	return nil
}

// A historical source cannot prove the requested instant without an observation clock.
func (r *Reader) supportsHistory() bool {
	return r.snapshots == "history" && (r.projection == nil || len(r.projection.Fields["observed_at_us"]) > 0)
}

// ReadSnapshot uses the same registered read-only address as raw observations.
func (r *Reader) ReadSnapshot(ctx context.Context, q source.SnapshotQuery) (source.Snapshot, error) {
	if err := r.CheckSnapshot(q.AtUS != nil); err != nil {
		return source.Snapshot{}, err
	}
	args := url.Values{"view": {"snapshot"}, "object_id": {q.ObjectID}, "as_of_us": {strconv.FormatInt(q.AsOfUS, 10)}}
	if q.AtUS != nil {
		args.Set("at_us", strconv.FormatInt(*q.AtUS, 10))
	}
	var wire snapshotEnvelope
	if err := r.readJSON(ctx, args, &wire); err != nil {
		return source.Snapshot{}, err
	}
	result, err := wire.decode(q, r.supportsHistory())
	if err != nil && r.tool != nil {
		return source.Snapshot{}, r.snapshotToolError(err)
	}
	return result, err
}

// Keep field errors distinct from a well-typed response outside the requested scope.
func (r *Reader) snapshotToolError(err error) error {
	var drift *source.FieldDrift
	if errors.As(err, &drift) {
		copy := *drift
		copy.Column = r.snapshotColumn(copy.Field)
		return &copy
	}
	detail := &source.FieldDrift{}
	switch {
	case errors.Is(err, errSnapshotObject):
		detail.Field, detail.Expected, detail.Actual = "object_id", "requested_object", "different_object"
	case errors.Is(err, errSnapshotVisibility):
		detail.Field, detail.Expected, detail.Actual = "available_at_us", "at_or_before_as_of_us", "after_as_of_us"
	case errors.Is(err, errSnapshotTime):
		detail.Field, detail.Expected, detail.Actual = "observed_at_us", "at_or_before_snapshot_time", "after_snapshot_time"
	default:
		return ToolError("mcp_invalid_result")
	}
	detail.Column = r.snapshotColumn(detail.Field)
	return errors.Join(ToolError("mcp_invalid_result"), detail)
}

func (r *Reader) snapshotColumn(field string) string {
	if r.projection != nil {
		if key := r.projection.Envelope[field]; len(key) > 0 {
			return key.String()
		}
		if key := r.projection.Fields[field]; len(key) > 0 {
			return r.projection.Records.String() + "." + key.String()
		}
	}
	if field == "object_id" || field == "observation" {
		return field
	}
	return "observation." + field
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
		return errSnapshotObject
	}
	o := got.Observation
	if o == nil {
		return nil
	}
	if err := snapshotFields(o); err != nil {
		return err
	}
	if *o.Available > q.AsOfUS {
		return errSnapshotVisibility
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
		return errSnapshotTime
	}
	return nil
}
