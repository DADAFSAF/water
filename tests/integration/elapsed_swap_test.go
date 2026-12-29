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

	"github.com/DADAFSAF/water/internal/catalog"
	"github.com/DADAFSAF/water/internal/source"
	"github.com/DADAFSAF/water/internal/source/httpobs"
	"github.com/DADAFSAF/water/internal/source/registry"
	"github.com/DADAFSAF/water/internal/storage/postgres"
	"github.com/DADAFSAF/water/internal/transport"
)

// The published contract remains HTTP. Only the test service gets a local reader.
func swapRouter(t *testing.T, store postgres.Store, url string, f *FakeSource) datasetHTTP {
	t.Helper()
	web, err := httpobs.NewRegistry(fmt.Sprintf(`[{"scope":"P","service":"web","url":"%[1]s/start","contract":"v1"},{"scope":"P","service":"web","url":"%[1]s/end","contract":"v1"},{"scope":"P","service":"fixture","url":"%[1]s/end","contract":"v1"}]`, url))
	requireDirectorySQL(t, err)
	a := registry.HTTP(web)
	testSources, err := registry.New(f.adapter("observations"))
	requireDirectorySQL(t, err)
	resolve := a.Elapsed
	a.Elapsed = func(p string, b catalog.SourceBinding) (source.ObservationReader, string, error) {
		r, path, err := resolve(p, b)
		if err == nil && b.SourceRef == "fixture" {
			// Change the execution view only, keeping the stored contract and digest intact.
			b.Adapter, b.Config = "fake", nil
			reader, lookupErr := testSources.Observation(p, b)
			return reader, "", lookupErr
		}
		return r, path, err
	}
	reg, err := registry.New(a)
	requireDirectorySQL(t, err)
	d := transport.Directory{Store: store, Sources: reg, ProjectExists: func(context.Context, string) (bool, error) { return true, nil }}
	store.ValidateSources = d.ValidateRegistrations
	d.Bindings = store
	return adapterHTTP(d, store)
}

func TestElapsedFixtureSwitch(t *testing.T) {
	withCatalog(t, func(t *testing.T, _ *sql.DB, store postgres.Store) {
		var calls atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			at := 1000000
			if r.URL.Path == "/end" {
				at = 121000000
			}
			_, _ = fmt.Fprintf(w, `{"object_id":"x","existence":"present","items":[{"record_id":"web-%[1]d","object_id":"x","revision":1,"occurred_at_us":%[1]d,"available_at_us":%[1]d,"retracted":false}],"coverage":{"complete":true}}`, at)
		}))
		defer server.Close()
		fixture := new(FakeSource)
		h := swapRouter(t, store, server.URL, fixture)
		post := func(path string, input any, status int) map[string]any {
			return h.call(t, adapterToken, "POST", contractRoot+path, input, status)
		}
		bindings := []catalog.HTTPBinding{{Dataset: "begin", Service: "web", Path: "/start", Contract: "v1"}, {Dataset: "finish", Service: "web", Path: "/end", Contract: "v1"}}
		draft := map[string]any{"revision": 0, "yaml": contractYAML, "http": bindings, "elapsed": catalog.ElapsedSpec{Start: "begin", End: "finish", Unit: "min"}}
		root := "definitions/" + post("definitions/switching/draft", draft, 200)["definition_id"].(string)
		v1 := post(root+"/publications", map[string]any{"revision": 1, "request_id": "swap-1"}, 201)["publication_id"].(string)
		first := assertSwapped(t, post(root+"/elapsed", contractWindow(), 200), v1, "web")
		bindings[1].Service = "fixture"
		draft["revision"] = 1
		post("definitions/switching/draft", draft, 200)
		preview := contractWindow()
		preview["revision"] = 2
		assertMinutes(t, post("definitions/switching/draft/elapsed", preview, 200), "2")
		v2 := post(root+"/publications", map[string]any{"revision": 2, "request_id": "swap-2", "expected_publication": v1}, 201)["publication_id"].(string)
		second := assertSwapped(t, post(root+"/elapsed", contractWindow(), 200), v2, "fixture")
		if first == second || fixture.calls.Load() != 2 {
			t.Fatal("reader or evidence not switched")
		}
		if assertSwapped(t, post("publications/"+v1+"/elapsed", contractWindow(), 200), v1, "web") != first {
			t.Fatal("v1 changed")
		}
		restored := post(root+"/rollback", map[string]any{"revision": 2, "expected_publication": v2, "target_publication": v1, "request_id": "swap-rollback"}, 201)["publication_id"].(string)
		if restored == v1 || restored == v2 {
			t.Fatal(restored)
		}
		fresh := new(FakeSource)
		h = swapRouter(t, store, server.URL, fresh)
		assertSwapped(t, post(root+"/elapsed", contractWindow(), 200), restored, "web")
		if assertSwapped(t, post("publications/"+v2+"/elapsed", contractWindow(), 200), v2, "fixture") != second {
			t.Fatal("lost v2 evidence")
		}
		if fresh.calls.Load() != 1 || calls.Load() != 9 {
			t.Fatal(fresh.calls.Load(), calls.Load())
		}
	})
}

func assertSwapped(t *testing.T, response map[string]any, pub, ref string) string {
	t.Helper()
	assertMinutes(t, response, "2")
	end := response["end"].(map[string]any)
	if response["publication_id"] != pub || end["service"] != ref || end["binding_id"] == nil || end["binding_digest"] == nil {
		t.Fatal(response)
	}
	id := end["page"].(map[string]any)["items"].([]any)[0].(map[string]any)["record_id"]
	if (ref == "fixture") != (id == "fixture-end") {
		t.Fatal(id)
	}
	return end["binding_id"].(string) + ":" + end["binding_digest"].(string)
}
