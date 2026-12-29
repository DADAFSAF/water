package transport

import (
	"context"
	"crypto/sha256"
	"encoding/json"

	"errors"
	"net/http"
	"strings"

	"github.com/DADAFSAF/water/internal/jsoncheck"
)

// Client binds a service credential to a publication scope and allowed operations.
type Client struct {
	Name      string
	Token     string
	Scope     string
	Queries   bool
	Timeline  bool
	Evolution bool
	Directory bool
}

// Clients accepts either one legacy credential or an explicit JSON array.
func Clients(raw, scope, token string) ([]Client, error) {
	if raw == "" {
		return validate([]Client{{Name: "default", Token: token, Scope: scope, Queries: true, Timeline: true}})
	}
	var clients []Client
	if scope != "" || token != "" || !jsoncheck.Decode([]byte(raw), &clients, jsoncheck.NonNull) || len(clients) == 0 {
		return nil, errors.New("invalid WATER_CLIENTS or mixed credential modes")
	}
	return validate(clients)
}
func validate(clients []Client) ([]Client, error) {
	names, tokens := map[string]bool{}, map[string]bool{}
	for _, c := range clients {
		if strings.TrimSpace(c.Name) == "" || strings.TrimSpace(c.Scope) == "" || (!c.Queries && !c.Timeline && !c.Evolution && !c.Directory) {
			return nil, errors.New("missing client name, scope or permission")
		}
		if len(c.Token) < 32 || strings.ContainsAny(c.Token, " \t\r\n") || names[c.Name] || tokens[c.Token] {
			return nil, errors.New("invalid or duplicate client credential")
		}
		names[c.Name], tokens[c.Token] = true, true
	}
	return clients, nil
}

type access map[[32]byte]Client

func credentials(clients []Client) access {
	keys := access{}
	for _, c := range clients {
		if c.Token == "" {
			continue
		}
		key := sha256.Sum256([]byte("Bearer " + c.Token))
		c.Token = ""
		keys[key] = c
	}
	return keys
}

func (keys access) protect(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		c, ok := keys[sha256.Sum256([]byte(r.Header.Get("Authorization")))]
		if !ok || len(r.Header.Values("Authorization")) != 1 {
			fail(w, r, "unauthorized", http.StatusUnauthorized)
			return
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
		if !allowed {
			fail(w, r, "forbidden", http.StatusForbidden)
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
