package transport

import (
	"context"
	"net/http"
	"time"

	"github.com/DADAFSAF/water/internal/catalog"
)

type importRequest struct {
	Apply queryOption[bool]      `json:"apply"`
	From  *int64                 `json:"active_from_us"`
	To    optionalMicros         `json:"active_to_us,omitempty"`
	Items []catalog.EndpointSpec `json:"items"`
}

func (d Directory) importEndpoints(w http.ResponseWriter, r *http.Request) {
	var input importRequest
	module, ok := directoryID(r, "module")
	if !ok || !decode(w, r, &input) || input.From == nil || input.To.value != nil && *input.To.value <= *input.From {
		fail(w, r, "invalid import input", 400)
		return
	}
	period := moduleFields{From: input.From, To: input.To.value}.period()
	batch := catalog.EndpointBatch{Project: r.PathValue("project"), Module: module, Period: period, Apply: input.Apply.value, Items: input.Items}
	if err := batch.Validate(); err != nil {
		fail(w, r, err.Error(), 400)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	if !d.requireProject(ctx, w, r, batch.Project) {
		return
	}
	items, err := d.Store.ImportEndpoints(ctx, batch)
	if directoryFailure(w, r, err) {
		return
	}
	conflicts := 0
	for _, item := range items {
		if item.Status == "conflict" {
			conflicts++
		}
	}
	if input.Apply.value && conflicts > 0 {
		writeRun(w, 409, map[string]any{"code": "conflict", "status": 409, "message": "endpoint conflict, no writes", "items": items, "conflicts": conflicts, "applied": false})
		return
	}
	writeRun(w, 200, map[string]any{"items": items, "conflicts": conflicts, "applied": input.Apply.value})
}
