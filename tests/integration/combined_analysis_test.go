//go:build integration

package integration

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DADAFSAF/water/internal/catalog"
	"github.com/DADAFSAF/water/internal/source/httpobs"
	pgsource "github.com/DADAFSAF/water/internal/source/postgres"
	"github.com/DADAFSAF/water/internal/storage/postgres"
	"github.com/DADAFSAF/water/internal/transport"
	"github.com/DADAFSAF/water/internal/workflow"
)

func TestCombinedAnalysis(t *testing.T) {
	withCatalog(t, func(t *testing.T, db *sql.DB, store postgres.Store) {
		var schema string
		requireDirectorySQL(t, db.QueryRowContext(t.Context(), "select current_schema()").Scan(&schema))
		_, err := db.ExecContext(t.Context(), "CREATE TABLE "+schema+".test_requests(project text, occurred bigint, available bigint); INSERT INTO "+schema+".test_requests VALUES ('P',1,2),('P',10,2),('P',2,4),('other',1,2)")
		requireDirectorySQL(t, err)
		counts, err := pgsource.NewCountRegistry(attributionDB(t), fmt.Sprintf(`[{"scope":"P","source_ref":"pg","resource_ref":"requests","version":"v1","schema":%q,"relation":"test_requests"}]`, schema))
		requireDirectorySQL(t, err)
		var timeout atomic.Bool
		es := httptest.NewServer(http.HandlerFunc(searchAttemptLog(t, &timeout)))
		defer es.Close()
		var calls atomic.Int32
		probe := newAnalysisProbe()
		api := httptest.NewServer(probe.wrap(combinedSnapshot(t, &calls)))
		defer api.Close()
		reg, err := httpobs.NewRegistry(`[{"scope":"P","service":"meter","url":"` + api.URL + `/read","contract":"v1","analysis":true}]`)
		requireDirectorySQL(t, err)
		d := transport.Directory{Store: store, Bindings: store, ObservationSources: reg, CountSources: counts, SearchSources: searchFixture(t, es.URL, "attempts", "")}
		plan := workflow.Plan{Roles: []string{"finish"}, Default: "finish", Steps: []workflow.Step{{ID: "ready", Op: "coverage"}}}
		pub := publishSourceCapabilities(t, store, catalog.HTTPBinding{Dataset: "population", Service: "meter", Path: "/read", Contract: "v1", Analysis: &plan})
		token := strings.Repeat("a", 32)
		h := datasetHTTP{d.Routes(store, nil, []transport.Client{{Name: "reader", Scope: "P", Token: token, Queries: true}}, nil, nil, nil)}
		path := "/v1/projects/P/publications/" + pub + "/analysis/population"
		body := map[string]any{"start_us": 0, "end_us": 10, "as_of_us": 3, "at_us": 2, "object_id": "R", "page_size": 2, "aggregate_dataset": "attempts", "evidence_dataset": "requests"}
		h.call(t, token, "POST", path, body, 422)
		if calls.Load() != 0 {
			t.Fatal("read before binding validation")
		}
		body["aggregate_dataset"], body["evidence_dataset"] = "requests", "attempts"
		checkCombined(t, h.call(t, token, "POST", path, body, 200), "ok", "ok")
		timeout.Store(true)
		checkCombined(t, h.call(t, token, "POST", path, body, 200), "ok", "timeout")
		timeout.Store(false)
		checkCombined(t, h.call(t, token, "POST", path, body, 200), "unavailable", "ok")
		got := h.call(t, token, "POST", path, body, 200)
		checkCombined(t, got, "unavailable", "ok")
		drift := got["analysis"].(map[string]any)["drift"].(map[string]any)
		if drift["dataset"] != "population" || drift["metric"] != "analysis" || drift["field"] != "complete" || drift["actual"] != "string" {
			t.Fatal(drift)
		}
		missing := h.call(t, token, "POST", path, body, 200)
		checkCombined(t, missing, "unavailable", "ok")
		detail, ok := missing["analysis"].(map[string]any)["drift"].(map[string]any)
		if !ok || detail["field"] != "rows.available_at_us" || detail["dataset"] != "population" || detail["expected"] != "integer" {
			t.Fatal(missing)
		}
		checkCombined(t, h.call(t, token, "POST", path, body, 200), "ok", "ok")
		probe.verify(t, h, token, path, body)
	})
}

