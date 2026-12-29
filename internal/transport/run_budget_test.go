package transport

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/DADAFSAF/water/internal/adapter/yi"
	"github.com/DADAFSAF/water/internal/task"
)

func evolutionPost(t *testing.T, ctx context.Context, h http.Handler, key string) *httptest.ResponseRecorder {
	t.Helper()
	body, err := os.ReadFile("../../testdata/lifecycle/evolution.json")
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequestWithContext(ctx, "POST", "/v1/tasks/evolution", bytes.NewReader(body))
	r.Header.Set("Authorization", "Bearer secret")
	if key != "" {
		r.Header.Set("Prefer", "respond-async")
		r.Header.Set("Idempotency-Key", key)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestSynchronousEngineSharesRequestBudget(t *testing.T) {
	for _, tc := range []struct {
		name  string
		limit time.Duration
	}{
		{"server", 50 * time.Second}, {"caller", 2 * time.Second},
	} {
		synctest.Test(t, func(t *testing.T) {
			ctx, stop := context.WithTimeout(t.Context(), tc.limit+time.Minute)
			defer stop()
			if tc.name == "caller" {
				time.AfterFunc(tc.limit, stop)
			}
			start := time.Now()
			calls := 0
			engine := func(engineCtx context.Context, _, _ string, _ task.Request) (task.Result, *task.Problem) {
				calls++
				deadline, ok := engineCtx.Deadline()
				if !ok || deadline.Sub(start) != 50*time.Second {
					t.Fatal("missing synchronous query deadline")
				}
				<-engineCtx.Done()
				return task.Result{Final: "late"}, nil
			}
			clients := []Client{{Name: "owner", Token: "secret", Scope: "demo", Evolution: true}}
			w := evolutionPost(t, ctx, TaskRoutes(missing{t}, nil, clients, engine), "")
			if w.Code != 504 || calls != 1 || time.Since(start) != tc.limit || bytes.Contains(w.Body.Bytes(), []byte("late")) {
				t.Fatalf("HTTP %d after %v, calls %d: %s", w.Code, time.Since(start), calls, w.Body.String())
			}
		})
	}
}

func TestAsyncAdmissionTimeoutDoesNotReserveKey(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		clients := []Client{{Name: "owner", Token: "secret", Scope: "demo", Evolution: true}}
		var checks, executions atomic.Int32
		allow := func(ctx context.Context, _ task.Grant) error {
			if checks.Add(1) == 1 {
				<-ctx.Done()
				return ctx.Err()
			}
			return nil
		}
		engine := func(ctx context.Context, obj, axis string, in task.Request) (task.Result, *task.Problem) {
			executions.Add(1)
			return yi.ApplyContext(ctx, obj, axis, in)
		}
		runs, err := task.NewRunner(task.Limits{Workers: 1, Entries: 1, PayloadBytes: 1 << 16, Retention: 5 * time.Minute}, allow, engine)
		if err != nil {
			t.Fatal(err)
		}
		defer runs.Close()
		h := RunRoutes(missing{t}, nil, clients, yi.ApplyContext, nil, runs)
		start := time.Now()
		expired := evolutionPost(t, t.Context(), h, "one")
		if expired.Code != 504 || time.Since(start) != 5*time.Second || expired.Header().Get("Location") != "" || executions.Load() != 0 {
			t.Fatalf("expired: status %d wait %s calls %d", expired.Code, time.Since(start), executions.Load())
		}
		accepted := evolutionPost(t, t.Context(), h, "one")
		synctest.Wait()
		if accepted.Code != 202 || accepted.Header().Get("Location") == "" || executions.Load() != 1 {
			t.Fatalf("new submission: %d calls %d", accepted.Code, executions.Load())
		}
	})
}

func TestRunAccessTimeoutPreservesTask(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		clients := []Client{{Name: "owner", Token: "secret", Scope: "demo", Evolution: true}}
		var slow atomic.Bool
		var executions atomic.Int32
		allow := func(ctx context.Context, _ task.Grant) error {
			if slow.Load() {
				<-ctx.Done()
				return ctx.Err()
			}
			return nil
		}
		engine := func(ctx context.Context, _, _ string, _ task.Request) (task.Result, *task.Problem) {
			executions.Add(1)
			<-ctx.Done()
			return task.Result{}, nil
		}
		runs, err := task.NewRunner(task.Limits{Workers: 1, Entries: 1, PayloadBytes: 1 << 16, Retention: 5 * time.Minute}, allow, engine)
		if err != nil {
			t.Fatal(err)
		}
		defer runs.Close()
		h := RunRoutes(missing{t}, nil, clients, yi.ApplyContext, nil, runs)
		receipt := evolutionPost(t, t.Context(), h, "stable")
		path := receipt.Header().Get("Location")
		if receipt.Code != 202 || path == "" {
			t.Fatal(receipt.Code)
		}
		synctest.Wait()
		check := func(method, url string, status int, state string) {
			t.Helper()
			req := httptest.NewRequest(method, url, nil)
			req.Header.Set("Authorization", "Bearer secret")
			w := httptest.NewRecorder()
			h.ServeHTTP(w, req)
			if w.Code != status || !bytes.Contains(w.Body.Bytes(), []byte(state)) || executions.Load() != 1 {
				t.Fatalf("%s: %d %s, executions %d", method, w.Code, w.Body.String(), executions.Load())
			}
		}
		for _, tc := range []struct{ method, url string }{{"GET", path}, {"POST", path + "/cancel"}} {
			slow.Store(true)
			start := time.Now()
			check(tc.method, tc.url, 504, "timeout")
			if time.Since(start) != 5*time.Second {
				t.Fatal("wrong access budget")
			}
			slow.Store(false)
			check("GET", path, 200, `"state":"running"`)
		}
		check("POST", path+"/cancel", 200, `"state":"cancelled"`)
		check("GET", path, 200, `"state":"cancelled"`)
	})
}
