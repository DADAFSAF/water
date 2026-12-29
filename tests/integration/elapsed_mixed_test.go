//go:build integration

package integration

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DADAFSAF/water/internal/catalog"
	"github.com/DADAFSAF/water/internal/source"
	"github.com/DADAFSAF/water/internal/source/httpobs"
	pg "github.com/DADAFSAF/water/internal/source/postgres"
	"github.com/DADAFSAF/water/internal/source/registry"
	"github.com/DADAFSAF/water/internal/storage/postgres"
	"github.com/DADAFSAF/water/internal/transport"
)

const contractRoot = "/v1/projects/P/"
const contractYAML = "namespace: P\nsubject: item\nidentity: [id]\naxis: state\nstart: began\ntarget: done"

func contractWindow() map[string]any {
	return map[string]any{"object_id": "x", "start_us": 0, "end_us": 130000000, "as_of_us": 130000000}
}

func assertMinutes(t *testing.T, result map[string]any, minutes string) {
	t.Helper()
	if result["elapsed_unit"] != "min" || result["elapsed_value"] != minutes || result["start"].(map[string]any)["page"] == nil || result["end"].(map[string]any)["page"] == nil {
		t.Fatal(result)
	}
}

func contractOperations(t *testing.T, response map[string]any, name string) map[string]any {
	t.Helper()
	for _, v := range response["items"].([]any) {
		row := v.(map[string]any)
		if row["dataset"] == name {
			return row["operations"].(map[string]any)
		}
	}
	t.Fatal(response)
	return nil
}

func TestMixedElapsed(t *testing.T) {
	withCatalog(t, func(t *testing.T, db *sql.DB, store postgres.Store) {
		var schema string
		requireDirectorySQL(t, db.QueryRow("SELECT current_schema()").Scan(&schema))
		_, err := db.Exec("CREATE TABLE test_requests(project text,subject text,id text,rev bigint,happened bigint,visible bigint,withdrawn boolean,covered boolean); INSERT INTO test_requests VALUES ('P','x','002',1,121000000,121000000,false,true)")
		requireDirectorySQL(t, err)
		trace := new(sourceSQLTrace)
		reg, err := pg.NewCountRegistry(trace.open(t), fmt.Sprintf(`[{"scope":"P","source_ref":"events","resource_ref":"ends","version":"v1","schema":%q,"relation":"test_requests"}]`, schema))
		requireDirectorySQL(t, err)
		var calls atomic.Int32
		var timeout atomic.Bool
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			if timeout.Load() {
				w.WriteHeader(504)
				return
			}
			_, _ = fmt.Fprint(w, `{"object_id":"x","existence":"present","items":[{"record_id":"001","object_id":"x","revision":1,"occurred_at_us":1000000,"available_at_us":1000000,"retracted":false}],"coverage":{"complete":true}}`)
		}))
		defer server.Close()
		web, err := httpobs.NewRegistry(fmt.Sprintf(`[{"scope":"P","service":"east","url":"%s/events","contract":"v1"}]`, server.URL))
		requireDirectorySQL(t, err)
		d := transport.Directory{Store: store, CountSources: reg, ObservationSources: web, ProjectExists: func(context.Context, string) (bool, error) { return true, nil }}
		requireDirectorySQL(t, d.ConfigureSources())
		store.ValidateSources = d.ValidateRegistrations
		store.ValidateTemplates = reg.ValidateTemplates
		d.Bindings = store
		h := adapterHTTP(d, store)
		id := checkMixedCandidate(t, h, elapsedTemplate(t, reg, "ends"))
		if calls.Load() != 0 || trace.reads.Load() != 0 {
			t.Fatal("configuration read business facts")
		}
		q := contractWindow()
		q["revision"] = 1
		assertMinutes(t, h.call(t, adapterToken, "POST", contractRoot+"definitions/mixed/draft/elapsed", q, 200), "2")
		pub := h.call(t, adapterToken, "POST", contractRoot+"definitions/"+id+"/publications", map[string]any{"revision": 1, "request_id": "mixed-release"}, 201)["publication_id"].(string)
		if calls.Load() != 1 || trace.reads.Load() != 1 {
			t.Fatal(calls.Load(), trace.reads.Load())
		}
		checkMixedOrder(t, d, store, pub)
		checkMixedRecovery(t, h, db, pub, &timeout)
		if calls.Load() != 7 || trace.reads.Load() != 7 {
			t.Fatal(calls.Load(), trace.reads.Load())
		}
	})
}

