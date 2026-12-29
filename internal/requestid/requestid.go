// Package requestid correlates downstream reads with one Water HTTP request.
package requestid

import (
	"context"
	"crypto/rand"
	"net/http"
)

type key struct{}

// Start generates a trusted identifier without adopting inbound headers.
func Start(r *http.Request, w http.ResponseWriter) *http.Request {
	id := rand.Text()
	w.Header().Set("X-Request-ID", id)
	return r.WithContext(context.WithValue(r.Context(), key{}, id))
}

// From returns the Water ID or an empty string outside an HTTP request.
func From(ctx context.Context) string {
	id, _ := ctx.Value(key{}).(string)
	return id
}

// Attach copies only Water's generated ID to a downstream request.
func Attach(req *http.Request) {
	if id := From(req.Context()); id != "" {
		req.Header.Set("X-Request-ID", id)
	}
}
