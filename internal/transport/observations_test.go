package transport

import (
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestObservations(t *testing.T) {
	data, err := os.ReadFile("../../testdata/lifecycle/facts-request.json")
	if err != nil {
		t.Fatal(err)
	}
	h := Handler(nil, nil, "fixed", "secret")
	call := func(body, token string, status int) string {
		t.Helper()
		w := httptest.NewRecorder()
		r := httptest.NewRequest("POST", "/v1/queries", strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+token)
		h.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%d %s", w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	body := string(data)
	call(body, "", 401)
	early := call(body, "secret", 200)
	if !strings.Contains(early, "a/1") || !strings.Contains(early, "b/1") || strings.Contains(early, "late") {
		t.Fatal(early)
	}
	late := call(strings.Replace(body, "10:00:00", "11:00:00", 1), "secret", 200)
	if strings.Contains(late, "a/1") || !strings.Contains(late, "b/1") {
		t.Fatal(late)
	}
	call(strings.Replace(body, `"source": "b"`, `"source": "a"`, 1), "secret", 422)
	call(strings.Replace(body, `"b/1"`, `""`, 1), "secret", 422)
	other := call(strings.Replace(body, `"01"`, `"02"`, 1), "secret", 200)
	if !strings.Contains(other, `"facts":[]`) {
		t.Fatal(other)
	}
}
