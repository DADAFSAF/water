package transport

import (
	"context"
	"net/http"
	"strconv"

	"github.com/DADAFSAF/water/internal/catalog"
)

// matchDirectory checks ownership without changing the published query grain.
func (d Directory) matchDirectory(ctx context.Context, w http.ResponseWriter, r *http.Request, filters map[string]string) bool {
	m, ok := filterID(filters, "module_id")
	e, valid := filterID(filters, "endpoint_id")
	if !ok || !valid {
		fail(w, r, "invalid directory filter", 400)
		return false
	}
	if ctx.Err() != nil {
		fail(w, r, "directory filter lookup timeout", http.StatusGatewayTimeout)
		return false
	}
	if m == 0 && e == 0 {
		return true
	}
	if d.Store == nil {
		fail(w, r, "directory unavailable", 503)
		return false
	}
	project := r.PathValue("project")
	var err error
	if e == 0 {
		_, err = d.Store.ReadModule(ctx, project, m)
	} else {
		var owner int64
		owner, err = d.Store.EndpointModule(ctx, project, e)
		if err == nil && m != 0 && owner != m {
			err = catalog.ErrDirectoryNotFound
		}
	}
	if lookupInterrupted(ctx, err) {
		fail(w, r, "directory filter lookup timeout", http.StatusGatewayTimeout)
		return false
	}
	return !directoryFailure(w, r, err)
}

func filterID(filters map[string]string, key string) (int64, bool) {
	raw, present := filters[key]
	if !present {
		return 0, true
	}
	return parseDirectoryID(raw)
}

func parseDirectoryID(raw string) (int64, bool) {
	if raw == "" || raw[0] < '1' || raw[0] > '9' {
		return 0, false
	}
	v, err := strconv.ParseInt(raw, 10, 64)
	return v, err == nil && v > 0
}
