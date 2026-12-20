//go:build integration

package integration

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/DADAFSAF/water/internal/adapter/yi"
	"github.com/DADAFSAF/water/internal/catalog"
	source "github.com/DADAFSAF/water/internal/source/postgres"
	"github.com/DADAFSAF/water/internal/storage/postgres"
	"github.com/DADAFSAF/water/internal/task"
	"github.com/DADAFSAF/water/internal/transport"
)

// Times are Unix microseconds. The correction moves relist to the exclusive
// end of [10,40). Other projects and SKUs must never enter the request.
const listingRows = `
CREATE TABLE listing_log (
 seq int primary key, project text, sku text, id text, rev bigint,
 visible bigint, happened bigint, prior text, next_state text
);
INSERT INTO listing_log VALUES
 (1,'demo','SKU-17','unlist',1,12,11,'listed','unlisted'),
 (2,'demo','SKU-17','relist',1,45,30,'unlisted','listed'),
 (3,'demo','SKU-17','relist',2,50,40,'unlisted','listed'),
 (4,'other','SKU-17','foreign',1,13,12,'listed','unlisted'),
 (5,'demo','SKU-18','other',1,13,12,'listed','unlisted');`

func TestListingEvolutionPostgres(t *testing.T) {
	withCatalog(t, func(t *testing.T, _ *sql.DB, store postgres.Store) {
		withListingSource(t, store, listingSource.verifyEvolution)
	})
}

const deviceTrack = `
CREATE TABLE track_coverage (
 project text, sku text, window_start_us bigint, window_end_us bigint,
 available_at_us bigint, initial_state text, complete bool, evidence_ref text
);
INSERT INTO track_coverage VALUES
 ('demo','device',28800000000,39600000000,28800000000,'unlisted',true,'cover-1'),
 ('demo','device',28800000000,39600000000,36960000000,'unlisted',false,'cover-2');
INSERT INTO listing_log VALUES
 (6,'demo','device','start',1,32400000000,32400000000,'unlisted','listed'),
 (7,'demo','device','stop',1,36900000000,36000000000,'listed','unlisted');
`

func TestEvolutionSourceCoverage(t *testing.T) {
	withCatalog(t, func(t *testing.T, _ *sql.DB, store postgres.Store) {
		withListingSource(t, store, listingSource.verifyTrackCoverage)
	})
}

func (f listingSource) verifyTrackCoverage(t *testing.T, store postgres.Store) {
	t.Helper()
	if _, err := f.owner.ExecContext(t.Context(), deviceTrack+"GRANT SELECT ON track_coverage TO "+f.role); err != nil {
		t.Fatal(err)
	}
	if _, err := f.owner.ExecContext(t.Context(), "CREATE VIEW alternate_log AS SELECT project,sku,id,rev,visible,happened AS event_time, prior,next_state FROM listing_log; GRANT SELECT ON alternate_log TO "+f.role); err != nil {
		t.Fatal(err)
	}
	client := transport.Client{Name: "reader", Scope: "demo", Token: strings.Repeat("x", 32), Evolution: true}
	pub := publishListing(t, store, "listing", "", 1)
	b := f.bindListing(t, store, client, pub, listingMapping+"coverage_relation: track_coverage\n")
	alternate := strings.NewReplacer("relation: listing_log", "relation: alternate_log", "occurred_at_us: happened", "occurred_at_us: event_time", "version: v1", "version: v2").Replace(listingMapping)
	other := f.bindListing(t, store, client, pub, alternate+"coverage_relation: track_coverage\n")
	for _, tc := range []struct {
		cut      int64
		changes  int
		complete bool
		duration int64
	}{
		{36300000000, 1, true, 0},
		{36899999999, 1, true, 0},
		{36900000000, 2, true, 3600000000},
		{36899999999, 1, true, 0},
		{36960000000, 2, false, 0},
	} {
		verifyDeviceTrack(t, b, tc.cut, tc.changes, tc.complete, tc.duration)
		verifyDeviceTrack(t, other, tc.cut, tc.changes, tc.complete, tc.duration)
	}
}

