//go:build integration

package integration

import (
	"database/sql"
	"os"
	"testing"

	"github.com/DADAFSAF/water/internal/storage/postgres"
)

// TestUpstreamReference checks independent PG baselines, never production data.
func TestUpstreamReference(t *testing.T) {
	withCatalog(t, func(t *testing.T, db *sql.DB, _ postgres.Store) {
		for _, tc := range []struct{ name, want string }{
			{"warehouse", "19/20/O/100/closed/a,19/35/O/100/paid/a,29/35/O/100/closed/b"},
			{"attribution", "30/x/first,30/y/unassigned,35/x/late,35/y/unassigned"},
			{"share", "x/a/100/51,x/b/100/50,y/a/100/26,y/b/100/77"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				data, err := os.ReadFile("../../testdata/lifecycle/" + tc.name + "-reference.sql")
				requireDirectorySQL(t, err)
				var got string
				requireDirectorySQL(t, db.QueryRowContext(t.Context(), string(data)).Scan(&got))
				if got != tc.want {
					t.Fatalf("want %s, got %s", tc.want, got)
				}
			})
		}
	})
}
