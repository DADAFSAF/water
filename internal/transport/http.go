// Package transport exposes read-only lifecycle observations.
package transport

import (
	"context"
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"time"

	"github.com/DADAFSAF/water/internal/core/observation"
	"github.com/DADAFSAF/water/internal/core/semantic"
	"github.com/DADAFSAF/water/internal/core/timeline"
)

var publicationID = regexp.MustCompile("^[a-fA-F0-9]{8}(-[a-fA-F0-9]{4}){3}-[a-fA-F0-9]{12}$")

type reader interface {
	Read(context.Context, string, string) (semantic.Definition, error)
}

type query struct {
	Publication string
	Definition  string
	Values      []string
	Events      []observation.Event
	Coverage    observation.Coverage
	At          time.Time
}

// Handler restricts publication reads to a server-configured scope.
func Handler(store reader, ready func(context.Context) error, scope, token string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		if ready(ctx) != nil {
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("POST /v1/timeline", func(w http.ResponseWriter, r *http.Request) {
		if token == "" || subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+token)) != 1 {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		var q query
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
		dec.DisallowUnknownFields()
		if dec.Decode(&q) != nil || dec.Decode(new(any)) != io.EOF || len(q.Definition) > 16384 || (q.Publication == "") == (q.Definition == "") {
			http.Error(w, "invalid request", http.StatusBadRequest)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		d, status := q.resolve(ctx, store, scope)
		if status != http.StatusOK {
			http.Error(w, http.StatusText(status), status)
			return
		}
		h, err := timeline.BuildFor(d, q.Values, q.Events, q.Coverage, q.At)
		if err != nil {
			http.Error(w, "invalid observations", http.StatusUnprocessableEntity)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		if err := json.NewEncoder(w).Encode(h); err != nil {
			return
		}
	})
	return mux
}

func (q query) resolve(ctx context.Context, store reader, scope string) (semantic.Definition, int) {
	if q.Publication == "" {

		d, err := semantic.Parse([]byte(q.Definition))
		if err != nil {
			return d, http.StatusUnprocessableEntity
		}
		return d, http.StatusOK
	}
	if !publicationID.MatchString(q.Publication) {
		return semantic.Definition{}, http.StatusBadRequest
	}
	d, err := store.Read(ctx, scope, q.Publication)
	if errors.Is(err, sql.ErrNoRows) {
		return d, http.StatusNotFound
	}
	if err != nil {
		return d, http.StatusServiceUnavailable
	}
	return d, http.StatusOK
}
