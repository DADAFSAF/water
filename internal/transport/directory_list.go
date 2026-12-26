package transport

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/DADAFSAF/water/internal/catalog"
	"github.com/DADAFSAF/water/internal/core/semantic"
)

type moduleView struct {
	ID      string `json:"id"`
	Project string `json:"project_id"`
	moduleFields
}

type endpointView struct {
	TypePublication string              `json:"type_publication_id,omitempty"`
	Attributes      semantic.Attributes `json:"attributes,omitempty"`

	ID     string `json:"id"`
	Module string `json:"module_id"`
	endpointFields
}

func moduleResponse(m catalog.Module) moduleView {
	return moduleView{strconv.FormatInt(m.ID, 10), m.ProjectID, fields(m.Name, m.Period)}
}

func endpointResponse(e catalog.Endpoint) endpointView {
	return endpointView{ID: strconv.FormatInt(e.ID, 10), Module: strconv.FormatInt(e.ModuleID, 10),
		TypePublication: e.TypePublication, Attributes: e.Attributes,
		endpointFields: endpointFields{fields(e.Name, e.Period), e.Description, e.Method, e.Path}}
}

func (d Directory) list(endpoint bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		after, limit, ok := directoryPagination(r.URL.RawQuery)
		var module int64
		if endpoint && ok {
			module, ok = directoryID(r, "module")
		}
		if !ok {
			fail(w, r, "invalid directory page", http.StatusBadRequest)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		if !d.allowProjectRead(ctx, w, r) {
			return
		}
		project := r.PathValue("project")
		if endpoint {
			rows, err := d.Store.ListEndpoints(ctx, project, module, after, limit+1)
			if !directoryFailure(w, r, err) {
				writeRun(w, 200, makeDirectoryPage(rows, limit, endpointResponse, func(v endpointView) string { return v.ID }))
			}
			return
		}
		rows, err := d.Store.ListModules(ctx, project, after, limit+1)
		if !directoryFailure(w, r, err) {
			writeRun(w, 200, makeDirectoryPage(rows, limit, moduleResponse, func(v moduleView) string { return v.ID }))
		}
	}
}

func directoryPagination(raw string) (int64, int, bool) {
	values, err := url.ParseQuery(raw)
	if err != nil {
		return 0, 0, false
	}
	var after int64
	limit := 50
	for key, val := range values {
		if len(val) != 1 {
			return 0, 0, false
		}
		switch key {
		case "after_id":
			id, ok := parseDirectoryID(val[0])
			if !ok {
				return 0, 0, false
			}
			after = id
		case "limit":
			n, err := strconv.Atoi(val[0])
			if err != nil || n < 1 || n > 100 {
				return 0, 0, false
			}
			limit = n
		default:
			return 0, 0, false
		}
	}
	return after, limit, true
}

type directoryPage[T any] struct {
	Items []T    `json:"items"`
	Next  string `json:"next_after_id,omitempty"`
}

func makeDirectoryPage[T, V any](rows []T, limit int, convert func(T) V, id func(V) string) directoryPage[V] {
	visible := min(len(rows), limit)
	page := directoryPage[V]{Items: make([]V, visible)}
	for i, row := range rows[:visible] {
		page.Items[i] = convert(row)
	}
	if len(rows) > limit {
		page.Next = id(page.Items[visible-1])
	}
	return page
}
