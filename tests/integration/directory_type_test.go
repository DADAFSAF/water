//go:build integration

package integration

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/DADAFSAF/water/internal/catalog"
	"github.com/DADAFSAF/water/internal/storage/postgres"
	"github.com/DADAFSAF/water/internal/transport"
)

func publishDirectoryType(t *testing.T, s postgres.Store, scope, previous, kind string, rev int64) string {
	t.Helper()
	raw := []byte("namespace: " + scope + "\nsubject: handler\nidentity: [id]\nproperty_groups:\n  extras:\n    timeout: {kind: " + kind + ", required: true}\n    label: {kind: text}")
	id, err := s.Save(t.Context(), "tester", "handlers", raw, rev-1)
	requireDirectorySQL(t, err)
	pub, err := s.Switch(t.Context(), catalog.Change{Definition: id, Scope: scope, Actor: "tester", RequestID: scope + kind, Revision: rev, ExpectedPublication: previous})
	requireDirectorySQL(t, err)
	return pub
}

func TestEndpointPublishedAttributes(t *testing.T) {
	withCatalog(t, func(t *testing.T, _ *sql.DB, s postgres.Store) {
		m, err := s.CreateModule(t.Context(), catalog.Module{ProjectID: "P", Name: "group", Period: catalog.Period{From: time.UnixMicro(0)}})
		requireDirectorySQL(t, err)
		d := transport.Directory{Store: s, ProjectExists: func(context.Context, string) (bool, error) { return true, nil }}
		token := strings.Repeat("t", 32)
		h := datasetHTTP{d.Routes(s, nil, []transport.Client{{Name: "console", Scope: "P", Token: token, Directory: true}}, nil, nil, nil)}
		path := fmt.Sprintf("/v1/projects/P/modules/%d/endpoints", m)
		create := func(pub string, attrs any, want int) string {
			t.Helper()
			body := map[string]any{"name": "test", "method": "GET", "path": "/read", "active_from_us": 0}
			if pub != "" {
				body["type_publication_id"] = pub
			}
			if attrs != nil {
				body["attributes"] = attrs
			}
			id, _ := h.call(t, token, "POST", path, body, want)["id"].(string)
			return id
		}
		v1 := publishDirectoryType(t, s, "P", "", "integer", 1)
		foreign := publishDirectoryType(t, s, "Q", "", "integer", 1)
		attrs := map[string]any{"extras": map[string]string{"timeout": "25"}}
		create(foreign, nil, 400)
		id, err := s.Save(t.Context(), "tester", "composite", []byte("namespace: P\nsubject: handler\nidentity: [zone,id]"), 0)
		requireDirectorySQL(t, err)
		multi, err := s.Switch(t.Context(), catalog.Change{Definition: id, Scope: "P", Actor: "tester", RequestID: "multi", Revision: 1})
		requireDirectorySQL(t, err)
		create(multi, nil, 400)
		create(v1, map[string]any{"extras": map[string]string{"timeout": "0", "unknown": "1"}}, 400)
		create("", attrs, 400)
		create(v1, map[string]any{"missing": map[string]string{"timeout": "25"}}, 400)
		create(v1, map[string]any{"extras": map[string]string{"label": "missing timeout"}}, 400)
		create(v1, map[string]any{"extras": map[string]any{"timeout": nil}}, 400)
		for _, bad := range []map[string]any{{"type_publication_id": nil}, {"type_publication_id": ""}, {"type_publication_id": v1, "attributes": nil}} {
			bad["name"], bad["method"], bad["path"], bad["active_from_us"] = "test", "GET", "/read", 0
			h.call(t, token, "POST", path, bad, 400)
		}
		plain := create(v1, nil, 201)
		typed := create(v1, attrs, 201)
		v2 := publishDirectoryType(t, s, "P", v1, "boolean", 2)
		create(v2, attrs, 400)
		create(v2, map[string]any{"extras": map[string]string{"timeout": "false"}}, 201)
		first := h.call(t, token, "GET", path+"/"+plain, nil, 200)
		if _, ok := first["attributes"]; ok || first["type_publication_id"] != v1 {
			t.Fatal(first)
		}
		got := h.call(t, token, "GET", path+"/"+typed, nil, 200)
		if got["type_publication_id"] != v1 || got["attributes"].(map[string]any)["extras"].(map[string]any)["timeout"] != "25" {
			t.Fatal(got)
		}
		items := h.call(t, token, "GET", path, nil, 200)["items"].([]any)
		if len(items) != 3 || items[1].(map[string]any)["type_publication_id"] != v1 {
			t.Fatal(items)
		}
	})
}
