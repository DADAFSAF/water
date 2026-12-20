package transport

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"github.com/DADAFSAF/water/internal/catalog"
)

// A missing filter means no restriction. An explicit empty or null ID must
// never turn a scoped request into a project-wide query.
type directoryFilter string

// UnmarshalJSON accepts only a nonempty string for a supplied directory ID.
func (id *directoryFilter) UnmarshalJSON(data []byte) error {
	var raw string
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	if raw == "" {
		return errors.New("empty directory filter")
	}
	*id = directoryFilter(raw)
	return nil
}

// matchDirectory checks ownership without changing the published query grain.
func (d Directory) matchDirectory(ctx context.Context, w http.ResponseWriter, r *http.Request, filters map[string]string) bool {
	m, ok := filterID(filters, "module_id")
	e, valid := filterID(filters, "endpoint_id")
	if !ok || !valid {
		fail(w, r, "invalid directory filter", 400)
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
	if e == 0 {
		_, err := d.Store.ReadModule(ctx, project, m)
		return !directoryFailure(w, r, err)
	}
	owner, err := d.Store.EndpointModule(ctx, project, e)
	if err == nil && m != 0 && owner != m {
		err = catalog.ErrDirectoryNotFound
	}
	return !directoryFailure(w, r, err)
}

func filterID(filters map[string]string, key string) (int64, bool) {
	raw, present := filters[key]
	if !present {
		return 0, true
	}
	if raw == "" || raw[0] < '1' || raw[0] > '9' {
		return 0, false
	}
	v, err := strconv.ParseInt(raw, 10, 64)
	return v, err == nil && v > 0
}
