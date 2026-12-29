package transport

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/DADAFSAF/water/internal/catalog"
	"github.com/DADAFSAF/water/internal/source/httpobs"
	"github.com/DADAFSAF/water/internal/source/infra"
)

func TestToolBindingIssueRecovery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const config = `[{"scope":"demo","source_project":"producer","service":"audit","tool":"events","contract":"v1","input_schema":{"type":"object"},"output_schema":{"type":"object"}}]`
		var discoveries, lookups atomic.Int32
		tools, err := (*httpobs.Registry)(nil).WithTools(config, func(_ context.Context, _ httpobs.Tool, args json.RawMessage) (json.RawMessage, error) {
			if args != nil {
				t.Error("unexpected business read")
			}
			discoveries.Add(1)
			return nil, nil
		})
		if err != nil {
			t.Fatal(err)
		}
		d := Directory{ObservationSources: tools, ProjectLookup: func(ctx context.Context, id string) (infra.Registration, error) {
			if id == "producer" && lookups.Add(1) <= 2 {
				<-ctx.Done() // A late successful lookup must not authorize either branch.
			}
			return infra.Registration{Exists: true, Classified: true, MCP: id == "producer"}, nil
		}}
		h := catalog.HTTPBinding{Service: "audit", Path: "/mcp-tools/producer/events", Contract: "v1", Dataset: "end"}
		req := d.withProject(httptest.NewRequest("GET", "/", nil))
		deadline, cancel := context.WithTimeout(req.Context(), 5*time.Second)
		defer cancel()
		b := catalog.BoundDraft{Scope: "demo", HTTP: []catalog.HTTPBinding{h}}
		if issue := d.releaseProject(deadline, b); issue == nil || issue.Code != "project_lookup_timeout" || issue.Dataset != "end" {
			t.Fatal(issue)
		}
		checkInterruptedBranches(t, d, h)
		if lookups.Load() != 2 || discoveries.Load() != 0 {
			t.Fatal(lookups.Load(), discoveries.Load())
		}
		ctx := d.withProject(httptest.NewRequest("GET", "/", nil)).Context()
		if issue := d.releaseProject(ctx, b); issue != nil || lookups.Load() != 3 || discoveries.Load() != 1 {
			t.Fatal(issue, lookups.Load(), discoveries.Load())
		}
		if issue := (Directory{}).releaseCompatibility(ctx, b); issue == nil || issue.Code != "mcp_tool_unavailable" || issue.Dataset != "end" {
			t.Fatal(issue)
		}
	})
}

func checkInterruptedBranches(t *testing.T, d Directory, h catalog.HTTPBinding) {
	t.Helper()
	req := d.withProject(httptest.NewRequest("GET", "/", nil))
	ctx, cancel := context.WithCancel(req.Context())
	defer cancel()
	if exists, err := d.projectIdentity(ctx, "demo"); !exists || err != nil {
		t.Fatal(exists, err)
	}
	results := make(chan error, 2)
	start := h
	start.Dataset = "start"
	go func() { results <- d.readGate(ctx, "demo", start) }()
	// Wait only for the first lookup. A second branch can block on sync.Once.
	synctest.Wait()
	go func() { results <- d.readGate(ctx, "demo", h) }()
	cancel()
	want := map[string]bool{"start": true, "end": true}
	for range 2 {
		err := <-results
		var issue *interfaceIssue
		if !errors.As(err, &issue) || issue.Code != "project_lookup_timeout" || !want[issue.dataset] {
			t.Fatal(err, want)
		}
		delete(want, issue.dataset)
	}
}

func TestReleaseCompatibilityRecovery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		web, err := httpobs.NewRegistry(`[{"scope":"P","service":"web","url":"http://127.0.0.1/items","contract":"v1"}]`)
		if err != nil {
			t.Fatal(err)
		}
		b := catalog.BoundDraft{Scope: "P", HTTP: []catalog.HTTPBinding{{Dataset: "items", Service: "web", Path: "/items", Contract: "v1"}}}
		for _, tc := range []struct {
			failure error
			code    string
		}{
			{infra.ErrIdentity, "project_identity_mismatch"},
			{errors.New("private cause"), "project_unavailable"},
			{context.Canceled, "project_lookup_timeout"},
			{context.DeadlineExceeded, "project_lookup_timeout"},
			{nil, "project_not_found"},
		} {
			calls := 0
			d := Directory{ObservationSources: web, ProjectLookup: func(ctx context.Context, id string) (infra.Registration, error) {
				calls++
				if calls == 1 {
					if errors.Is(tc.failure, context.DeadlineExceeded) {
						<-ctx.Done()
						return infra.Registration{Exists: true, Classified: true}, nil
					}
					return infra.Registration{}, tc.failure
				}
				return infra.Registration{Exists: true, Classified: true}, nil
			}}
			check := func() *releaseIssue {
				req := d.withProject(httptest.NewRequest("GET", "/", nil))
				ctx, cancel := context.WithTimeout(req.Context(), 5*time.Second)
				defer cancel()
				return d.releaseCompatibility(ctx, b)
			}
			if issue := check(); issue == nil || issue.Code != tc.code || issue.Message == "private cause" {
				t.Fatal(tc, issue)
			}
			if issue := check(); issue != nil || calls != 2 {
				t.Fatal(tc, issue, calls)
			}
		}
	})
}

func TestReleaseProjectScope(t *testing.T) {
	calls := 0
	d := Directory{Bindings: new(capabilityProbe), ProjectLookup: func(context.Context, string) (infra.Registration, error) {
		calls++
		return infra.Registration{Exists: true, Classified: true, MCP: true}, nil
	}}
	ctx := d.withProject(httptest.NewRequest("GET", "/", nil)).Context()
	b := catalog.BoundDraft{Scope: "P", Datasets: []catalog.DatasetBinding{{Dataset: "logs", Adapter: "elasticsearch"}}}
	if issue := d.releaseProject(ctx, b); issue != nil {
		t.Fatal(issue)
	}
	b.HTTP = []catalog.HTTPBinding{{Dataset: "clock"}}
	if issue := d.releaseProject(ctx, b); issue == nil || issue.Code != "mcp_tool_unavailable" || calls != 1 {
		t.Fatal(issue, calls)
	}
	// A read-only setup with a detail lookup and no separate existence hook
	// must use the same project gate as the full deployment.
	r := httptest.NewRequest("POST", "/v1/projects/P/source-capabilities", strings.NewReader(`{"http":[{"dataset":"clock","service":"web","contract":"v1","path":"/items"}]}`))
	r.Header.Set("Authorization", "Bearer "+strings.Repeat("c", 32))
	r.Header.Set("Accept", "application/json")
	w := httptest.NewRecorder()
	previewRouter(d).ServeHTTP(w, r)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"code":"mcp_tool_unavailable"`) || calls != 2 {
		t.Fatal(w.Code, w.Body, calls)
	}
}
