package transport

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/DADAFSAF/water/internal/core/model"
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
	saved := q.Records[2]
	q.Records[2].Revision = 0
	call("ok", 200)
	*q.AsOf = 35
	call("ok", 422)
	*q.AsOf = 30
	q.Records[2] = saved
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

func TestPropertyConflictComparison(t *testing.T) {
	raw, err := os.ReadFile("../../testdata/lifecycle/property-history.json")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		kind                 model.Kind
		identifier, conflict bool
	}{
		{model.Instant, false, false}, {model.Integer, true, true}, {model.Decimal, true, true}, {model.Integer, false, false},
	} {
		var q propertyInput
		if err := json.Unmarshal(raw, &q); err != nil {
			t.Fatal(err)
		}
		q.Property.Type.Kind = tc.kind
		q.Property.Type.Identifier = tc.identifier
		q.Property.Mutability = model.Fixed
		q.Records = q.Records[:2]
		for i, v := range []string{"001", "1"} {
			q.Records[i].Change = false
			q.Records[i].Text = &v
		}
		out, err := q.inspect()
		if err != nil || out.Fixed == nil || *out.Fixed != tc.conflict || out.Conflict != tc.conflict || len(out.Evidence) != 2 || *out.Records[0].Text != "001" {
			t.Errorf("%s identifier=%t: fixed=%v conflict=%t err=%v", tc.kind, tc.identifier, out.Fixed, out.Conflict, err)
		}
	}
}

func TestPropertyHistoryNullFields(t *testing.T) {
	raw, err := os.ReadFile("../../testdata/lifecycle/property-history.json")
	if err != nil {
		t.Fatal(err)
	}
	h := Routes(missing{t}, nil, []Client{{Token: "ok", Queries: true}})
	for _, field := range []string{`"retracted":null`, `"null":null`, `"change":null`, `"text":null,"null":true`, `"unexpected":true`, `"null":true`} {
		body := strings.Replace(string(raw), `"change": false`, field, 1)
		if strings.Contains(field, `"null":true`) {
			body = strings.Replace(body, `"text": "waiting",`, "", 1)
		}
		req := httptest.NewRequest("POST", "/v1/queries/property-history", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer ok")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		want := 400
		if field == `"null":true` {
			want = 200
		}
		if w.Code != want {
			t.Errorf("%s got %d want %d", field, w.Code, want)
		}
	}
}

func TestPropertyDeclarationOptions(t *testing.T) {
	h := Routes(missing{t}, nil, []Client{{Token: "ok", Queries: true}})
	const body = `{"subject":{"Namespace":"lab","TypeCode":"unit","Key":[{"Name":"id","Value":"01"}]},
    "at_us":0,"as_of_us":0,"records":[],"property":{"Name":"code","Type":{"Code":"code","Kind":"integer"}}}`
	for _, tc := range []struct {
		field, option string
		want          int
	}{
		{`"at_us"`, `"authority":null`, 400},
		{`"at_us"`, `"authority":""`, 400},
		{`"at_us"`, `"authority":" a "`, 400},
		{`"Name":"code"`, `"Mutability":null`, 400},
		{`"Kind"`, `"Identifier":null`, 400},
		{`"Kind"`, `"Unit":null`, 400},
		{`"Kind"`, `"Identifier":false,"Unit":""`, 200},
		{`"Name":"code"`, `"Mutability":""`, 200},
	} {
		input := strings.Replace(body, tc.field, tc.option+","+tc.field, 1)
		req := httptest.NewRequest("POST", "/v1/queries/property-history", strings.NewReader(input))
		req.Header.Set("Authorization", "Bearer ok")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != tc.want {
			t.Errorf("%s: got %d want %d", tc.option, w.Code, tc.want)
		}
	}
}
