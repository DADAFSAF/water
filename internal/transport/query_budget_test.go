package transport

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"testing"
	"testing/synctest"
	"time"

	"github.com/DADAFSAF/water/internal/core/semantic"
)

type delayedDefinition struct {
	delay      time.Duration
	definition string
}

func (d delayedDefinition) Read(ctx context.Context, _, _ string) (semantic.Definition, error) {
	select {
	case <-ctx.Done():
		return semantic.Definition{}, ctx.Err()
	case <-time.After(d.delay):
		return semantic.Parse([]byte(d.definition))
	}
}

func TestTimelineBudget(t *testing.T) {
	raw, err := os.ReadFile("../../testdata/lifecycle/request.json")
	if err != nil {
		t.Fatal(err)
	}
	var input query
	if err := json.Unmarshal(raw, &input); err != nil {
		t.Fatal(err)
	}
	definition := input.Definition
	input.Definition = ""
	input.Publication = "00000000-0000-0000-0000-000000000001"
	body, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	synctest.Test(t, func(t *testing.T) {
		for _, tc := range []struct {
			delay, wait time.Duration
			code        int
		}{
			{6 * time.Second, 6 * time.Second, 200},
			{51 * time.Second, 50 * time.Second, 504},
		} {
			store := delayedDefinition{tc.delay, definition}
			r := httptest.NewRequest("POST", "/v1/timeline", bytes.NewReader(body))
			r.Header.Set("Authorization", "Bearer secret")
			w := httptest.NewRecorder()
			start := time.Now()
			Handler(store, nil, "fixed", "secret").ServeHTTP(w, r)
			if time.Since(start) != tc.wait || w.Code != tc.code {
				t.Fatalf("delay %v waited %v HTTP %d: %s", tc.delay, time.Since(start), w.Code, w.Body.String())
			}
		}
	})
}
