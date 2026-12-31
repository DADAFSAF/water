package task_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/DADAFSAF/water/internal/adapter/yi"
	"github.com/DADAFSAF/water/internal/core/semantic"
	"github.com/DADAFSAF/water/internal/task"
)

func sample() (task.Source, task.Request) {
	start, end, cut, at := int64(0), int64(30), int64(40), int64(10)
	src := task.Source{Scope: "demo", Definition: semantic.Definition{Namespace: "demo", Subject: "product", Identity: []string{"sku"}, Axis: "listing", Start: "A", Target: "B"}}
	req := task.Request{Values: []string{"17"}, Initial: "A", Start: &start, End: &end, Cutoff: &cut,
		Changes: []task.Change{{ID: "move", Revision: 1, Occurred: &at, Available: &cut, From: "A", To: "B"}}}
	return src, req
}

func permit(context.Context, task.Grant) error { return nil }

func runner(t *testing.T, allow task.Authorize, engine task.Engine) *task.Runner {
	t.Helper()
	r, err := task.NewRunner(task.Limits{Workers: 1, Entries: 3, PayloadBytes: 4096, Retention: time.Minute}, allow, engine)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)
	return r
}

func submit(t *testing.T, r *task.Runner, key string) string {
	t.Helper()
	src, in := sample()
	id, err := r.Submit(t.Context(), "user", key, src, in)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func status(t *testing.T, r *task.Runner, id string, want task.Status) task.Snapshot {
	t.Helper()
	got, err := r.Lookup(t.Context(), "user", "demo", id)
	if err != nil || got.State != want || (got.Result != nil) != (want == task.Succeeded) {
		t.Fatalf("want %s got %+v %v", want, got, err)
	}
	return got
}

func TestRunnerConcurrentSubmit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var calls atomic.Int32
		r := runner(t, permit, func(ctx context.Context, obj, axis string, in task.Request) (task.Result, *task.Problem) {
			calls.Add(1)
			return yi.ApplyContext(ctx, obj, axis, in)
		})
		var wg sync.WaitGroup
		ids := make([]string, 32)
		for i := range ids {
			wg.Go(func() {
				src, in := sample()
				id, err := r.Submit(t.Context(), "user", "same", src, in)
				if err != nil {
					t.Error(err)
				}
				ids[i] = id
			})
		}
		wg.Wait()
		synctest.Wait()
		for _, id := range ids {
			if id != ids[0] {
				t.Fatal("duplicate execution")
			}
		}
		got := status(t, r, ids[0], task.Succeeded)
		if calls.Load() != 1 || got.Result.Final != "B" || got.Result.Provenance == nil {
			t.Fatal("missing Yi result or duplicate execution")
		}
		got.Result.Applied[0].ID = "changed"
		if status(t, r, ids[0], task.Succeeded).Result.Applied[0].ID != "move" {
			t.Fatal("result leaked")
		}
		src, in := sample()
		*in.End = 31
		if _, err := r.Submit(t.Context(), "user", "same", src, in); !errors.Is(err, task.ErrKeyConflict) {
			t.Fatal(err)
		}
		time.Sleep(time.Minute)
		synctest.Wait()
		if _, err := r.Lookup(t.Context(), "user", "demo", ids[0]); !errors.Is(err, task.ErrUnavailable) {
			t.Fatal(err)
		}
		if submit(t, r, "same") == ids[0] {
			t.Fatal("expired key retained")
		}
	})
}

func TestRunnerSlotAndDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		var calls atomic.Int32
		r := runner(t, permit, func(ctx context.Context, obj, axis string, in task.Request) (task.Result, *task.Problem) {
			calls.Add(1)
			<-release
			return task.Result{Final: "late"}, nil
		})
		first := submit(t, r, "first")
		synctest.Wait()
		status(t, r, first, task.Running)
		waiting := submit(t, r, "waiting")
		cancelled := submit(t, r, "cancel")
		if _, err := r.Cancel(t.Context(), "user", "demo", cancelled); err != nil {
			t.Fatal(err)
		}
		if _, err := r.Cancel(t.Context(), "user", "demo", first); err != nil {
			t.Fatal(err)
		}
		status(t, r, first, task.Cancelled)
		status(t, r, cancelled, task.Cancelled)
		status(t, r, waiting, task.Queued)
		src, in := sample()
		if _, err := r.Submit(t.Context(), "user", "full", src, in); !errors.Is(err, task.ErrCapacity) {
			t.Fatal(err)
		}
		if submit(t, r, "waiting") != waiting {
			t.Fatal("queue capacity defeated deduplication")
		}
		time.Sleep(5 * time.Minute)
		synctest.Wait()
		status(t, r, waiting, task.TimedOut)
		close(release)
		synctest.Wait()
		if calls.Load() != 1 {
			t.Fatal("cancel released a slot early")
		}
		status(t, r, waiting, task.TimedOut)
	})
}

