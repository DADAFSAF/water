package httpobs

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"sort"
	"strings"

	"github.com/DADAFSAF/water/internal/catalog"
	"github.com/DADAFSAF/water/internal/jsoncheck"
	"github.com/DADAFSAF/water/internal/source"
)

// CheckContract reports only registered names and fixed descriptions, never values from discovery.
func (t Tool) CheckContract(input, output, hints json.RawMessage) error {
	var a map[string]any
	if !jsoncheck.Check(hints, nil) || json.Unmarshal(hints, &a) != nil || a["readOnlyHint"] != true {
		return mismatch("annotations", "readOnlyHint", "true", "missing_or_invalid")
	}
	if d, ok := a["destructiveHint"]; ok && d != false {
		return mismatch("annotations", "destructiveHint", "absent_or_false", "invalid")
	}
	pinned := schema(t.Input)
	if err := checkReadParameters(pinned, t.Snapshots); err != nil {
		return err
	}
	if err := checkSchema("input_schema", pinned, input, nil); err != nil {
		return err
	}
	return checkSchema("output_schema", schema(t.Output), output, t.outputDependencies())
}

// CheckInputContract distinguishes an unusable registration from a bad request value.
func (t Tool) CheckInputContract() error {
	return checkReadParameters(schema(t.Input), t.Snapshots)
}

// Agreement with discovery alone cannot prove that Water can supply the
// required arguments. Validate the first request without inventing source data.
func checkReadParameters(spec map[string]any, snapshots string) error {
	sent := []string{"object_id", "as_of_us", "view"}
	if snapshots == "" {
		sent = []string{"object_id", "as_of_us", "start_us", "end_us", "limit"}
	}
	if raw, present := spec["required"]; present {
		if err := checkRequiredParameters(raw, sent); err != nil {
			return err
		}
	}
	if snapshots == "history" {
		sent = append(sent, "at_us")
	}
	properties, _ := spec["properties"].(map[string]any)
	if snapshots == "" {
		// A first page has no cursor. If a tool declares a cursor type it
		// must accept Water's opaque string without numeric conversion.
		if err := checkParameterType("cursor", properties["cursor"]); err != nil {
			return err
		}
	}
	for _, name := range sent {
		rule, present := properties[name]
		if !present && spec["patternProperties"] == nil {
			rule = spec["additionalProperties"]
		}
		if rule == false {
			return mismatch("input_schema", name, "accepted_parameter", "forbidden")
		}
		if err := checkParameterType(name, rule); err != nil {
			return err
		}
	}
	return nil
}

func checkRequiredParameters(raw any, sent []string) error {
	required, ok := raw.([]any)
	if !ok {
		return mismatch("input_schema", "required", "array", "invalid")
	}
	for _, item := range required {
		name, valid := item.(string)
		if valid && slices.Contains(sent, name) {
			continue
		}
		if !valid || !toolName.MatchString(name) {
			name = "required"
		}
		return mismatch("input_schema", name, "supplied_by_water", "required_but_unavailable")
	}
	return nil
}

// Reject contradictions with the wire types before publication. Value ranges
// and composed constraints still apply to the actual arguments on each read.
func checkParameterType(name string, rule any) error {
	spec, ok := rule.(map[string]any)
	if !ok {
		return nil
	}
	want := "integer"
	if name == "object_id" || name == "view" || name == "cursor" {
		want = "string"
	}
	if kind, set := spec["type"]; set && !acceptsParameterType(kind, want) {
		return mismatch("input_schema", name, want, constraintLabel(kind))
	}
	if name == "view" {
		if value, set := spec["const"]; set && value != "snapshot" {
			return mismatch("input_schema", name, "snapshot", "incompatible_const")
		}
		if values, set := spec["enum"].([]any); set && !slices.Contains(values, any("snapshot")) {
			return mismatch("input_schema", name, "snapshot", "incompatible_enum")
		}
	}
	return nil
}

func acceptsParameterType(kind any, want string) bool {
	types, union := kind.([]any)
	if !union {
		types = []any{kind}
	}
	return slices.Contains(types, any(want)) || want == "integer" && slices.Contains(types, any("number"))
}

func (t Tool) outputDependencies() map[string]string {
	roles := make(map[string]string, len(t.Roles)+10)
	prefix := ""
	if t.Envelope != "" {
		prefix = "data."
		for _, k := range []string{"status", "http_status", "ok", "body_present"} {
			roles[k] = ""
		}
	}
	for k := range t.Roles {
		roles[prefix+k] = ""
	}
	if len(t.Roles) == 0 {
		for _, k := range []string{"object_id", "existence", "items", "coverage", "snapshot_as_of_us", "observed_max_available_us", "next_cursor", "snapshot_ref", "observation"} {
			roles[prefix+k] = "strict"
		}
	}
	return roles
}

func mismatch(field, path, want, got string) error {
	if path == "" {
		path = field
	}
	detail := &source.FieldDrift{Field: field, Column: path, Expected: want, Actual: got}
	return fmt.Errorf("%w: %w", ToolError("mcp_contract_mismatch"), detail)
}

