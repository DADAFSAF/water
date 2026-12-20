//go:build integration && order_export

package integration

import (
	"database/sql"
	"fmt"
	"os"
	"strconv"
	"testing"

	"github.com/DADAFSAF/water/internal/catalog"
	"github.com/DADAFSAF/water/internal/source/httpobs"
	"github.com/DADAFSAF/water/internal/storage/postgres"
	"github.com/DADAFSAF/water/internal/transport"
)

// TestOrderExport exercises the independently started Java bridge with its synthetic export.
func TestOrderExport(t *testing.T) {
	port, err := strconv.ParseUint(os.Getenv("WATER_TEST_ORDER_PORT"), 10, 16)
	if err != nil || port == 0 {
		t.Fatal("WATER_TEST_ORDER_PORT required")
	}
	withCatalog(t, func(t *testing.T, _ *sql.DB, store postgres.Store) {
		registry, err := httpobs.NewRegistry(fmt.Sprintf(`[
 {"scope":"demo","service":"orders","contract":"v1","url":"http://127.0.0.1:%[1]d/payment"},
 {"scope":"demo","service":"orders","contract":"v1","url":"http://127.0.0.1:%[1]d/buyer-confirmed"}]`, port))
		requireDirectorySQL(t, err)
		d := transport.Directory{Bindings: store, ObservationSources: registry}
		store.ValidateSources = d.ValidateSources
		bound := catalog.BoundDraft{Scope: "demo", Elapsed: &catalog.ElapsedSpec{Start: "paid", End: "receipt"}, HTTP: []catalog.HTTPBinding{
			{Dataset: "paid", Service: "orders", Contract: "v1", Path: "/payment"},
			{Dataset: "receipt", Service: "orders", Contract: "v1", Path: "/buyer-confirmed"},
		}}
		raw := []byte("namespace: demo\nsubject: order\nidentity: [id]\naxis: lifecycle\nstart: paid\ntarget: received")
		id, err := store.SaveBound(t.Context(), "tester", "elapsed", raw, 0, bound)
		requireDirectorySQL(t, err)
		pub, err := store.Switch(t.Context(), catalog.Change{Definition: id, Scope: "demo", Actor: "tester", RequestID: "test", Revision: 1})
		requireDirectorySQL(t, err)
		h := datasetHTTP{d.Routes(store, nil, []transport.Client{{Token: "query", Scope: "demo", Queries: true}}, nil, nil, nil)}
		for _, tc := range []struct {
			end, cutoff int
			want        any
			reason      string
		}{
			{50, 29, nil, "missing_observation"}, {50, 30, float64(10), ""}, {50, 60, nil, "missing_observation"}, {51, 60, float64(40), ""}, {51, 91, nil, "incomplete_coverage"},
		} {
			body := map[string]any{"object_id": "demo", "start_us": 0, "end_us": tc.end, "as_of_us": tc.cutoff}
			out := h.call(t, "query", "POST", mallRoot+"/publications/"+pub+"/elapsed", body, 200)
			end := out["end"].(map[string]any)
			if out["elapsed_us"] != tc.want || tc.reason != "" && end["reason"] != tc.reason || end["binding_id"] == nil || end["page"] == nil {
				t.Fatalf("case %+v: %v", tc, out)
			}
		}
	})
}