func checkMixedCandidate(t *testing.T, h datasetHTTP, ends catalog.DatasetBinding) string {
	t.Helper()
	bad := ends
	bad.Named = append([]catalog.NamedTemplate(nil), ends.Named...)
	bad.Named[0].Fields = bad.Named[0].Fields[:6]
	start := []catalog.HTTPBinding{{Dataset: "begin", Service: "east", Path: "/events", Contract: "v1"}}
	input := map[string]any{"http": start, "datasets": []catalog.DatasetBinding{bad}}
	check := func() map[string]any {
		out := h.call(t, adapterToken, "POST", contractRoot+"source-capabilities", input, 200)
		return contractOperations(t, out, "ends")["elapsed"].(map[string]any)
	}
	if row := check(); row["supported"] != false || row["field"] != "coverage_complete" || row["code"] != "elapsed_field_missing" {
		t.Fatal(row)
	}
	save := func(status int) map[string]any {
		return h.call(t, adapterToken, "POST", contractRoot+"definitions/mixed/draft", map[string]any{"http": start, "datasets": input["datasets"], "revision": 0, "yaml": contractYAML, "elapsed": catalog.ElapsedSpec{Start: "begin", End: "ends", Unit: "min"}}, status)
	}
	if row := save(422); row["code"] != "elapsed_field_missing" || row["dataset"] != "ends" || row["field"] != "coverage_complete" {
		t.Fatal(row)
	}
	input["datasets"] = []catalog.DatasetBinding{ends}
	if row := check(); row["supported"] != true {
		t.Fatal(row)
	}
	return save(200)["definition_id"].(string)
}

func checkMixedRecovery(t *testing.T, h datasetHTTP, db *sql.DB, pub string, timeout *atomic.Bool) {
	t.Helper()
	base := contractRoot + "publications/" + pub + "/"
	read := func() map[string]any { return h.call(t, adapterToken, "POST", base+"elapsed", contractWindow(), 200) }
	ok := read()
	assertMinutes(t, ok, "2")
	if ok["publication_id"] != pub || ok["end"].(map[string]any)["adapter"] != "postgres" {
		t.Fatal(ok)
	}
	_, err := db.Exec("UPDATE test_requests SET covered=false")
	requireDirectorySQL(t, err)
	if v := read(); v["elapsed_us"] != nil || v["end"].(map[string]any)["reason"] != "incomplete_coverage" || v["start"].(map[string]any)["page"] == nil {
		t.Fatal(v)
	}
	_, err = db.Exec("UPDATE test_requests SET covered=true,happened=1000000")
	requireDirectorySQL(t, err)
	timeout.Store(true)
	if v := read(); v["elapsed_us"] != nil || v["start"].(map[string]any)["reason"] != "source_timeout" || v["end"].(map[string]any)["page"] == nil {
		t.Fatal(v)
	}
	rows := h.call(t, adapterToken, "POST", base+"source-capabilities", map[string]any{"datasets": []string{"begin", "ends"}}, 200)
	for _, name := range []string{"begin", "ends"} {
		if contractOperations(t, rows, name)["elapsed"].(map[string]any)["supported"] != true {
			t.Fatal(rows)
		}
	}
	timeout.Store(false)
	assertMinutes(t, read(), "0")
}

type orderedReader struct {
	source.ObservationReader
	first bool
	ready chan struct{}
}

// Read delays the second source until the first has returned its real page.
func (r orderedReader) Read(ctx context.Context, q source.Query) (source.Page, error) {
	if r.first {
		defer close(r.ready)
	} else {
		select {
		case <-ctx.Done():
			return source.Page{}, ctx.Err()
		case <-time.After(3 * time.Second):
			return source.Page{}, context.DeadlineExceeded
		case <-r.ready:
		}
	}
	return r.ObservationReader.Read(ctx, q)
}

func checkMixedOrder(t *testing.T, d transport.Directory, store postgres.Store, pub string) {
	t.Helper()
	for _, first := range []string{"http", "postgres"} {
		ready := make(chan struct{})
		adapters := []registry.Adapter{registry.HTTP(d.ObservationSources), registry.Postgres(d.CountSources)}
		for i, a := range adapters {
			adapters[i].Elapsed = func(p string, b catalog.SourceBinding) (source.ObservationReader, string, error) {
				reader, key, err := a.Elapsed(p, b)
				return orderedReader{reader, a.Name == first, ready}, key, err
			}
		}
		reg, err := registry.New(adapters...)
		requireDirectorySQL(t, err)
		d.Sources = reg
		response := adapterHTTP(d, store).call(t, adapterToken, "POST", contractRoot+"publications/"+pub+"/elapsed", contractWindow(), 200)
		assertMinutes(t, response, "2")
	}
}
