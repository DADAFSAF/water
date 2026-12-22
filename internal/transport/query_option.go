package transport

import (
	"encoding/json"
	"errors"
	"strings"
)

// A missing field selects the default. An explicit blank must not remove a
// calendar constraint or broaden a directory or outcome filter.
type queryLabel string

// UnmarshalJSON rejects null and blank labels without trimming valid identifiers.
func (label *queryLabel) UnmarshalJSON(data []byte) error {
	var raw string
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	if strings.TrimSpace(raw) == "" {
		return errors.New("empty query label")
	}
	*label = queryLabel(raw)
	return nil
}

// Absent options use their zero value. Explicit null must not select a default.
// A slice may still contain null dimension values for unassigned records.
type queryOption[T any] struct {
	value T
}

// UnmarshalJSON rejects null options before publication lookup.
func (o *queryOption[T]) UnmarshalJSON(data []byte) error {
	if string(data) == "null" {
		return errors.New("null query option")
	}
	var value T
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	o.value = value
	return nil
}
