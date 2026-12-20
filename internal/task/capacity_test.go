package task_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/DADAFSAF/water/internal/task"
)

func TestPayloadReservation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		limits := task.Limits{Workers: 2, Pending: 4, Entries: 16, Clients: 2, PayloadBytes: 4096, Retention: time.Minute}
		r, err := task.NewRunner(limits, permit, func(context.Context, string, string, task.Request) (task.Result, *task.Problem) {
			return task.Result{Final: strings.Repeat("x", 2600)}, nil
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(r.Close)
		first := submit(t, r, "a")
		second := submit(t, r, "b")
		synctest.Wait()
		status(t, r, first, task.Succeeded)
		status(t, r, second, task.Succeeded)
		// Two retained results exceed half this client's 8192 bytes. A further
		// 4096-byte reservation must fail even though the queue is empty.
		src, in := sample()
		if _, err := r.Submit(t.Context(), "user", "c", src, in); !errors.Is(err, task.ErrCapacity) {
			t.Fatal("ignored encoded byte budget", err)
		}
		if _, err := r.Submit(t.Context(), "peer", "c", src, in); err != nil {
			t.Fatal(err)
		}
		if submit(t, r, "a") != first {
			t.Fatal("duplicate consumed capacity")
		}
		time.Sleep(time.Minute)
		synctest.Wait()
		fresh := submit(t, r, "c")
		synctest.Wait()
		status(t, r, fresh, task.Succeeded)
	})
}

func TestReceiptQuota(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		limits := task.Limits{Workers: 2, Pending: 4, Entries: 6, Clients: 2, PayloadBytes: 4096, Retention: time.Minute}
		r, err := task.NewRunner(limits, permit, func(context.Context, string, string, task.Request) (task.Result, *task.Problem) {
			return task.Result{}, &task.Problem{Code: "empty"}
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(r.Close)
		for _, key := range []string{"one", "two", "three"} {
			id := submit(t, r, key)
			synctest.Wait()
			status(t, r, id, task.Failed)
		}
		src, in := sample()
		if _, err := r.Submit(t.Context(), "user", "four", src, in); !errors.Is(err, task.ErrCapacity) {
			t.Fatal("ignored receipt quota", err)
		}
		if _, err := r.Submit(t.Context(), "peer", "four", src, in); err != nil {
			t.Fatal(err)
		}
	})
}
