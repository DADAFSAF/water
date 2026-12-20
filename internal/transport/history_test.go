package transport

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/DADAFSAF/water/internal/adapter/yi"
	"github.com/DADAFSAF/water/internal/task"
)

// A denied request must not reach the publication catalog or the source.
func TestHistoryGrant(t *testing.T) {
	t.Parallel()
	const pub = "b32c2e9d-aed0-4cb3-aef5-c67e86d3e824"
	const body = `{"publication":"` + pub + `","source":"changes"}`
	token := strings.Repeat("x", 32)
	client := Client{Name: "reader", Token: token, Scope: "demo", Evolution: true}
	grant := task.History{Client: "reader", Scope: "demo", Publication: pub, Dataset: "changes"}
	for _, tc := range []struct {
		name, request, client, scope string
		status                       int
	}{
		{"client", body, "another", "demo", 403},
		{"scope", body, "reader", "elsewhere", 403},
		{"publication", strings.Replace(body, "b32c", "a32c", 1), "reader", "demo", 403},
		{"dataset", strings.Replace(body, "changes", "other", 1), "reader", "demo", 403},
		{"inline", `{"definition":"x","source":"changes"}`, "reader", "demo", 400},
		{"mixed", body[:len(body)-1] + `,"changes":[]}`, "reader", "demo", 400},
		{"null", body[:len(body)-1] + `,"changes":null}`, "reader", "demo", 400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := client
			c.Name, c.Scope = tc.client, tc.scope
			h := TaskRoutesWithHistory(missing{t}, nil, []Client{c}, yi.ApplyContext, &grant)
			req := httptest.NewRequest("POST", "/v1/tasks/evolution", strings.NewReader(tc.request))
			req.Header.Set("Authorization", "Bearer "+token)
			w := httptest.NewRecorder()
			h.ServeHTTP(w, req)
			if w.Code != tc.status {
				t.Fatalf("got %d, want %d", w.Code, tc.status)
			}
		})
	}
}
