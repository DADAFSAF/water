package transport

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/DADAFSAF/water/internal/catalog"
)

const elapsedPublicationsPattern = "GET /v1/projects/{project}/elapsed-publications"

func (d Directory) listElapsedPublications(w http.ResponseWriter, r *http.Request) {
	before, limit, ok := publicationPagination(r.URL.RawQuery)
	if !ok {
		fail(w, r, "invalid publication page", 400)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	if !d.allowProjectRead(ctx, w, r) {
		return
	}
	rows, err := d.Bindings.ListElapsedPublications(ctx, r.PathValue("project"), before, limit+1)
	if bindingFailure(w, r, err) {
		return
	}
	next := ""
	if len(rows) > limit {
		rows = rows[:limit]
		next = rows[limit-1].ID
	}
	writeRun(w, 200, struct {
		Items []catalog.ElapsedPublication `json:"items"`
		Next  string                       `json:"next_before,omitempty"`
	}{rows, next})
}

func publicationPagination(raw string) (string, int, bool) {
	values, err := url.ParseQuery(raw)
	if err != nil {
		return "", 0, false
	}
	before := ""
	limit := 30
	for key, val := range values {
		if len(val) != 1 {
			return "", 0, false
		}
		switch key {
		case "before":
			if !publicationID.MatchString(val[0]) {
				return "", 0, false
			}
			before = val[0]
		case "limit":
			limit, err = strconv.Atoi(val[0])
			if err != nil || limit < 1 || limit > 100 {
				return "", 0, false
			}
		default:
			return "", 0, false
		}
	}
	return before, limit, true
}
