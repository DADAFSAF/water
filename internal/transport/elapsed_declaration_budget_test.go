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
)

type elapsedDeclarationProbe struct {
	BindingStore
	failure error
	delayed bool
}

type delayedPublication struct {
	BindingStore
	calls int
}

func (p *delayedPublication) ActivePublication(ctx context.Context, _, _ string, _ time.Time) (string, error) {
	p.calls++
	<-ctx.Done()
	return "", catalog.ErrNoActivePublication
}

func TestInterruptedPublicationSelection(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store := new(delayedPublication)
		d := Directory{Bindings: store}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		for _, target := range []readTarget{{definition: declarationID}, {publication: declarationID}} {
			w := httptest.NewRecorder()
			r := httptest.NewRequestWithContext(ctx, "POST", "/", nil)
			if _, ok := d.pinRead(ctx, w, r, target, time.Now()); ok || w.Code != 504 || store.calls != 0 {
				t.Errorf("canceled selection: ok=%t status=%d lookups=%d", ok, w.Code, store.calls)
			}
		}
		out, elapsed := requestPublishedElapsed(t, d, "definitions")
		if out.Code != 504 || elapsed != budget.Query || !strings.Contains(out.Body.String(), "gateway_timeout") {
			t.Fatal(out.Code, elapsed, out.Body.String())
		}
	})
}

const declarationID = "11111111-1111-1111-1111-111111111111"

func (elapsedDeclarationProbe) ActivePublication(context.Context, string, string, time.Time) (string, error) {
	return declarationID, nil
}

func (p elapsedDeclarationProbe) ReadElapsedSpec(ctx context.Context, _, _ string) (catalog.ElapsedSpec, error) {
	if p.delayed && p.failure != nil {
		<-ctx.Done()
	}
	if p.failure != nil {
		return catalog.ElapsedSpec{}, p.failure
	}
	<-ctx.Done()
	return catalog.ElapsedSpec{}, fmt.Errorf("read elapsed declaration: %w", ctx.Err())
}

func TestPublishedElapsedDeclarationErrors(t *testing.T) {
	reg, err := httpobs.NewRegistry(`[{"scope":"P","service":"unused","contract":"v1","url":"http://127.0.0.1:1/events"}]`)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name    string
		failure error
		status  int
		code    string
		elapsed time.Duration
	}{
		{"timeout", nil, http.StatusGatewayTimeout, "gateway_timeout", budget.Query},
		{"driver error at deadline", errors.New("query interrupted"), http.StatusGatewayTimeout, "gateway_timeout", budget.Query},
		{"missing", catalog.ErrElapsedNotFound, http.StatusNotFound, "not_found", 0},
		{"unavailable", errors.New("catalog down"), http.StatusServiceUnavailable, "catalog_unavailable", 0},
	} {
		for _, kind := range []string{"publications", "definitions"} {
			t.Run(kind+"/"+tc.name, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					d := Directory{Bindings: elapsedDeclarationProbe{failure: tc.failure, delayed: tc.elapsed > 0}, ObservationSources: reg}
					out, elapsed := requestPublishedElapsed(t, d, kind)
					if out.Code != tc.status || elapsed != tc.elapsed ||
						!strings.Contains(out.Body.String(), `"code":"`+tc.code+`"`) {
						t.Fatalf("unexpected declaration failure: status=%d elapsed=%v body=%s", out.Code, elapsed, out.Body)
					}
				})
			})
		}
	}
}

func requestPublishedElapsed(t *testing.T, d Directory, kind string) (*httptest.ResponseRecorder, time.Duration) {
	t.Helper()
	const token = "test-elapsed-authorization-token-01"
	handler := d.Routes(nil, nil, []Client{{Name: "reader", Scope: "P", Token: token, Queries: true}}, nil, nil, nil)
	r := httptest.NewRequest(http.MethodPost, "/v1/projects/P/"+kind+"/"+declarationID+"/elapsed",
		strings.NewReader(`{"object_id":"order","start_us":0,"end_us":10,"as_of_us":20}`))
	r.Header.Set("Authorization", "Bearer "+token)
	r.Header.Set("Accept", "application/json")
	out := httptest.NewRecorder()
	start := time.Now()
	handler.ServeHTTP(out, r)
	return out, time.Since(start)
}
