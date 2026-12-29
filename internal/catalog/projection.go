package catalog

import (
	"maps"
	"slices"
	"strings"
	"unicode"
)

// Projection maps one operation's unpacked response. Fields are relative to one record.
type Projection struct {
	Operation string             `json:"operation"`
	Records   KeyPath            `json:"records"`
	Envelope  map[string]KeyPath `json:"envelope"`
	Fields    map[string]KeyPath `json:"fields"`
}

// KeyPath stores exact object keys. A dot in a key is data, never a separator.
type KeyPath []string

// String is a unique display label for the deployment registry and diagnostics.
func (p KeyPath) String() string {
	parts := make([]string, len(p))
	for i, key := range p {
		parts[i] = strings.NewReplacer("\\", "\\\\", ".", "\\.").Replace(key)
	}
	return strings.Join(parts, ".")
}

func (p KeyPath) valid() bool {
	if len(p) == 0 || len(p) > 12 {
		return false
	}
	for _, key := range p {
		if key == "" || len(key) > 256 || strings.IndexFunc(key, unicode.IsControl) != -1 {
			return false
		}
	}
	return true
}

// Kinds defines the Water roles an operation can consume. Optional roles have a ? suffix.
func (p Projection) Kinds() (map[string]string, map[string]string) {
	env := map[string]string{"object_id": "string"}
	fields := map[string]string{"record_id": "string", "revision": "integer", "available_at_us": "integer", "state": "string"}
	switch p.Operation {
	case "observations":
		env["existence"] = "string"
		env["coverage.complete"] = "boolean"
		env["coverage.reason"] = "string?"
		env["coverage.missing_partitions"] = "strings?"
		env["coverage.watermark_us"] = "integer?"
		env["next_cursor"] = "string?"
		env["snapshot_ref"] = "string?"
		env["snapshot_as_of_us"] = "integer?"
		env["observed_max_available_us"] = "integer?"
		fields["object_id"] = "string"
		fields["occurred_at_us"] = "integer"
		fields["retracted"] = "boolean"
		fields["state"] = "string?"
		fields["message"] = "string?"
	case "snapshot":
		fields["observed_at_us"] = "integer?"
	default:
		return nil, nil
	}
	return env, fields
}

func pathIssue(group string, paths map[string]KeyPath, kinds map[string]string, records KeyPath) string {
	seen := []KeyPath{records}
	for _, role := range slices.Sorted(maps.Keys(paths)) {
		path := paths[role]
		if kinds[role] == "" || !path.valid() || slices.ContainsFunc(seen, func(other KeyPath) bool { return pathConflict(other, path) }) {
			return group + "." + role
		}
		seen = append(seen, path)
	}
	for _, role := range slices.Sorted(maps.Keys(kinds)) {
		if !strings.HasSuffix(kinds[role], "?") && len(paths[role]) == 0 {
			return group + "." + role
		}
	}
	return ""
}

func pathConflict(records, path KeyPath) bool {
	if len(records) == 0 {
		return false
	}
	n := min(len(records), len(path))
	return slices.Equal(records[:n], path[:n])
}

func (p *Projection) issue() string {
	if p == nil {
		return ""
	}
	env, fields := p.Kinds()
	if env == nil {
		return "operation"
	}
	if !p.Records.valid() {
		return "records"
	}
	if issue := pathIssue("envelope", p.Envelope, env, p.Records); issue != "" {
		return issue
	}
	return pathIssue("fields", p.Fields, fields, nil)
}

// ProjectionIssue locates an incomplete or ambiguous mapping before source selection.
type ProjectionIssue struct{ Dataset, Field string }

// Error identifies a declaration error without including any source values.
func (e *ProjectionIssue) Error() string { return "invalid field mapping: " + e.Field }

// Unwrap preserves the existing invalid-binding status.
func (e *ProjectionIssue) Unwrap() error { return ErrAdapterConfig }
