package transport

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/DADAFSAF/water/internal/budget"
	"github.com/DADAFSAF/water/internal/catalog"
	"github.com/DADAFSAF/water/internal/core/model"
	"github.com/DADAFSAF/water/internal/source"
)

const snapshotPattern = "POST /v1/projects/{project}/publications/{publication}/snapshots/{dataset}"

type snapshotRequest struct {
	Object string         `json:"object_id"`
	At     optionalMicros `json:"at_us"`
	AsOf   optionalMicros `json:"as_of_us"`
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
	if !publicationID.MatchString(pub) || !catalog.ValidDataset(dataset) || !decode(w, r, &input) || !input.valid() {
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
	b, err := d.publishedSource(ctx, r.PathValue("project"), pub, dataset)
	if queryBindingFailure(ctx, w, r, err) {
		return
	}
	if interfaceFailure(w, r, d.sourceGate(ctx, r.PathValue("project"), b.SourceBinding)) {
		return
	}
	reader, err := d.Sources.Snapshot(r.PathValue("project"), b.SourceBinding, q.AtUS != nil)
	if errors.Is(err, source.ErrSnapshotUnsupported) || errors.Is(err, source.ErrSnapshotHistoryUnsupported) {
		unsupportedOperation(w, r, err)
		return
	}
	if !queryBindingFailure(ctx, w, r, err) {
		deliverSnapshot(ctx, w, r, q, snapshotResponse{Publication: pub, Dataset: dataset, Binding: b.ID, Digest: b.Digest, Service: b.SourceRef, Contract: b.Version, At: q.AtUS, AsOf: q.AsOfUS}, reader)
	}
}

func (input snapshotRequest) valid() bool {
	return model.ValidIdentityText(input.Object) && len(input.Object) <= 512 && (input.At.value != nil || input.AsOf.value == nil)
}

func deliverSnapshot(ctx context.Context, w http.ResponseWriter, r *http.Request, q source.SnapshotQuery, out snapshotResponse, snapshots source.SnapshotReader) {
	snapshot, err := snapshots.ReadSnapshot(ctx, q)
	switch {
	case ctx.Err() != nil || errors.Is(err, context.DeadlineExceeded):
		fail(w, r, "snapshot source timeout", 504)
	case errors.Is(err, source.ErrSnapshotUnsupported) || errors.Is(err, source.ErrSnapshotHistoryUnsupported):
		unsupportedOperation(w, r, err)
	case writeDrift(w, r, err, 502, "snapshot"), toolFailure(w, r, err):
		return
	case err != nil:
		fail(w, r, "snapshot source failed", 502)
	default:
		out.Snapshot = snapshot
		writeRun(w, 200, out)
	}
}
