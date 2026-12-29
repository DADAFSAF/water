package registry

import (
	"errors"
	"reflect"
	"testing"

	"github.com/DADAFSAF/water/internal/catalog"
	"github.com/DADAFSAF/water/internal/source"
)

func TestAdapterSelection(t *testing.T) {
	if _, err := New(HTTP(nil), HTTP(nil)); err == nil {
		t.Fatal("duplicate registration accepted")
	}
	r, err := New(HTTP(nil), Postgres(nil), Elasticsearch(nil))
	if err != nil {
		t.Fatal(err)
	}
	b := catalog.SourceBinding{Dataset: "events", SourceRef: "east", Version: "v1"}
	for _, tc := range []struct {
		name, config string
		want         error
	}{
		{"unknown", `{"path":"/events"}`, catalog.ErrUnknownAdapter},
		{"http", `{"path":"/events","query_template":{}}`, catalog.ErrAdapterConfig},
		{"http", `{"path":"/events","path":"/other"}`, catalog.ErrAdapterConfig},
		{"http", `{"path":"/../events"}`, catalog.ErrAdapterConfig},
		{"elasticsearch", `{"resource_ref":"raw","fields":{"project_id":"p"},"tool":"read"}`, catalog.ErrAdapterConfig},
		{"elasticsearch", `{"resource_ref":"raw","fields":{"project_id":"p"},"query_templates":[]}`, catalog.ErrAdapterConfig},
		{"postgres", `{"resource_ref":"raw","fields":{"project_id":"p"},"path":"/events"}`, catalog.ErrAdapterConfig},
	} {
		b.Adapter, b.Config = tc.name, []byte(tc.config)
		if err := r.Validate("P", b); !errors.Is(err, tc.want) {
			t.Fatalf("%s %s: %v", b.Adapter, tc.config, err)
		}
	}
	if _, err := r.Observation("P", b); !errors.Is(err, source.ErrObservationUnsupported) {
		t.Fatal(err)
	}
}

func TestTemplateRoundTrip(t *testing.T) {
	q := catalog.QueryTemplate{Fields: []string{"record_id"}, Filters: []string{"object_id"}, Generated: "original", SQL: "confirmed"}
	old := catalog.DatasetBinding{Dataset: "events", Adapter: "postgres", Source: "pg", Resource: "rows", DatasetMapping: catalog.DatasetMapping{Version: "v1", Fields: map[string]string{"project_id": "p"}, Query: &q, Named: []catalog.NamedTemplate{{Name: "one", QueryTemplate: q}, {Name: "two", QueryTemplate: q}}}}
	view, err := old.SourceBinding()
	if err != nil {
		t.Fatal(err)
	}
	got, err := view.DatasetBinding()
	if err != nil || !reflect.DeepEqual(old, got) {
		t.Fatal(got, err)
	}
	got.Named[0].Fields[0] = "changed"
	got.Fields["project_id"] = "other"
	if q.Fields[0] != "record_id" || old.Fields["project_id"] != "p" {
		t.Fatal("shared mutable template or fields")
	}
}
