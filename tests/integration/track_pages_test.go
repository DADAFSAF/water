//go:build integration

package integration

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/DADAFSAF/water/internal/storage/postgres"
	"github.com/DADAFSAF/water/internal/task"
	"github.com/DADAFSAF/water/internal/transport"
)

// Starting already listed puts one confirmed interval across rows 20 and 21.
// A later witness withdraws coverage without changing any source transition.
const trackPages = `
INSERT INTO track_coverage VALUES
 ('other','paged',0,100,NULL,'listed',false,'other-project'),
 ('demo','other',0,100,NULL,'listed',false,'other-object'),
 ('demo','paged',0,99,NULL,'listed',false,'other-window'),
 ('demo','paged',0,100,1,'listed',true,'full'),
 ('demo','paged',0,100,101,'listed',false,'gap'),
 ('demo','paged',0,100,102,'listed',true,'   '),
 ('demo','paged',0,100,103,'listed',true,'a'),
 ('demo','paged',0,100,103,'listed',false,'b'),
 ('demo','paged',0,100,104,'listed',NULL,'unknown'),
 ('demo','paged',0,100,105,'listed',true,'full-again');
INSERT INTO listing_log
 SELECT 100+i,'demo','paged','step-'||i,1,i,i,
 CASE WHEN i%2=1 THEN 'listed' ELSE 'unlisted' END,
 CASE WHEN i%2=1 THEN 'unlisted' ELSE 'listed' END
 FROM generate_series(1,21) i;
`

func TestTrackPagesAndGaps(t *testing.T) {
	withCatalog(t, func(t *testing.T, _ *sql.DB, store postgres.Store) {
		withListingSource(t, store, listingSource.verifyTrackPages)
	})
}

func (f listingSource) verifyTrackPages(t *testing.T, store postgres.Store) {
	t.Helper()
	_, err := f.owner.ExecContext(t.Context(), deviceTrack+trackPages+`
INSERT INTO listing_log
 SELECT 200+i,'demo','paged','step-1',1,1,1,'listed','unlisted'
 FROM generate_series(1,9979) i;
GRANT SELECT ON track_coverage TO `+f.role)
	requireDirectorySQL(t, err)
	client := transport.Client{Name: "reader", Scope: "demo", Token: strings.Repeat("x", 32), Evolution: true}
	pub := publishListing(t, store, "listing", "", 1)
	b := f.bindListing(t, store, client, pub, listingMapping+"coverage_relation: track_coverage\n")
	for _, cut := range []int64{100, 101, 105, 100} {
		w := b.trackResponse(t, cut)
		var got task.Result
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil || got.Coverage == nil ||
			got.Coverage.Complete != (cut != 101) || len(got.Applied) != 21 {
			t.Fatalf("unexpected track %d: %d %s", cut, w.Code, w.Body.String())
		}
		if cut == 101 {
			if len(got.Intervals) != 0 {
				t.Fatal("incomplete coverage yielded durations")
			}
			continue
		}
		if len(got.Intervals) != 10 || got.Intervals[9] != (task.ClosedInterval{Start: 20, End: 21, Duration: 1}) {
			t.Fatalf("missing interval across display pages: %+v", got.Intervals)
		}
	}
	for _, cut := range []int64{102, 103, 104} {
		checkTrackFailure(t, b.trackResponse(t, cut), 503, "invalid_track_coverage")
	}
	checkTrackFailure(t, b.trackResponse(t, 0), 422, "missing_initial_evidence")
	_, err = f.owner.ExecContext(t.Context(), `INSERT INTO listing_log VALUES
 (20000,'demo','paged','step-1',1,106,1,'listed','unlisted')`)
	requireDirectorySQL(t, err)
	checkTrackFailure(t, b.trackResponse(t, 106), 503, "history_limit_exceeded")
	// An undated witness cannot be ordered relative to the last complete one.
	_, err = f.owner.ExecContext(t.Context(), `INSERT INTO track_coverage VALUES
 ('demo','paged',0,100,NULL,'listed',false,'undated-gap')`)
	requireDirectorySQL(t, err)
	checkTrackFailure(t, b.trackResponse(t, 100), 503, "invalid_track_coverage")
	checkTrackFailure(t, b.trackResponse(t, 0), 503, "invalid_track_coverage")
}

func (b listingBinding) trackResponse(t *testing.T, cut int64) *httptest.ResponseRecorder {
	t.Helper()
	body, err := json.Marshal(map[string]any{
		"publication": b.publication, "source": "changes", "values": []string{"paged"},
		"window_start_us": 0, "window_end_us": 100, "as_of_us": cut,
	})
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodPost, "/v1/tasks/evolution", bytes.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+b.client.Token)
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept", "application/json")
	w := httptest.NewRecorder()
	b.handler.ServeHTTP(w, r)
	return w
}

func checkTrackFailure(t *testing.T, w *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	body := w.Body.String()
	if w.Code != status || !strings.Contains(body, code) || strings.Contains(body, "closed_intervals") || strings.Contains(body, "applied") {
		t.Fatalf("unexpected status or partial result: %d %s", w.Code, body)
	}
}
