package catalog

import "errors"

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
}

// Validate checks registered references, adapter type and field mappings.
func (b DatasetBinding) Validate() error {
	if (b.Adapter != "postgres" && b.Adapter != "elasticsearch") ||
		!reference(b.Dataset) || !reference(b.Source) || !reference(b.Resource) || !reference(b.Version) {
		return ErrInvalidBinding
	}
	if len(b.Fields) > 64 || b.Fields["project_id"] == "" {
		return ErrInvalidBinding
	}
	if b.Query != nil && (b.Adapter != "postgres" || !b.Query.valid()) {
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
