//go:build integration

package integration

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/DADAFSAF/water/internal/catalog"
	"github.com/DADAFSAF/water/internal/source/httpobs"
	"github.com/DADAFSAF/water/internal/storage/postgres"
	"github.com/DADAFSAF/water/internal/transport"
)

func TestBoundObjectSnapshot(t *testing.T) {
	withCatalog(t, func(t *testing.T, _ *sql.DB, store postgres.Store) {
		verifyBoundObjectSnapshot(t, store)
	})
}

const online = `{"record_id":"check-9","revision":1,"state":"online","observed_at_us":32400000000,"available_at_us":32400000000}`
const offline = `{"record_id":"check-10","revision":1,"state":"offline","observed_at_us":36000000000,"available_at_us":36900000000}`
const rawChecks = `{"object_id":"X","existence":"present","coverage":{"complete":true},"items":[
{"object_id":"X","record_id":"check-9","revision":1,"occurred_at_us":32400000000,"available_at_us":32400000000,"retracted":false,"state":"online"},
{"object_id":"X","record_id":"check-10","revision":1,"occurred_at_us":36000000000,"available_at_us":36900000000,"retracted":false,"state":"offline"}]}`

type snapshotFixture struct {
	snapshots atomic.Int32
	raw       atomic.Int32
}

func (f *snapshotFixture) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if q.Get("view") != "snapshot" {
		f.raw.Add(1)
		_, _ = w.Write([]byte(rawChecks))
		return
	}
	f.snapshots.Add(1)
	var observation string
	switch {
	case r.URL.Path == "/current":
		observation = `{"record_id":"unclocked","revision":1,"state":"idle","observed_at_us":null,"available_at_us":1}`
	case q.Get("object_id") == "unclocked":
		observation = `{"record_id":"check","revision":1,"state":"idle","observed_at_us":null,"available_at_us":0}`
	case q.Get("object_id") == "bad":
		observation = offline
	case q.Get("object_id") == "corrected" && q.Get("at_us") == "36000000000" && q.Get("as_of_us") == "37000000000":
		observation = `{"record_id":"check-10","revision":2,"state":"standby","observed_at_us":36000000000,"available_at_us":37000000000}`
	case q.Get("at_us") == "36000000000" && q.Get("as_of_us") == "36300000000":
		observation = online
	case q.Get("at_us") == "" || q.Get("at_us") == "36000000000":
		observation = offline
	default:
		observation = "null"
	}
	payload := map[string]any{"object_id": q.Get("object_id"), "observation": json.RawMessage(observation)}
	_ = json.NewEncoder(w).Encode(payload)
}

func verifyBoundObjectSnapshot(t *testing.T, store postgres.Store) {
	t.Helper()
	fixture := new(snapshotFixture)
	upstream := httptest.NewServer(fixture)
	defer upstream.Close()
	h, base, token := snapshotRouter(t, store, upstream.URL)
	check := func(dataset string, body map[string]any, want int) map[string]any {
		t.Helper()
		return h.call(t, token, "POST", base+"/snapshots/"+dataset, body, want)
	}
	latest := check("checks", map[string]any{"object_id": "X"}, 200)
	if item := latest["observation"].(map[string]any); item["state"] != "offline" || item["observed_at_us"] != float64(36000000000) ||
		latest["history_supported"] != true || latest["binding_id"] == "" || fixture.snapshots.Load() != 1 || fixture.raw.Load() != 0 {
		t.Fatal(latest)
	}
	verifySnapshotHistory(t, check)
	if fixture.raw.Load() != 0 || fixture.snapshots.Load() != 5 {
		t.Fatalf("unexpected reads: snapshots=%d, raw=%d", fixture.snapshots.Load(), fixture.raw.Load())
	}
	h.call(t, token, "POST", strings.Replace(base, "/P/", "/Q/", 1)+"/snapshots/checks", map[string]any{"object_id": "X"}, 403)
	h.call(t, token, "POST", base+"/snapshots/checks", map[string]any{"object_id": "X", "as_of_us": 1}, 400)
	page := h.call(t, token, "POST", base+"/observations/checks",
		map[string]any{"object_id": "X", "start_us": 0, "end_us": 40000000000, "as_of_us": 36900000000}, 200)["page"].(map[string]any)
	items := page["items"].([]any)
	if len(items) != 2 || items[0].(map[string]any)["state"] != "online" || items[1].(map[string]any)["state"] != "offline" || fixture.raw.Load() != 1 {
		t.Fatal(page)
	}
}

