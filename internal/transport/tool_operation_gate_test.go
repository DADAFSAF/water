package transport

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"

	"github.com/DADAFSAF/water/internal/catalog"
	"github.com/DADAFSAF/water/internal/source/httpobs"
	"github.com/DADAFSAF/water/internal/source/infra"
)

type toolOperationStore struct {
	BindingStore
	h catalog.HTTPBinding
}

// ReadHTTPBinding returns the same publication as the capability endpoint.
func (s toolOperationStore) ReadHTTPBinding(context.Context, string, string, string) (catalog.PublishedHTTPBinding, error) {
	return catalog.PublishedHTTPBinding{ID: "id", Digest: "digest", HTTPBinding: s.h}, nil
}

// ReadSourceBinding exposes the stored binding through the generic registry.
func (s toolOperationStore) ReadSourceBinding(context.Context, string, string, string) (catalog.PublishedSourceBinding, error) {
	b, err := s.h.SourceBinding()
	return catalog.PublishedSourceBinding{ID: "id", Digest: "digest", SourceBinding: b}, err
}

func operationDirectory(t *testing.T, target string) (Directory, catalog.HTTPBinding) {
	t.Helper()
	config := `[{"scope":"P","source_project":"` + target + `","service":"audit","tool":"events","contract":"v1","input_schema":{"type":"object"},"output_schema":{"type":"object"}}]`
	reg, err := (*httpobs.Registry)(nil).WithTools(config, func(context.Context, httpobs.Tool, json.RawMessage) (json.RawMessage, error) {
		t.Error("unsupported operation reached the gateway")
		return nil, context.Canceled
	})
	if err != nil {
		t.Fatal(err)
	}
	h := catalog.HTTPBinding{Dataset: "events", Service: "audit", Path: httpobs.ToolPath + target + "/events", Contract: "v1"}
	return Directory{Bindings: toolOperationStore{h: h}, ObservationSources: reg}, h
}

func TestToolOperationReasons(t *testing.T) {
	for _, target := range []string{"P", "producer"} {
		t.Run(target, func(t *testing.T) {
			d, h := operationDirectory(t, target)
			enabled := true
			var failure error
			d.ProjectLookup = func(_ context.Context, id string) (infra.Registration, error) {
				if id == target {
					return infra.Registration{Exists: true, Classified: true, MCP: enabled}, failure
				}
				return infra.Registration{Exists: true, Classified: true}, nil
			}
			router := previewRouter(d)
			checkToolOperations(t, router, h, "", 422)
			enabled = false
			checkToolOperations(t, router, h, "mcp_category_changed", 422)
			if target != "P" {
				failure = context.DeadlineExceeded
				checkToolOperations(t, router, h, "project_lookup_timeout", 503)
				failure = context.Canceled
				checkToolOperations(t, router, h, "project_lookup_timeout", 503)
				failure = nil
			}
			enabled = true
			checkToolOperations(t, router, h, "", 422)
			disabled := d
			disabled.ObservationSources = nil
			checkToolOperations(t, previewRouter(disabled), h, "mcp_tool_unavailable", 422)
			checkToolOperations(t, previewRouter(d), h, "", 422)
		})
	}
}

func TestToolOperationConcurrentCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d, _ := operationDirectory(t, "producer")
		var lookups atomic.Int32
		d.ProjectLookup = func(ctx context.Context, id string) (infra.Registration, error) {
			if id == "producer" && lookups.Add(1) == 1 {
				<-ctx.Done() // Late success must not override the canceled request.
			}
			return infra.Registration{Exists: true, Classified: true, MCP: id == "producer"}, nil
		}
		router := previewRouter(d)
		read := func(ctx context.Context) *httptest.ResponseRecorder {
			const body = `{"object_id":"a","start_us":0,"end_us":10,"at_us":3,"as_of_us":12}`
			r := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/projects/P/publications/"+declarationID+"/analysis/events", strings.NewReader(body))
			r.Header.Set("Authorization", "Bearer "+strings.Repeat("a", 32))
			r.Header.Set("Accept", "application/json")
			out := httptest.NewRecorder()
			router.ServeHTTP(out, r)
			return out
		}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := make(chan *httptest.ResponseRecorder, 1)
		go func() { done <- read(ctx) }()
		synctest.Wait()
		second := read(t.Context())
		cancel()
		first := <-done
		if lookups.Load() != 2 || first.Code != 503 || !strings.Contains(first.Body.String(), "project_lookup_timeout") ||
			second.Code != 422 || !strings.Contains(second.Body.String(), "analysis_unsupported") {
			t.Fatal(lookups.Load(), first.Code, first.Body, second.Code, second.Body)
		}
	})
}

func checkToolOperations(t *testing.T, router http.Handler, h catalog.HTTPBinding, issue string, status int) {
	t.Helper()
	const pub = "publications/" + declarationID + "/"
	call := func(path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "/v1/projects/P/"+path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+strings.Repeat("a", 32))
		r.Header.Set("Accept", "application/json")
		out := httptest.NewRecorder()
		router.ServeHTTP(out, r)
		return out
	}
	expected := map[string]string{"member_sum": "member_sum_unsupported", "analysis": "analysis_unsupported", "aggregate": "aggregate_unsupported"}
	if issue != "" {
		expected["member_sum"], expected["analysis"] = issue, issue
	}
	raw, err := json.Marshal([]catalog.HTTPBinding{h})
	if err != nil {
		t.Fatal(err)
	}
	for path, body := range map[string]string{"source-capabilities": `{"http":` + string(raw) + `}`, pub + "source-capabilities": `{"datasets":["events"]}`} {
		out := call(path, body)
		var res struct {
			Items []capabilityRow `json:"items"`
		}
		if out.Code != 200 || json.Unmarshal(out.Body.Bytes(), &res) != nil || len(res.Items) != 1 {
			t.Fatalf("%s: %d %s", path, out.Code, out.Body)
		}
		for name, code := range expected {
			if got := res.Items[0].Operations[name]; got.Supported || got.Code != code {
				t.Errorf("%s %s: got %+v want %s", path, name, got, code)
			}
		}
	}
	for _, op := range []struct {
		name, path, body string
		status           int
	}{
		{"member_sum", "member-sums", `{"group_id":"g","membership_at_us":1,"sample_at_us":1,"as_of_us":2}`, status},
		{"analysis", "analysis", `{"object_id":"a","start_us":0,"end_us":10,"at_us":3,"as_of_us":12}`, status},
		{"aggregate", "counts", `{"start_us":0,"end_us":10,"as_of_us":12}`, 422},
	} {
		out := call(pub+op.path+"/events", op.body)
		var res struct {
			Code string `json:"code"`
		}
		if out.Code != op.status || json.Unmarshal(out.Body.Bytes(), &res) != nil || res.Code != expected[op.name] {
			t.Errorf("%s: got %d %s want %d %s", op.name, out.Code, out.Body, op.status, expected[op.name])
		}
	}
}
