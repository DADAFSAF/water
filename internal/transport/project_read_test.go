package transport

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Leave all downstream stores nil. A rejected read must not touch them.
func TestUnknownProjectStopsBeforeResolution(t *testing.T) {
	const id = "11111111-1111-4111-8111-111111111111"
	const window = `{"object_id":"a","start_us":0,"end_us":5,"as_of_us":5}`
	var lookups int
	d := Directory{ProjectExists: func(_ context.Context, project string) (bool, error) {
		if project != "missing" {
			t.Fatal(project)
		}
		lookups++
		return false, nil
	}}
	for _, test := range []struct {
		name    string
		handler http.HandlerFunc
		body    string
		current bool
	}{
		{"published", d.measureElapsed, window, false},
		{"current", d.measureElapsed, window, true},
		{"members", d.readPublishedMembers, `{"group_id":"G","membership_at_us":1,"sample_at_us":2,"as_of_us":3}`, false},
		{"snapshot", d.readSnapshot, `{"object_id":"a","at_us":2,"as_of_us":5}`, false},
		{"draft", d.previewElapsed, `{"revision":1,"object_id":"a","start_us":0,"end_us":5,"as_of_us":5}`, false},
		{"template", d.previewTemplate, `{"start_us":0,"end_us":1,"page":1,"page_size":2}`, false},
		{"publications", d.listElapsedPublications, "", false},
		{"modules", d.list(false), "", false},
		{"module", d.record(false), "", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			lookups = 0
			method := http.MethodPost
			if test.body == "" {
				method = http.MethodGet
			}
			r := httptest.NewRequest(method, "/", strings.NewReader(test.body))
			r.Header.Set("Content-Type", "application/json")
			r.SetPathValue("project", "missing")
			r.SetPathValue("module", "1")
			r.SetPathValue("code", "elapsed")
			r.SetPathValue("dataset", "a")
			if test.current {
				r.SetPathValue("definition", id)
			} else {
				r.SetPathValue("publication", id)
			}
			w := httptest.NewRecorder()
			test.handler(w, r)
			if w.Code != 404 || strings.TrimSpace(w.Body.String()) != "project not found" || lookups != 1 {
				t.Fatalf("lookups %d status %d: %s", lookups, w.Code, w.Body.String())
			}
		})
	}
}
