package transport

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/DADAFSAF/water/internal/catalog"
)

type readTarget struct {
	project, definition, publication string
}

func targetFor(r *http.Request) readTarget {
	return readTarget{project: r.PathValue("project"), definition: r.PathValue("definition"), publication: r.PathValue("publication")}
}

func (t readTarget) valid() bool {
	if t.definition != "" {
		return publicationID.MatchString(t.definition)
	}
	return publicationID.MatchString(t.publication)
}

// Standalone readers use their scoped bindings when no Infra registry is configured.
func (d Directory) allowProjectRead(ctx context.Context, w http.ResponseWriter, r *http.Request) bool {
	return d.ProjectExists == nil || d.requireProject(ctx, w, r, r.PathValue("project"))
}

func (d Directory) pinRead(ctx context.Context, w http.ResponseWriter, r *http.Request, t readTarget, started time.Time) (string, bool) {
	if !d.allowProjectRead(ctx, w, r) {
		return "", false
	}
	if t.definition == "" {
		return t.publication, true
	}
	pub, err := d.Bindings.ActivePublication(ctx, t.project, t.definition, started)
	if errors.Is(err, context.DeadlineExceeded) || (err == nil && ctx.Err() != nil) {
		fail(w, r, "active publication lookup timeout", http.StatusGatewayTimeout)
		return "", false
	}
	if errors.Is(err, catalog.ErrNoActivePublication) {
		fail(w, r, "definition has no active publication", 404)
		return "", false
	}
	return pub, !bindingFailure(w, r, err)
}

// Query reads share the same budget across publication selection and binding
// resolution. A late binding must not start a business read.
func queryBindingFailure(ctx context.Context, w http.ResponseWriter, r *http.Request, err error) bool {
	if ctx.Err() != nil || errors.Is(err, context.DeadlineExceeded) {
		fail(w, r, "source binding lookup timeout", http.StatusGatewayTimeout)
		return true
	}
	return bindingFailure(w, r, err)
}
