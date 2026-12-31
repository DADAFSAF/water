package transport

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

// TestDeploymentProbe verifies the status observed by the deployment worker.
func TestDeploymentProbe(t *testing.T) {
	probe := func(h http.Handler, path string, want int) {
		t.Helper()
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil))
		if w.Code != want {
			t.Fatalf("%s: got %d, want %d", path, w.Code, want)
		}
		if path == "/readyz" && w.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("readiness response may be cached")
		}
		if want == 200 && w.Body.Len() != 0 {
			t.Fatal("expected empty probe body")
		}
	}
	var issue error
	h := Handler(nil, func(context.Context) error { return issue }, "default")
	for _, want := range []int{503, 200, 503} {
		issue = context.DeadlineExceeded
		if want == 200 {
			issue = nil
		}
		probe(h, "/readyz", want)
	}
}
