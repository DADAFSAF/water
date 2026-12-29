package transport

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/DADAFSAF/water/internal/budget"
	"github.com/DADAFSAF/water/internal/catalog"
	"github.com/DADAFSAF/water/internal/source"
	"github.com/DADAFSAF/water/internal/source/httpobs"
	"github.com/DADAFSAF/water/internal/source/registry"
)

type observationDraftStore struct {
	BindingStore
	calls atomic.Int32
}

func (s *observationDraftStore) ReadProjectDraft(_ context.Context, project, code string) (catalog.ProjectDraft, error) {
	s.calls.Add(1)
	if project != "P" || code != "sample" {
		return catalog.ProjectDraft{}, catalog.ErrBindingNotFound
	}
	return catalog.ProjectDraft{Definition: "definition", Revision: 2, BoundDraft: catalog.BoundDraft{
		Scope: "P", HTTP: []catalog.HTTPBinding{{Dataset: "events", Service: "east", Contract: "v1", Path: "/events"}},
	}}, nil
}

func previewRouter(d Directory) http.Handler {
	clients := []Client{
		{Name: "both", Scope: "P", Token: strings.Repeat("a", 32), Directory: true, Queries: true},
		{Name: "reader", Scope: "P", Token: strings.Repeat("b", 32), Queries: true},
		{Name: "editor", Scope: "P", Token: strings.Repeat("c", 32), Directory: true},
		{Name: "other", Scope: "Q", Token: strings.Repeat("d", 32), Directory: true, Queries: true},
	}
	return d.Routes(nil, nil, clients, nil, nil, nil)
}

func draftObservationRequest(ctx context.Context, h http.Handler, key, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/projects/P/definitions/sample/draft/observations/events", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+strings.Repeat(key, 32))
	out := httptest.NewRecorder()
	h.ServeHTTP(out, req)
	return out
}

func TestDraftObservationGuards(t *testing.T) {
	store := new(observationDraftStore)
	var lookups atomic.Int32
	h := previewRouter(Directory{Bindings: store, ProjectExists: func(context.Context, string) (bool, error) { lookups.Add(1); return true, nil }})
	for _, key := range []string{"b", "c", "d", "e"} {
		want := 403
		if key == "e" {
			want = 401
		}
		if out := draftObservationRequest(t.Context(), h, key, previewBody); out.Code != want {
			t.Fatal(key, out.Code, out.Body.String())
		}
	}
	for _, field := range []string{`"cursor":"x"`, `"limit":21`, `"limit":null`, `"limit":0`, `"service":"other"`} {
		if out := draftObservationRequest(t.Context(), h, "a", previewBody[:len(previewBody)-1]+","+field+"}"); out.Code != 400 {
			t.Fatal(field, out.Code, out.Body.String())
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if out := draftObservationRequest(ctx, h, "a", previewBody); out.Code != 504 {
		t.Fatal(out.Code, out.Body.String())
	}
	if lookups.Load() != 0 || store.calls.Load() != 0 {
		t.Fatal("rejected preview reached metadata")
	}
}

func TestDraftObservationDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := previewRouter(Directory{Bindings: draftCompletedAtDeadline{}})
		start := time.Now()
		out := draftObservationRequest(t.Context(), h, "a", previewBody)
		if out.Code != 504 || time.Since(start) != budget.Query {
			t.Fatal(out.Code, out.Body.String(), time.Since(start))
		}
	})
}

func TestDraftObservationRecovery(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
			return
		}
		_, _ = fmt.Fprint(w, `{"object_id":"order","existence":"present","items":[],"coverage":{"complete":true}}`)
	}))
	t.Cleanup(server.Close)
	reg, err := httpobs.NewRegistry(fmt.Sprintf(`[{"scope":"P","service":"east","url":"%s/events","contract":"v1"}]`, server.URL))
	if err != nil {
		t.Fatal(err)
	}
	store := new(observationDraftStore)
	h := previewRouter(Directory{Bindings: store, ObservationSources: reg})
	if out := draftObservationRequest(t.Context(), h, "a", previewBody); out.Code != 502 {
		t.Fatal(out.Code, out.Body.String())
	}
	var wg sync.WaitGroup
	for range 6 {
		wg.Go(func() {
			out := draftObservationRequest(t.Context(), h, "a", previewBody)
			if out.Code != 200 || !strings.Contains(out.Body.String(), `"source_ref":"east"`) {
				t.Error(out.Code, out.Body.String())
			}
		})
	}
	wg.Wait()
	if store.calls.Load() != 7 || calls.Load() != 7 {
		t.Fatal(store.calls.Load(), calls.Load())
	}
}

type interruptedSample struct{ calls int }

func (s *interruptedSample) Read(ctx context.Context, q source.Query) (source.Page, error) {
	s.calls++
	<-ctx.Done()
	// Even a late success must not escape a canceled or expired query.
	return source.Page{ObjectID: q.ObjectID, Next: "private"}, nil
}

func TestDraftObservationInterruptedRead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		reader := new(interruptedSample)
		reg, err := registry.New(registry.Adapter{Name: "http", Observation: func(_ string, _ catalog.SourceBinding) (source.ObservationReader, error) {
			return reader, nil
		}})
		if err != nil {
			t.Fatal(err)
		}
		h := previewRouter(Directory{Sources: reg, Bindings: new(observationDraftStore), ProjectExists: func(context.Context, string) (bool, error) {
			time.Sleep(time.Second)
			return true, nil
		}})
		for _, want := range []time.Duration{2 * time.Second, budget.Query} {
			ctx, cancel := context.WithCancel(t.Context())
			if want < budget.Query {
				time.AfterFunc(want, cancel)
			}
			start := time.Now()
			out := draftObservationRequest(ctx, h, "a", previewBody)
			cancel()
			if out.Code != 504 || time.Since(start) != want || strings.Contains(out.Body.String(), "private") {
				t.Fatal(out.Code, out.Body.String(), time.Since(start))
			}
		}
		if reader.calls != 2 {
			t.Fatal(reader.calls)
		}
	})
}