func verifyDeviceTrack(t *testing.T, b listingBinding, cut int64, changes int, complete bool, duration int64) {
	t.Helper()
	body, err := json.Marshal(map[string]any{
		"publication": b.publication, "source": "changes", "values": []string{"device"},
		"window_start_us": int64(28800000000), "window_end_us": int64(39600000000), "as_of_us": cut,
	})
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodPost, "/v1/tasks/evolution", bytes.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+b.client.Token)
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	b.handler.ServeHTTP(w, r)
	var result task.Result
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &result) != nil {
		t.Fatal(w.Code, w.Body.String())
	}
	if result.Coverage == nil || result.Coverage.Complete != complete || len(result.Applied) != changes {
		t.Fatalf("unexpected coverage at %d: %+v", cut, result)
	}
	if result.Cutoff != cut || result.Start != 28800000000 || result.End != 39600000000 {
		t.Fatalf("wrong window at %d", cut)
	}
	for i, c := range result.Applied {
		if c.ID != []string{"start", "stop"}[i] || c.Revision != 1 || c.Occurred == nil || *c.Occurred != []int64{32400000000, 36000000000}[i] || c.Available == nil || *c.Available != []int64{32400000000, 36900000000}[i] {
			t.Fatalf("first different transition at cutoff %d, position %d: %+v", cut, i, c)
		}
	}
	if duration == 0 && len(result.Intervals) != 0 || duration != 0 &&
		(len(result.Intervals) != 1 || result.Intervals[0] != (task.ClosedInterval{Start: 32400000000, End: 36000000000, Duration: duration})) {
		t.Fatalf("unexpected intervals at %d: %+v", cut, result.Intervals)
	}
}

// Provision the source separately from the metadata schema. Only the fixture
// owner writes rows. The adapter receives a pool with SELECT on one table.
func withListingSource(t *testing.T, store postgres.Store, verify func(listingSource, *testing.T, postgres.Store)) {
	t.Helper()
	schema := "listing_" + time.Now().Format("20060102150405000000")
	role := schema + "_reader"
	admin := attributionDB(t)
	if _, err := admin.ExecContext(t.Context(), "CREATE ROLE "+role+" NOLOGIN"); err != nil {
		t.Fatal(err)
	}
	defer cleanupSQL(t, admin, "DROP ROLE "+role)
	if _, err := admin.ExecContext(t.Context(), "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	defer cleanupSQL(t, admin, "DROP SCHEMA "+schema+" CASCADE")
	dsn := os.Getenv("WATER_TEST_DSN") + " search_path=" + schema
	owner, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer closeDB(t, owner)
	if _, err := owner.ExecContext(t.Context(), listingRows+"GRANT USAGE ON SCHEMA "+schema+" TO "+role+"; GRANT SELECT ON listing_log TO "+role); err != nil {
		t.Fatal(err)
	}
	reader, err := sql.Open("pgx", dsn+" role="+role)
	if err != nil {
		t.Fatal(err)
	}
	defer closeDB(t, reader)
	if _, err := reader.ExecContext(t.Context(), "UPDATE listing_log SET rev=rev WHERE false"); err == nil {
		t.Fatal("unexpected source write grant")
	}
	f := listingSource{owner: owner, reader: reader, schema: schema, role: role}
	verify(f, t, store)
}

type listingSource struct {
	owner, reader *sql.DB
	schema, role  string
}

func (f listingSource) verifyEvolution(t *testing.T, store postgres.Store) {
	t.Helper()
	token := strings.Repeat("x", 32)
	client := transport.Client{Name: "reader", Scope: "demo", Token: token, Evolution: true}
	first := publishListing(t, store, "listing", "", 1)
	originalBinding := f.bindListing(t, store, client, first, listingMapping)
	run := func(cut int64) task.Result { return originalBinding.run(t, cut) }
	early := run(44)
	original := run(45)
	corrected := run(50)
	if early.Final != "unlisted" || len(early.Applied) != 1 || early.Applied[0].ID != "unlist" ||
		original.Final != "listed" || len(original.Applied) != 2 || original.Applied[0].ID != "unlist" ||
		original.Applied[1].ID != "relist" || original.Applied[1].Revision != 1 {
		t.Fatalf("unexpected visible history: %+v / %+v", early, original)
	}
	want := task.Exclusion{ID: "relist", Revision: 2, Reason: "outside_window"}
	if corrected.Final != "unlisted" || !reflect.DeepEqual(corrected.Applied, early.Applied) ||
		len(corrected.Excluded) != 1 || corrected.Excluded[0] != want ||
		corrected.Provenance.DataVersion == early.Provenance.DataVersion {
		t.Fatalf("lost correction or reused revision 1: %+v", corrected)
	}
	if again := run(45); !reflect.DeepEqual(again, original) {
		t.Fatalf("changed historical replay: %+v", again)
	}
	f.checkListingSwitch(t, store, originalBinding, original)
	f.checkAccess(t, originalBinding, original)
	f.checkWithdrawal(t, store, originalBinding)
	// More than one normal detail page of retransmissions cannot hide the first step.
	if _, err := f.owner.ExecContext(t.Context(), `insert into listing_log select i,'demo','SKU-17','relist',1,45,30,'unlisted','listed' from generate_series(6,250) i`); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(run(45), original) {
		t.Fatal("retransmissions changed history")
	}
	if _, err := f.owner.ExecContext(t.Context(), `insert into listing_log select i,'demo','SKU-17','relist',1,45,30,'unlisted','listed' from generate_series(251,10004) i`); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		cut    int64
		status int
		reason string
	}{{10, 422, "missing_source_evidence"}, {50, 503, "source unavailable"}} {
		w := originalBinding.response(t, first, tc.cut)
		if w.Code != tc.status || !strings.Contains(w.Body.String(), tc.reason) || strings.Contains(w.Body.String(), "final_state") {
			t.Fatal(w.Code, w.Body.String())
		}
	}
}

