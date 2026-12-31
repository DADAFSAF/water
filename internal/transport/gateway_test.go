package transport

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/DADAFSAF/water/internal/core/semantic"
	"github.com/DADAFSAF/water/internal/source/infra"
	"github.com/DADAFSAF/water/internal/task"
)

type scopedReader struct{ calls atomic.Int32 }

func (s *scopedReader) Read(ctx context.Context, scope, publication string) (semantic.Definition, error) {
	s.calls.Add(1)
	p := ctx.Value(projectScopeKey{}).(*projectScope)
	if p.project != scope {
		panic("registration and publication scopes differ")
	}
	return semantic.Definition{}, sql.ErrNoRows
}

func TestGatewayProjectSwitch(t *testing.T) {
	var calls atomic.Int32
	var added atomic.Bool
	d := Directory{Bindings: nil, ProjectLookup: func(ctx context.Context, id string) (infra.Registration, error) {
		calls.Add(1)
		return infra.Registration{Exists: id == "A" || id == "B" && added.Load()}, nil
	}}
	c := Client{Name: "default", Scope: "gateway", Queries: true, Timeline: true}
	store := new(scopedReader)
	h := d.Gateway(d.Routes(store, nil, []Client{c}, nil, nil, nil), c)
	send := func(scope, operation, path string, want int) {
		t.Helper()
		r := httptest.NewRequest("POST", path, strings.NewReader(`{"publication":"00000000-0000-0000-0000-000000000001"}`))
		r.Header.Set("X-Water-Project", scope)
		r.Header.Set("X-Water-Principal", "alice")
		r.Header.Set("X-Water-Operations", operation)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want {
			t.Errorf("%s %s status=%d %s", scope, path, w.Code, w.Body)
		}
	}
	send("", "timeline", "/v1/timeline", 403)
	send("A", "query", "/v1/timeline", 403)
	r := httptest.NewRequest("POST", "/v1/projects/B", nil)
	r.Pattern = elapsedPattern
	r.SetPathValue("project", "B")
	r.Header.Set("X-Water-Project", "A")
	r.Header.Set("X-Water-Principal", "alice")
	r.Header.Set("X-Water-Operations", "query")
	w := httptest.NewRecorder()
	d.Gateway(grants([]Client{c}).protect(func(http.ResponseWriter, *http.Request) { t.Fatal("cross project") }), c).ServeHTTP(w, r)
	if w.Code != 403 {
		t.Fatal(w.Code)
	}
	if calls.Load() != 0 {
		t.Fatal("unauthorized lookup")
	}
	send("B", "timeline", "/v1/timeline", 404)
	if store.calls.Load() != 0 {
		t.Fatal("unknown project reached storage")
	}
	added.Store(true)
	for _, id := range []string{"A", "B"} {
		t.Run(id, func(t *testing.T) {
			t.Parallel()
			for range 10 {
				send(id, "timeline", "/v1/timeline", 404)
			}
		})
	}
	t.Cleanup(func() {
		if store.calls.Load() != 20 || calls.Load() != 21 {
			t.Errorf("reads=%d registrations=%d", store.calls.Load(), calls.Load())
		}
	})
}

func TestProjectRunAccessPinsRequestButRechecksDispatch(t *testing.T) {
	lookups := 0
	d := Directory{
		ProjectLookup: func(context.Context, string) (infra.Registration, error) {
			lookups++
			return infra.Registration{Exists: true}, nil
		},
		ProjectExists: func(context.Context, string) (bool, error) { return false, nil },
	}
	check := d.ProjectRunAccess(nil, nil)
	ctx := d.withProject(httptest.NewRequest("GET", "/", nil)).Context()
	g := task.Grant{Client: "alice", Scope: "A"}
	for range 2 {
		if err := check(ctx, g); err != nil {
			t.Fatal(err)
		}
	}
	if lookups != 1 || !errors.Is(check(t.Context(), g), task.ErrUnavailable) {
		t.Fatal("dispatch reused stale registration or request repeated lookup")
	}
	g.Scope = "B"
	if check(ctx, g) == nil {
		t.Fatal("cross-project grant accepted")
	}
}
