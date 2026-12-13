package transport

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
)

// Client binds a service credential to a publication scope and allowed operations.
type Client struct {
	Name     string
	Token    string
	Scope    string
	Queries  bool
	Timeline bool
}

// Clients accepts either one legacy credential or an explicit JSON array.
func Clients(raw, scope, token string) ([]Client, error) {
	if raw == "" {
		return validate([]Client{{"default", token, scope, true, true}})
	}
	var clients []Client
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.DisallowUnknownFields()
	if scope != "" || token != "" || !json.Valid([]byte(raw)) || dec.Decode(&clients) != nil || len(clients) == 0 {
		return nil, errors.New("invalid WATER_CLIENTS or mixed credential modes")
	}
	return validate(clients)
}
func validate(clients []Client) ([]Client, error) {
	names, tokens := map[string]bool{}, map[string]bool{}
	for _, c := range clients {
		if strings.TrimSpace(c.Name) == "" || strings.TrimSpace(c.Scope) == "" || (!c.Queries && !c.Timeline) {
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
		allowed := r.Pattern == "POST /v1/queries" && c.Queries || r.Pattern == "POST /v1/timeline" && c.Timeline
		if !allowed {
			fail(w, r, "forbidden", http.StatusForbidden)
			return
		}
		r.SetPathValue("scope", c.Scope)
		next(w, r)
	}
}

func fail(w http.ResponseWriter, r *http.Request, message string, status int) {
	w.Header().Add("Vary", "Accept")
	if r.Header.Get("Accept") != "application/json" {
		http.Error(w, message, status)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	code := strings.ToLower(strings.ReplaceAll(http.StatusText(status), " ", "_"))
	if err := json.NewEncoder(w).Encode(map[string]any{"code": code, "message": message, "status": status}); err != nil {
		return
	}
}
