package transport

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBindingNullBeforeLookup(t *testing.T) {
	d := Directory{ProjectExists: func(context.Context, string) (bool, error) {
		t.Error("invalid request reached project lookup")
		return false, nil
	}}
	const draft = `{"revision":0,"yaml":"example","http":[{"dataset":"x","service":"s","contract":"v","path":"/a"},{"dataset":"y","service":"s","contract":"v","path":"/b"}],`
	for _, tc := range []struct {
		fn   http.HandlerFunc
		body string
	}{
		{d.saveProjectDraft, draft + `"elapsed":{"start_dataset":"x","end_dataset":"y","unit":null}}`},
		{d.saveProjectDraft, draft + `"elapsed":null}`},
		{d.saveProjectDraft, draft + `"datasets":null}`},
		{d.publishProjectDraft, `{"revision":1,"request_id":"abc","expected_publication":null}`},
	} {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("POST", "/", strings.NewReader(tc.body))
		r.SetPathValue("code", "valid")
		r.SetPathValue("project", "mall")
		r.SetPathValue("definition", "11111111-1111-4111-8111-111111111111")
		tc.fn(w, r)
		if w.Code != 400 {
			t.Errorf("body %s got %d", tc.body, w.Code)
		}
	}
}

func TestClientRegistrationNull(t *testing.T) {
	prefix := `[{"name":"demo","token":"` + strings.Repeat("a", 32) + `","scope":"P","queries":true,`
	for _, tail := range []string{`"Scope":"Q"`, `"directory":null`} {
		if _, err := Clients(prefix+tail+"}]", "", ""); err == nil {
			t.Error("accepted ambiguous client")
		}
	}
}

func TestNullAnalysisOptions(t *testing.T) {
	for _, option := range []string{"object_key", "aggregate_dataset", "evidence_dataset", "page_size", "require_complete", "time_role"} {
		r := httptest.NewRequest("POST", "/", strings.NewReader(`{"`+option+`":null}`))
		if decodeNonNull(httptest.NewRecorder(), r, new(analysisInput)) {
			t.Errorf("accepted null %s", option)
		}
	}
}

func TestObservationControlNull(t *testing.T) {
	for _, tc := range []struct {
		fn   http.HandlerFunc
		body string
	}{
		{observations, `{"mode":"observations","facts":[{"retracted":null}]}`},
		{observations, `{"mode":"observations","facts":[{"value":{"Text":null}}]}`},
		{readTimeline(nil), `{"definition":"x","events":[{"Snapshot":null}]}`},
	} {
		w := httptest.NewRecorder()
		tc.fn(w, httptest.NewRequest("POST", "/", strings.NewReader(tc.body)))
		if w.Code != 400 {
			t.Errorf("got %d for %s", w.Code, tc.body)
		}
	}
}
