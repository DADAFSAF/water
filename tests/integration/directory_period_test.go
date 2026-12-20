//go:build integration

package integration

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/DADAFSAF/water/internal/catalog"
	"github.com/DADAFSAF/water/internal/storage/postgres"
	"github.com/DADAFSAF/water/internal/transport"
)

func TestDirectoryEndpointPeriod(t *testing.T) {
	withCatalog(t, func(t *testing.T, _ *sql.DB, store postgres.Store) {
		end := time.UnixMicro(20)
		parent, err := store.CreateModule(t.Context(), catalog.Module{
			ProjectID: "demo", Name: "retired", Period: catalog.Period{From: time.UnixMicro(10), To: &end},
		})
		requireDirectorySQL(t, err)
		token := strings.Repeat("a", 32)
		directory := transport.Directory{Store: store, ProjectExists: func(_ context.Context, id string) (bool, error) { return id == "demo", nil }}
		h := directory.Routes(store, nil, []transport.Client{{Name: "test", Scope: "demo", Token: token, Directory: true}}, nil, nil, nil)
		for _, tc := range []struct {
			period string
			want   int
		}{
			{`"active_from_us":9,"active_to_us":20`, http.StatusBadRequest},
			{`"active_from_us":10,"active_to_us":21`, http.StatusBadRequest},
			{`"active_from_us":10`, http.StatusBadRequest},
			{`"active_from_us":20,"active_to_us":21`, http.StatusBadRequest},
			{`"active_from_us":10,"active_to_us":20`, http.StatusCreated},
		} {
			path := fmt.Sprintf("/v1/projects/demo/modules/%d/endpoints", parent)
			body := `{"name":"historical","method":"GET","path":"/example",` + tc.period + `}`
			req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
			req.Header.Set("Authorization", "Bearer "+token)
			w := httptest.NewRecorder()
			h.ServeHTTP(w, req)
			if w.Code != tc.want {
				t.Fatalf("%s: status %d, %s", tc.period, w.Code, w.Body)
			}
		}
		rows, err := store.ListEndpoints(t.Context(), "demo", parent, 0, 10)
		requireDirectorySQL(t, err)
		if len(rows) != 1 || rows[0].To == nil || !rows[0].To.Equal(end) {
			t.Fatal(rows)
		}
	})
}