func TestSnapshotClockBoundaries(t *testing.T) {
	withCatalog(t, func(t *testing.T, _ *sql.DB, store postgres.Store) {
		fixture := new(snapshotFixture)
		upstream := httptest.NewServer(fixture)
		defer upstream.Close()
		h, base, token := snapshotRouter(t, store, upstream.URL)
		query := func(body map[string]any, status int) map[string]any {
			t.Helper()
			return h.call(t, token, "POST", base+"/snapshots/checks", body, status)
		}
		for _, body := range []map[string]any{
			{"object_id": "X", "at_us": nil},
			{"object_id": "X", "at_us": 0, "as_of_us": nil},
			{"object_id": "X", "at_us": "0"},
			{"object_id": "X", "as_of_us": 0},
		} {
			query(body, 400)
		}
		if fixture.snapshots.Load() != 0 {
			t.Fatal("invalid clocks reached the source")
		}
		empty := query(map[string]any{"object_id": "X", "at_us": 0, "as_of_us": 0}, 200)
		if empty["at_us"] != float64(0) || empty["as_of_us"] != float64(0) || empty["observation"] != nil {
			t.Fatal(empty)
		}
		for _, id := range []string{"bad", "unclocked"} {
			query(map[string]any{"object_id": id, "at_us": 35999999999, "as_of_us": 36900000000}, 502)
		}
		for _, tc := range []struct {
			cut      int64
			revision float64
			state    string
		}{
			{36900000000, 1, "offline"}, {37000000000, 2, "standby"}, {36900000000, 1, "offline"},
		} {
			got := query(map[string]any{"object_id": "corrected", "at_us": 36000000000, "as_of_us": tc.cut}, 200)
			o := got["observation"].(map[string]any)
			if o["revision"] != tc.revision || o["state"] != tc.state || got["as_of_us"] != float64(tc.cut) {
				t.Fatal(got)
			}
		}
	})
}

func verifySnapshotHistory(t *testing.T, check func(string, map[string]any, int) map[string]any) {
	t.Helper()
	q := map[string]any{"object_id": "X", "at_us": 36000000000, "as_of_us": 36300000000}
	earlier := check("checks", q, 200)
	if earlier["observation"].(map[string]any)["state"] != "online" {
		t.Fatal(earlier)
	}
	q["as_of_us"] = 36900000000
	later := check("checks", q, 200)
	if later["observation"].(map[string]any)["state"] != "offline" {
		t.Fatal(later)
	}
	check("current", q, 422)
	q["object_id"], q["as_of_us"] = "bad", 36300000000
	check("checks", q, 502)
	current := check("current", map[string]any{"object_id": "X"}, 200)
	if current["history_supported"] != false || current["observation"].(map[string]any)["observed_at_us"] != nil {
		t.Fatal(current)
	}
}

func snapshotRouter(t *testing.T, store postgres.Store, address string) (datasetHTTP, string, string) {
	t.Helper()
	draft := catalog.BoundDraft{Scope: "P", HTTP: []catalog.HTTPBinding{
		{Dataset: "checks", Service: "devices", Path: "/checks", Contract: "snapshot-v1"},
		{Dataset: "current", Service: "devices", Path: "/current", Contract: "snapshot-v1"},
	}}
	definition, err := store.SaveBound(t.Context(), "tester", "power", []byte("namespace: P\nsubject: device\nidentity: [id]\naxis: power\nstart: online\ntarget: offline"), 0, draft)
	requireDirectorySQL(t, err)
	pub, err := store.Switch(t.Context(), catalog.Change{Definition: definition, Scope: "P", Actor: "tester", RequestID: "publish", Revision: 1})
	requireDirectorySQL(t, err)
	raw, err := json.Marshal([]map[string]string{
		{"scope": "P", "service": "devices", "url": address + "/checks", "contract": "snapshot-v1", "snapshots": "history"},
		{"scope": "P", "service": "devices", "url": address + "/current", "contract": "snapshot-v1", "snapshots": "current"},
	})
	requireDirectorySQL(t, err)
	registry, err := httpobs.NewRegistry(string(raw))
	requireDirectorySQL(t, err)
	token := strings.Repeat("t", 32)
	router := (transport.Directory{Bindings: store, ObservationSources: registry}).Routes(store, nil,
		[]transport.Client{{Name: "console", Scope: "P", Token: token, Queries: true}}, nil, nil, nil)
	return datasetHTTP{router}, "/v1/projects/P/publications/" + pub, token
}