func TestRunnerSourceAndAccess(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var denied atomic.Bool
		r := runner(t, func(_ context.Context, g task.Grant) error {
			if denied.Load() || g.Dataset != "log" || g.BindingDigest != "v1" {
				return task.ErrUnavailable
			}
			return nil
		}, yi.ApplyContext)
		src, in := sample()
		original := in.Changes
		in.Changes = nil
		src.Publication = "pub"
		gate := make(chan struct{})
		src.History = &task.History{Client: "user", Scope: "demo", Publication: "pub", Dataset: "log", BindingDigest: "v1",
			Read: func(ctx context.Context, keys, values []string, cut int64) ([]task.Change, error) {
				select {
				case <-ctx.Done():
					return nil, ctx.Err()
				case <-gate:
				}
				if keys[0] != "sku" || values[0] != "17" || cut != 40 {
					t.Error("aliased request")
				}
				return original, nil
			}}
		ctx, stop := context.WithCancel(t.Context())
		id, err := r.Submit(ctx, "user", "one", src, in)
		stop()
		if err != nil {
			t.Fatal(err)
		}
		in.Values[0] = "other"
		src.Definition.Identity[0] = "other"
		src.History.BindingDigest = "v2"
		close(gate)
		synctest.Wait()
		status(t, r, id, task.Succeeded)
		if _, err := r.Cancel(t.Context(), "other", "demo", id); !errors.Is(err, task.ErrUnavailable) {
			t.Fatal(err)
		}
		denied.Store(true)
		if _, err := r.Lookup(t.Context(), "user", "demo", id); !errors.Is(err, task.ErrUnavailable) {
			t.Fatal(err)
		}
		denied.Store(false)
		status(t, r, id, task.Succeeded)
	})
}

func TestRunnerSnapshotOnlyHistory(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		src, in := sample()
		src.Publication = "pub"
		changes := in.Changes
		in.Initial, in.Changes = "", nil
		var reads atomic.Int32
		src.History = &task.History{Scope: "demo", Client: "user", Publication: "pub", Dataset: "log", BindingDigest: "v1",
			ReadSnapshot: func(ctx context.Context, _ []string, _ task.Request) ([]task.Change, *task.TrackCoverage, error) {
				reads.Add(1)
				deadline, ok := ctx.Deadline()
				if !ok || time.Until(deadline) != 5*time.Minute {
					t.Error("snapshot missing task deadline")
				}
				return changes, &task.TrackCoverage{Initial: "A", Complete: true, Evidence: "snapshot-1"}, nil
			}}
		r := runner(t, permit, yi.ApplyContext)
		id, err := r.Submit(t.Context(), "user", "snapshot", src, in)
		if err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		for range 2 {
			got := status(t, r, id, task.Succeeded)
			if got.Result.Final != "B" || got.Result.Coverage == nil || got.Result.Coverage.Evidence != "snapshot-1" || reads.Load() != 1 {
				t.Fatalf("result %+v reads %d", got.Result, reads.Load())
			}
		}
	})
}

func TestRunnerTimeoutRejectsLateSuccess(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := runner(t, permit, func(ctx context.Context, obj, axis string, in task.Request) (task.Result, *task.Problem) {
			<-ctx.Done()
			return task.Result{Final: "late"}, nil
		})
		id := submit(t, r, "late")
		synctest.Wait()
		time.Sleep(5 * time.Minute)
		synctest.Wait()
		status(t, r, id, task.TimedOut)
		got, err := r.Cancel(t.Context(), "user", "demo", id)
		if err != nil || got.State != task.TimedOut {
			t.Fatal("terminal state changed")
		}
	})
}

