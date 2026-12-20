package catalog

import (
	"errors"
	"testing"
)

func TestDatasetDeclaration(t *testing.T) {
	data := DatasetBinding{Dataset: "rows", Adapter: "postgres", Source: "pg", Resource: "requests", DatasetMapping: DatasetMapping{Version: "v1", Fields: map[string]string{"project_id": "project"}}}
	h := HTTPBinding{Dataset: "payment", Service: "mall", Path: "/pay", Contract: "v1"}
	draft := BoundDraft{Scope: "mall", HTTP: []HTTPBinding{h}, Datasets: []DatasetBinding{data}}
	if err := draft.Validate(); err != nil {
		t.Fatal(err)
	}
	draft.Datasets[0].Dataset = h.Dataset
	if !errors.Is(draft.Validate(), ErrInvalidBinding) {
		t.Fatal("accepted two adapters for one dataset")
	}
	draft.Datasets[0] = data
	draft.Elapsed = &ElapsedSpec{Start: "payment", End: "rows"}
	if !errors.Is(draft.Validate(), ErrInvalidBinding) {
		t.Fatal("accepted non-HTTP elapsed dataset")
	}
	draft.Elapsed = nil
	delete(draft.Datasets[0].Fields, "project_id")
	if !errors.Is(draft.Validate(), ErrInvalidBinding) {
		t.Fatal("accepted binding without a scope field")
	}
}
