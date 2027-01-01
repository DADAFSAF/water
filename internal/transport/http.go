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

	"github.com/DADAFSAF/water/internal/budget"
	"github.com/DADAFSAF/water/internal/core/model"
	"github.com/DADAFSAF/water/internal/core/observation"
	"github.com/DADAFSAF/water/internal/core/semantic"
	"github.com/DADAFSAF/water/internal/core/timeline"
	"github.com/DADAFSAF/water/internal/jsoncheck"
	"github.com/DADAFSAF/water/internal/requestid"
	"github.com/DADAFSAF/water/internal/source"
	"github.com/DADAFSAF/water/internal/task"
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
	AsOfUS      json.RawMessage `json:"as_of_us,omitempty"`
}

// Handler restricts publication reads to a server-configured scope.
func Handler(store reader, ready func(context.Context) error, scope string) http.Handler {
	return Routes(store, ready, []Client{{Name: "default", Scope: scope, Queries: true, Timeline: true}})
}

// Routes serves the API for clients validated at startup.
func Routes(store reader, ready func(context.Context) error, clients []Client) http.Handler {
	return TaskRoutes(store, ready, clients, nil)
}

// TaskRoutes adds the separately authorized evolution task when an engine is configured.
func TaskRoutes(store reader, ready func(context.Context) error, clients []Client, apply task.Engine) http.Handler {
	return TaskRoutesWithHistory(store, ready, clients, apply, nil)
}

// TaskRoutesWithHistory enables a server-bound source without extending legacy grants.
func TaskRoutesWithHistory(store reader, ready func(context.Context) error, clients []Client, apply task.Engine, history *task.History) http.Handler {
	return RunRoutes(store, ready, clients, apply, history, nil)
}

// RunRoutes adds opt-in asynchronous evolution to the synchronous handlers.
func RunRoutes(store reader, ready func(context.Context) error, clients []Client, apply task.Engine, history *task.History, runs *task.Runner) http.Handler {
	return (Directory{}).Routes(store, ready, clients, apply, history, runs)
}

// Routes adds configured directory operations.
func (directory Directory) Routes(store reader, ready func(context.Context) error, clients []Client, apply task.Engine, history *task.History, runs *task.Runner) http.Handler {
	if directory.Sources == nil {
		if err := directory.ConfigureSources(); err != nil {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fail(w, r, "invalid source registry", 503) })
		}
	}
	keys := grants(clients)
	mux := http.NewServeMux()
	documentation(mux)
	configs, _ := store.(operationConfigStore)
	registerOperationConfigs(mux, keys, configs)
	directory.register(mux, keys)
	// A restart may remove a source registration while its publication still exists.
	// Resolve each binding after authorization so reads retain their failure contract.
	if directory.Bindings != nil {
		mux.HandleFunc(elapsedPublicationsPattern, keys.protect(directory.listElapsedPublications))
		mux.HandleFunc(analysisPattern, keys.protect(directory.analyze(store)))
		mux.HandleFunc(boundObservationsPattern, keys.protect(directory.readBoundObservations))
		mux.HandleFunc(snapshotPattern, keys.protect(directory.readSnapshot))
		mux.HandleFunc(currentObservationsPattern, keys.protect(directory.readBoundObservations))
		mux.HandleFunc(publishedMembersPattern, keys.protect(directory.readPublishedMembers))
		mux.HandleFunc(elapsedPattern, keys.protect(directory.measureElapsed))
		mux.HandleFunc(currentElapsedPattern, keys.protect(directory.measureElapsed))
		mux.HandleFunc(candidateCapabilitiesPattern, keys.protect(directory.capabilities))
		mux.HandleFunc(publishedCapabilitiesPattern, keys.protect(directory.capabilities))
		mux.HandleFunc(elapsedPreviewPattern, keys.protect(directory.previewElapsed))
		mux.HandleFunc(observationPreviewPattern, keys.protect(directory.previewObservations))
		mux.HandleFunc(boundCountPattern, keys.protect(directory.readBoundCount))
		mux.HandleFunc(currentCountPattern, keys.protect(directory.readBoundCount))
		mux.HandleFunc(trendPattern, keys.protect(directory.readBoundCount))
		mux.HandleFunc(currentCountDetailsPattern, keys.protect(directory.readBoundCount))
		mux.HandleFunc(generateTemplatePattern, keys.protect(directory.generateTemplate))
		mux.HandleFunc(previewTemplatePattern, keys.protect(directory.previewTemplate))
		mux.HandleFunc(readTemplatePattern, keys.protect(directory.readTemplate))
	}
	if apply != nil {
		historySource := directory.EvolutionHistory
		if historySource == nil {
			historySource = func() *task.History { return history }
		}
		mux.Handle("POST /v1/tasks/evolution", keys.protect(keys.limitEvolution(evolutionTask(store, apply, historySource, runs))))
	}
	if runs != nil {
		mux.Handle("GET /v1/runs/{id}", keys.protect(runStatus(runs, false)))
		mux.Handle("POST /v1/runs/{id}/cancel", keys.protect(runStatus(runs, true)))
	}
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		if ready(ctx) != nil {
			fail(w, r, "unavailable", http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc(memberSumPattern, keys.protect(sumMembers))
	mux.HandleFunc(propertyPattern, keys.protect(readProperty))
	mux.Handle("POST /v1/queries", keys.protect(observations))
	mux.Handle("POST /v1/timeline", keys.protect(readTimeline(store)))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		scoped := directory.withProject(requestid.Start(r, w))
		mux.ServeHTTP(w, scoped)
		// ServeMux records the matched route on the request it receives.
		r.Pattern = scoped.Pattern
	})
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
	status := http.StatusOK
	switch {
	case ctx.Err() != nil || errors.Is(err, context.DeadlineExceeded):
		status = http.StatusGatewayTimeout
	case errors.Is(err, sql.ErrNoRows):
		status = http.StatusNotFound
	case err != nil:
		status = http.StatusServiceUnavailable
	}
	return d, status
}

