package projection_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/DADAFSAF/water/internal/catalog"
	"github.com/DADAFSAF/water/internal/source"
	"github.com/DADAFSAF/water/internal/source/projection"
)

func fields(key string) catalog.Projection {
	return catalog.Projection{Operation: "observations", Records: catalog.KeyPath{"data", "rows"},
		Envelope: map[string]catalog.KeyPath{"object_id": {"subject"}, "existence": {"exists"}, "coverage.complete": {"all"}, "coverage.reason": {"why"}},
		Fields:   map[string]catalog.KeyPath{"object_id": {"identity", key}, "record_id": {"event"}, "occurred_at_us": {"at"}, "available_at_us": {"seen"}, "retracted": {"void"}, "revision": {"rev"}}}
}

const record = `{"identity":{"order_no":"0007"},"event":"09","at":0,"seen":9007199254740993,"void":false,"rev":2,"remark":null}`

func envelope(rows string) []byte {
	return []byte(fmt.Sprintf(`{"subject":"0007","exists":"present","all":false,"why":"partial","revision":99,"data":{"rows":[%s]}}`, rows))
}

func TestTwoProjectProjection(t *testing.T) {
	for _, tc := range []struct{ project, key string }{{"A", "order_no"}, {"B", "trade_id"}} {
		rows := strings.ReplaceAll(record, "order_no", tc.key)
		withdrawn := strings.NewReplacer(`"rev":2`, `"rev":3`, `"void":false`, `"void":true`).Replace(rows)
		data, err := projection.ProjectResponse(fields(tc.key), envelope(rows+","+rows+","+withdrawn))
		if err != nil {
			t.Fatal(tc.project, err)
		}
		var page source.Page
		if err := json.Unmarshal(data, &page); err != nil {
			t.Fatal(err)
		}
		q := source.Query{ObjectID: "0007", StartUS: 0, EndUS: 1, AsOfUS: 9007199254740993, Limit: 3}
		if page.Validate(q, false) != nil || *page.Coverage.Complete || page.Coverage.Reason != "partial" || len(page.Items) != 3 {
			t.Fatal(tc.project, page)
		}
		r := page.Items[0]
		if r.ID != "09" || r.ObjectID != "0007" || *r.Occurred != 0 || *r.Available != 9007199254740993 || r.Revision != 2 || r.Retracted || !page.Items[2].Retracted || page.Items[2].Revision != 3 {
			t.Fatal(tc.project, string(data))
		}
	}
}

func TestMappingDrift(t *testing.T) {
	p := fields("order_no")
	for _, tc := range []struct{ old, new, path, kind string }{
		{`"at":0`, `"at":null`, "at", "null"},
		{`"at":0`, `"at":"0"`, "at", "string"},
		{`"void":false,`, "", "void", "missing"},
		{`"rev":2`, `"rev":1.5`, "rev", "incompatible"},
		{"order_no", "trade_id", "identity.order_no", "missing"},
		{`"0007"`, "7", "identity.order_no", "integer"},
	} {
		rows := record + "," + strings.Replace(record, tc.old, tc.new, 1)
		_, err := projection.ProjectResponse(p, envelope(rows))
		var d *source.FieldDrift
		if !errors.As(err, &d) || d.Actual != tc.kind || d.Column != "data.rows[1]."+tc.path {
			t.Fatal(tc, err, d)
		}
	}
	for _, data := range []string{strings.Replace(string(envelope("")), "rows", "other", 1), strings.Replace(string(envelope("")), "\"all\":false,", "", 1), strings.Replace(string(envelope(record)), "\"rev\":2", "\"rev\":2,\"rev\":3", 1)} {
		if _, err := projection.ProjectResponse(p, []byte(data)); err == nil {
			t.Fatal(data)
		}
	}
	if out, err := projection.ProjectResponse(p, envelope("")); err != nil || !strings.Contains(string(out), `"items":[]`) {
		t.Fatal(err, string(out))
	}
}

func declaredRoles() map[string]string {
	return map[string]string{"data.rows": "observations", "subject": "object_id", "exists": "existence", "all": "coverage.complete", "why": "coverage.reason", "data.rows.identity.order_no": "object_id", "data.rows.event": "record_id", "data.rows.at": "occurred_at_us", "data.rows.seen": "available_at_us", "data.rows.rev": "revision", "data.rows.void": "retracted", "note": "extra"}
}

func TestRoleCompatibility(t *testing.T) {
	p := fields("order_no")
	roles := declaredRoles()
	if err := projection.CheckProjection(&p, roles); err != nil {
		t.Fatal(err)
	}
	for path, role := range map[string]string{"all": "page_complete", "data.rows.seen": "occurred_at_us", "data.rows.at": "occurred_at_ms", "data.rows.rev": "connection_revision"} {
		before := roles[path]
		roles[path] = role
		var d *source.FieldDrift
		if err := projection.CheckProjection(&p, roles); !errors.As(err, &d) || d.Column != path || d.Expected != before || d.Actual != role {
			t.Fatal(path, err)
		}
		roles[path] = before
	}
}

