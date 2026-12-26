//go:build integration

package integration

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/DADAFSAF/water/internal/catalog"
	"github.com/DADAFSAF/water/internal/core/model"
	"github.com/DADAFSAF/water/internal/source/httpobs"
	"github.com/DADAFSAF/water/internal/storage/postgres"
	"github.com/DADAFSAF/water/internal/transport"
)

func memberPair(site, id string) []model.KeyPart {
	return []model.KeyPart{{Name: "site", Value: site}, {Name: "id", Value: id}}
}

func TestPublishedCompositeMembers(t *testing.T) {
	withCatalog(t, func(t *testing.T, _ *sql.DB, store postgres.Store) {
		var reads atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			reads.Add(1)
			serveComposite(w, r)
		}))
		defer server.Close()
		registry, err := httpobs.NewRegistry(memberConfig(t, server.URL))
		requireDirectorySQL(t, err)
		directory := transport.Directory{Bindings: store, ObservationSources: registry}
		store.ValidateSources = directory.ValidateSources
		pub := publishCompositeMembers(t, store)
		clients := []transport.Client{{Token: "query", Scope: "demo", Queries: true, Timeline: true}}
		h := datasetHTTP{directory.Routes(store, nil, clients, nil, nil, nil)}
		path := "/v1/projects/demo/publications/" + pub + "/member-sums/population"
		body := map[string]any{"group_id": "G", "membership_at_us": 10, "sample_at_us": 20, "as_of_us": 30}
		h.call(t, "query", "POST", path, body, 422)
		delete(body, "group_id")
		key := memberPair("root", "G")
		body["group_key"] = []model.KeyPart{key[1], key[0]}
		h.call(t, "query", "POST", path, body, 422)
		if reads.Load() != 0 {
			t.Fatal("invalid group reached business source")
		}
		body["group_key"] = key
		got := h.call(t, "query", "POST", path, body, 200)
		if got["total"] != "8" || got["expected"] != float64(2) || len(got["samples"].([]any)) != 2 || len(got["links"].([]any)) != 2 {
			t.Fatal(got)
		}
		body["membership_at_us"] = 11
		h.call(t, "query", "POST", path, body, 502)
		body["membership_at_us"] = 12
		h.call(t, "query", "POST", path, body, 502)
	})
}

func publishCompositeMembers(t *testing.T, store postgres.Store) string {
	t.Helper()
	keys := []string{"site", "id"}
	spec := &catalog.MemberSumSpec{Measure: "quantity", Unit: "kg", MemberKeys: keys, GroupKeys: keys,
		Routing: &catalog.MemberRouting{Member: "item", Group: "group", Edges: []catalog.MemberEdge{{From: "item", To: "group", Forward: "parent", Inverse: "children"}}, Paths: [][]string{{"parent"}}}}
	binding := catalog.HTTPBinding{Dataset: "population", Service: "groups", Path: "/members", Contract: "groups-v1", MemberSum: spec}
	draft := catalog.BoundDraft{Scope: "demo", HTTP: []catalog.HTTPBinding{binding}}
	data := []byte("namespace: demo\nsubject: group\nidentity: [site,id]")
	id, err := store.SaveBound(t.Context(), "tester", "grouping", data, 0, draft)
	requireDirectorySQL(t, err)
	pub, err := store.Switch(t.Context(), catalog.Change{Definition: id, Scope: "demo", Actor: "tester", RequestID: "grouping", Revision: 1})
	requireDirectorySQL(t, err)
	got, err := store.Read(t.Context(), "demo", pub)
	if err != nil || got.HasAxis() || !slices.Equal(got.Identity, keys) {
		t.Fatal(got, err)
	}
	return pub
}

func serveComposite(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	var group []model.KeyPart
	if q.Has("group_id") || json.Unmarshal([]byte(q.Get("group_key")), &group) != nil || !slices.Equal(group, memberPair("root", "G")) || !slices.Equal(q["member_keys"], []string{"site", "id"}) || !slices.Equal(q["group_keys"], q["member_keys"]) {
		w.WriteHeader(400)
		return
	}
	at := 10
	if q.Get("membership_at_us") == "11" {
		at = 11
		group = memberPair("foreign", "G")
	}
	var samples, links []any
	for _, site := range []string{"west", "east", "outside"} {
		key := memberPair(site, "same")
		sample := map[string]any{"member_key": key, "value": "4", "unit": "kg", "available_at_us": 20, "evidence_ref": site}
		if q.Get("membership_at_us") == "12" {
			at = 12
			sample["member_id"] = "same"
		}
		samples = append(samples, sample)
		if site == "outside" {
			continue
		}
		links = append(links, map[string]any{"member_key": key, "group_key": group, "record_id": "same", "revision": 1, "from_us": 1, "available_at_us": 2, "evidence_ref": site})
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"project_id": "demo", "dataset": "population", "contract": "groups-v1", "measure": "quantity", "unit": "kg", "group_keys": q["group_keys"], "member_keys": q["member_keys"], "group_key": group, "relationship_path": q["direction"], "snapshot_id": "s", "membership_at_us": at, "sample_at_us": 20, "as_of_us": 30, "relations_complete": true, "links": links, "samples": samples})
}
