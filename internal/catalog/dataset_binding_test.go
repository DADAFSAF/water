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

func TestESTemplatePresence(t *testing.T) {
	b := DatasetBinding{Dataset: "events", Adapter: "elasticsearch", Source: "es", Resource: "rows",
		DatasetMapping: DatasetMapping{Version: "v1", Fields: map[string]string{"project_id": "project"}}}
	if err := b.Validate(); err != nil {
		t.Fatal(err)
	}
	b.Named = []NamedTemplate{}
	if !errors.Is(b.Validate(), ErrAdapterConfig) {
		t.Fatal("allowed empty template declaration on ES")
	}
	if _, err := b.SourceBinding(); !errors.Is(err, ErrAdapterConfig) {
		t.Fatal("lost explicit template declaration during conversion", err)
	}
	b.Adapter = "postgres"
	if err := b.Validate(); err != nil || b.HasTemplates() {
		t.Fatal("empty PG template list changed meaning", err)
	}
}

func TestPostgresOutcomeMapping(t *testing.T) {
	fields := map[string]string{"project_id": "project", "occurred_at_us": "event", "available_at_us": "arrival"}
	b := DatasetBinding{Dataset: "requests", Adapter: "postgres", Source: "pg", Resource: "view", DatasetMapping: DatasetMapping{Version: "v1", Fields: fields}}
	for _, tc := range []struct {
		known, failed, raw string
		valid              bool
	}{
		{"", "", "", true},
		{"known", "failed", "code", true},
		{"known", "known", "", false},
		{"known", "", "", false},
		{"", "failed", "", false},
		{"", "", "code", false},
		{"known", "failed", "known", false},
	} {
		for k, v := range map[string]string{"outcome_known": tc.known, "outcome_failed": tc.failed, "outcome_raw": tc.raw} {
			if v == "" {
				delete(fields, k)
			} else {
				fields[k] = v
			}
		}
		if err := b.Validate(); (err == nil) != tc.valid {
			t.Errorf("mapping %+v: %v", tc, err)
		}
	}
}
