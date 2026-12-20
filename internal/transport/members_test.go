package transport

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"os"
	"reflect"
	"testing"
)

func memberFixture(t *testing.T) memberRequest {
	t.Helper()
	data, err := os.ReadFile("../../testdata/lifecycle/member-sum.json")
	if err != nil {
		t.Fatal(err)
	}
	var q memberRequest
	if err := json.Unmarshal(data, &q); err != nil {
		t.Fatal(err)
	}
	return q
}

func memberCall(t *testing.T, q memberRequest, token string, status int) memberResponse {
	t.Helper()
	data, err := json.Marshal(q)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("POST", "/v1/queries/member-sum", bytes.NewReader(data))
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	Routes(missing{t}, nil, []Client{{Token: "ok", Queries: true}, {Token: "timeline", Timeline: true}}).ServeHTTP(w, req)
	if w.Code != status {
		t.Fatalf("got %d: %s", w.Code, w.Body.String())
	}
	var out memberResponse
	if status == 200 {
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
	} else if bytes.Contains(w.Body.Bytes(), []byte("ref-A")) {
		t.Fatal("leaked evidence")
	}
	return out
}

func TestMemberSnapshot(t *testing.T) {
	q := memberFixture(t)
	raw, err := os.ReadFile("../../doc/external/member-sum-response.json")
	if err != nil {
		t.Fatal(err)
	}
	var example memberResponse
	if err := json.Unmarshal(raw, &example); err != nil {
		t.Fatal(err)
	}
	original := memberCall(t, q, "ok", 200)
	if !reflect.DeepEqual(original, example) {
		t.Fatalf("%+v", original)
	}
	*q.At = 20
	end := memberCall(t, q, "ok", 200)
	if end.Total == nil || *end.Total != "12" || end.Links[1].Member != "C" || *end.ValueAt != 20 {
		t.Fatal(end)
	}
	*q.At = 10
	q.Samples[1].Value = "0.01"
	q.Samples[0].Value = "9007199254740993.09"
	got := memberCall(t, q, "ok", 200)
	if got.Total == nil || *got.Total != "9007199254740993.10" {
		t.Fatal(got)
	}
	q.Samples[1].Unit = "different"
	got = memberCall(t, q, "ok", 200)
	if got.Total != nil || got.Gaps["wrong_unit"] != 1 {
		t.Fatal(got)
	}
	*q.Samples[1].Available = 31
	got = memberCall(t, q, "ok", 200)
	if got.Total != nil || len(got.Samples) != 1 || got.Gaps["missing_sample"] != 1 {
		t.Fatal(got)
	}
	*q.Complete = false
	got = memberCall(t, q, "ok", 200)
	if got.Total != nil || got.Expected != nil {
		t.Fatal(got)
	}
}

func TestMemberRevisions(t *testing.T) {
	q := memberFixture(t)
	correction := q.Links[0]
	available := int64(31)
	correction.Available = &available
	correction.Revision = 2
	correction.Evidence = "corrected"
	q.Links = append(q.Links, correction)
	original := memberCall(t, q, "ok", 200)
	if original.Links[0].Revision != 1 {
		t.Fatal(original)
	}
	*q.Cutoff = 31
	corrected := memberCall(t, q, "ok", 200)
	if corrected.Links[0].Revision != 2 || corrected.Links[0].Evidence != "corrected" {
		t.Fatal(corrected)
	}
	correction.Retracted = true
	correction.Group = ""
	q.Links = append(q.Links, correction)
	memberCall(t, q, "ok", 422)
	correction.Revision = 3
	q.Links[len(q.Links)-1] = correction
	got := memberCall(t, q, "ok", 200)
	if got.Total == nil || *got.Total != "3" || len(got.Links) != 1 || got.Samples[0].Member != "B" {
		t.Fatal(got)
	}
	*q.Cutoff = 30
	if !reflect.DeepEqual(memberCall(t, q, "ok", 200), original) {
		t.Fatal("historical result changed")
	}
}

func TestMemberBoundaries(t *testing.T) {
	q := memberFixture(t)
	memberCall(t, q, "timeline", 403)
	memberCall(t, q, "bad", 401)
	q.Samples = append(q.Samples, q.Samples[0])
	memberCall(t, q, "ok", 422)
	q.Samples = q.Samples[:2]
	q.Group = "empty"
	got := memberCall(t, q, "ok", 200)
	if got.Expected == nil || *got.Expected != 0 || got.Total != nil || len(got.Samples) != 0 {
		t.Fatal(got)
	}
	q.Group = "G"
	q.Samples[0].Value = "-3"
	got = memberCall(t, q, "ok", 200)
	if got.Total == nil || *got.Total != "0" {
		t.Fatal(got)
	}
	q.Links[0].Available = nil
	memberCall(t, q, "ok", 422)
	q.At = nil
	memberCall(t, q, "ok", 400)
}
