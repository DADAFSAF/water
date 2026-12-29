package transport

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/DADAFSAF/water/internal/budget"

	"github.com/DADAFSAF/water/internal/catalog"
	"github.com/DADAFSAF/water/internal/source/httpobs"
)

const previewBody = `{"revision":2,"object_id":"order","start_us":0,"end_us":10,"as_of_us":20}`

type draftCompletedAtDeadline struct{ BindingStore }

func (draftCompletedAtDeadline) ReadProjectDraft(ctx context.Context, _, _ string) (catalog.ProjectDraft, error) {
	<-ctx.Done()
	return catalog.ProjectDraft{Definition: "definition", Revision: 2, BoundDraft: catalog.BoundDraft{
		Scope: "P", Elapsed: &catalog.ElapsedSpec{Start: "paid", End: "received"},
		HTTP: []catalog.HTTPBinding{
			{Dataset: "paid", Service: "pay", Path: "/payments", Contract: "v1"},
			{Dataset: "received", Service: "order", Path: "/receipts", Contract: "v2"},
		},
	}}, nil
}

func requestDraftPreview(t *testing.T, bindings BindingStore, body string) *httptest.ResponseRecorder {
	t.Helper()
	const token = "test-draft-authorization-token-01"
	reg, err := httpobs.NewRegistry(`[{"scope":"P","service":"unused","contract":"v1","url":"http://127.0.0.1:1/events"}]`)
	if err != nil {
		t.Fatal(err)
	}
	d := Directory{Bindings: bindings, ObservationSources: reg}
	client := Client{Name: "reader", Scope: "P", Token: token, Queries: true, Directory: true}
	handler := d.Routes(nil, nil, []Client{client}, nil, nil, nil)
	r := httptest.NewRequest(http.MethodPost, "/v1/projects/P/definitions/shipping/draft/elapsed",
		strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+token)
	r.Header.Set("Accept", "application/json")
	out := httptest.NewRecorder()
	handler.ServeHTTP(out, r)
	return out
}

func TestPreviewElapsedPreservesDraftAtDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		out := requestDraftPreview(t, draftCompletedAtDeadline{}, previewBody)
		var got struct {
			Definition string `json:"definition_id"`
			Revision   int64  `json:"draft_revision"`
			elapsedEvidence
		}
		if out.Code != http.StatusOK || json.Unmarshal(out.Body.Bytes(), &got) != nil {
			t.Fatalf("unexpected preview response: %d %s", out.Code, out.Body)
		}
		if got.Definition != "definition" || got.Revision != 2 || got.Reason != "incomplete_evidence" || got.Elapsed != nil || got.Value != nil {
			t.Fatalf("lost draft scope or calculated elapsed: %s", out.Body)
		}
		for i, side := range []elapsedSide{got.Start, got.End} {
			if side.Reason != "source_timeout" || side.Page != nil || side.Pages != 0 ||
				side.Service != [2]string{"pay", "order"}[i] || side.Contract != [2]string{"v1", "v2"}[i] {
				t.Fatalf("unexpected side %d: %+v", i, side)
			}
		}
	})
}

type draftTimedOut struct {
	BindingStore
	driverError bool
}

func (p draftTimedOut) ReadProjectDraft(ctx context.Context, _, _ string) (catalog.ProjectDraft, error) {
	<-ctx.Done()
	if p.driverError {
		return catalog.ProjectDraft{}, catalog.ErrProjectDraftNotFound
	}
	return catalog.ProjectDraft{}, ctx.Err()
}

func TestPreviewElapsedDraftReadTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for _, driverError := range []bool{false, true} {
			start := time.Now()
			out := requestDraftPreview(t, draftTimedOut{driverError: driverError}, previewBody)
			if out.Code != http.StatusGatewayTimeout || time.Since(start) != budget.Query ||
				!strings.Contains(out.Body.String(), `"code":"gateway_timeout"`) {
				t.Fatalf("unexpected draft read failure: status=%d elapsed=%v body=%s", out.Code, time.Since(start), out.Body)
			}
		}
	})
}

func TestDraftRejectsMixedClocks(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for _, field := range []string{`"day":"today","time_zone":"UTC"`, `"time_zone":"UTC"`} {
			body := strings.TrimSuffix(previewBody, "}") + "," + field + "}"
			if got := requestDraftPreview(t, draftTimedOut{}, body); got.Code != http.StatusBadRequest {
				t.Errorf("%s: expected 400 before draft lookup, got %d", field, got.Code)
			}
		}
	})
}

type wrongPreviewProject struct{ BindingStore }

func (wrongPreviewProject) ReadProjectDraft(context.Context, string, string) (catalog.ProjectDraft, error) {
	return catalog.ProjectDraft{Definition: "other", Revision: 2, BoundDraft: catalog.BoundDraft{Scope: "Q", Elapsed: &catalog.ElapsedSpec{Start: "a", End: "b"}}}, nil
}

func TestPreviewElapsedRejectsMismatchedProject(t *testing.T) {
	out := requestDraftPreview(t, wrongPreviewProject{}, previewBody)
	if out.Code != 422 || !strings.Contains(out.Body.String(), `"code":"source_project_mapping"`) || strings.Contains(out.Body.String(), "other") {
		t.Fatal(out.Code, out.Body)
	}
}

func TestElapsedPreviewCancelledBeforeDraft(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	store := new(observationDraftStore)
	req := httptest.NewRequestWithContext(ctx, "POST", "/v1/projects/P/definitions/sample/draft/elapsed", strings.NewReader(previewBody))
	req.Header.Set("Authorization", "Bearer "+strings.Repeat("a", 32))
	out := httptest.NewRecorder()
	previewRouter(Directory{Bindings: store}).ServeHTTP(out, req)
	if out.Code != http.StatusGatewayTimeout || store.calls.Load() != 0 {
		t.Fatal(out.Code, store.calls.Load(), out.Body)
	}
}
