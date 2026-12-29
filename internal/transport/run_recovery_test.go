package transport

import (
	"context"
	"database/sql"
	"errors"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DADAFSAF/water/internal/adapter/yi"
	"github.com/DADAFSAF/water/internal/core/semantic"
	"github.com/DADAFSAF/water/internal/task"
)

type runCatalogProbe struct{ state atomic.Int32 }

// Read simulates a temporary outage and an actually missing publication.
func (p *runCatalogProbe) Read(context.Context, string, string) (semantic.Definition, error) {
	switch p.state.Load() {
	case 1:
		return semantic.Definition{}, errors.New("private database failure")
	case 2:
		return semantic.Definition{}, sql.ErrNoRows
	case 3:
		return semantic.Definition{}, context.DeadlineExceeded
	}
	return semantic.Parse([]byte("namespace: demo\nsubject: item\nidentity: [item_id]\naxis: phase\nstart: A\ntarget: B"))
}

func TestRunCatalogRecovery(t *testing.T) {
	store := new(runCatalogProbe)
	clients := []Client{{Name: "owner", Scope: "P", Token: "testonly", Evolution: true}}
	started := make(chan struct{})
	engine := func(ctx context.Context, _, _ string, _ task.Request) (task.Result, *task.Problem) {
		close(started)
		<-ctx.Done()
		return task.Result{}, nil
	}
	runs, err := task.NewRunner(task.Limits{Workers: 1, Entries: 1, PayloadBytes: 1 << 16, Retention: time.Minute}, RunAccess(store, clients, nil), engine)
	if err != nil {
		t.Fatal(err)
	}
	defer runs.Close()
	h := RunRoutes(store, nil, clients, yi.ApplyContext, nil, runs)
	body := `{"publication":"` + declarationID + `","values":["x"],"initial_state":"A","window_start_us":0,"window_end_us":30,"as_of_us":40,"changes":[]}`
	r := httptest.NewRequest("POST", "/v1/tasks/evolution", strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer testonly")
	r.Header.Set("Prefer", "respond-async")
	r.Header.Set("Idempotency-Key", "same")
	receipt := httptest.NewRecorder()
	h.ServeHTTP(receipt, r)
	if receipt.Code != 202 {
		t.Fatal(receipt.Code, receipt.Body)
	}
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("not dispatched")
	}
	path := receipt.Header().Get("Location")
	for _, tc := range []struct {
		mode           int32
		method, suffix string
		status         int
		want           string
	}{
		{1, "GET", "", 503, "run_access_unavailable"}, {1, "POST", "/cancel", 503, "run_access_unavailable"},
		{3, "GET", "", 504, "run_access_timeout"}, {2, "GET", "", 404, "not_found"},
		{0, "GET", "", 200, "running"}, {0, "POST", "/cancel", 200, "cancelled"},
	} {
		store.state.Store(tc.mode)
		req := httptest.NewRequest(tc.method, path+tc.suffix, nil)
		req.Header.Set("Authorization", "Bearer testonly")
		req.Header.Set("Accept", "application/json")
		out := httptest.NewRecorder()
		h.ServeHTTP(out, req)
		if out.Code != tc.status || !strings.Contains(out.Body.String(), tc.want) || strings.Contains(out.Body.String(), "private") {
			t.Fatal(tc, out.Code, out.Body)
		}
	}
}
