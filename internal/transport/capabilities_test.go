package transport

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/DADAFSAF/water/internal/catalog"
)

type capabilityProbe struct {
	BindingStore
	calls int
}

// ReadSourceBinding injects a timeout after one successful lookup.
func (p *capabilityProbe) ReadSourceBinding(_ context.Context, _, _, name string) (catalog.PublishedSourceBinding, error) {
	p.calls++
	if p.calls == 2 {
		return catalog.PublishedSourceBinding{}, context.DeadlineExceeded
	}
	b, err := (catalog.HTTPBinding{Dataset: name, Service: "missing", Contract: "v1", Path: "/events"}).SourceBinding()
	return catalog.PublishedSourceBinding{ID: "id-" + name, Digest: "digest", SourceBinding: b}, err
}

func TestCapabilityRequestScopeAndRecovery(t *testing.T) {
	store := new(capabilityProbe)
	h := previewRouter(Directory{Bindings: store})
	const root = "/v1/projects/P/"
	const published = root + "publications/11111111-1111-4111-8111-111111111111/source-capabilities"
	const candidate = root + "source-capabilities"
	const draft = `{"http":[{"dataset":"begin","service":"missing","contract":"v1","path":"/events"}]}`
	const names = `{"datasets":["begin","end"]}`
	run := func(ctx context.Context, key, path, body string, status int) {
		t.Helper()
		r := httptest.NewRequestWithContext(ctx, "POST", path, strings.NewReader(body))
		r = WithClient(r, map[string]string{"a": "both", "b": "reader", "c": "editor", "d": "other"}[key])
		r.Header.Set("Accept", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		got := w.Body.String()
		if w.Code != status || (status == 200) != strings.Contains(got, `"items":`) {
			t.Fatal(status, w.Code, got)
		}
		if status == 200 && !strings.Contains(got, `"code":"source_unconfigured"`) {
			t.Fatal(got)
		}
	}
	run(t.Context(), "b", candidate, draft, 403)
	run(t.Context(), "c", candidate, draft, 200)
	run(t.Context(), "d", published, names, 403)
	run(t.Context(), "b", published, `{"datasets":["begin","begin"]}`, 400)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	run(ctx, "b", published, names, 504)
	if store.calls != 0 {
		t.Fatal(store.calls)
	}
	run(t.Context(), "b", published, names, 504)
	run(t.Context(), "c", published, names, 200)
	run(t.Context(), "b", published, names, 200)
	if store.calls != 6 {
		t.Fatal("unexpected cache or retry", store.calls)
	}
}
