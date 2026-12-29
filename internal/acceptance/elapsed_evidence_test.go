package acceptance

import (
	"encoding/json"
	"strings"
	"testing"
)

const incompleteCase = `{"cases":[{"name":"evidence-v1","query":{"object_id":"order","start_us":0,"end_us":30,"as_of_us":40},
 "elapsed_us":null,"reason":"incomplete_evidence","start":{"dataset":"payment","record":{"record_id":"pay","revision":1,"occurred_at_us":4,"available_at_us":6}},
 "end":{"dataset":"receipt","reason":"REASON"}}]}`

const incompleteResponse = `{"publication_id":"` + testPublication + `","object_id":"order","start_us":0,"end_us":30,"as_of_us":40,
 "elapsed_us":null,"elapsed_unit":"us","elapsed_value":null,"reason":"incomplete_evidence",
 "start":{"dataset":"payment","binding_id":"a","binding_digest":"b","page":{"object_id":"order","existence":"present","coverage":{"complete":true},"items":[{"record_id":"pay","object_id":"order","revision":1,"occurred_at_us":4,"available_at_us":6}]}},
 "end":{"dataset":"receipt","binding_id":"c","binding_digest":"d","reason":"REASON","page":PAGE}}`

func TestElapsedReasonRequiresEvidence(t *testing.T) {
	const row = `{"record_id":"r","object_id":"order","revision":1,"occurred_at_us":10,"available_at_us":14}`
	const page = `{"object_id":"order","existence":"present","coverage":{"complete":true},"items":[]}`
	one := strings.Replace(page, "[]", "["+row+"]", 1)
	pair := func(second string) string { return strings.Replace(page, "[]", "["+row+","+second+"]", 1) }
	conflict := pair(strings.Replace(row, ":10", ":11", 1))
	newer := strings.Replace(row, `"revision":1`, `"revision":2`, 1)
	olderConflict := strings.Replace(conflict, "]", ","+newer+"]", 1)
	ambiguous := pair(strings.Replace(row, `"r"`, `"b"`, 1))
	for _, tc := range []struct{ reason, valid, invalid string }{
		{"retraction_unknown", strings.Replace(one, `"revision":1`, `"revision":1,"retraction_unknown":true`, 1), one},
		{"conflicting_revision", conflict, pair(row)},
		{"conflicting_revision", olderConflict, pair(newer)},
		{"ambiguous_observation", ambiguous, conflict},
		{"missing_observation", page, strings.Replace(page, "present", "unknown", 1)},
		{"object_unknown", strings.Replace(page, "present", "unknown", 1), page},
		{"object_absent", strings.Replace(page, "present", "absent", 1), strings.Replace(one, "present", "absent", 1)},
		{"additional_pages", strings.Replace(one, `"items"`, `"next_cursor":"more","items"`, 1), one},
		{"incomplete_coverage", strings.Replace(one, "true", `false,"reason":"gap"`, 1), one},
		{"source_timeout", "null", strings.Replace(one, ":14", ":41", 1)},
	} {
		t.Run(tc.reason, func(t *testing.T) {
			c := reasonCase(t, tc.reason)
			bad := reasonResponse(tc.reason, tc.invalid)
			good := reasonResponse(tc.reason, tc.valid)
			checkComparison(t, c, bad, true)
			checkComparison(t, c, good, false)
			checkComparison(t, c, strings.Replace(good, `"elapsed_value":null`, `"elapsed_value":"0"`, 1), true)
		})
	}
}

func reasonCase(t *testing.T, reason string) ElapsedCase {
	t.Helper()
	p, err := ReadElapsedPlan(strings.NewReader(strings.ReplaceAll(incompleteCase, "REASON", reason)))
	if err != nil {
		t.Fatal(err)
	}
	return p.Cases[0]
}

func reasonResponse(reason, page string) string {
	return strings.NewReplacer("REASON", reason, "PAGE", page).Replace(incompleteResponse)
}

func checkComparison(t *testing.T, c ElapsedCase, body string, fail bool) {
	t.Helper()
	var got elapsedResponse
	if err := json.Unmarshal([]byte(body), &got); err != nil {
		t.Fatal(err)
	}
	err := compareElapsed(got, testPublication, c)
	if (err != nil) != fail {
		t.Fatalf("input=%s expected rejection=%t, first difference=%v", c.Name, fail, err)
	}
	t.Logf("input=%s reason=%s expected rejection=%t first difference=%v", c.Name, c.End.Reason, fail, err)
}

func TestUnsupportedElapsedReason(t *testing.T) {
	_, err := ReadElapsedPlan(strings.NewReader(strings.ReplaceAll(incompleteCase, "REASON", "looks_plausible")))
	if err == nil {
		t.Fatal("unverifiable reason was accepted")
	}
}

