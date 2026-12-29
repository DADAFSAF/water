//go:build integration

package integration

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/DADAFSAF/water/internal/catalog"
	"github.com/DADAFSAF/water/internal/source/httpobs"
	"github.com/DADAFSAF/water/internal/storage/postgres"
	"github.com/DADAFSAF/water/internal/transport"
)

type memberService struct {
	sample []byte
	reads  atomic.Int32
}

func memberServer(t *testing.T) (*memberService, *httptest.Server) {
	t.Helper()
	raw, err := os.ReadFile("../../testdata/lifecycle/member-sum.json")
	requireDirectorySQL(t, err)
	m := &memberService{sample: raw}
	server := httptest.NewServer(m)
	t.Cleanup(server.Close)
	return m, server
}

func (m *memberService) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/infra/api/project-registrations/demo" {
		_, _ = w.Write([]byte(`{"project_id":"demo","category_codes":[]}`))
		return
	}
	m.reads.Add(1)
	q := r.URL.Query()
	at, err := strconv.Atoi(q.Get("membership_at_us"))
	if err != nil || r.URL.Path != "/members" || r.Method != "GET" || q.Get("project_id") != "demo" ||
		q.Get("dataset") != "population" || q.Get("view") != "members" || q.Get("contract") != "groups-v1" ||
		q.Get("group_id") != "G" || q.Get("measure") != "quantity" || q.Get("unit") != "件" ||
		q.Get("sample_at_us") != "20" || q.Get("as_of_us") != "30" {
		w.WriteHeader(400)
		return
	}
	var snapshot map[string]any
	if json.Unmarshal(m.sample, &snapshot) != nil {
		w.WriteHeader(500)
		return
	}
	if at != 21 {
		snapshot["relationship_path"] = q["direction"]
	}
	snapshot["project_id"] = "demo"
	snapshot["dataset"] = "population"
	snapshot["contract"] = "groups-v1"
	snapshot["membership_at_us"] = at
	if !prepareMemberResponse(snapshot, at) {
		w.WriteHeader(503)
		return
	}
	_ = json.NewEncoder(w).Encode(snapshot)
}
func prepareMemberResponse(snapshot map[string]any, at int) bool {
	switch at {
	case 9:
		snapshot["relations_complete"] = false
		snapshot["samples"] = snapshot["samples"].([]any)[:1]
	case 11:
		snapshot["samples"] = snapshot["samples"].([]any)[:1]
	case 12:
		snapshot["relations_complete"] = false
	case 13:
		snapshot["project_id"] = "other"
	case 14:
		snapshot["as_of_us"] = 31
	case 15:
		snapshot["unit"] = "other"
	case 16:
		return false
	case 17:
		snapshot["samples"] = append(snapshot["samples"].([]any), snapshot["samples"].([]any)[0])
	case 18:
		snapshot["membership_at_us"] = 19
	case 19:
		delete(snapshot, "relations_complete")
	default:
		injectMemberNulls(snapshot, at)
	}
	return true
}

func injectMemberNulls(snapshot map[string]any, at int) {
	switch at {
	case 22:
		snapshot["links"].([]any)[1].(map[string]any)["until_us"] = nil
	case 23:
		snapshot["links"].([]any)[0].(map[string]any)["retracted"] = nil
	case 24:
		snapshot["member_keys"] = nil
	case 25:
		snapshot["group_keys"] = nil
	}
}

func memberConfig(t *testing.T, base string) string {
	t.Helper()
	raw, err := json.Marshal([]map[string]any{{"scope": "demo", "service": "groups", "url": base + "/members", "contract": "groups-v1", "member_sums": true}})
	requireDirectorySQL(t, err)
	return string(raw)
}

func publishMembers(t *testing.T, store postgres.Store, previous string, routing ...*catalog.MemberRouting) (string, string) {
	t.Helper()
	binding := catalog.HTTPBinding{Dataset: "population", Service: "groups", Path: "/members", Contract: "groups-v1",
		MemberSum: &catalog.MemberSumSpec{Measure: "quantity", Unit: "件"}}
	if len(routing) > 0 {
		binding.MemberSum.Routing = routing[0]
	}
	rev := int64(0)
	if previous != "" {
		rev = 1
		binding.MemberSum = nil
	}
	draft := catalog.BoundDraft{Scope: "demo", HTTP: []catalog.HTTPBinding{binding}}
	data := []byte("namespace: demo\nsubject: group\nidentity: [id]\naxis: membership\nstart: open\ntarget: closed")
	id, err := store.SaveBound(t.Context(), "tester", "groups", data, rev, draft)
	requireDirectorySQL(t, err)
	pub, err := store.Switch(t.Context(), catalog.Change{Definition: id, Scope: "demo", Actor: "tester", RequestID: "members" + strconv.Itoa(int(rev)), Revision: rev + 1, ExpectedPublication: previous})
	requireDirectorySQL(t, err)
	return id, pub
}

