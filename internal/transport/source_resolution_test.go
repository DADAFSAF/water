package transport

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"

	"github.com/DADAFSAF/water/internal/budget"
	"github.com/DADAFSAF/water/internal/catalog"
	"github.com/DADAFSAF/water/internal/source"
	"github.com/DADAFSAF/water/internal/source/httpobs"
	"github.com/DADAFSAF/water/internal/source/registry"
)

func TestDraftAdapterDiagnostics(t *testing.T) {
	d := Directory{ProjectExists: func(context.Context, string) (bool, error) {
		t.Fatal("invalid draft reached project lookup")
		return false, nil
	}}
	const header = `{"revision":0,"yaml":"example",`
	const h = `"http":[{"dataset":"events","service":"east","path":"/events","contract":"v1"}]`
	for _, tt := range []struct {
		body, code, field string
		status            int
	}{
		{`"http":[{"dataset":"events","adapter":"secret"}]`, "source_config_invalid", "adapter", 400},
		{`"datasets":[{"adapter":"postgres","projection":{"secret":"private"}}]`, "source_config_invalid", "projection", 400},
		{`"datasets":[{"adapter":"postgres","member_sum":{},"service":"secret"}]`, "source_config_invalid", "member_sum", 400},
		{h + `,"datasets":[{"dataset":"events","adapter":"postgres"}]`, "duplicate_dataset", "duplicate dataset", 422},
		{`"datasets":[{"dataset":"events","adapter":"future"}]`, "source_adapter_unknown", "unknown source adapter", 422},
		{`"http":[{"dataset":"events","query_template":{"sql":"secret"}}]`, "source_config_invalid", "query_template", 400},
		{`"http":[{"dataset":"events","index":"secret"}]`, "source_config_invalid", "index", 400},
		{`"datasets":[{"adapter":"elasticsearch","tool":"secret"}]`, "source_config_invalid", "tool", 400},
		{`"datasets":[{"adapter":"elasticsearch","query_template":{"sql":"secret"}}]`, "source_config_invalid", "query_template", 422},
		{`"datasets":[{"adapter":"elasticsearch","query_templates":[]}]`, "source_config_invalid", "query_templates", 422},
	} {
		for _, save := range []bool{true, false} {
			prefix := "{"
			if save {
				prefix = header
			}
			req := httptest.NewRequest("POST", "/", strings.NewReader(prefix+tt.body+"}"))
			req.Header.Set("Accept", "application/json")
			req.SetPathValue("project", "P")
			req.SetPathValue("code", "events")
			out := httptest.NewRecorder()
			if save {
				d.saveProjectDraft(out, req)
			} else {
				d.capabilities(out, req)
			}
			got := out.Body.String()
			if out.Code != tt.status || !strings.Contains(got, tt.code) || !strings.Contains(got, tt.field) || strings.Contains(got, "secret") {
				t.Fatal(save, out.Code, got)
			}
		}
	}
}

type sourceFixture struct {
	BindingStore
	binding catalog.PublishedSourceBinding
}

func (s sourceFixture) ReadSourceBinding(_ context.Context, project, pub, dataset string) (catalog.PublishedSourceBinding, error) {
	if project != "P" || pub != declarationID || dataset != "events" {
		return catalog.PublishedSourceBinding{}, catalog.ErrBindingNotFound
	}
	return s.binding, nil
}

type blockedSource struct{ calls atomic.Int32 }

func (b *blockedSource) Read(ctx context.Context, q source.Query) (source.Page, error) {
	b.calls.Add(1)
	if q.BindingScope != declarationID+"/id/digest" {
		return source.Page{}, errors.New("unexpected evidence")
	}
	<-ctx.Done()
	return source.Page{}, ctx.Err()
}