func TestSnapshotProjection(t *testing.T) {
	p := catalog.Projection{Operation: "snapshot", Records: catalog.KeyPath{"data", "last"}, Envelope: map[string]catalog.KeyPath{"object_id": {"id"}}, Fields: map[string]catalog.KeyPath{"record_id": {"event"}, "revision": {"rev"}, "state": {"value"}, "available_at_us": {"seen"}}}
	for _, v := range []string{"null", `{"event":"01","rev":1,"value":"0","seen":0}`} {
		raw, err := projection.ProjectResponse(p, []byte(`{"id":"007","data":{"last":`+v+`}}`))
		var out source.Snapshot
		if err != nil || json.Unmarshal(raw, &out) != nil || out.ObjectID != "007" || (out.Observation == nil) != (v == "null") {
			t.Fatal(err, string(raw))
		}
		if o := out.Observation; o != nil && (o.State != "0" || o.Observed != nil || *o.Available != 0) {
			t.Fatal(o)
		}
	}
}
func TestLiteralKeyNotNested(t *testing.T) {
	p := fields("id")
	p.Fields["object_id"] = catalog.KeyPath{"identity.id"}
	raw := strings.Replace(record, `"identity":{"order_no":"0007"}`, `"identity":{"id":"wrong"},"identity.id":"0007"`, 1)
	out, err := projection.ProjectResponse(p, envelope(raw))
	if err != nil || !strings.Contains(string(out), `"object_id":"0007"`) || strings.Contains(string(out), "wrong") {
		t.Fatal(string(out), err)
	}
	if p.Fields["object_id"].String() == fields("id").Fields["object_id"].String() {
		t.Fatal("literal and nested paths collided")
	}
}

func TestProjectionPageGuards(t *testing.T) {
	p := fields("order_no")
	for _, role := range []string{"coverage.watermark_us", "coverage.missing_partitions", "coverage.reason", "next_cursor", "snapshot_ref", "snapshot_as_of_us", "observed_max_available_us"} {
		roles := declaredRoles()
		delete(p.Envelope, role)
		roles["meta.key"] = role
		var d *source.FieldDrift
		if err := projection.CheckProjection(&p, roles); !errors.As(err, &d) || d.Field != role || d.Actual != "unmapped" {
			t.Fatal(role, err, d)
		}
		p = fields("order_no")
	}
	p.Envelope["next_cursor"] = catalog.KeyPath{"meta", "key"}
	roles := declaredRoles()
	roles["meta.key"] = "next_cursor"
	var d *source.FieldDrift
	if err := projection.CheckProjection(&p, roles); !errors.As(err, &d) || d.Field != "snapshot_ref" {
		t.Fatal(err, d)
	}
}

func TestProjectionOptionalParents(t *testing.T) {
	p := fields("order_no")
	p.Envelope["next_cursor"] = catalog.KeyPath{"meta", "next"}
	p.Fields["message"] = catalog.KeyPath{"detail", "message"}
	for _, tc := range []struct{ extra, field, column string }{
		{`"meta":null,`, "next_cursor", "meta"},
		{`"meta":[{"next":"1"}],`, "next_cursor", "meta"},
		{`"meta":"wrong",`, "next_cursor", "meta"},
		{`"detail":false,`, "message", "data.rows[0].detail"},
		{`"meta":{},`, "", ""},
		{"", "", ""},
	} {
		raw := strings.Replace(string(envelope(record)), "{", "{"+tc.extra, 1)
		if tc.field == "message" {
			raw = string(envelope("{" + tc.extra + record[1:]))
		}
		_, err := projection.ProjectResponse(p, []byte(raw))
		var d *source.FieldDrift
		if tc.field == "" && err == nil {
			continue
		}
		if !errors.As(err, &d) || d.Field != tc.field || d.Column != tc.column || d.Expected != "object" {
			t.Fatal(tc, err, d)
		}
	}
}

func TestProjectionAmbiguousPaths(t *testing.T) {
	p := fields("order_no")
	draft := catalog.BoundDraft{Scope: "P", HTTP: []catalog.HTTPBinding{{Dataset: "events", Service: "web", Path: "/events", Contract: "v1", Projection: &p}}}
	for _, tc := range []struct {
		field catalog.KeyPath
		valid bool
	}{
		{catalog.KeyPath{"identity"}, false},
		{catalog.KeyPath{"identity", "order_no", "key"}, false},
		{catalog.KeyPath{"identity", "order_no"}, false},
		{catalog.KeyPath{"identity.order_no"}, true},
		{catalog.KeyPath{"identity", "event"}, true},
	} {
		p.Fields["record_id"] = tc.field
		err := draft.Validate()
		var issue *catalog.ProjectionIssue
		if tc.valid && err != nil || !tc.valid && (!errors.As(err, &issue) || issue.Field != "projection.fields.record_id") {
			t.Fatal(tc, err)
		}
	}
}

func TestProjectionPageLimit(t *testing.T) {
	rows := strings.Repeat(record+",", 200) + record
	_, err := projection.ProjectResponse(fields("order_no"), envelope(rows))
	var d *source.FieldDrift
	if !errors.As(err, &d) || d.Field != "items" || d.Actual != "array over 200" {
		t.Fatal(err, d)
	}
}
