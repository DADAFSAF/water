package transport

import (
	"context"
	"database/sql"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/DADAFSAF/water/internal/core/semantic"
)

type missing struct{ t *testing.T }

func (m missing) Read(_ context.Context, scope, pub string) (semantic.Definition, error) {
	if scope != "fixed" || pub != "00000000-0000-0000-0000-000000000001" {
		m.t.Fatal("unexpected scope or publication")
	}
	return semantic.Definition{}, sql.ErrNoRows
}

func TestTimeline(t *testing.T) {
	data, err := os.ReadFile("../../testdata/lifecycle/request.json")
	if err != nil {
		t.Fatal(err)
	}
	h := Handler(missing{t}, func(context.Context) error { return sql.ErrConnDone }, "fixed", "secret")
	for _, tc := range []struct {
		body, token string
		status      int
	}{
		{string(data), "", 401}, {string(data), "secret", 200},
		{string(data) + "{}", "secret", 400},
		{`{"sql":"select 1"}`, "secret", 400},
		{`{"publication":"invalid"}`, "secret", 400},
		{`{"publication":"00000000-0000-0000-0000-000000000001"}`, "secret", 404},
	} {
		r := httptest.NewRequest("POST", "/v1/timeline", strings.NewReader(tc.body))
		r.Header.Set("Authorization", "Bearer "+tc.token)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.status || (w.Code == 200 && !strings.Contains(w.Body.String(), `"End":"2026-01-01T10:30:00Z"`)) {
			t.Fatalf("%d: %s", w.Code, w.Body.String())
		}
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/readyz", nil))
	if w.Code != 503 {
		t.Fatal(w.Code)
	}
}

func TestTimelineIndependentCutoff(t *testing.T) {
	data, err := os.ReadFile("../../testdata/lifecycle/request.json")
	if err != nil {
		t.Fatal(err)
	}
	h := Handler(missing{t}, nil, "fixed", "secret")
	for _, tc := range []struct {
		cut    string
		status int
		end    bool
	}{
		{"1767263400000000", 200, false}, {"1767263460000000", 200, true}, {"0", 200, false}, {"null", 400, false},
	} {
		body := strings.Replace(string(data), "{", `{"as_of_us":`+tc.cut+",", 1)
		req := httptest.NewRequest("POST", "/v1/timeline", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer secret")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != tc.status || strings.Contains(w.Body.String(), `"End":"2026-01-01T10:30:00Z"`) != tc.end {
			t.Fatal(tc, w.Body.String())
		}
	}
}
