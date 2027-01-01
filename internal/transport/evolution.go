package transport

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/DADAFSAF/water/internal/budget"
	"github.com/DADAFSAF/water/internal/task"
)

type evolutionRequest struct {
	Publication string `json:"publication"`
	Definition  string `json:"definition"`
	task.Request
}

func evolutionTask(store reader, apply task.Engine, historySource func() *task.History, runs *task.Runner) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		key, ok := asyncKey(r)
		if !ok || (key != "" && runs == nil) {
			fail(w, r, "invalid async request", http.StatusBadRequest)
			return
		}
		var body struct {
			evolutionRequest
			Initial queryLabel      `json:"initial_state"`
			Source  json.RawMessage `json:"source"`
			Changes json.RawMessage `json:"changes"`
		}
		if !decode(w, r, &body) || len(body.Definition) > 16384 || (body.Publication == "") == (body.Definition == "") {
			fail(w, r, "invalid request", http.StatusBadRequest)
			return
		}
		body.Request.Initial = string(body.Initial)
		scope := r.PathValue("scope")
		var selected *task.History
		if body.Source != nil {
			var name string
			if json.Unmarshal(body.Source, &name) != nil || name == "" || body.Publication == "" || body.Changes != nil {
				fail(w, r, "invalid request", http.StatusBadRequest)
				return
			}
			history := historySource()
			if history == nil {
				codedFailure(w, r, http.StatusServiceUnavailable, "evolution_source_unconfigured", "轨迹数据源未配置或配置无效")
				return
			}
			if history.Client != r.PathValue("client") || (scope != "" && history.Scope != scope) ||
				history.Publication != body.Publication || history.Dataset != name {
				fail(w, r, "forbidden", http.StatusForbidden)
				return
			}
			selected = history
			scope = history.Scope
		} else if body.Changes != nil {
			body.Request.Changes, ok = inlineChanges(body.Changes)
			if !ok {
				fail(w, r, "invalid request", http.StatusBadRequest)
				return
			}
		}
		limit := budget.Query
		if key != "" {
			limit = 5 * time.Second
		}
		ctx, cancel := context.WithTimeout(r.Context(), limit)
		defer cancel()
		q := query{Definition: body.Definition, Publication: body.Publication}
		d, status := q.resolve(ctx, store, scope)
		if status != http.StatusOK {
			fail(w, r, http.StatusText(status), status)
			return
		}
		if !d.HasAxis() {
			fail(w, r, "state axis not declared", 422)
			return
		}
		src := task.Source{History: selected, Scope: scope, Standalone: selected != nil && r.PathValue("scope") == "", Publication: body.Publication, Definition: d}
		if key != "" {
			submitRun(w, r.WithContext(ctx), runs, key, src, body.Request)
			return
		}
		result, problem := task.Run(ctx, src, body.Request, apply)
		if ctx.Err() != nil {
			fail(w, r, "timeout", http.StatusGatewayTimeout)
			return
		}
		if problem != nil && sourceFailure(w, r, problem.Code) {
			return
		}
		writeEvolution(w, result, problem)
	}
}

// Check optional evidence before submitting a run. Once decoded into task.Change,
// null would otherwise look like a live revision with no ordering evidence.
func inlineChanges(raw []byte) ([]task.Change, bool) {
	var rows []struct {
		task.Change
		Retracted queryOption[bool]   `json:"retracted"`
		Scope     queryLabel          `json:"order_scope"`
		Position  queryOption[*int64] `json:"position"`
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if dec.Decode(&rows) != nil || rows == nil {
		return nil, false
	}
	changes := make([]task.Change, len(rows))
	for i, row := range rows {
		if (row.Scope == "") != (row.Position.value == nil) {
			return nil, false
		}
		change := row.Change
		change.Retracted = row.Retracted.value
		change.Scope, change.Position = string(row.Scope), row.Position.value
		changes[i] = change
	}
	return changes, true
}

// Preserve the synchronous 503 contract while identifying unusable source data.
func sourceFailure(w http.ResponseWriter, r *http.Request, code string) bool {
	switch code {
	case "source_unavailable":
		codedFailure(w, r, http.StatusServiceUnavailable, code, "source unavailable")
	case "history_limit_exceeded", "invalid_track_coverage":
		codedFailure(w, r, http.StatusServiceUnavailable, code, "source unavailable: "+code)
	default:
		return false
	}
	return true
}

func writeEvolution(w http.ResponseWriter, result task.Result, problem *task.Problem) {
	w.Header().Set("Content-Type", "application/json")
	if problem != nil {
		status := http.StatusUnprocessableEntity
		if problem.Code == "internal" {
			status = http.StatusInternalServerError
		}
		w.WriteHeader(status)
		if err := json.NewEncoder(w).Encode(problem); err != nil {
			return
		}
		return
	}
	if err := json.NewEncoder(w).Encode(result); err != nil {
		return
	}
}
