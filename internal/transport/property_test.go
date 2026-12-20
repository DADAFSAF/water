package transport

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"os"
	"testing"
)

func TestPropertyHistoryHTTP(t *testing.T) {
	data, err := os.ReadFile("../../testdata/lifecycle/property-history.json")
	if err != nil {
		t.Fatal(err)
	}
	var q propertyInput
	if err = json.Unmarshal(data, &q); err != nil {
		t.Fatal(err)
	}
	handler := Routes(missing{t}, nil, []Client{{Token: "ok", Queries: true}, {Token: "deny", Directory: true}})
	call := func(token string, status int) propertyOutput {
		t.Helper()
		body, err := json.Marshal(q)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest("POST", "/v1/queries/property-history", bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("%d %s", w.Code, w.Body.String())
		}
		var result propertyOutput
		if status == 200 {
			if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
		}
		return result
	}
	call("deny", 403)
	r := call("ok", 200)
	if !r.Conflict || r.Current != nil || r.Changes == nil || *r.Changes != 1 || len(r.Records) != 2 || len(r.Evidence) != 2 || r.Origin != "caller" {
		t.Fatal(r)
	}
	q.Authority = "a"
	r = call("ok", 200)
	if !r.Conflict || r.AuthorityUsed != "a" || r.Current == nil || *r.Current != "ready" {
		t.Fatal(r)
	}
	*q.AsOf = 35
	r = call("ok", 200)
	if r.Conflict || r.Current == nil || *r.Current != "waiting" || r.Records[0].Revision != 2 {
		t.Fatal(r)
	}
	q.Records[2].Retracted = true
	call("ok", 422)
	q.Records[2].Change = false
	q.Records[2].Text = nil
	r = call("ok", 200)
	if len(r.Records) != 1 || r.AuthorityUsed != "" || r.Changes != nil {
		t.Fatal(r)
	}
	q.Records[1].Text = nil
	q.Records[1].Null = true
	r = call("ok", 200)
	if !r.ExplicitNull || r.Current != nil {
		t.Fatal(r)
	}
	*q.At = 9
	r = call("ok", 200)
	if r.ExplicitNull || len(r.Records) != 0 || r.Current != nil {
		t.Fatal(r)
	}
	q.At = nil
	call("ok", 400)
}

func TestPropertyEquivalentNumbers(t *testing.T) {
	var q propertyInput
	raw, err := os.ReadFile("../../testdata/lifecycle/property-history.json")
	if err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(raw, &q); err != nil {
		t.Fatal(err)
	}
	q.Property.Type.Kind = "decimal"
	q.Property.Mutability = "fixed"
	q.Records = q.Records[:2]
	for i, v := range []string{"001.200", "+1.2"} {
		q.Records[i].Change = false
		q.Records[i].Text = &v
	}
	out, err := q.inspect()
	if err != nil || out.Current == nil || *out.Current != "1.2" || out.Conflict || out.Fixed == nil || *out.Fixed || *out.Records[0].Text != "001.200" {
		t.Fatal(out, err)
	}
}
