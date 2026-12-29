package httpobs

import (
	"errors"
	"testing"

	"github.com/DADAFSAF/water/internal/catalog"
	"github.com/DADAFSAF/water/internal/source"
)

func TestRegistryMatchesExactBinding(t *testing.T) {
	const row = `{"scope":"project","service":"mall","contract":"v1","url":"http://127.0.0.1:8099/pay"}`
	registry, err := NewRegistry("[" + row + "]")
	if err != nil {
		t.Fatal(err)
	}
	good := catalog.HTTPBinding{Dataset: "payment", Service: "mall", Path: "/pay", Contract: "v1"}
	if _, err := registry.Resolve("project", good); err != nil {
		t.Fatal(err)
	}
	good.MemberSum = &catalog.MemberSumSpec{Measure: "quantity", Unit: "kg"}
	if _, err := registry.Resolve("project", good); !errors.Is(err, ErrUnconfigured) {
		t.Fatal("ordinary HTTP registration accepted member reads")
	}
	for _, tc := range []struct{ scope, service, path, contract string }{
		{"other", "mall", "/pay", "v1"},
		{"project", "other", "/pay", "v1"},
		{"project", "mall", "/unregistered", "v1"},
		{"project", "mall", "/pay", "v2"},
	} {
		binding := catalog.HTTPBinding{Dataset: "payment", Service: tc.service, Path: tc.path, Contract: tc.contract}
		if _, err := registry.Resolve(tc.scope, binding); !errors.Is(err, ErrUnconfigured) {
			t.Errorf("expected unconfigured source for %+v, got %v", tc, err)
		}
	}
	if _, err := NewRegistry("[" + row + "," + row + "]"); err == nil {
		t.Fatal("duplicate source registration accepted")
	}
}

func TestRegistryRejectsAmbiguousConfig(t *testing.T) {
	const row = `[{"scope":"project","service":"mall","contract":"v1","url":"http://127.0.0.1:8099/pay",`
	for _, tail := range []string{`"analysis":null`, `"scope":"other"`, `"SCO\u0050E":"other"`, `"member_sums":true,"member_sums":false`} {
		if _, err := NewRegistry(row + tail + "}]"); err == nil {
			t.Errorf("accepted %s", tail)
		}
	}
}

func TestProjectionDriftIdentifiesBinding(t *testing.T) {
	reg, err := NewRegistry(`[{"scope":"P","service":"web","contract":"v1","url":"http://127.0.0.1/events","field_roles":{"subject":"object_id","latest":"snapshot","latest.at":"available_at_ms","latest.id":"record_id","latest.rev":"revision","latest.state":"state"},"snapshots":"current"}]`)
	if err != nil {
		t.Fatal(err)
	}
	p := &catalog.Projection{Operation: "snapshot", Records: catalog.KeyPath{"latest"}, Envelope: map[string]catalog.KeyPath{"object_id": {"subject"}}, Fields: map[string]catalog.KeyPath{"record_id": {"id"}, "revision": {"rev"}, "state": {"state"}, "available_at_us": {"at"}}}
	for _, dataset := range []string{"first", "second"} {
		b := catalog.HTTPBinding{Dataset: dataset, Service: "web", Path: "/events", Contract: "v1", Projection: p}
		_, err := reg.Resolve("P", b)
		var drift *source.FieldDrift
		if !errors.As(err, &drift) || drift.Dataset != dataset || drift.Column != "latest.at" || drift.Expected != "available_at_us" || drift.Actual != "available_at_ms" {
			t.Fatal(err, drift)
		}
	}
}
