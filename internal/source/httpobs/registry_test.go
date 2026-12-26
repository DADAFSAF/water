package httpobs

import (
	"errors"
	"testing"

	"github.com/DADAFSAF/water/internal/catalog"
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
