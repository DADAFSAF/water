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
	for _, raw := range []string{"[]", "null", "{}", `{"name":"x","queries":true}`, `{"queries":null}`, `{"queries":true,"Queries":false}`} {
		if _, err := Clients(raw, "fixed"); err == nil {
			t.Fatal("accepted invalid permissions", raw)
		}
	}
	if _, err := Clients("", " "); err == nil {
		t.Fatal("accepted empty scope")
	}
	clients, err := Clients("", "fixed")
	if err != nil || len(clients) != 1 || clients[0] != (Client{Name: "default", Scope: "fixed", Queries: true, Timeline: true}) {
		t.Fatal(clients, err)
	}
}

func TestAccess(t *testing.T) {
	clients, err := Clients(`{"timeline":true}`, "fixed")
	if err != nil {
		t.Fatal(err)
	}
	h := Routes(missing{t}, nil, clients)
	for _, tc := range []struct {
		path   string
		status int
	}{{"queries", 403}, {"timeline", 404}} {
		r := httptest.NewRequest("POST", "/v1/"+tc.path, strings.NewReader(`{"publication":"00000000-0000-0000-0000-000000000001"}`))
		r.Header.Set("X-Water-Scope", "other")
		r.Header.Set("X-Water-Client", "admin")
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
