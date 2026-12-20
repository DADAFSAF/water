package catalog

import (
	"errors"
	"testing"
)

func TestBoundDraftValidation(t *testing.T) {
	valid := HTTPBinding{Dataset: "receipt", Service: "mall", Path: "/observations/receipt", Contract: "observations-v1"}
	if err := (BoundDraft{Scope: "mall-project", HTTP: []HTTPBinding{valid}}).Validate(); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"https://example.org/resource", "//example.org", "/a/../b", "/a/%2e%2e/b", "/a?x=y", "/a#b", "relative"} {
		b := valid
		b.Path = path
		if err := (BoundDraft{Scope: "mall-project", HTTP: []HTTPBinding{b}}).Validate(); !errors.Is(err, ErrInvalidBinding) {
			t.Errorf("invalid path %q: %v", path, err)
		}
	}
	if err := (BoundDraft{Scope: "mall-project", HTTP: []HTTPBinding{valid, valid}}).Validate(); !errors.Is(err, ErrInvalidBinding) {
		t.Fatal("duplicate dataset accepted")
	}
}

func TestElapsedDeclarationUnit(t *testing.T) {
	start := HTTPBinding{Dataset: "a", Service: "mall", Path: "/a", Contract: "v1"}
	end := HTTPBinding{Dataset: "b", Service: "mall", Path: "/b", Contract: "v1"}
	spec := &ElapsedSpec{Start: "a", End: "b"}
	draft := BoundDraft{Scope: "P", HTTP: []HTTPBinding{start, end}, Elapsed: spec}
	for _, unit := range []string{"", "us", "ms", "s", "min", "h"} {
		spec.Unit = unit
		if err := draft.Validate(); err != nil {
			t.Fatalf("unit %q: %v", unit, err)
		}
	}
	spec.Unit = "day"
	if !errors.Is(draft.Validate(), ErrInvalidBinding) {
		t.Fatal("unsupported elapsed unit accepted")
	}
}
