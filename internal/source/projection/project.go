// Package projection maps an unwrapped source response without converting facts.
package projection

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/DADAFSAF/water/internal/catalog"
	"github.com/DADAFSAF/water/internal/jsoncheck"
	"github.com/DADAFSAF/water/internal/source"
)

// CheckProjection matches published dependencies and guards against losing page boundaries.
// Role names include clock semantics, units and completeness assumptions.
func CheckProjection(p *catalog.Projection, roles map[string]string) error {
	if p == nil {
		return nil
	}
	expected := map[string]string{p.Records.String(): p.Operation}
	for role, path := range p.Envelope {
		expected[path.String()] = role
	}
	for role, path := range p.Fields {
		expected[p.Records.String()+"."+path.String()] = role
	}
	for _, path := range sortedRoles(expected) {
		if roles[path] != expected[path] {
			actual := roles[path]
			if actual == "" {
				actual = "missing"
			}
			return &source.FieldDrift{Field: expected[path], Column: path, Expected: expected[path], Actual: actual}
		}
	}
	if p.Operation == "observations" {
		return checkPageRoles(p, roles)
	}
	return nil
}

// A new page boundary or coverage guard changes the meaning of a previously
// complete result. Other additions, including alternative clocks, are harmless.
func checkPageRoles(p *catalog.Projection, roles map[string]string) error {
	env, _ := p.Kinds()
	for _, path := range sortedRoles(roles) {
		role := roles[path]
		if env[role] != "" && len(p.Envelope[role]) == 0 {
			return &source.FieldDrift{Field: role, Column: path, Expected: role, Actual: "unmapped"}
		}
	}
	if len(p.Envelope["next_cursor"]) != 0 && len(p.Envelope["snapshot_ref"]) == 0 {
		return &source.FieldDrift{Field: "snapshot_ref", Column: "projection.envelope.snapshot_ref", Expected: "snapshot_ref", Actual: "unmapped"}
	}
	return nil
}

func sortedRoles[T any](m map[string]T) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func decodeSource(data []byte) (map[string]any, error) {
	if !jsoncheck.Check(data, nil) {
		return nil, fmt.Errorf("ambiguous source document")
	}
	var input map[string]any
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	if err := dec.Decode(&input); err != nil {
		return nil, err
	}
	return input, nil
}

// ProjectResponse accepts a protocol-unwrapped JSON object. Never use float64 for record facts.
func ProjectResponse(p catalog.Projection, data []byte) ([]byte, error) {
	input, err := decodeSource(data)
	if err != nil {
		return nil, err
	}
	env, kinds := p.Kinds()
	out, err := projectFields(input, p.Envelope, env, "")
	if err != nil {
		return nil, err
	}
	v, ok, err := findField(input, p.Records, p.Operation, "")
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, &source.FieldDrift{Field: p.Operation, Column: p.Records.String(), Expected: p.Operation, Actual: "missing"}
	}
	if p.Operation == "snapshot" {
		if v == nil {
			out["observation"] = nil
		} else {
			out["observation"], err = projectRecord(p, kinds, v, p.Records.String())
		}
	} else {
		out["items"], err = projectRows(p, kinds, v)
	}
	if err != nil {
		return nil, err
	}
	return json.Marshal(out)
}

func projectRows(p catalog.Projection, kinds map[string]string, v any) ([]map[string]any, error) {
	rows, ok := v.([]any)
	if len(rows) > 200 {
		return nil, &source.FieldDrift{Field: "items", Column: p.Records.String(), Expected: "array up to 200", Actual: "array over 200"}
	}
	if !ok {
		return nil, &source.FieldDrift{Field: "items", Column: p.Records.String(), Expected: "array up to 200", Actual: valueKind(v)}
	}
	out := make([]map[string]any, len(rows))
	for i, row := range rows {
		item, err := projectRecord(p, kinds, row, fmt.Sprintf("%s[%d]", p.Records, i))
		if err != nil {
			return nil, err
		}
		out[i] = item
	}
	return out, nil
}

func projectRecord(p catalog.Projection, kinds map[string]string, v any, path string) (map[string]any, error) {
	row, ok := v.(map[string]any)
	if !ok {
		return nil, &source.FieldDrift{Field: p.Operation, Column: path, Expected: "record", Actual: valueKind(v)}
	}
	return projectFields(row, p.Fields, kinds, path+".")
}

func findField(input map[string]any, path catalog.KeyPath, role, prefix string) (any, bool, error) {
	var v any = input
	for i, key := range path {
		object, ok := v.(map[string]any)
		if !ok {
			return nil, false, &source.FieldDrift{Field: role, Column: prefix + path[:i].String(), Expected: "object", Actual: valueKind(v)}
		}
		v, ok = object[key]
		if !ok {
			return nil, false, nil
		}
	}
	return v, true, nil
}

func projectFields(input map[string]any, paths map[string]catalog.KeyPath, kinds map[string]string, prefix string) (map[string]any, error) {
	out := map[string]any{}
	coverage := map[string]any{}
	for _, role := range sortedRoles(paths) {
		path := paths[role]
		v, found, err := findField(input, path, role, prefix)
		if err != nil {
			return nil, err
		}
		if !found && strings.HasSuffix(kinds[role], "?") {
			continue
		}
		kind := strings.TrimSuffix(kinds[role], "?")
		actual := valueKind(v)
		if !found {
			actual = "missing"
		}
		if actual != kind {
			return nil, &source.FieldDrift{Field: role, Column: prefix + path.String(), Expected: kind, Actual: actual}
		}
		if name, ok := strings.CutPrefix(role, "coverage."); ok {
			coverage[name] = v
			out["coverage"] = coverage
		} else {
			out[role] = v
		}
	}
	return out, nil
}

func arrayKind(items []any) string {
	for _, item := range items {
		if _, ok := item.(string); !ok {
			return "array"
		}
	}
	return "strings"
}

func valueKind(v any) string {
	kind := "incompatible"
	switch x := v.(type) {
	case string:
		kind = "string"
	case bool:
		kind = "boolean"
	case json.Number:
		if _, err := x.Int64(); err == nil {
			kind = "integer"
		}
	case nil:
		kind = "null"
	case map[string]any:
		kind = "object"
	case []any:
		kind = arrayKind(x)
	}
	return kind
}
