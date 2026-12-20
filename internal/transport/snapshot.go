package transport

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/DADAFSAF/water/internal/budget"
	"github.com/DADAFSAF/water/internal/source"
)

const snapshotPattern = "POST /v1/projects/{project}/publications/{publication}/snapshots/{dataset}"

// A missing clock uses the default. Explicit null must not silently select the latest state.
type snapshotClock struct {
	value *int64
}

// UnmarshalJSON accepts only a supplied integer microsecond, including zero.
func (c *snapshotClock) UnmarshalJSON(data []byte) error {
	us, err := strconv.ParseInt(string(data), 10, 64)
	if err != nil {
		return err
	}
	c.value = &us
	return nil
}

type snapshotRequest struct {
	Object string        `json:"object_id"`
	At     snapshotClock `json:"at_us"`
	AsOf   snapshotClock `json:"as_of_us"`
}

type snapshotResponse struct {
	source.Snapshot
	Publication string `json:"publication_id"`
	Dataset     string `json:"dataset"`
	Binding     string `json:"binding_id"`
	Digest      string `json:"binding_digest"`
	Service     string `json:"service"`
	Contract    string `json:"contract"`
	At          *int64 `json:"at_us"`
	AsOf        int64  `json:"as_of_us"`
}

func (d Directory) readSnapshot(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	var input snapshotRequest
	dataset, pub := r.PathValue("dataset"), r.PathValue("publication")
	if !publicationID.MatchString(pub) || !draftCode.MatchString(dataset) || !decode(w, r, &input) || !input.valid() {
		fail(w, r, "invalid snapshot query", 400)
		return
	}
	q := source.SnapshotQuery{ObjectID: input.Object, AtUS: input.At.value, AsOfUS: started.UnixMicro()}
	if input.AsOf.value != nil {
		q.AsOfUS = *input.AsOf.value
	}
	ctx, cancel := context.WithTimeout(r.Context(), budget.Query)
	defer cancel()
	if !d.allowProjectRead(ctx, w, r) {
		return
	}
	reader, binding, err := d.resolveObservation(ctx, r.PathValue("project"), pub, dataset)
	if !bindingFailure(w, r, err) {
		deliverSnapshot(ctx, w, r, q, snapshotResponse{
			Publication: pub, Dataset: dataset, Binding: binding.ID, Digest: binding.Digest,
			Service: binding.Service, Contract: binding.Contract, At: q.AtUS, AsOf: q.AsOfUS,
		}, reader)
	}
}

func (input snapshotRequest) valid() bool {
	return strings.TrimSpace(input.Object) != "" && len(input.Object) <= 512 && (input.At.value != nil || input.AsOf.value == nil)
}

func deliverSnapshot(ctx context.Context, w http.ResponseWriter, r *http.Request, q source.SnapshotQuery, out snapshotResponse, reader source.ObservationReader) {
	snapshots, supported := reader.(source.SnapshotReader)
	if !supported {
		fail(w, r, source.ErrSnapshotUnsupported.Error(), 422)
		return
	}
	snapshot, err := snapshots.ReadSnapshot(ctx, q)
	switch {
	case ctx.Err() != nil || errors.Is(err, context.DeadlineExceeded):
		fail(w, r, "snapshot source timeout", 504)
	case errors.Is(err, source.ErrSnapshotUnsupported) || errors.Is(err, source.ErrSnapshotHistoryUnsupported):
		fail(w, r, err.Error(), 422)
	case writeDrift(w, r, err, 502, "snapshot"):
		return
	case err != nil:
		fail(w, r, "snapshot source failed", 502)
	default:
		out.Snapshot = snapshot
		writeRun(w, 200, out)
	}
}
