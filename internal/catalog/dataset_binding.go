package catalog

import (
	"errors"
	"slices"
)

// ErrProjectMapping means the deployment cannot isolate this project with the published mapping.
var ErrProjectMapping = errors.New("missing or ambiguous project mapping")

// DatasetBinding ties a logical dataset to a registered read-only PG or ES
// resource. Source and Resource are references resolved by the adapter.
type DatasetBinding struct {
	Dataset  string `json:"dataset"`
	Adapter  string `json:"adapter"`
	Source   string `json:"source_ref"`
	Resource string `json:"resource_ref"`
	DatasetMapping
}

// DedicatedScope denotes ownership by a single registered project, not a column.
const DedicatedScope = "$scope"

// DatasetMapping pins the source contract and maps logical fields to source fields.
// The project mapping is required, and directory IDs can be mapped where available.
type DatasetMapping struct {
	Version string            `json:"version"`
	Fields  map[string]string `json:"fields"`
	Query   *QueryTemplate    `json:"query_template,omitempty"`
	Named   []NamedTemplate   `json:"query_templates,omitempty"`
}

// Validate checks registered references, adapter type and field mappings.
func (b DatasetBinding) Validate() error {
	if (b.Adapter != "postgres" && b.Adapter != "elasticsearch") ||
		!ValidDataset(b.Dataset) || !reference(b.Source) || !reference(b.Resource) || !reference(b.Version) {
		return ErrInvalidBinding
	}
	if len(b.Fields) > 64 || b.Fields["project_id"] == "" {
		return ErrInvalidBinding
	}
	isCount := b.Adapter == "postgres" && b.Fields["occurred_at_us"] != "" && b.Fields["available_at_us"] != ""
	if !b.validTemplates() || (isCount && !b.ValidOutcomeMapping()) {
		return ErrInvalidBinding
	}
	for logical, physical := range b.Fields {
		if logical == "project_id" && physical == DedicatedScope {
			continue
		}
		if !reference(logical) || !reference(physical) {
			return ErrInvalidBinding
		}
	}
	return nil
}

// ValidOutcomeMapping checks the two independent flags and optional raw code
// used by PostgreSQL counts. A count-only dataset may omit all three.
func (b DatasetMapping) ValidOutcomeMapping() bool {
	known, failed, raw := b.Fields["outcome_known"], b.Fields["outcome_failed"], b.Fields["outcome_raw"]
	if known == "" {
		return failed == "" && raw == ""
	}
	return failed != "" && known != failed && raw != known && raw != failed
}

// PublishedDatasetBinding includes the identity and digest of a released binding.
type PublishedDatasetBinding struct {
	ID     string `json:"binding_id"`
	Digest string `json:"digest"`
	DatasetBinding
}

// QueryTemplate stores both the generated baseline and the confirmed draft.
type QueryTemplate struct {
	Fields    []string `json:"fields"`
	Filters   []string `json:"filters,omitempty"`
	Generated string   `json:"generated_sql"`
	SQL       string   `json:"sql"`
}

func (t QueryTemplate) valid() bool {
	return len(t.Fields) > 0 && len(t.Fields) <= 64 && len(t.Filters) <= 32 && t.Generated != "" && len(t.Generated) <= 16384 && t.SQL != "" && len(t.SQL) <= 16384
}

// NamedTemplate shares a binding's physical mapping and publication.
type NamedTemplate struct {
	Name string `json:"name"`
	QueryTemplate
}

// HasTemplates includes bindings with only named templates.
func (b DatasetBinding) HasTemplates() bool {
	return b.Query != nil || len(b.Named) > 0
}

func (b DatasetBinding) validTemplates() bool {
	if b.HasTemplates() && b.Adapter != "postgres" || len(b.Named) > 16 || b.Query != nil && !b.Query.valid() {
		return false
	}
	seen := make(map[string]bool, len(b.Named))
	for _, t := range b.Named {
		if !reference(t.Name) || seen[t.Name] || !t.valid() {
			return false
		}
		seen[t.Name] = true
	}
	return true
}

// SelectTemplate creates an execution view without modifying the released binding.
// An omitted name only selects the legacy default, never the first named entry.
func (b DatasetBinding) SelectTemplate(name string) (DatasetBinding, error) {
	if b.Validate() != nil {
		return DatasetBinding{}, ErrInvalidBinding
	}
	if name != "" {
		b.Query = nil
		for _, t := range b.Named {
			if t.Name == name {
				b.Query = &t.QueryTemplate
				break
			}
		}
	}
	if b.Query == nil {
		return DatasetBinding{}, ErrInvalidBinding
	}
	b.Named = nil
	return b, nil
}

// SupportsElapsed requires an explicit observation projection. Generic detail
// templates do not imply complete revision history or observation coverage.
func (b DatasetBinding) SupportsElapsed() bool {
	selected, err := b.SelectTemplate("elapsed")
	if err != nil {
		return false
	}
	t := selected.Query
	fields := []string{"object_id", "record_id", "revision", "occurred_at_us", "available_at_us", "retracted", "coverage_complete"}
	if t.SQL != t.Generated || !slices.Equal(t.Fields, fields) || !slices.Equal(t.Filters, []string{"object_id"}) {
		return false
	}
	seen := map[string]bool{b.Fields["project_id"]: true}
	for _, key := range fields {
		col := b.Fields[key]
		if col == "" || seen[col] {
			return false
		}
		seen[col] = true
	}
	return true
}
