package acceptance

import (
	"encoding/json"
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
