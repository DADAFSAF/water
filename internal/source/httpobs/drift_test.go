package httpobs

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/DADAFSAF/water/internal/source"
)

func TestDriftAndIncompleteEvidence(t *testing.T) {
	var page source.Page
	err := decodeObservation(strings.NewReader(`{"items":[{"revision":888888888888888888888888888}]}`), &page)
	var d *source.FieldDrift
	if !errors.As(err, &d) || d.Field != "items.revision" || d.Actual != "number" {
		t.Fatalf("type error: %#v", err)
	}
	q := source.Query{ObjectID: "x", EndUS: 5, AsOfUS: 5, Limit: 2}
	var at int64
	row := source.Record{ObjectID: "x", ID: "r", Revision: 1, Occurred: &at}
	complete := false
	page = source.Page{ObjectID: "x", Existence: "present", Items: []source.Record{row}, Coverage: source.Coverage{Complete: &complete, Reason: "gap", MissingPartitions: []string{"p"}}}
	if err = page.Validate(q, false); !errors.As(err, &d) || d.Field != "available_at_us" {
		t.Fatalf("missing field: %#v", err)
	}
	row.Available = &at
	page.Items = []source.Record{row, row}
	if err = page.Validate(q, false); err != nil || len(page.Items) != 2 || *page.Coverage.Complete {
		t.Fatalf("raw evidence: %+v %v", page, err)
	}
	err = snapshotFields(&source.SnapshotObservation{ID: "r", Revision: 1, Available: &at})
	if !errors.As(err, &d) || d.Field != "state" {
		t.Fatalf("snapshot: %#v", err)
	}
}

func TestPageAndSnapshotEnvelopeDrift(t *testing.T) {
	for _, tc := range []struct {
		body, field string
		snapshot    bool
	}{
		{`{"items":[]}`, "object_id", false},
		{`{"object_id":"x"}`, "items", false},
		{`{"object_id":"x","items":[]}`, "coverage.complete", false},
		{`{"object_id":"x","items":[],"coverage":{"complete":false}}`, "coverage.reason", false},
		{`{"object_id":"x","items":[],"coverage":{"complete":true}}`, "existence", false},
		{`{"object_id":"x","items":[],"coverage":{"complete":true},"existence":"unknown"}`, "", false},
		{`{"observation":null}`, "object_id", true},
		{`{"object_id":"x"}`, "observation", true},
		{`{"object_id":"x","observation":{"record_id":"r","revision":1,"state":"a","available_at_us":0}}`, "observed_at_us", true},
		{`{"object_id":"x","observation":null}`, "", true},
	} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(tc.body))
		}))
		reader, err := New(server.URL+"/observations", false, nil)
		if err != nil {
			t.Fatal(err)
		}
		if tc.snapshot {
			reader.snapshots = "history"
			var at int64
			_, err = reader.ReadSnapshot(t.Context(), source.SnapshotQuery{ObjectID: "x", AtUS: &at})
		} else {
			_, err = reader.Read(t.Context(), Query{ObjectID: "x", EndUS: 5, Limit: 2})
		}
		server.Close()
		if tc.field == "" && err == nil {
			continue
		}
		var d *source.FieldDrift
		if !errors.As(err, &d) || d.Field != tc.field || d.Actual != "missing_or_invalid" {
			t.Fatalf("%s: want %s, got %#v", tc.body, tc.field, err)
		}
	}
}