func TestElapsedDisplayScale(t *testing.T) {
	var us int64 = 7
	for _, tc := range []struct{ unit, value string }{
		{"us", "7"}, {"ms", "0.007"}, {"s", "0.000007"}, {"min", "0.000000116667"}, {"h", "0.000000001944"},
	} {
		display := elapsedResponse{Unit: tc.unit, Value: json.RawMessage(`"` + tc.value + `"`)}
		if !display.matchesDisplay(&us, tc.unit) || !display.matchesDisplay(&us, "") || display.matchesDisplay(&us, "wrong") {
			t.Fatalf("7 us converted to %s %s", tc.value, tc.unit)
		}
	}
	zero := int64(0)
	display := elapsedResponse{Unit: "us", Value: json.RawMessage(`"0"`)}
	if !display.matchesDisplay(&zero, "us") || display.matchesDisplay(nil, "us") {
		t.Fatal("zero and unknown must remain distinct")
	}
}

func TestElapsedSnapshotDriftRetainsAcceptedPage(t *testing.T) {
	const reason = "page_snapshot_changed"
	const page = `{"object_id":"order","existence":"present","coverage":{"complete":true},"snapshot_ref":"fixed","next_cursor":"next","items":[]}`
	c := reasonCase(t, reason)
	good := strings.Replace(reasonResponse(reason, page), `"page":`+page, `"pages_read":1,"page":`+page, 1)
	checkComparison(t, c, good, false)
	for _, bad := range []string{
		reasonResponse(reason, "null"),
		reasonResponse(reason, page),
		strings.Replace(good, `"snapshot_ref":"fixed"`, `"snapshot_ref":""`, 1),
		strings.Replace(good, `"next_cursor":"next"`, `"next_cursor":""`, 1),
		strings.Replace(good, `"pages_read":1`, `"pages_read":3`, 1),
	} {
		checkComparison(t, c, bad, true)
	}
}

func TestElapsedReadFailureRetainsConsistentPage(t *testing.T) {
	for _, reason := range []string{"source_timeout", "source_failed"} {
		t.Run(reason, func(t *testing.T) { checkPartialRead(t, reason) })
	}
}

func checkPartialRead(t *testing.T, reason string) {
	t.Helper()
	const page = `{"object_id":"order","existence":"present","coverage":{"complete":true},"snapshot_ref":"fixed","next_cursor":"next","items":[{"record_id":"r","object_id":"order","revision":1,"occurred_at_us":10,"available_at_us":14}]}`
	c := reasonCase(t, reason)
	empty := reasonResponse(reason, "null")
	good := strings.Replace(reasonResponse(reason, page), `"page":`+page, `"pages_read":1,"page":`+page, 1)
	checkComparison(t, c, empty, false)
	checkComparison(t, c, good, false)
	checkComparison(t, c, strings.Replace(good, `"pages_read":1`, `"pages_read":2`, 1), false)
	for _, bad := range []string{
		strings.Replace(empty, `"page":null`, `"pages_read":1,"page":null`, 1),
		reasonResponse(reason, page),
		strings.Replace(good, `"next_cursor":"next"`, `"next_cursor":""`, 1),
		strings.Replace(good, `"snapshot_ref":"fixed"`, `"snapshot_ref":""`, 1),
		strings.Replace(good, `"pages_read":1`, `"pages_read":3`, 1),
		strings.Replace(good, `"record_id":"r","object_id":"order"`, `"record_id":"r","object_id":"other"`, 1),
	} {
		checkComparison(t, c, bad, true)
	}
}

func TestUnresolvedBindingHasNoPage(t *testing.T) {
	for _, reason := range []string{"binding_unavailable", "binding_integrity_failed", "source_unconfigured"} {
		c := reasonCase(t, reason)
		checkComparison(t, c, reasonResponse(reason, "null"), false)
		checkComparison(t, c, reasonResponse(reason, `{"object_id":"order","existence":"present","coverage":{"complete":true},"items":[]}`), true)
	}
}

func TestElapsedPageLimits(t *testing.T) {
	const reason = "additional_pages"
	const page = `{"object_id":"order","existence":"present","snapshot_ref":"s","coverage":{"complete":true},"next_cursor":"next","items":[]}`
	c := reasonCase(t, reason)
	good := strings.Replace(reasonResponse(reason, page), `"page":`+page, `"pages_read":3,"page":`+page, 1)
	checkComparison(t, c, good, false)
	checkComparison(t, c, strings.Replace(good, `"pages_read":3`, `"pages_read":2`, 1), true)
	checkComparison(t, c, strings.Replace(good, `"snapshot_ref":"s"`, `"snapshot_ref":" "`, 1), true)

	const row = `{"record_id":"r","object_id":"order","revision":1,"occurred_at_us":10,"available_at_us":14}`
	full := strings.Replace(good, `"items":[]`, `"items":[`+strings.Repeat(row+",", 599)+row+"]", 1)
	checkComparison(t, c, full, false)
	checkComparison(t, c, strings.Replace(full, `"next_cursor":"next","items":[`, `"next_cursor":"next","items":[`+row+",", 1), true)
}

func TestToolPartialEvidence(t *testing.T) {
	for _, reason := range []string{"mcp_result_unknown", "mcp_tool_unavailable", "mcp_contract_mismatch", "mcp_access_denied"} {
		checkPartialRead(t, reason)
	}
}
