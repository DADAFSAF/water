package transport

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/DADAFSAF/water/internal/catalog"
	"github.com/DADAFSAF/water/internal/source/httpobs"
	"github.com/DADAFSAF/water/internal/source/infra"
)

type budgetReleaseStore struct {
	*toolReleaseStore
	remaining time.Duration
}

// SwitchProjectDraft captures only the transaction deadline.
func (s *budgetReleaseStore) SwitchProjectDraft(ctx context.Context, c catalog.Change) (string, error) {
	deadline, _ := ctx.Deadline()
	s.remaining = time.Until(deadline)
	return s.toolReleaseStore.SwitchProjectDraft(ctx, c)
}

func TestReleaseDiscoveryBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const config = `[{"scope":"P","source_project":"P","service":"audit","tool":"one","contract":"v1","input_schema":{"type":"object"},"output_schema":{"type":"object"}},{"scope":"P","source_project":"P","service":"audit","tool":"two","contract":"v1","input_schema":{"type":"object"},"output_schema":{"type":"object"}}]`
		delay := 3 * time.Second
		calls := 0
		reg, err := (*httpobs.Registry)(nil).WithTools(config, func(ctx context.Context, _ httpobs.Tool, args json.RawMessage) (json.RawMessage, error) {
			calls++
			if args != nil {
				t.Fatal("unexpected business call")
			}
			select {
			case <-time.After(delay):
			case <-ctx.Done():
			}
			return nil, nil
		})
		if err != nil {
			t.Fatal(err)
		}
		draft := catalog.BoundDraft{Scope: "P"}
		for _, name := range []string{"one", "two"} {
			draft.HTTP = append(draft.HTTP, catalog.HTTPBinding{Dataset: name, Service: "audit", Contract: "v1", Path: httpobs.ToolPath + "P/" + name})
		}
		store := &budgetReleaseStore{toolReleaseStore: &toolReleaseStore{draft: draft}}
		d := Directory{Bindings: store, ObservationSources: reg, ProjectLookup: func(context.Context, string) (infra.Registration, error) {
			return infra.Registration{Exists: true, Classified: true, MCP: true}, nil
		}}
		submit := func(parent time.Duration, want int) {
			ctx, cancel := context.WithTimeout(t.Context(), parent)
			defer cancel()
			r := d.withProject(httptest.NewRequestWithContext(ctx, "POST", "/", strings.NewReader(`{"revision":1,"request_id":"new"}`)))
			r.SetPathValue("project", "P")
			r.SetPathValue("definition", declarationID)
			r.Header.Set("Accept", "application/json")
			w := httptest.NewRecorder()
			d.publishProjectDraft(w, r)
			if w.Code != want || want == 503 && !strings.Contains(w.Body.String(), "mcp_discovery_timeout") {
				t.Fatal(w.Code, w.Body)
			}
		}
		submit(time.Minute, 201)
		if store.remaining != releaseWrite || calls != 2 {
			t.Fatal(store.remaining, calls)
		}
		submit(time.Second, 503)
		if store.switches != 1 || calls != 3 {
			t.Fatal(store.switches, calls)
		}
		delay = 30 * time.Second
		start := time.Now()
		submit(time.Minute, 503)
		if time.Since(start) != releaseChecks || store.switches != 1 {
			t.Fatal(time.Since(start), store.switches)
		}
		delay = time.Second
		submit(4*time.Second, 201)
		if store.remaining != 2*time.Second || store.switches != 2 {
			t.Fatal(store.remaining, store.switches)
		}
	})
}