func TestRunnerFailures(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var calls atomic.Int32
		r := runner(t, permit, func(ctx context.Context, obj, axis string, in task.Request) (task.Result, *task.Problem) {
			switch calls.Add(1) {
			case 1:
				panic("private source error")
			case 2:
				return task.Result{Final: strings.Repeat("x", 5000)}, nil
			default:
				return yi.ApplyContext(ctx, obj, axis, in)
			}
		})
		first := submit(t, r, "first")
		second := submit(t, r, "second")
		third := submit(t, r, "third")
		synctest.Wait()
		if status(t, r, first, task.Failed).Problem.Code != "internal" || status(t, r, second, task.Failed).Problem.Code != "result_too_large" {
			t.Fatal("unexpected failure")
		}
		status(t, r, third, task.Succeeded)
		if submit(t, r, "first") != first || calls.Load() != 3 {
			t.Fatal("retried failed request")
		}
	})
}

func TestRunnerCloseAndCancelSource(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := runner(t, permit, yi.ApplyContext)
		src, in := sample()
		src.Publication = "pub"
		in.Changes = nil
		var exits atomic.Int32
		src.History = &task.History{Client: "user", Scope: "demo", Publication: "pub", Dataset: "log", BindingDigest: "v1",
			Read: func(ctx context.Context, _ []string, _ []string, _ int64) ([]task.Change, error) {
				<-ctx.Done()
				exits.Add(1)
				return nil, ctx.Err()
			}}
		start := func(key string) string {
			t.Helper()
			id, err := r.Submit(t.Context(), "user", key, src, in)
			if err != nil {
				t.Fatal(err)
			}
			synctest.Wait()
			return id
		}
		id := start("cancel")
		if _, err := r.Cancel(t.Context(), "user", "demo", id); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if exits.Load() != 1 {
			t.Fatal("read still running")
		}
		status(t, r, id, task.Cancelled)
		active := start("active")
		queued := start("waiting")
		status(t, r, active, task.Running)
		status(t, r, queued, task.Queued)
		r.Close()
		if exits.Load() != 2 {
			t.Fatal("shutdown did not stop exactly one active reader")
		}
		if _, err := r.Lookup(t.Context(), "user", "demo", id); !errors.Is(err, task.ErrUnavailable) {
			t.Fatal(err)
		}
		if _, err := r.Submit(t.Context(), "user", "new", src, in); !errors.Is(err, task.ErrUnavailable) {
			t.Fatal(err)
		}
	})
}

// A drained queue may still have no free entries. Polling or repeating an
// accepted request must not extend its original retention period.
func TestRunnerRetentionAtCapacity(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := runner(t, permit, yi.ApplyContext)
		first := submit(t, r, "first")
		submit(t, r, "second")
		submit(t, r, "third")
		synctest.Wait()
		time.Sleep(time.Minute - time.Nanosecond)
		status(t, r, first, task.Succeeded)
		if submit(t, r, "first") != first {
			t.Fatal("lost retained key")
		}
		src, in := sample()
		if _, err := r.Submit(t.Context(), "user", "new", src, in); !errors.Is(err, task.ErrCapacity) {
			t.Fatal("expected retained entries to count toward capacity", err)
		}
		time.Sleep(time.Nanosecond)
		synctest.Wait()
		fresh := submit(t, r, "new")
		if _, err := r.Lookup(t.Context(), "user", "demo", first); !errors.Is(err, task.ErrUnavailable) {
			t.Fatal("expired entry remained accessible", err)
		}
		synctest.Wait()
		status(t, r, fresh, task.Succeeded)
	})
}