func (b listingBinding) response(t *testing.T, publication string, cut int64) *httptest.ResponseRecorder {
	t.Helper()
	body := listingBody(t, publication, cut)
	r := httptest.NewRequest(http.MethodPost, "/v1/tasks/evolution", bytes.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+b.client.Token)
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	b.handler.ServeHTTP(w, r)
	return w
}

func listingBody(t *testing.T, publication string, cut int64) []byte {
	t.Helper()
	body, err := json.Marshal(map[string]any{
		"publication": publication, "source": "changes",
		"values": []string{"SKU-17"}, "initial_state": "listed", "window_start_us": 10, "window_end_us": 40,
		"as_of_us": cut,
	})
	if err != nil {
		t.Fatal(err)
	}
	return body
}

func (b listingBinding) run(t *testing.T, cut int64) task.Result {
	t.Helper()
	w := b.response(t, b.publication, cut)
	var result task.Result
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &result) != nil || result.Provenance == nil || result.Cutoff != cut {
		t.Fatalf("cut %d: %d %s", cut, w.Code, w.Body.String())
	}
	return result
}

const listingMapping = `client: reader
publication: PUBLICATION_ID
version: v1
keys: {sku: sku}
binding:
  dataset: changes
  project_id: demo
  schema: SOURCE_SCHEMA
  relation: listing_log
  project_column: project
  time_us_column: visible
  columns: {id: id, revision: rev, occurred_at_us: happened, from: prior, to: next_state}
`

type listingBinding struct {
	client      transport.Client
	publication string
	handler     http.Handler
}

func (f listingSource) bindListing(t *testing.T, store postgres.Store, client transport.Client, publication, mapping string) listingBinding {
	t.Helper()
	mapping = strings.Replace(mapping, "SOURCE_SCHEMA", f.schema, 1)
	history, err := source.NewHistory(f.reader, strings.Replace(mapping, "PUBLICATION_ID", publication, 1))
	if err != nil {
		t.Fatal(err)
	}
	handler := transport.TaskRoutesWithHistory(store, nil, []transport.Client{client}, yi.ApplyContext, history)
	return listingBinding{client, publication, handler}
}

