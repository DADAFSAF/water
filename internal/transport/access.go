package transport

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/DADAFSAF/water/internal/jsoncheck"
)

// Client binds a service identity to a publication scope and allowed operations.
type Client struct {
	Name      string
	Scope     string
	Queries   bool
	Timeline  bool
	Evolution bool
	Directory bool
}

// Clients binds one local service identity to the configured publication scope.
func Clients(raw, scope string) ([]Client, error) {
	if strings.TrimSpace(scope) == "" || scope != strings.TrimSpace(scope) {
		return nil, errors.New("require WATER_SCOPE")
	}
	return newClients(raw, scope)
}

// LocalClients grants operations to the trusted loopback entry without binding a project.
func LocalClients(raw string) ([]Client, error) {
	return newClients(raw, "")
}

func newClients(raw, scope string) ([]Client, error) {
	c := Client{Name: "default", Scope: scope, Queries: true, Timeline: true}
	if raw != "" {
		var permissions struct{ Queries, Timeline, Directory, Evolution bool }
		if !jsoncheck.Decode([]byte(raw), &permissions, jsoncheck.NonNull) {
			return nil, errors.New("invalid WATER_PERMISSIONS")
		}
		c.Queries, c.Timeline, c.Directory, c.Evolution = permissions.Queries, permissions.Timeline, permissions.Directory, permissions.Evolution
	}
	if !c.Queries && !c.Timeline && !c.Directory && !c.Evolution {
		return nil, errors.New("empty WATER_PERMISSIONS")
	}
	return []Client{c}, nil
}

type access map[string]Client
type clientKey struct{}

// WithClient selects a grant for trusted in-process integrations only.
// Never derive the name from an HTTP header or URL.
func WithClient(r *http.Request, name string) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), clientKey{}, name))
}

func grants(clients []Client) access {
	m := make(access, len(clients))
	for _, c := range clients {
		if _, ok := m[c.Name]; ok {
			return nil
		}
		m[c.Name] = c
	}
	return m
}

func (keys access) protect(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		name, selected := r.Context().Value(clientKey{}).(string)
		if !selected && len(keys) == 1 {
			for id := range keys {
				name = id
			}
		}
		c, ok := keys[name]
		if !ok || (!selected && len(keys) != 1) {
			fail(w, r, "forbidden", http.StatusForbidden)
			return
		}
		grant, dynamic := r.Context().Value(gatewayKey{}).(gatewayGrant)
		if dynamic {
			c = grant.client
		}
		if !dynamic && c.Scope == "" && r.PathValue("project") != "" {
			project := r.PathValue("project")
			if !gatewayProject.MatchString(project) || project == "." || project == ".." {
				fail(w, r, "invalid project", http.StatusBadRequest)
				return
			}
			c.Scope = project
		}
		allowed := (r.Pattern == "POST /v1/queries" || r.Pattern == memberSumPattern || r.Pattern == propertyPattern) && c.Queries || r.Pattern == "POST /v1/timeline" && c.Timeline ||
			(r.Pattern == "POST /v1/tasks/evolution" || r.Pattern == "GET /v1/runs/{id}" || r.Pattern == "POST /v1/runs/{id}/cancel") && c.Evolution
		if strings.HasPrefix(r.Pattern, "GET /v1/projects/") || strings.HasPrefix(r.Pattern, "POST /v1/projects/") ||
			strings.HasPrefix(r.Pattern, "PATCH /v1/projects/") {
			allowed = c.Directory && c.Scope == r.PathValue("project")
		}
		if r.Pattern == analysisPattern || r.Pattern == publishedMembersPattern || r.Pattern == snapshotPattern || r.Pattern == boundObservationsPattern || r.Pattern == elapsedPattern || r.Pattern == currentElapsedPattern || r.Pattern == elapsedPublicationsPattern || r.Pattern == boundCountPattern || r.Pattern == currentCountPattern || r.Pattern == trendPattern || r.Pattern == currentCountDetailsPattern || r.Pattern == currentObservationsPattern || r.Pattern == readTemplatePattern {
			allowed = c.Queries && c.Scope == r.PathValue("project")
		}
		if r.Pattern == publishedCapabilitiesPattern {
			allowed = (c.Queries || c.Directory) && c.Scope == r.PathValue("project")
		}
		if r.Pattern == elapsedPreviewPattern || r.Pattern == observationPreviewPattern {
			allowed = c.Queries && c.Directory && c.Scope == r.PathValue("project")
		}
		switch r.Pattern {
		case "GET " + operationConfigPath, "POST " + operationConfigPath:
			allowed = c.Directory && c.Scope == ""
		case "POST " + operationConfigPath + "/execute":
			allowed = c.Scope == "" && (r.PathValue("operation") == "query" && c.Queries ||
				r.PathValue("operation") == "timeline" && c.Timeline || r.PathValue("operation") == "evolution" && c.Evolution)
		}
		if !allowed {
			fail(w, r, "forbidden", http.StatusForbidden)
			return
		}
		if dynamic && !grant.directory.requireProject(r.Context(), w, r, c.Scope) {
			return
		}
		if r.Pattern == analysisPattern && c.Timeline {
			r.SetPathValue("timeline_grant", "yes")
		}
		r.SetPathValue("scope", c.Scope)
		r.SetPathValue("client", c.Name)
		next(w, r)
	}
}

func fail(w http.ResponseWriter, r *http.Request, message string, status int) {
	code := strings.ToLower(strings.ReplaceAll(http.StatusText(status), " ", "_"))
	respondFailure(w, r, status, code, message, message)
}

func codedFailure(w http.ResponseWriter, r *http.Request, status int, code, message string) {
	respondFailure(w, r, status, code, message, message)
}

func catalogFailure(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, context.DeadlineExceeded), errors.Is(r.Context().Err(), context.DeadlineExceeded):
		codedFailure(w, r, 504, "catalog_query_timeout", "catalog operation timed out")
	case errors.Is(err, context.Canceled), errors.Is(r.Context().Err(), context.Canceled):
		codedFailure(w, r, 504, "catalog_query_canceled", "catalog operation interrupted")
	default:
		codedFailure(w, r, 503, "catalog_unavailable", "source catalog unavailable")
	}
}

func respondFailure(w http.ResponseWriter, r *http.Request, status int, code, message, plain string) {
	w.Header().Add("Vary", "Accept")
	if r.Header.Get("Accept") != "application/json" {
		http.Error(w, plain, status)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(map[string]any{"code": code, "message": message, "status": status}); err != nil {
		return
	}
}
