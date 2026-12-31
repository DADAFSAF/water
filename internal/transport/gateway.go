package transport

import (
	"context"
	"net/http"
	"regexp"
	"strings"
)

type gatewayKey struct{}
type gatewayGrant struct {
	client    Client
	directory Directory
}

var gatewayProject = regexp.MustCompile(`^[A-Za-z0-9._-]{1,128}$`)
var gatewayPrincipal = regexp.MustCompile(`^[!-~]{1,128}$`)

// Gateway accepts assertions only on the private listener owned by the session
// gateway. The ordinary HTTP handler never interprets these headers.
func (d Directory) Gateway(next http.Handler, ceiling Client) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, ok := gatewayClient(r.Header, ceiling)
		if !ok || d.ProjectLookup == nil {
			fail(w, r, "forbidden", 403)
			return
		}
		ctx := context.WithValue(r.Context(), gatewayKey{}, gatewayGrant{c, d})
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func gatewayClient(h http.Header, ceiling Client) (Client, bool) {
	for _, key := range []string{"X-Water-Project", "X-Water-Principal", "X-Water-Operations"} {
		if len(h.Values(key)) != 1 {
			return Client{}, false
		}
	}
	c := Client{Name: h.Get("X-Water-Principal"), Scope: h.Get("X-Water-Project")}
	if !gatewayProject.MatchString(c.Scope) || c.Scope == "." || c.Scope == ".." || !gatewayPrincipal.MatchString(c.Name) {
		return Client{}, false
	}
	for _, op := range strings.Split(h.Get("X-Water-Operations"), ",") {
		switch op {
		case "query":
			c.Queries = ceiling.Queries
		case "timeline":
			c.Timeline = ceiling.Timeline
		case "directory":
			c.Directory = ceiling.Directory
		case "evolution":
			c.Evolution = ceiling.Evolution
		default:
			return Client{}, false
		}
	}
	return c, true
}