func publishListing(t *testing.T, store postgres.Store, axis, previous string, revision int64) string {
	t.Helper()
	raw := []byte("namespace: demo\nsubject: product\nidentity: [sku]\naxis: " + axis + "\nstart: listed\ntarget: unlisted")
	id, err := store.Save(t.Context(), "tester", "listing", raw, revision-1)
	if err != nil {
		t.Fatal(err)
	}
	pub, err := store.Switch(t.Context(), catalog.Change{Definition: id, Scope: "demo", Actor: "tester", RequestID: axis, Revision: revision, ExpectedPublication: previous})
	if err != nil {
		t.Fatal(err)
	}
	return pub
}

func (f listingSource) checkListingSwitch(t *testing.T, store postgres.Store, old listingBinding, before task.Result) {
	t.Helper()
	second := publishListing(t, store, "availability", old.publication, 2)
	if w := old.response(t, second, 45); w.Code != http.StatusForbidden {
		t.Fatalf("old binding accepted new publication: %d", w.Code)
	}
	current := f.bindListing(t, store, old.client, second, listingMapping)
	after := current.run(t, 45)
	if before.Axis != "listing" || after.Axis != "availability" || before.Provenance.RuleVersion == after.Provenance.RuleVersion ||
		before.Final != after.Final || !reflect.DeepEqual(before.Applied, after.Applied) {
		t.Fatalf("version or evidence mismatch: %+v / %+v", before, after)
	}
	if w := current.response(t, old.publication, 45); w.Code != http.StatusForbidden {
		t.Fatalf("new binding accepted old publication: %d", w.Code)
	}
	// Reopen the original mapping after the switch. No handler cache may supply the result.
	replay := f.bindListing(t, store, old.client, old.publication, listingMapping)
	if !reflect.DeepEqual(replay.run(t, 45), before) {
		t.Fatal("published history changed after switch")
	}
	other := old.client
	other.Scope = "other"
	wrong := f.bindListing(t, store, other, second, strings.Replace(listingMapping, "project_id: demo", "project_id: other", 1))
	if w := wrong.response(t, second, 45); w.Code != http.StatusNotFound || strings.Contains(w.Body.String(), "SKU-17") {
		t.Fatalf("publication escaped its scope: %d", w.Code)
	}
}

func (f listingSource) checkWithdrawal(t *testing.T, store postgres.Store, old listingBinding) {
	t.Helper()
	// A withdrawal has no event time or transition and must still be read.
	if _, err := f.owner.ExecContext(t.Context(), `alter table listing_log add column withdrawn boolean not null default false;
 insert into listing_log values (0,'demo','SKU-17','relist',3,55,NULL,NULL,NULL,true)`); err != nil {
		t.Fatal(err)
	}
	mapping := strings.Replace(listingMapping, "to: next_state", "to: next_state, retracted: withdrawn", 1)
	revised := f.bindListing(t, store, old.client, old.publication, mapping)
	withdrawn := revised.run(t, 55)
	if len(withdrawn.Excluded) != 1 || withdrawn.Excluded[0] != (task.Exclusion{ID: "relist", Revision: 3, Reason: "retracted"}) || withdrawn.Final != "unlisted" {
		t.Fatal(withdrawn)
	}
}

func (f listingSource) checkAccess(t *testing.T, b listingBinding, before task.Result) {
	t.Helper()
	if _, err := f.owner.ExecContext(t.Context(), "REVOKE SELECT ON listing_log FROM "+f.role); err != nil {
		t.Fatal(err)
	}
	w := b.response(t, b.publication, 45)
	if w.Code != http.StatusServiceUnavailable || strings.TrimSpace(w.Body.String()) != "source unavailable" {
		t.Fatalf("expected a sanitized source failure, got %d %s", w.Code, w.Body.String())
	}
	if _, err := f.owner.ExecContext(t.Context(), "GRANT SELECT ON listing_log TO "+f.role); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(b.run(t, 45), before) {
		t.Fatal("restored access changed historical result")
	}
}