func decode(w http.ResponseWriter, r *http.Request, dst any) bool {
	return decodeWithNulls(w, r, dst, nil)
}

func decodeNonNull(w http.ResponseWriter, r *http.Request, dst any) bool {
	return decodeWithNulls(w, r, dst, jsoncheck.NonNull)
}

func decodeWithNulls(w http.ResponseWriter, r *http.Request, dst any, allowed jsoncheck.NullPolicy) bool {
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	return err == nil && jsoncheck.Decode(data, dst, allowed)
}

func observationNull(path []string) bool {
	return source.RequiredFieldKind(path) == ""
}

func observations(w http.ResponseWriter, r *http.Request) {
	var q struct {
		Mode    string
		Subject model.ObjectRef
		At      time.Time `json:"as_of"`
		Facts   []observation.Fact
	}
	if !decodeWithNulls(w, r, &q, observationNull) || q.Mode != "observations" || q.Facts == nil {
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

func readTimeline(store reader) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var q query
		switch {
		case !decodeWithNulls(w, r, &q, observationNull):
			timelineFailure(w, r, 400, "timeline_request_invalid", "请求无法解析，请检查 JSON 字段、时间格式及 1 MiB 大小限制。")
			return
		case (q.Publication == "") == (q.Definition == ""):
			timelineFailure(w, r, 400, "timeline_definition_selection_invalid", "definition 和 publication 必须且只能提供一个。")
			return
		case len(q.Definition) > 16384:
			timelineFailure(w, r, 400, "timeline_definition_too_large", "definition 超过 16 KiB，请缩小定义或引用已发布版本。")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), budget.Query)
		defer cancel()
		d, status := q.resolve(ctx, store, r.PathValue("scope"))
		if status != http.StatusOK {
			timelineDefinitionFailure(w, r, status)
			return
		}
		if !d.HasAxis() {
			timelineInputFailure(w, r, &timeline.InputError{Kind: timeline.MissingAxis})
			return
		}
		cutoff := q.At
		if q.AsOfUS != nil {
			var us *int64
			if json.Unmarshal(q.AsOfUS, &us) != nil || !memberTime(us) {
				timelineFailure(w, r, 400, string(timeline.MissingCutoff), "as_of_us 须为安全整数范围内的 Unix 微秒，不能为 null。")
				return
			}
			cutoff = time.UnixMicro(*us)
		}
		h, err := timeline.BuildAsOf(d, q.Values, q.Events, q.Coverage, q.At, cutoff)
		if err != nil {
			timelineInputFailure(w, r, err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		if q.AsOfUS != nil {
			us := cutoff.UnixMicro()
			h.AsOfUS = &us
		}
		if err := json.NewEncoder(w).Encode(h); err != nil {
			return
		}
	}
}
