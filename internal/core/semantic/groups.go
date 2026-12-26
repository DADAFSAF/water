package semantic

import (
	"errors"
	"slices"
	"strings"

	"github.com/DADAFSAF/water/internal/core/model"
)

// PropertyGroups are optional extensions of a published subject. Required
// fields apply only when the caller supplies their group.
type PropertyGroups map[string]map[string]Field

// Field declares a scalar in one optional property group.
type Field struct {
	Kind     model.Kind `json:"kind"`
	Unit     string     `json:"unit,omitempty"`
	Required bool       `json:"required,omitempty"`
}

// Attributes holds supplied groups only, preserving explicit null for validation.
type Attributes map[string]map[string]*string

var errGroup = errors.New("invalid property group or field")

func (f Field) scalar(name string) model.Scalar {
	return model.Scalar{Code: name, Kind: f.Kind, Unit: f.Unit}
}

func fieldName(name string) bool {
	return name != "" && len(name) <= 128 && name == strings.TrimSpace(name)
}

func (groups PropertyGroups) validate(identity []string) error {
	for group, fields := range groups {
		if !fieldName(group) || len(fields) == 0 {
			return errGroup
		}
		for name, field := range fields {
			if !fieldName(name) || slices.Contains(identity, name) || field.scalar(name).Validate() != nil {
				return errGroup
			}
		}
	}
	return nil
}

// ValidateAttributes checks instance values against the exact published schema.
// A missing group contributes no values, even for required members.
func (groups PropertyGroups) ValidateAttributes(input Attributes) error {
	for group, values := range input {
		fields, ok := groups[group]
		if !ok || len(values) == 0 {
			return errGroup
		}
		for name, value := range values {
			field, ok := fields[name]
			if !ok || value == nil {
				return errGroup
			}
			if _, gap := field.scalar(name).Parse(model.Value{TypeCode: name, Text: *value}, field.Unit); gap != "" {
				return errGroup
			}
		}
		for name, field := range fields {
			if field.Required && values[name] == nil {
				return errGroup
			}
		}
	}
	return nil
}