// Model a non-preemptible call whose return races with cancellation.
func TestCancelReceiptPrecedesWorkerExit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		exited := make(chan time.Time, 1)
		r := runner(t, permit, func(context.Context, string, string, task.Request) (task.Result, *task.Problem) {
			time.Sleep(6 * time.Second)
			exited <- time.Now()
			return task.Result{Final: "late"}, nil
		})
		start := time.Now()
		id := submit(t, r, "late-cancel")
		synctest.Wait()
		time.Sleep(time.Second)
		receipt, err := r.Cancel(t.Context(), "user", "demo", id)
		ack := time.Since(start)
		if err != nil || receipt.State != task.Cancelled || ack != time.Second {
			t.Fatal(receipt, err, ack)
		}
		status(t, r, id, task.Cancelled)
		exit := (<-exited).Sub(start)
		synctest.Wait()
		if exit != 6*time.Second {
			t.Fatal(exit)
		}
		status(t, r, id, task.Cancelled)
		t.Logf("virtual time: cancellation acknowledged at %v, engine exited at %v", ack, exit)
	})
}

func TestHistoryReadInterruptionAndReplay(t *testing.T) {
	src, req := sample()
	src.Publication = "pub"
	changes := req.Changes
	req.Changes = nil
	coverage := &task.TrackCoverage{Initial: "A", Complete: true, Evidence: "checkpoint"}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	src.History = &task.History{Scope: src.Scope, Publication: src.Publication, BindingDigest: "binding",
		ReadSnapshot: func(readCtx context.Context, _ []string, _ task.Request) ([]task.Change, *task.TrackCoverage, error) {
			if readCtx == ctx {
				cancel()
				return nil, nil, readCtx.Err()
			}
			return changes, coverage, nil
		}}
	if out, problem := task.Run(ctx, src, req, yi.ApplyContext); problem == nil || problem.Code != "cancelled" || out.Provenance != nil {
		t.Error("interrupted history", out, problem)
	}
	first, problem := task.Run(t.Context(), src, req, yi.ApplyContext)
	if problem != nil || len(first.Applied) != 1 {
		t.Fatal(first, problem)
	}
	*first.Applied[0].Occurred = 99
	*first.Applied[0].Available = 100
	first.Coverage.Evidence = "edited"
	again, problem := task.Run(t.Context(), src, req, yi.ApplyContext)
	if problem != nil || again.Final != "B" || len(again.Applied) != 1 || *again.Applied[0].Occurred != 10 || again.Coverage.Evidence != "checkpoint" || *again.Provenance != *first.Provenance {
		t.Fatal("replay changed", again, problem)
	}
}

func TestOnlySourceCanConfirmHistoryCoverage(t *testing.T) {
	src, req := sample()
	apply := func(ctx context.Context, object, axis string, in task.Request) (task.Result, *task.Problem) {
		out, problem := yi.ApplyContext(ctx, object, axis, in)
		out.Coverage = &task.TrackCoverage{Complete: true, Initial: in.Initial, Evidence: "not supplied by source"}
		return out, problem
	}
	got, problem := task.Run(t.Context(), src, req, apply)
	if problem != nil || got.Coverage != nil || len(got.Intervals) != 0 || got.Final != "B" {
		t.Fatal(got, problem)
	}
}

func TestRunnerProjectQuota(t *testing.T) {
	r, err := task.NewRunner(task.Limits{ByProject: true, Clients: 2, Workers: 2, Pending: 2, Entries: 2, PayloadBytes: 1 << 20, Retention: time.Minute}, permit, yi.ApplyContext)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	src, req := sample()
	a, err := r.Submit(t.Context(), "alice", "same", src, req)
	if err != nil {
		t.Fatal(err)
	}
	if id, err := r.Submit(t.Context(), "alice", "same", src, req); err != nil || id != a {
		t.Fatal("receipt changed", err)
	}
	if _, err := r.Submit(t.Context(), "bob", "other", src, req); !errors.Is(err, task.ErrCapacity) {
		t.Fatal("project quota bypassed", err)
	}
	src.Scope = "other"
	b, err := r.Submit(t.Context(), "alice", "same", src, req)
	if err != nil || a == b {
		t.Fatal("project collision", err)
	}
	if _, err := r.Cancel(t.Context(), "alice", "demo", b); !errors.Is(err, task.ErrUnavailable) {
		t.Fatal("cross project cancel", err)
	}
	if _, err := r.Lookup(t.Context(), "bob", "other", b); !errors.Is(err, task.ErrUnavailable) {
		t.Fatal("cross caller read", err)
	}
}