func combinedSnapshot(t *testing.T, calls *atomic.Int32) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		for k, v := range map[string]string{"project_id": "P", "dataset": "population", "object_id": "R", "time_role": "finish", "start_us": "0", "end_us": "10", "at_us": "2", "as_of_us": "3"} {
			if q.Get(k) != v {
				t.Errorf("wrong scope %s", k)
			}
		}
		cutoff := 3
		n := calls.Add(1)
		if n == 4 {
			_ = json.NewEncoder(w).Encode(map[string]any{"complete": "wrong"})
			return
		}
		// One visible request (PG), one measured entity (HTTP), three attempts
		// (ES) with only the first two returned. Their counts are independent.
		rows := []any{map[string]any{
			"source": "meter", "record_id": "reading", "revision": 1, "available_at_us": 2,
			"entity_id": "R", "times_us": map[string]int{"finish": 1}, "values": map[string]any{},
		}}
		if n == 5 {
			rows = append(rows, map[string]any{"source": "meter", "record_id": "x", "revision": 1})
		}
		if n == 6 {
			rows = append(rows, map[string]any{"available_at_us": 4})
		}
		if n == 3 {
			cutoff = 4
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"project_id": "P", "dataset": "population", "contract": "v1", "binding_digest": q.Get("binding_digest"), "complete": true, "rows": rows, "request": map[string]any{"object_id": "R", "time_role": "finish", "start_us": 0, "end_us": 10, "at_us": 2, "as_of_us": cutoff}})
	}
}

func checkCombined(t *testing.T, got map[string]any, flow, es string) {
	t.Helper()
	a := got["analysis"].(map[string]any)
	if a["status"] != flow || (a["report"] != nil) != (flow == "ok") || got["aggregate"].(map[string]any)["count"] != float64(1) || got["evidence"].(map[string]any)["status"] != es || got["partial"] != (flow != "ok" || es != "ok") {
		t.Fatal(got)
	}
	if flow == "ok" {
		report := a["report"].(map[string]any)
		records := report["records"].([]any)
		request := report["request"].(map[string]any)
		if len(records) != 1 || records[0].(map[string]any)["record_id"] != "reading" ||
			request["as_of_us"] != float64(3) || request["at_us"] != float64(2) {
			t.Fatal("wrong HTTP evidence or time scope", report)
		}
	}
	page := got["evidence"].(map[string]any)["page"]
	if es != "ok" {
		if page != nil {
			t.Fatal("unavailable evidence leaked a previous page")
		}
		return
	}
	evidence := page.(map[string]any)
	items := evidence["items"].([]any)
	if len(items) != 2 || items[0].(map[string]any)["record_id"] != "a" ||
		items[1].(map[string]any)["record_id"] != "b" || evidence["next_cursor"] == nil {
		t.Fatal("missing ES evidence or continuation", evidence)
	}
}

type analysisProbe struct {
	block             atomic.Bool
	started, finished chan struct{}
}

func newAnalysisProbe() *analysisProbe {
	return &analysisProbe{started: make(chan struct{}, 1), finished: make(chan struct{}, 1)}
}

func (p *analysisProbe) wrap(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !p.block.CompareAndSwap(true, false) {
			next(w, r)
			return
		}
		p.started <- struct{}{}
		select {
		case <-r.Context().Done():
			p.finished <- struct{}{}
		case <-time.After(8 * time.Second):
			http.Error(w, "request did not stop", 500)
		}
	}
}

func (p *analysisProbe) verify(t *testing.T, h datasetHTTP, token, path string, body map[string]any) {
	t.Helper()
	raw, err := json.Marshal(body)
	requireDirectorySQL(t, err)
	for _, interrupt := range []bool{true, false} {
		p.block.Store(true)
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		req := httptest.NewRequestWithContext(ctx, "POST", path, bytes.NewReader(raw))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Accept", "application/json")
		writer := httptest.NewRecorder()
		done := make(chan struct{})
		go func() { defer close(done); h.handler.ServeHTTP(writer, req) }()
		select {
		case <-p.started:
		case <-ctx.Done():
			cancel()
			t.Fatal("analysis source never started")
		}
		if interrupt {
			checkCombined(t, h.call(t, token, "POST", path, body, 200), "ok", "ok")
			cancel()
		}
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			cancel()
			t.Fatal("combined read blocked after cancellation")
		}
		cancel()
		select {
		case <-p.finished:
		case <-time.After(3 * time.Second):
			t.Fatal("cancellation did not reach HTTP source")
		}
		var result map[string]any
		requireDirectorySQL(t, json.Unmarshal(writer.Body.Bytes(), &result))
		if result["partial"] != true || result["analysis"].(map[string]any)["report"] != nil {
			t.Fatal(result)
		}
		if !interrupt {
			checkCombined(t, result, "timeout", "ok")
		}
		checkCombined(t, h.call(t, token, "POST", path, body, 200), "ok", "ok")
	}
}
