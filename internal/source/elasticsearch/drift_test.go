package elasticsearch

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/DADAFSAF/water/internal/source"
)

func TestDriftKeepsPhysicalField(t *testing.T) {
	r := Reader{dedicated: true, fields: fields{Object: "subject", Record: "key"}}
	h := hit{Fields: map[string][]json.RawMessage{"subject": {json.RawMessage(`"x"`)}}}
	for _, tc := range []struct {
		values []json.RawMessage
		actual string
	}{
		{nil, "missing"}, {[]json.RawMessage{json.RawMessage("null")}, "null"},
		{[]json.RawMessage{json.RawMessage("1")}, "incompatible"},
		{[]json.RawMessage{json.RawMessage("1"), json.RawMessage("2")}, "multiple"},
	} {
		h.Fields["key"] = tc.values
		_, _, err := r.record(h)
		var d *source.FieldDrift
		if !errors.As(err, &d) || d.Field != "record_id" || d.Column != "key" || d.Actual != tc.actual {
			t.Fatalf("want %s, got %#v", tc.actual, err)
		}
	}
}

func TestOptionalFieldDrift(t *testing.T) {
	r := Reader{dedicated: true, fields: fields{Object: "obj", Record: "id", Revision: "rev", Occurred: "at", Available: "seen", Message: "msg", Module: "mod", Endpoint: "uri", EndpointName: "label"}}
	h := hit{Fields: map[string][]json.RawMessage{
		"obj": {json.RawMessage(`"x"`)}, "id": {json.RawMessage(`"r"`)}, "rev": {json.RawMessage("1")},
		"at": {json.RawMessage("2")}, "seen": {json.RawMessage("3")},
	}, Sort: []json.RawMessage{json.RawMessage("2"), json.RawMessage(`"r"`)}}
	if _, _, err := r.record(h); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ role, column string }{
		{"message", "msg"}, {"module_id", "mod"}, {"endpoint_id", "uri"}, {"endpoint_name", "label"},
	} {
		for _, empty := range [][]json.RawMessage{nil, {}} {
			h.Fields[tc.column] = empty
			if _, _, err := r.record(h); err == nil {
				t.Errorf("accepted %s without a value", tc.role)
			}
		}
		h.Fields[tc.column] = []json.RawMessage{json.RawMessage("true")}
		_, _, err := r.record(h)
		var d *source.FieldDrift
		if !errors.As(err, &d) || d.Field != tc.role || d.Column != tc.column || d.Actual != "incompatible" {
			t.Fatalf("want %s, got %#v", tc.role, err)
		}
		delete(h.Fields, tc.column)
	}
}
