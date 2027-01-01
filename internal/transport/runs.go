package transport

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/DADAFSAF/water/internal/task"
)

// RunAccess is also called at dispatch and retrieval, after request authentication.
func RunAccess(store reader, clients []Client, history *task.History) task.Authorize {
	return runAccess(store, clients, func() *task.History { return history }, nil)
}

// ProjectRunAccess checks registration again when queued work is dispatched.
// Lookup and cancellation additionally require the original client and scope.
func (d Directory) ProjectRunAccess(store reader, history *task.History) task.Authorize {
	if d.ProjectExists == nil || d.ProjectLookup == nil {
		return func(context.Context, task.Grant) error { return task.ErrUnavailable }
	}
	return runAccess(store, nil, func() *task.History { return history }, d.projectIdentity)
}

// DeferredRunAccess resolves configured history only for a run that references it.
func (d Directory) DeferredRunAccess(store reader, clients []Client, dynamic bool) task.Authorize {
	if !dynamic {
		return runAccess(store, clients, d.EvolutionHistory, nil)
	}
	if d.ProjectExists == nil || d.ProjectLookup == nil {
		return func(context.Context, task.Grant) error { return task.ErrUnavailable }
	}
	return runAccess(store, nil, d.EvolutionHistory, d.projectIdentity)
}

func runAccess(store reader, clients []Client, historySource func() *task.History, exists func(context.Context, string) (bool, error)) task.Authorize {
	type owner struct{ client, scope string }
	allowed := make(map[owner]bool)
	for _, c := range clients {
		allowed[owner{c.Name, c.Scope}] = c.Evolution
	}
	return func(ctx context.Context, g task.Grant) error {
		if g.Standalone {
			if exists != nil || g.Dataset == "" || !allowed[owner{g.Client, ""}] {
				return task.ErrUnavailable
			}
		} else if exists != nil {
			ok, err := exists(ctx, g.Scope)
			if err != nil {
				return err
			}
			if !ok || g.Client == "" {
				return task.ErrUnavailable
			}
		} else if !allowed[owner{g.Client, g.Scope}] {
			return task.ErrUnavailable
		}
		if g.Publication != "" {
			if err := checkRunPublication(ctx, store, g); err != nil {
				return err
			}
		}
		if g.Dataset == "" && g.BindingDigest == "" {
			return nil
		}
		var history *task.History
		if historySource != nil && g.Dataset != "" {
			history = historySource()
		}
		if g.Dataset == "" || history == nil || history.Client != g.Client || history.Scope != g.Scope ||
			history.Publication != g.Publication || history.Dataset != g.Dataset ||
			history.BindingDigest != g.BindingDigest || history.CheckAccess == nil {
			return task.ErrUnavailable
		}
		return history.CheckAccess(ctx)
	}
}

func checkRunPublication(ctx context.Context, store reader, g task.Grant) error {
	if store == nil {
		return task.ErrUnavailable
	}
	_, err := store.Read(ctx, g.Scope, g.Publication)
	if errors.Is(err, sql.ErrNoRows) {
		return task.ErrUnavailable
	}
	return err
}

func runAccessFailure(w http.ResponseWriter, r *http.Request, err error) {
	if lookupInterrupted(r.Context(), err) {
		respondFailure(w, r, 504, "run_access_timeout", "run access timeout", "run access timeout")
		return
	}
	const message = "run access check unavailable, retry with the original key or run ID"
	respondFailure(w, r, 503, "run_access_unavailable", message, message)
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
	case lookupInterrupted(r.Context(), err):
		runAccessFailure(w, r, err)
	case errors.Is(err, task.ErrKeyConflict):
		fail(w, r, "request key conflict", http.StatusConflict)
	case errors.Is(err, task.ErrCapacity):
		fail(w, r, "run capacity reached", http.StatusTooManyRequests)
	case errors.Is(err, task.ErrRequest):
		fail(w, r, "invalid run input", http.StatusBadRequest)
	case errors.Is(err, task.ErrUnavailable):
		fail(w, r, "run unavailable", http.StatusForbidden)
	default:
		runAccessFailure(w, r, err)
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
		if err != nil && (lookupInterrupted(ctx, err) || !errors.Is(err, task.ErrUnavailable)) {
			runAccessFailure(w, r.WithContext(ctx), err)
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