func checkSchema(field string, old map[string]any, offered json.RawMessage, roles map[string]string) error {
	now := schema(offered)
	if old == nil || now == nil {
		return mismatch(field, "", "object", "missing_or_invalid")
	}
	return checkNode(field, "", old, now, roles)
}

// Descend through literal properties and array items only. A change in any
// other constraint (including required, units and composed schemas) fails closed.
func checkNode(field, path string, old, now map[string]any, roles map[string]string) error {
	if reflect.DeepEqual(old, now) {
		return nil
	}
	if old["type"] == "array" && now["type"] == "array" {
		if err := checkChild(field, path, old["items"], now["items"], roles); err != nil {
			return err
		}
		delete(old, "items")
		delete(now, "items")
	}
	if old["type"] == "object" && now["type"] == "object" {
		if err := checkProperties(field, path, old, now, roles); err != nil {
			return err
		}
		delete(old, "properties")
		delete(now, "properties")
	}
	if !reflect.DeepEqual(old, now) {
		if !reflect.DeepEqual(old["required"], now["required"]) {
			return mismatch(field, path, "registered_required", "changed_required")
		}
		return changedConstraint(field, path, old, now)
	}
	return nil
}

func changedConstraint(field, path string, old, now map[string]any) error {
	for _, key := range []string{"type", "unit", "x-unit", "format"} {
		if reflect.DeepEqual(old[key], now[key]) {
			continue
		}
		want, got := constraintLabel(old[key]), constraintLabel(now[key])
		if want != got {
			return mismatch(field, strings.TrimPrefix(path+"."+key, "."), want, got)
		}
	}
	return mismatch(field, path, "registered_schema", "changed_schema")
}

// Keep arbitrary schema values out of HTTP errors.
func constraintLabel(v any) string {
	switch v {
	case "us", "ms", "s", "ns", "integer", "number", "string", "boolean", "array", "object", "null", "date-time", "date":
		return v.(string)
	case nil:
		return "absent"
	}
	return "other"
}

func checkChild(field, path string, a, b any, roles map[string]string) error {
	if reflect.DeepEqual(a, b) {
		return nil
	}
	left, ok := a.(map[string]any)
	right, valid := b.(map[string]any)
	if !ok || !valid {
		return mismatch(field, path, "registered_schema", "changed_schema")
	}
	return checkNode(field, path, left, right, roles)
}

// Use the same literal key escaping as field_roles and projection diagnostics.
func propertyPath(parent, key string) string {
	segment := catalog.KeyPath{key}.String()
	if parent == "" {
		return segment
	}
	return parent + "." + segment
}

func checkProperties(field, path string, old, now map[string]any, roles map[string]string) error {
	before, after := old["properties"], now["properties"]
	if reflect.DeepEqual(before, after) {
		return nil
	}
	left, ok := before.(map[string]any)
	right, valid := after.(map[string]any)
	if _, exists := old["properties"]; exists && !ok || !valid {
		return mismatch(field, path, "properties", "missing_or_invalid")
	}
	keys := make([]string, 0, len(left))
	for k := range left {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		p := propertyPath(path, k)
		v, present := right[k]
		if !present {
			return mismatch(field, p, "registered_property", "missing")
		}
		if err := checkChild(field, p, left[k], v, roles); err != nil {
			return err
		}
	}
	for k, v := range right {
		if _, exists := left[k]; !exists && !optionalProperty(old, k, v, propertyPath(path, k), field, roles) {
			return mismatch(field, path, "registered_properties", "incompatible_addition")
		}
	}
	return nil
}

func optionalProperty(parent map[string]any, name string, value any, path, field string, roles map[string]string) bool {
	if rule, ok := parent["additionalProperties"]; ok && rule != true {
		return false
	}
	for _, k := range []string{"$ref", "$dynamicRef", "patternProperties", "unevaluatedProperties", "propertyNames", "dependentSchemas", "dependentRequired", "allOf", "anyOf", "oneOf", "if", "not"} {
		if _, ok := parent[k]; ok {
			return false
		}
	}
	required, _ := parent["required"].([]any)
	for _, key := range required {
		if key == name {
			return false
		}
	}
	if usedProperty(field, path, roles) {
		return false
	}
	return plainAddition(name, value)
}

func plainAddition(name string, value any) bool {
	spec, ok := value.(map[string]any)
	if !ok || name == "" {
		return false
	}
	for key := range spec {
		switch key {
		case "type", "title", "description":
		default:
			return false
		}
	}
	switch spec["type"] {
	case "string", "number", "integer", "boolean", "object", "array", "null":
		return true
	}
	return false
}

func usedProperty(field, path string, roles map[string]string) bool {
	if field == "input_schema" {
		switch path {
		case "object_id", "view", "at_us", "start_us", "end_us", "as_of_us", "limit", "cursor":
			return true
		}
		return false
	}
	for key, kind := range roles {
		if key == path || strings.HasPrefix(key, path+".") || kind == "strict" && strings.HasPrefix(path, key+".") {
			return true
		}
	}
	return false
}
