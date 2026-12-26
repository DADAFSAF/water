package transport

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/DADAFSAF/water/internal/task"
)

// RunAccess is also called at dispatch and retrieval, after request authentication.
func RunAccess(store reader, clients []Client, history *task.History) task.Authorize {
	type owner struct{ client, scope string }
	allowed := make(map[owner]bool)
	for _, c := range clients {
		allowed[owner{c.Name, c.Scope}] = c.Evolution
	}
	return func(ctx context.Context, g task.Grant) bool {
		if !allowed[owner{g.Client, g.Scope}] {
			return false
		}
		if g.Publication != "" {
			if store == nil {
				return false
			}
			if _, err := store.Read(ctx, g.Scope, g.Publication); err != nil {
				return false
			}
		}
		if g.Dataset == "" {
			return g.BindingDigest == ""
		}
		return history != nil && history.Client == g.Client && history.Scope == g.Scope &&
			history.Publication == g.Publication && history.Dataset == g.Dataset &&
			history.BindingDigest == g.BindingDigest && history.CheckAccess != nil && history.CheckAccess(ctx)
	}
}

func asyncKey(r *http.Request) (string, bool) {
	prefer, keys := r.Header.Values("Prefer"), r.Header.Values("Idempotency-Key")
	if len(prefer) == 0 && len(keys) == 0 {
		return "", true
	}
	if len(prefer) != 1 || !strings.EqualFold(prefer[0], "respond-async") || len(keys) != 1 || len(keys[0]) == 0 || len(keys[0]) > 256 {
		return "", false
	}
	for _, ch := range keys[0] {
		if ch < 33 || ch > 126 || ch == ',' {
			return "", false
		}
	}
	return keys[0], true
}

func submitRun(w http.ResponseWriter, r *http.Request, runs *task.Runner, key string, src task.Source, in task.Request) {
	id, err := runs.Submit(r.Context(), r.PathValue("client"), key, src, in)
	switch {
	case err == nil:
		w.Header().Set("Location", "/v1/runs/"+id)
		w.Header().Set("Preference-Applied", "respond-async")
		writeRun(w, http.StatusAccepted, map[string]string{"run_id": id})
	case errors.Is(r.Context().Err(), context.DeadlineExceeded):
		fail(w, r, "run admission timeout", http.StatusGatewayTimeout)
	case errors.Is(err, task.ErrKeyConflict):
		fail(w, r, "request key conflict", http.StatusConflict)
	case errors.Is(err, task.ErrCapacity):
		fail(w, r, "run capacity reached", http.StatusTooManyRequests)
	case errors.Is(err, task.ErrRequest):
		fail(w, r, "invalid run input", http.StatusBadRequest)
	default:
		fail(w, r, "run unavailable", http.StatusForbidden)
	}
}

type runResponse struct {
	ID      string        `json:"run_id"`
	State   task.Status   `json:"state"`
	Result  *task.Result  `json:"result,omitempty"`
	Problem *task.Problem `json:"problem,omitempty"`
}

func runStatus(runs *task.Runner, cancel bool) http.HandlerFunc {
	lookup := runs.Lookup
	if cancel {
		lookup = runs.Cancel
	}
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, stop := context.WithTimeout(r.Context(), 5*time.Second)
		defer stop()
		id := r.PathValue("id")
		snapshot, err := lookup(ctx, r.PathValue("client"), r.PathValue("scope"), id)
		if err != nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
			fail(w, r, "run access timeout", http.StatusGatewayTimeout)
			return
		}
		if err != nil {
			fail(w, r, "run unavailable", http.StatusNotFound)
			return
		}
		writeRun(w, http.StatusOK, runResponse{id, snapshot.State, snapshot.Result, snapshot.Problem})
	}
}

func writeRun(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		return
	}
}
