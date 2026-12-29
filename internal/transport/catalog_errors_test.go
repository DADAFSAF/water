package transport

import (
	"context"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/DADAFSAF/water/internal/catalog"
)

type failedPublication struct {
	BindingStore
	DirectoryStore
	cause error
}

// SwitchProjectDraft injects a catalog failure at the write boundary.
func (s failedPublication) SwitchProjectDraft(context.Context, catalog.Change) (string, error) {
	return "", s.cause
}

func TestPublicationFailureCodes(t *testing.T) {
	for _, tc := range []struct {
		cause  error
		status int
		code   string
	}{
		{context.DeadlineExceeded, 504, "catalog_query_timeout"},
		{context.Canceled, 504, "catalog_query_canceled"},
		{errors.New("private database error"), 503, "catalog_unavailable"},
		{catalog.ErrConflict, 409, "publication_conflict"},
		{errors.Join(context.DeadlineExceeded, catalog.ErrPublicationUnconfirmed), 503, "publication_unconfirmed"},
	} {
		store := failedPublication{cause: tc.cause}
		d := Directory{Bindings: store, Store: store, ProjectExists: func(context.Context, string) (bool, error) { return true, nil }}
		r := httptest.NewRequest("POST", "/v1/projects/P/definitions/"+declarationID+"/publications", strings.NewReader(`{"revision":1,"request_id":"a"}`))
		r.Header.Set("Accept", "application/json")
		r.Header.Set("Authorization", "Bearer "+strings.Repeat("a", 32))
		w := httptest.NewRecorder()
		previewRouter(d).ServeHTTP(w, r)
		if w.Code != tc.status || !strings.Contains(w.Body.String(), tc.code) || strings.Contains(w.Body.String(), "private") {
			t.Fatal(tc, w.Code, w.Body)
		}
	}
}

func TestDirectoryFailureCodes(t *testing.T) {
	for err, code := range map[error]string{catalog.ErrEndpointType: "endpoint_type_invalid", catalog.ErrDirectoryPeriod: "endpoint_period_invalid", catalog.ErrDirectoryNotFound: "directory_not_found"} {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "/", nil)
		r.Header.Set("Accept", "application/json")
		if !directoryFailure(w, r, err) || !strings.Contains(w.Body.String(), code) {
			t.Fatal(err, w.Body)
		}
	}
}
