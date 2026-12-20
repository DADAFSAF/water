package elasticsearch

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DADAFSAF/water/internal/source"
)

func TestCancelReachesSearch(t *testing.T) {
	entered, stopped := make(chan struct{}, 1), make(chan struct{}, 1)
	var calls atomic.Int32
	ctx, stop := context.WithTimeout(t.Context(), 5*time.Second)
	defer stop()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if _, err := io.Copy(io.Discard, r.Body); err != nil {
			t.Error(err)
			return
		}
		entered <- struct{}{}
		select {
		case <-r.Context().Done():
			stopped <- struct{}{}
		case <-ctx.Done():
		}
	}))
	defer server.Close()
	reader := Reader{endpoint: server.URL, project: "P", projectValue: "P", client: readClient(), fields: fields{Project: "project", Object: "object", Record: "id", Occurred: "at", Available: "visible", Revision: "rev"}}
	child, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := reader.Read(child, source.Query{ObjectID: "one", EndUS: 5, Limit: 1})
		done <- err
	}()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("search not started")
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	select {
	case <-stopped:
	case <-ctx.Done():
		t.Fatal("upstream search still active")
	}
	if calls.Load() != 1 {
		t.Fatal("retried cancelled search")
	}
}