func TestPublishedMemberRead(t *testing.T) {
	withCatalog(t, func(t *testing.T, _ *sql.DB, store postgres.Store) {
		m, server := memberServer(t)
		registry, err := httpobs.NewRegistry(memberConfig(t, server.URL))
		requireDirectorySQL(t, err)
		d := transport.Directory{Bindings: store, ObservationSources: registry}
		store.ValidateSources = d.ValidateSources
		id, pub := publishMembers(t, store, "")
		release, err := store.ReadRelease(t.Context(), "demo", id, pub)
		requireDirectorySQL(t, err)
		if spec := release.HTTP[0].MemberSum; spec == nil || spec.Measure != "quantity" || spec.Unit != "件" {
			t.Fatal(release.HTTP)
		}
		clients := []transport.Client{{Token: "query", Scope: "demo", Queries: true}, {Token: "admin", Scope: "demo", Directory: true}}
		h := datasetHTTP{d.Routes(store, nil, clients, nil, nil, nil)}
		path := "/v1/projects/demo/publications/" + pub + "/member-sums/population"
		body := map[string]any{"group_id": "G", "membership_at_us": 10, "sample_at_us": 20, "as_of_us": 30}
		h.call(t, "admin", "POST", path, body, 403)
		h.call(t, "query", "POST", strings.Replace(path, "demo", "other", 1), body, 403)
		h.call(t, "query", "POST", path+"missing", body, 404)
		body["samples"] = []any{}
		h.call(t, "query", "POST", path, body, 400)
		delete(body, "samples")
		if m.reads.Load() != 0 {
			t.Fatal("invalid request reached member source")
		}
		offline := transport.Directory{Bindings: store}
		missing := datasetHTTP{offline.Routes(store, nil, clients, nil, nil, nil)}
		if got := missing.call(t, "query", "POST", path, body, 503); got["code"] != "source_unconfigured" {
			t.Fatal(got)
		}
		old := h.call(t, "query", "POST", path, body, 200)
		if old["origin"] != "published" || old["total"] != "8" || old["publication_id"] != pub || len(old["binding_digest"].(string)) != 64 || m.reads.Load() != 1 {
			t.Fatal(old)
		}
		_, next := publishMembers(t, store, pub)
		h.call(t, "query", "POST", strings.Replace(path, pub, next, 1), body, 422)
		if !reflect.DeepEqual(old, h.call(t, "query", "POST", path, body, 200)) || m.reads.Load() != 2 {
			t.Fatal("old binding changed or undeclared source called")
		}
		for at := 11; at <= 20; at++ {
			body["membership_at_us"] = at
			status := 502
			if at <= 12 || at == 20 {
				status = 200
			}
			got := h.call(t, "query", "POST", path, body, status)
			if at == 20 && got["total"] != "12" || at < 20 && got["total"] != nil || at == 12 && got["expected"] != nil {
				t.Fatal(at, got)
			}
		}
		beforeNulls := m.reads.Load()
		nullCases := []int{22, 23, 24, 25}
		for _, at := range nullCases {
			body["membership_at_us"] = at
			h.call(t, "query", "POST", path, body, 502)
		}
		body["membership_at_us"] = 9
		partial := h.call(t, "query", "POST", path, body, 200)
		if partial["expected"] != nil || partial["total"] != nil || !reflect.DeepEqual(partial["gaps"], map[string]any{"missing_sample": float64(1)}) {
			t.Fatal(partial)
		}
		if m.reads.Load() != beforeNulls+int32(len(nullCases))+1 {
			t.Fatal(m.reads.Load())
		}
	})
}

func TestPublishedMemberPaths(t *testing.T) {
	withCatalog(t, func(t *testing.T, _ *sql.DB, store postgres.Store) {
		m, server := memberServer(t)
		registry, err := httpobs.NewRegistry(memberConfig(t, server.URL))
		requireDirectorySQL(t, err)
		d := transport.Directory{Bindings: store, ObservationSources: registry}
		store.ValidateSources = d.ValidateSources
		routing := &catalog.MemberRouting{
			Member: "entry", Group: "group",
			Edges: []catalog.MemberEdge{
				{From: "entry", To: "group", Forward: "owner", Inverse: "owned"},
				{From: "entry", To: "group", Forward: "viewer", Inverse: "viewed"},
			}, Paths: [][]string{{"viewer"}, {"owner"}}}
		_, pub := publishMembers(t, store, "", routing)
		h := datasetHTTP{d.Routes(store, nil, []transport.Client{{Token: "query", Scope: "demo", Queries: true}}, nil, nil, nil)}
		path := "/v1/projects/demo/publications/" + pub + "/member-sums/population"
		body := map[string]any{"group_id": "G", "membership_at_us": 10, "sample_at_us": 20, "as_of_us": 30}
		choices := h.call(t, "query", "POST", path, body, 409)
		if !reflect.DeepEqual(choices["choices"], []any{[]any{"owner"}, []any{"viewer"}}) {
			t.Fatal(choices)
		}
		for _, invalid := range []any{nil, []string{}, []string{"bad path"}, make([]string, 17)} {
			body["relationship_path"] = invalid
			h.call(t, "query", "POST", path, body, 400)
		}
		body["relationship_path"] = []string{"owned"}
		h.call(t, "query", "POST", path, body, 422)
		if m.reads.Load() != 0 {
			t.Fatal("unexpected source read")
		}
		body["relationship_path"] = []string{"viewer"}
		out := h.call(t, "query", "POST", path, body, 200)
		if out["binding_digest"] != choices["binding_digest"] || !reflect.DeepEqual(out["relationship_path"], []any{"viewer"}) || out["total"] != "8" {
			t.Fatal(out)
		}
		body["membership_at_us"] = 21
		h.call(t, "query", "POST", path, body, 502)
	})
}
