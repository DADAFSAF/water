package transport

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/DADAFSAF/water/internal/core/model"
	"github.com/DADAFSAF/water/internal/core/observation"
)

type observationQuery struct {
	Mode    string             `json:"mode"`
	Subject model.ObjectRef    `json:"subject"`
	At      string             `json:"as_of"`
	Facts   []observation.Fact `json:"facts"`
}

func (q observationQuery) query(t *testing.T, cut string, status int) []observation.Fact {
	t.Helper()
	q.At = "2026-01-01T" + cut + "Z"
	body, err := json.Marshal(q)
	if err != nil {
		t.Fatal(err)
	}
	return queryObservations(t, body, status)
}

func queryObservations(t *testing.T, raw []byte, status int) []observation.Fact {
	t.Helper()

	r := httptest.NewRequest("POST", "/v1/queries", bytes.NewReader(raw))

	w := httptest.NewRecorder()
	Handler(missing{t}, nil, "fixed").ServeHTTP(w, r)
	if w.Code != status {
		t.Fatal(w.Code, w.Body.String())
	}
	if status != 200 {
		if strings.Contains(w.Body.String(), `"facts"`) {
			t.Fatal("partial facts on failure")
		}
		return nil
	}
	var got struct{ Facts []observation.Fact }
	if json.Unmarshal(w.Body.Bytes(), &got) != nil {
		t.Fatal(w.Code, w.Body.String())
	}
	return got.Facts
}

func TestObservations(t *testing.T) {
	data, err := os.ReadFile("../../testdata/lifecycle/facts-request.json")
	if err != nil {
		t.Fatal(err)
	}
	h := Handler(nil, nil, "fixed")
	call := func(body string, status int) string {
		t.Helper()
		w := httptest.NewRecorder()
		r := httptest.NewRequest("POST", "/v1/queries", strings.NewReader(body))

		h.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%d %s", w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	body := string(data)
	early := call(body, 200)
	if !strings.Contains(early, "a/1") || !strings.Contains(early, "b/1") || strings.Contains(early, "late") {
		t.Fatal(early)
	}
	late := call(strings.Replace(body, "10:00:00", "11:00:00", 1), 200)
	if strings.Contains(late, "a/1") || !strings.Contains(late, "b/1") {
		t.Fatal(late)
	}
	call(strings.Replace(body, `"source": "b"`, `"source": "a"`, 1), 422)
	call(strings.Replace(body, `"b/1"`, `""`, 1), 422)
	other := call(strings.Replace(body, `"01"`, `"02"`, 1), 200)
	if !strings.Contains(other, `"facts":[]`) {
		t.Fatal(other)
	}
}
