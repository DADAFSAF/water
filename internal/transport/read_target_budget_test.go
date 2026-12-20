package transport

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/DADAFSAF/water/internal/budget"
	"github.com/DADAFSAF/water/internal/catalog"
	"github.com/DADAFSAF/water/internal/source/httpobs"
	pg "github.com/DADAFSAF/water/internal/source/postgres"
)

type activePublicationFailure struct {
	BindingStore
	failure  error
	resolved bool
}

func (s activePublicationFailure) ActivePublication(ctx context.Context, _, _ string, _ time.Time) (string, error) {
	if s.failure != nil {
		return "", s.failure
	}
	<-ctx.Done()
	if s.resolved {
		return declarationID, nil
	}
	return "", fmt.Errorf("select active publication: %w", ctx.Err())
}

func TestDefinitionReadPublicationFailures(t *testing.T) {
	reg, err := httpobs.NewRegistry(`[{"scope":"P","service":"unused","contract":"v1","url":"http://127.0.0.1:1/events"}]`)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, path, body string
		failure          error
		status           int
		resolved         bool
	}{
		{"elapsed", "/elapsed", `{"object_id":"x","start_us":0,"end_us":10}`, nil, 504, false},
		{"observations", "/observations/events", `{"object_id":"x","start_us":0,"end_us":10}`, nil, 504, false},
		{"count", "/counts/events", `{"start_us":0,"end_us":10}`, nil, 504, false},
		{"details", "/counts/events/details", `{"start_us":0,"end_us":10,"page":1,"page_size":10}`, nil, 504, false},
		{"trend", "/counts/events/trend", `{"day":"2026-12-01","time_zone":"UTC"}`, nil, 504, false},
		{"template", "/sql-results/events", `{"start_us":0,"end_us":10,"page":1,"page_size":10}`, nil, 504, false},
		{"release at deadline", "/elapsed", `{"object_id":"x","start_us":0,"end_us":10}`, nil, 504, true},
		{"no release", "/elapsed", `{"object_id":"x","start_us":0,"end_us":10}`, catalog.ErrNoActivePublication, 404, false},
		{"catalog failure", "/elapsed", `{"object_id":"x","start_us":0,"end_us":10}`, errors.New("catalog down"), 503, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				d := Directory{Bindings: activePublicationFailure{failure: tc.failure, resolved: tc.resolved}, ObservationSources: reg, CountSources: &pg.CountRegistry{}}
				out, elapsed := requestDefinitionRead(t, d, tc.path, tc.body)
				if out.Code != tc.status || (tc.status == 504 && elapsed != budget.Query) {
					t.Fatalf("status=%d elapsed=%v body=%s", out.Code, elapsed, out.Body)
				}
				if tc.status == 504 && !strings.Contains(out.Body.String(), `"code":"gateway_timeout"`) {
					t.Fatalf("unexpected error response: %s", out.Body)
				}
			})
		})
	}
}

func requestDefinitionRead(t *testing.T, d Directory, path, body string) (*httptest.ResponseRecorder, time.Duration) {
	t.Helper()
	const token = "test-definition-read-token-000001"
	h := d.Routes(nil, nil, []Client{{Name: "reader", Scope: "P", Token: token, Queries: true}}, nil, nil, nil)
	r := httptest.NewRequest(http.MethodPost, "/v1/projects/P/definitions/"+declarationID+path, strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+token)
	r.Header.Set("Accept", "application/json")
	out := httptest.NewRecorder()
	start := time.Now()
	h.ServeHTTP(out, r)
	return out, time.Since(start)
}
