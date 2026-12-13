// Package transport exposes read-only lifecycle observations.
package transport

import (
	"context"

	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"time"

	"github.com/DADAFSAF/water/internal/core/model"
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
	return Routes(store, ready, []Client{{"default", token, scope, true, true}})
}

// Routes serves the API for clients validated at startup.
func Routes(store reader, ready func(context.Context) error, clients []Client) http.Handler {
	keys := credentials(clients)
	mux := http.NewServeMux()
	documentation(mux)
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		if ready(ctx) != nil {
			fail(w, r, "unavailable", http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
	})
	mux.Handle("POST /v1/queries", keys.protect(observations))
	mux.Handle("POST /v1/timeline", keys.protect(func(w http.ResponseWriter, r *http.Request) {
		var q query
		if !decode(w, r, &q) || len(q.Definition) > 16384 || (q.Publication == "") == (q.Definition == "") {
			fail(w, r, "invalid request", http.StatusBadRequest)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		d, status := q.resolve(ctx, store, r.PathValue("scope"))
		if status != http.StatusOK {
			fail(w, r, http.StatusText(status), status)
			return
		}
		h, err := timeline.BuildFor(d, q.Values, q.Events, q.Coverage, q.At)
		if err != nil {
			fail(w, r, "invalid observations", http.StatusUnprocessableEntity)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		if err := json.NewEncoder(w).Encode(h); err != nil {
			return
		}
	}))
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

func decode(w http.ResponseWriter, r *http.Request, dst any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	dec.DisallowUnknownFields()
	return dec.Decode(dst) == nil && dec.Decode(new(any)) == io.EOF
}

func observations(w http.ResponseWriter, r *http.Request) {
	var q struct {
		Mode    string
		Subject model.ObjectRef
		At      time.Time `json:"as_of"`
		Facts   []observation.Fact
	}
	if !decode(w, r, &q) || q.Mode != "observations" || q.Facts == nil {
		fail(w, r, "invalid request", http.StatusBadRequest)
		return
	}
	facts, err := observation.AsOf(q.Subject, q.At, q.Facts)
	if err != nil {
		fail(w, r, "invalid observations", http.StatusUnprocessableEntity)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(map[string]any{"subject": q.Subject, "as_of": q.At, "facts": facts, "origin": "caller"}); err != nil {
		return
	}
}