func TestSourceTemplateGuardOwnership(t *testing.T) {
	var resolved, checked int
	plans := errors.New("stale template")
	r, err := registry.New(registry.Adapter{
		Name: "http",
		Observation: func(string, catalog.SourceBinding) (source.ObservationReader, error) {
			resolved++
			return new(blockedSource), nil
		},
		CheckTemplates: func(string, catalog.SourceBinding) error {
			checked++
			return plans
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	d := Directory{Sources: r}
	b := catalog.BoundDraft{Scope: "P", HTTP: []catalog.HTTPBinding{{Dataset: "events", Service: "east", Path: "/events", Contract: "v1"}}}
	if err := d.ValidateRegistrations(b); err != nil || resolved != 1 || checked != 0 {
		t.Fatal("transaction repeats template checks", err, resolved, checked)
	}
	if err := d.ValidateSources(b); !errors.Is(err, errSourceRegistration) || resolved != 2 || checked != 1 {
		t.Fatal("release inspection skipped template checks", err, resolved, checked)
	}
}

func TestRegisteredReaderDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := catalog.HTTPBinding{Dataset: "events", Service: "east", Path: "/events", Contract: "v1"}
		b, err := h.SourceBinding()
		if err != nil {
			t.Fatal(err)
		}
		probe := new(blockedSource)
		var alternate atomic.Int32
		selected := registry.Adapter{Name: "http", Observation: func(project string, input catalog.SourceBinding) (source.ObservationReader, error) {
			got, err := input.HTTP()
			if err != nil || got != h || project != "P" {
				return nil, catalog.ErrInvalidBinding
			}
			return probe, nil
		}}
		other := registry.Adapter{Name: "elasticsearch", Observation: func(string, catalog.SourceBinding) (source.ObservationReader, error) {
			alternate.Add(1)
			return probe, nil
		}}
		r, err := registry.New(selected, other)
		if err != nil {
			t.Fatal(err)
		}
		d := Directory{Sources: r, Bindings: sourceFixture{binding: catalog.PublishedSourceBinding{ID: "id", Digest: "digest", SourceBinding: b}}}
		if err := d.ValidateSources(catalog.BoundDraft{Scope: "P", HTTP: []catalog.HTTPBinding{h}}); err != nil || probe.calls.Load() != 0 {
			t.Fatal(err)
		}
		out, duration := requestProjectRead(t, d, "publications/"+declarationID+"/observations/events", `{"object_id":"x","start_us":0,"end_us":10,"as_of_us":11}`)
		if out.Code != 504 || duration != budget.Query || probe.calls.Load() != 1 || alternate.Load() != 0 || !strings.Contains(out.Body.String(), "observation source timeout") {
			t.Fatal(out.Code, duration, out.Body.String(), probe.calls.Load(), alternate.Load())
		}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if _, _, err := d.resolveObservation(ctx, "P", declarationID, "events"); !errors.Is(err, context.Canceled) || probe.calls.Load() != 1 {
			t.Fatal(err)
		}
	})
}

func TestSameServiceScopedConcurrentReads(t *testing.T) {
	var p, q atomic.Int32
	server := func(calls *atomic.Int32) string {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			_, _ = fmt.Fprint(w, `{"object_id":"x","existence":"present","items":[],"coverage":{"complete":true}}`)
		}))
		t.Cleanup(s.Close)
		return s.URL
	}
	registered, err := httpobs.NewRegistry(fmt.Sprintf(`[{"scope":"P","service":"east","url":"%s/events","contract":"v1"},{"scope":"Q","service":"east","url":"%s/events","contract":"v1"}]`, server(&p), server(&q)))
	if err != nil {
		t.Fatal(err)
	}
	h := catalog.HTTPBinding{Dataset: "events", Service: "east", Path: "/events", Contract: "v1"}
	b, err := h.SourceBinding()
	if err != nil {
		t.Fatal(err)
	}
	d := Directory{ObservationSources: registered, Bindings: sourceFixture{binding: catalog.PublishedSourceBinding{ID: "id", Digest: "digest", SourceBinding: b}}}
	if err := d.ConfigureSources(); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			out, _ := requestProjectRead(t, d, "publications/"+declarationID+"/observations/events", `{"object_id":"x","start_us":0,"end_us":10,"as_of_us":11}`)
			if out.Code != 200 {
				t.Error(out.Code, out.Body.String())
			}
		})
	}
	wg.Wait()
	if p.Load() != 8 || q.Load() != 0 {
		t.Fatal(p.Load(), q.Load())
	}
}
