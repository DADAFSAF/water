package main

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
)

// Keep the boundary small: the CLI checks required top-level fields and
// their wire types. Domain rules and nested evidence belong to Water.
type wireSchema struct {
	Ref        string `json:"$ref"`
	Type       json.RawMessage
	Required   []string
	Properties map[string]wireSchema
	OneOf      []wireSchema
}
type fields map[string][]string

func responseContract(id string, raw json.RawMessage, refs map[string]json.RawMessage) ([]fields, error) {
	switch id {
	case "runEvolution", "getEvolutionRun", "cancelEvolutionRun":
		return nil, nil // dedicated validators
	case "getContract":
		return []fields{{"openapi": {"string"}, "info": {"object"}, "paths": {"object"}}}, nil
	}
	var resp struct {
		Content map[string]struct{ Schema wireSchema }
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil, err
	}
	schema := resp.Content["application/json"].Schema
	var alternatives []fields
	for _, branch := range schema.variants() {
		shape, err := branch.fields(refs)
		if err != nil {
			return nil, err
		}
		alternatives = append(alternatives, shape)
	}
	return alternatives, nil
}

func (s wireSchema) variants() []wireSchema {
	if len(s.OneOf) > 0 {
		return s.OneOf
	}
	return []wireSchema{s}
}

func (s wireSchema) resolve(refs map[string]json.RawMessage) wireSchema {
	if s.Ref == "" {
		return s
	}
	var resolved wireSchema
	if json.Unmarshal(refs[strings.TrimPrefix(s.Ref, "#/components/schemas/")], &resolved) != nil {
		return wireSchema{}
	}
	return resolved
}

func (s wireSchema) fields(refs map[string]json.RawMessage) (fields, error) {
	s = s.resolve(refs)
	if len(s.Required) == 0 {
		return nil, errors.New("missing response requirements in contract")
	}
	shape := fields{}
	for _, key := range s.Required {
		for _, variant := range s.Properties[key].variants() {
			raw := variant.resolve(refs).Type
			var name string
			var names []string
			if json.Unmarshal(raw, &name) == nil && name != "" {
				names = []string{name}
			} else if json.Unmarshal(raw, &names) != nil || len(names) == 0 {
				return nil, errors.New("missing required field type in contract")
			}
			shape[key] = append(shape[key], names...)
		}
	}
	return shape, nil
}

func validateDocument(data []byte, alternatives []fields) error {
	var row map[string]json.RawMessage
	if json.Unmarshal(data, &row) != nil {
		return errors.New("invalid Water document")
	}
	matches := 0
	for _, shape := range alternatives {
		valid := true
		for key, types := range shape {
			value := row[key]
			if len(value) == 0 || !slices.Contains(types, wireType(value)) {
				valid = false
				break
			}
		}
		if valid {
			matches++
		}
	}
	if matches != 1 {
		return errors.New("response from Water does not match required fields and types")
	}
	return nil
}

func wireType(raw json.RawMessage) string {
	switch raw[0] {
	case '{':
		return "object"
	case '[':
		return "array"
	case '"':
		return "string"
	case 'n':
		return "null"
	case 't', 'f':
		return "boolean"
	}
	return numericType(raw)
}

func numericType(raw []byte) string {
	if strings.ContainsAny(string(raw), ".Ee") {
		return "number"
	}
	return "integer"
}
