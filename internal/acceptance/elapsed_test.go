package acceptance

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const testPublication = "bc2c6049-ac55-4d5e-951a-ebd046279330"

func TestElapsedAcceptanceRejectsChangedEvidence(t *testing.T) {
	manifest := `{"cases":[{"name":"known","query":{"object_id":"order","start_us":0,"end_us":30,"as_of_us":40},"elapsed_us":7,
 "start":{"dataset":"payment","record":{"record_id":"pay","revision":2,"occurred_at_us":4,"available_at_us":6}},
 "end":{"dataset":"receipt","record":{"record_id":"receive","revision":1,"occurred_at_us":11,"available_at_us":13}}}]}`
	plan, err := ReadElapsedPlan(strings.NewReader(manifest))
	if err != nil {
		t.Fatal(err)
	}
	response := `{"publication_id":"` + testPublication + `","object_id":"order","start_us":0,"end_us":30,"as_of_us":40,"elapsed_us":7,"elapsed_unit":"us","elapsed_value":"7",
 "start":{"dataset":"payment","binding_id":"1","binding_digest":"digest1","page":{"object_id":"order","existence":"present","coverage":{"complete":true},"items":[{"record_id":"pay","object_id":"order","revision":2,"occurred_at_us":4,"available_at_us":6}]}},
 "end":{"dataset":"receipt","binding_id":"2","binding_digest":"digest2","page":{"object_id":"order","existence":"present","coverage":{"complete":true},"items":[{"record_id":"receive","object_id":"order","revision":1,"occurred_at_us":11,"available_at_us":13}]}}}`
	for _, bad := range []string{
		strings.Replace(manifest, `"elapsed_us":7`, `"elapsed_us":8`, 1),
		strings.Replace(manifest, `"as_of_us":40`, `"as_of_us":12`, 1),
		strings.Replace(manifest, `"end_us":30`, `"end_us":11`, 1),
	} {
		if _, err := ReadElapsedPlan(strings.NewReader(bad)); err == nil {
			t.Fatal("inconsistent independent expectation accepted")
		}
	}
	for _, tc := range []struct {
		name, raw string
		fail      bool
	}{
		{"match", response, false},
		{"zero watermark", strings.Replace(response, `"complete":true`, `"complete":true,"watermark_us":0`, 1), false},
		{"valid clocks", strings.Replace(response, `"page":{`, `"page":{"snapshot_ref":"a","snapshot_as_of_us":40,"observed_max_available_us":6,`, 1), false},
		{"wrong cutoff", strings.Replace(response, `"page":{`, `"page":{"snapshot_ref":"a","snapshot_as_of_us":39,"observed_max_available_us":6,`, 1), true},
		{"orphan progress", strings.Replace(response, `"page":{`, `"page":{"observed_max_available_us":6,`, 1), true},
		{"record exceeds progress", strings.Replace(response, `"page":{`, `"page":{"snapshot_ref":"a","snapshot_as_of_us":40,"observed_max_available_us":5,`, 1), true},
		{"future progress", strings.Replace(response, `"page":{`, `"page":{"snapshot_ref":"a","snapshot_as_of_us":40,"observed_max_available_us":41,`, 1), true},
		{"missing progress", strings.Replace(response, `"page":{`, `"page":{"snapshot_ref":"a","snapshot_as_of_us":40,`, 1), true},
		{"missing ref", strings.Replace(response, `"page":{`, `"page":{"snapshot_as_of_us":40,"observed_max_available_us":6,`, 1), true},
		{"zero pages", strings.Replace(response, `"page":`, `"pages_read":0,"page":`, 1), true},
		{"null pages", strings.Replace(response, `"page":`, `"pages_read":null,"page":`, 1), true},
		{"too many pages", strings.Replace(response, `"page":{`, `"pages_read":4,"page":{"snapshot_ref":"s",`, 1), true},
		{"missing snapshot", strings.Replace(response, `"page":`, `"pages_read":2,"page":`, 1), true},
		{"same snapshot", strings.Replace(response, `"page":{`, `"pages_read":3,"page":{"snapshot_ref":"s",`, 1), false},
		{"missing partition", strings.Replace(response, `"complete":true`, `"complete":true,"missing_partitions":["p"]`, 1), true},
		{"missing display", strings.Replace(response, `,"elapsed_value":"7"`, "", 1), true},
		{"incorrect scale", strings.Replace(response, `"elapsed_unit":"us"`, `"elapsed_unit":"ms"`, 1), true},
		{"incorrect decimal", strings.Replace(response, `"elapsed_value":"7"`, `"elapsed_value":"8"`, 1), true},
		{"wrong number", strings.Replace(response, `"elapsed_us":7`, `"elapsed_us":8`, 1), true},
		{"coverage removed", strings.Replace(response, `"complete":true`, `"complete":false`, 1), true},
		{"invalid reference", strings.Replace(response, `"binding_digest":"digest1"`, `"binding_digest":""`, 1), true},
		{"same number different member", strings.Replace(response, `"record_id":"pay"`, `"record_id":"other"`, 1), true},
		{"withdrawn after matching", strings.Replace(response, `"items":[`, `"items":[{"record_id":"pay","object_id":"order","revision":3,"occurred_at_us":4,"available_at_us":9,"retracted":true},`, 1), true},
		{"extra member", strings.Replace(response, `"items":[`, `"items":[{"record_id":"extra","object_id":"order","revision":1,"occurred_at_us":4,"available_at_us":6},`, 1), true},
		{"repeat delivery", strings.Replace(response, `"items":[`, `"items":[{"record_id":"pay","object_id":"order","revision":2,"occurred_at_us":4,"available_at_us":6},`, 1), false},
		{"different cutoff", strings.Replace(response, `"as_of_us":40`, `"as_of_us":39`, 1), true},
		{"changed revision", strings.Replace(response, `"revision":2`, `"revision":3`, 1), true},
		{"changed availability", strings.Replace(response, `"available_at_us":6`, `"available_at_us":5`, 1), true},
		{"missing value", strings.Replace(response, `,"elapsed_us":7`, "", 1), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got elapsedResponse
			if err := json.Unmarshal([]byte(tc.raw), &got); err != nil {
				t.Fatal(err)
			}
			if err := compareElapsed(got, testPublication, plan.Cases[0]); (err != nil) != tc.fail {
				t.Fatalf("comparison error: %v", err)
			}
		})
	}
}

