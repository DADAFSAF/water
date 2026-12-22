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
	return requestProjectRead(t, d, "definitions/"+declarationID+path, body)
}

func requestProjectRead(t *testing.T, d Directory, path, body string) (*httptest.ResponseRecorder, time.Duration) {
	t.Helper()
	const token = "test-definition-read-token-000001"
	h := d.Routes(nil, nil, []Client{{Name: "reader", Scope: "P", Token: token, Queries: true}}, nil, nil, nil)
	r := httptest.NewRequest(http.MethodPost, "/v1/projects/P/"+path, strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+token)
	r.Header.Set("Accept", "application/json")
	out := httptest.NewRecorder()
	start := time.Now()
	h.ServeHTTP(out, r)
	return out, time.Since(start)
}

func TestReadRejectsNullClocksBeforePublicationLookup(t *testing.T) {
	reg, err := httpobs.NewRegistry(`[{"scope":"P","service":"unused","contract":"v1","url":"http://127.0.0.1:1/events"}]`)
	if err != nil {
		t.Fatal(err)
	}
	d := Directory{Bindings: activePublicationFailure{failure: catalog.ErrNoActivePublication}, ObservationSources: reg, CountSources: &pg.CountRegistry{}}
	for _, tc := range []struct{ path, body string }{
		{"/counts/events", `{"start_us":0,"end_us":10,"day":null}`},
		{"/counts/events/details", `{"start_us":0,"end_us":10,"time_zone":"","page":1,"page_size":10}`},
		{"/observations/events", `{"object_id":"x","start_us":0,"end_us":10,"cursor":null}`},
		{"/observations/events", `{"object_id":"x","start_us":0,"end_us":10,"limit":null}`},
		{"/observations/events", `{"object_id":"x","start_us":0,"end_us":10,"page_size":null}`},
		{"/observations/events", `{"object_id":"x","start_us":0,"end_us":10,"time_zone":null}`},
		{"/observations/events", `{"object_id":"x","start_us":0,"end_us":10,"day":""}`},
		{"/elapsed", `{"object_id":"x","start_us":0,"end_us":10,"as_of_us":null}`},
		{"/observations/events", `{"object_id":"x","day":"today","time_zone":"UTC","as_of_us":null}`},
		{"/counts/events", `{"start_us":0,"end_us":10,"structure_at_us":null}`},
		{"/counts/events/details", `{"start_us":0,"end_us":10,"page":1,"page_size":10,"as_of_us":null}`},
		{"/counts/events/trend", `{"day":"today","time_zone":"UTC","start_us":null}`},
		{"/sql-results/events", `{"start_us":0,"end_us":10,"page":1,"page_size":10,"as_of_us":null}`},
	} {
		out, _ := requestDefinitionRead(t, d, tc.path, tc.body)
		if out.Code != 400 {
			t.Errorf("%s: expected 400, got %d", tc.path, out.Code)
		}
	}
}

func TestCountOptionsBeforePublicationLookup(t *testing.T) {
	d := Directory{Bindings: activePublicationFailure{failure: catalog.ErrNoActivePublication}, CountSources: &pg.CountRegistry{}}
	const window = `{"day":"today","time_zone":"UTC",`
	for _, tc := range []struct {
		suffix, options string
		want            int
	}{
		{"", `"outcome":null`, 400},
		{"", `"outcome":""`, 400},
		{"", `"min_duration_us":null`, 400},
		{"", `"require_complete":null`, 400},
		{"", `"page":null`, 400},
		{"/details", `"page":1,"page_size":10,"assignment_at_event":null`, 400},
		{"/details", `"page":1,"page_size":10,"outcome":null`, 400},
		{"/trend", `"group_by":null`, 400},
		{"/trend", `"group_by":""`, 400},
		{"/trend", `"slice":null`, 400},
		{"/trend", `"slice":{"channel":null},"assignment_at_event":false`, 404},
		{"", `"require_complete":false,"outcome":"unknown"`, 404},
	} {
		out, _ := requestDefinitionRead(t, d, "/counts/events"+tc.suffix, window+tc.options+"}")
		if out.Code != tc.want {
			t.Errorf("%s %s: expected %d, got %d: %s", tc.suffix, tc.options, tc.want, out.Code, out.Body)
		}
	}
}
