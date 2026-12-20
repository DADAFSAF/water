//go:build integration

package integration

import (
	"database/sql"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/DADAFSAF/water/internal/catalog"
	"github.com/DADAFSAF/water/internal/storage/postgres"
)

func TestImportEndpoints(t *testing.T) {
	withCatalog(t, func(t *testing.T, db *sql.DB, s postgres.Store) {
		ctx := t.Context()
		start, end := time.UnixMicro(0), time.UnixMicro(50)
		module, err := s.CreateModule(ctx, catalog.Module{ProjectID: "P", Name: "events", Period: catalog.Period{From: start}})
		requireDirectorySQL(t, err)
		b := catalog.EndpointBatch{Module: module, Project: "P", Period: catalog.Period{From: start, To: &end},
			Items: []catalog.EndpointSpec{{Method: "GET", Path: "/a/{id}", Name: "a"}, {Method: "PUT", Path: "/a/{id}", Name: "a"}}}
		list, err := s.ImportEndpoints(ctx, b)
		requireDirectorySQL(t, err)
		if len(list) != 2 || list[0].Status != "new" || list[0].ID != "" {
			t.Fatal(list)
		}
		b.Apply = true
		assertConcurrentImport(t, s, b)
		b.Items[0].Path = "/a/{other}"
		b.Items[1].Path = "/new"
		list, err = s.ImportEndpoints(ctx, b)
		requireDirectorySQL(t, err)
		if list[0].Status != "conflict" || list[1].ID != "" {
			t.Fatal(list)
		}
		var n int
		requireDirectorySQL(t, db.QueryRowContext(ctx, "SELECT count(*) FROM endpoints WHERE module_id=$1", module).Scan(&n))
		if n != 2 {
			t.Fatal(n)
		}
		b.Project = "other"
		if _, err = s.ImportEndpoints(ctx, b); !errors.Is(err, catalog.ErrDirectoryNotFound) {
			t.Fatal(err)
		}
		b.Project = "P"
		b.Period = catalog.Period{From: end}
		list, err = s.ImportEndpoints(ctx, b)
		requireDirectorySQL(t, err)
		if list[0].Status != "created" {
			t.Fatal(list)
		}
	})
}

func assertConcurrentImport(t *testing.T, s postgres.Store, b catalog.EndpointBatch) {
	t.Helper()
	var wg sync.WaitGroup
	var results [2][]catalog.EndpointDecision
	var errs [2]error
	for i := range results {
		wg.Go(func() { results[i], errs[i] = s.ImportEndpoints(t.Context(), b) })
	}
	wg.Wait()
	for _, err := range errs {
		requireDirectorySQL(t, err)
	}
	if results[0][0].Status == results[1][0].Status || results[0][1].ID != results[1][1].ID {
		t.Fatal(results)
	}
}