func TestVerifierRejectsAmbiguousEvidence(t *testing.T) {
	const reason = "missing_observation"
	manifest := strings.ReplaceAll(incompleteCase, "REASON", reason)
	for _, bad := range []string{
		strings.Replace(manifest, `"elapsed_us":null`, `"elapsed_us":8,"elapsed_us":null`, 1),
		strings.Replace(manifest, `"revision":1`, `"Revision":3,"revision":1`, 1),
	} {
		if _, err := ReadElapsedPlan(strings.NewReader(bad)); err == nil {
			t.Error("accepted ambiguous manifest")
		}
	}
	c := reasonCase(t, reason)
	good := reasonResponse(reason, `{"object_id":"order","existence":"present","coverage":{"complete":true},"items":[]}`)
	for _, tc := range []struct{ name, old, changed string }{
		{"null partition name", `"complete":true`, `"complete":true,"missing_partitions":[null]`},
		{"unknown partitions", `"complete":true`, `"complete":true,"missing_partitions":null`},
		{"unknown snapshot", `"page":{`, `"page":{"snapshot_as_of_us":null,`},
		{"unknown watermark", `"complete":true`, `"complete":true,"watermark_us":null`},
		{"invalid watermark", `"complete":true`, `"complete":true,"watermark_us":"0"`},
		{"unknown maximum", `"page":{`, `"page":{"observed_max_available_us":null,`},
		{"unknown withdrawal", `"revision":1`, `"revision":1,"retracted":null`},
		{"coverage", `"complete":true`, `"complete":false,"complete":true`},
		{"escaped", `"revision":1`, `"revisio\u006e":2,"revision":1`},
		{"clock", `"as_of_us":40`, `"AS_OF_US":20,"as_of_us":40`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			responses := make(chan string, 2)
			responses <- strings.Replace(good, tc.old, tc.changed, 1)
			responses <- good
			close(responses)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, <-responses)
			}))
			defer srv.Close()
			v, err := NewElapsedVerifier(srv.URL, "P", testPublication, strings.Repeat("a", 32))
			if err != nil {
				t.Fatal(err)
			}
			if v.Verify(t.Context(), c) == nil {
				t.Error("accepted contradictory evidence")
			}
			if err := v.Verify(t.Context(), c); err != nil {
				t.Fatal(err)
			}
		})
	}
}
