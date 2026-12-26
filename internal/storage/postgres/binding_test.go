package postgres

import (
	"strings"
	"testing"

	"github.com/DADAFSAF/water/internal/catalog"
	"github.com/DADAFSAF/water/internal/jsoncheck"
)

func TestStoredBindingNullCompatibility(t *testing.T) {
	const old = `{"yaml":"v1","bindings":{"scope":"P","http":null,"datasets":[{"dataset":"events","adapter":"postgres","source_ref":"pg","resource_ref":"rows","version":"v1","fields":{"project_id":"pid"}}]}}`
	var value draft
	if !decodeStoredDraft([]byte(old), &value) || value.Bindings.HTTP == nil {
		t.Fatal("PG-only draft should return an empty HTTP array")
	}
	for _, bad := range []string{`"query_template":null`, `"query_templates":[null]`, `"version":"v2"`, `"unknown":false`} {
		raw := strings.Replace(old, `"fields":`, bad+`,"fields":`, 1)
		if decodeStoredDraft([]byte(raw), new(draft)) {
			t.Errorf("accepted %s", bad)
		}
	}
	legacy, err := parseElapsed([]byte(`{"start_dataset":"x","end_dataset":"y"}`))
	if err != nil || legacy.OutputUnit() != "us" {
		t.Fatal("legacy default unit lost")
	}
	if _, err = parseElapsed([]byte(`{"start_dataset":"x","end_dataset":"y","unit":null}`)); err == nil {
		t.Error("accepted ambiguous unit")
	}
}

func TestBindingAnalysisNulls(t *testing.T) {
	const plan = `{"contract":"v","analysis":{"relation":{"Forward":{"Max":null},"Inverse":{"Max":0}},"require_complete":false}}`
	var m httpMapping
	if !jsoncheck.Decode([]byte(plan), &m, catalog.BindingNull) || m.Analysis.Relation.Forward.Max != nil || *m.Analysis.Relation.Inverse.Max != 0 {
		t.Fatal("lost distinct relation limits")
	}
	if jsoncheck.Decode([]byte(strings.Replace(plan, "false", "null", 1)), &m, catalog.BindingNull) {
		t.Error("null changed coverage requirement")
	}
}
