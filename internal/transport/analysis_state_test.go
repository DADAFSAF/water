package transport

import (
	"context"
	"errors"
	"net/http/httptest"
	"testing"

	"github.com/DADAFSAF/water/internal/catalog"
	"github.com/DADAFSAF/water/internal/core/semantic"
	"github.com/DADAFSAF/water/internal/workflow"
)

type interruptedBinding struct {
	BindingStore
	cancel  context.CancelFunc
	failure error
}

func (s interruptedBinding) ReadHTTPBinding(context.Context, string, string, string) (catalog.PublishedHTTPBinding, error) {
	if s.cancel != nil {
		s.cancel()
	}
	return catalog.PublishedHTTPBinding{}, s.failure
}

func TestStateBindingInterruption(t *testing.T) {
	main := catalog.PublishedHTTPBinding{}
	main.Dataset = "primary"
	main.Analysis = &workflow.Plan{Roles: []string{"finish"}, StateSources: []string{"other"}, Steps: []workflow.Step{
		{ID: "s", Op: "state", Property: "status", Kind: "text", Type: "label"},
	}}
	def := semantic.Definition{Namespace: "demo", Subject: "group", Identity: []string{"id"}, Axis: "phase", Start: "open", Target: "closed"}
	data := workflow.Snapshot{Complete: new(true)}
	q := workflow.Request{Object: "G", Start: new(int64(0)), End: new(int64(10)), At: new(int64(9)), Cutoff: new(int64(20)), Role: "finish"}

	for _, want := range []error{context.DeadlineExceeded, context.Canceled, catalog.ErrInvalidBinding} {
		ctx, cancel := context.WithCancel(t.Context())
		store := interruptedBinding{failure: want}
		if errors.Is(want, context.Canceled) {
			store.cancel = cancel
			store.failure = errors.New("driver interrupted")
		}
		d := Directory{Bindings: store}
		r := httptest.NewRequestWithContext(ctx, "POST", "/analysis", nil)
		_, _, err := d.runStateAnalysis(r, main, def, q, data)
		cancel()
		if !errors.Is(err, want) {
			t.Fatalf("got %v, want %v", err, want)
		}
		w := httptest.NewRecorder()
		writeHTTPAnalysis(w, r, main, analysisPart{}, err)
		status := 504
		if errors.Is(want, catalog.ErrInvalidBinding) {
			status = 502
		}
		if w.Code != status {
			t.Fatalf("got %d, want %d for %v", w.Code, status, want)
		}
	}
}
