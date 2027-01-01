package transport

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
)

const operationConfigPath = "/v1/operation-configurations/{operation}/{name}"

type operationConfigStore interface {
	SaveOperationConfig(context.Context, string, string, json.RawMessage) error
	ReadOperationConfig(context.Context, string) (json.RawMessage, error)
}

func operationConfigTarget(operation string) string {
	switch operation {
	case "query":
		return "/v1/queries"
	case "timeline":
		return "/v1/timeline"
	case "evolution":
		return "/v1/tasks/evolution"
	default:
		return ""
	}
}

func registerOperationConfigs(mux *http.ServeMux, keys access, store operationConfigStore) {
	mux.HandleFunc("GET "+operationConfigPath, keys.protect(operationConfig(store, mux, false, false)))
	mux.HandleFunc("POST "+operationConfigPath, keys.protect(operationConfig(store, mux, true, false)))
	mux.HandleFunc("POST "+operationConfigPath+"/execute", keys.protect(operationConfig(store, mux, false, true)))
}

func operationConfig(store operationConfigStore, mux *http.ServeMux, save, execute bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		op, name := r.PathValue("operation"), r.PathValue("name")
		target := operationConfigTarget(op)
		if target == "" || !draftCode.MatchString(name) {
			codedFailure(w, r, 400, "operation_config_invalid", "unknown operation or invalid configuration name")
			return
		}
		if store == nil {
			codedFailure(w, r, 503, "operation_config_unavailable", "operation configuration store unavailable")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), releaseChecks)
		defer cancel()
		key := op + ":" + name
		if save {
			saveOperationConfig(ctx, w, r, store, key)
			return
		}
		raw, err := store.ReadOperationConfig(ctx, key)
		if errors.Is(err, sql.ErrNoRows) {
			codedFailure(w, r, 404, "operation_config_not_found", "operation configuration not found")
			return
		}
		if err != nil {
			catalogFailure(w, r, err)
			return
		}
		if !execute {
			writeRun(w, 200, raw)
			return
		}
		// Invoke the regular endpoint so authorization and input validation stay in one place.
		next := r.Clone(r.Context())
		next.URL.Path, next.URL.RawPath = target, ""
		next.Body = io.NopCloser(bytes.NewReader(raw))
		next.ContentLength = int64(len(raw))
		mux.ServeHTTP(w, next)
	}
}

func saveOperationConfig(ctx context.Context, w http.ResponseWriter, r *http.Request, store operationConfigStore, key string) {
	var fields map[string]json.RawMessage
	if !decode(w, r, &fields) || len(fields) == 0 || fields["project"] != nil || fields["project_id"] != nil {
		codedFailure(w, r, 400, "operation_config_invalid", "configuration must be a non-project JSON object")
		return
	}
	raw, err := json.Marshal(fields)
	if err != nil {
		codedFailure(w, r, 400, "operation_config_invalid", "invalid configuration")
		return
	}
	if err := store.SaveOperationConfig(ctx, key, r.PathValue("client"), raw); err != nil {
		catalogFailure(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
