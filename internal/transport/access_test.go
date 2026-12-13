package transport

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/DADAFSAF/water/doc/external"
)

func TestClientConfig(t *testing.T) {
	token := strings.Repeat("x", 32)
	entry := `{"name":"worker","scope":"fixed","token":"` + token + `","timeline":true}`
	for _, raw := range []string{"[]", "null", "[" + entry + "," + entry + "]", "[" + entry + "]{}", "[{}]"} {
		if _, err := Clients(raw, "", ""); err == nil {
			t.Fatal("accepted invalid config")
		}
	}
	if _, err := Clients("["+entry+"]", "fixed", token); err == nil {
		t.Fatal("mixed modes")
	}
	if _, err := Clients("", "fixed", token); err != nil {
		t.Fatal(err)
	}
}

func TestAccess(t *testing.T) {
	token := strings.Repeat("x", 32)
	clients, err := Clients(`[{"name":"worker","scope":"fixed","token":"`+token+`","timeline":true}]`, "", "")
	if err != nil {
		t.Fatal(err)
	}
	h := Routes(missing{t}, nil, clients)
	for _, tc := range []struct {
		path, token string
		status      int
	}{
		{"queries", token, 403}, {"timeline", "bad", 401}, {"timeline", token, 404},
	} {
		r := httptest.NewRequest("POST", "/v1/"+tc.path, strings.NewReader(`{"publication":"00000000-0000-0000-0000-000000000001"}`))
		r.Header.Set("Authorization", "Bearer "+tc.token)
		r.Header.Set("Accept", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		var problem struct {
			Status int
			Code   string
		}
		if json.Unmarshal(w.Body.Bytes(), &problem) != nil || w.Code != tc.status || problem.Status != tc.status || problem.Code == "" {
			t.Fatal(w.Code, w.Body.String())
		}
	}
}
func TestPublicContract(t *testing.T) {
	h := Routes(nil, func(context.Context) error { return nil }, nil)
	for _, path := range []string{"/openapi.json", "/docs", "/docs/init.js", "/docs/swagger-ui.css", "/docs/swagger-ui-bundle.js"} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if w.Code != 200 || w.Body.Len() == 0 {
			t.Fatal(path, w.Code)
		}
		if path == "/openapi.json" && w.Body.String() != external.Contract() {
			t.Fatal("contract mismatch")
		}
	}
}
