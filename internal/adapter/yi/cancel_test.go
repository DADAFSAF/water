package yi

import (
	"context"
	"reflect"
	"sync/atomic"
	"testing"

	"github.com/DADAFSAF/water/internal/task"
)

// With an empty batch Water only checks before and after the call.
// A third poll requires Yi to have received the same context.
type cancelOnThirdPoll struct {
	context.Context
	cancel context.CancelFunc
	polls  atomic.Int32
}

func (c *cancelOnThirdPoll) Err() error {
	if c.polls.Add(1) == 3 {
		c.cancel()
	}
	return c.Context.Err()
}

func TestApplyContextPropagatesCancellationToYi(t *testing.T) {
	t.Parallel()
	parent, cancel := context.WithCancel(t.Context())
	defer cancel()
	ctx := &cancelOnThirdPoll{Context: parent, cancel: cancel}
	start, end := int64(0), int64(10)
	got, problem := ApplyContext(ctx, "item", "phase", task.Request{
		Start: &start, End: &end, Cutoff: &end, Initial: "A",
	})
	if problem == nil || problem.Code != "cancelled" || !reflect.DeepEqual(got, task.Result{}) {
		t.Fatalf("expected cancellation without partial output, got %+v, %+v", got, problem)
	}
}
