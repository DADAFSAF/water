// Package jsoncheck checks JSON boundaries before typed decoding.
package jsoncheck

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Unambiguous requires a single UTF-8 document with unique object fields.
// encoding/json merges repeated fields and matches struct tags without regard
// to case. Compare decoded names separately inside each object.
func Unambiguous(data []byte) bool {
	return Check(data, nil)
}

// NullPolicy receives a transient path with case-folded field names and [] for array elements.
// A nil policy leaves null handling to the typed decoder.
type NullPolicy func(path []string) bool

// NonNull is the default for configuration without nullable fields.
func NonNull([]string) bool { return false }

// Decode rejects unknown keys, ambiguous documents and disallowed explicit nulls.
// Callers must discard the destination on failure.
func Decode(data []byte, dst any, allowed NullPolicy) bool {
	if !Check(data, allowed) {
		return false
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	return dec.Decode(dst) == nil
}

// Check applies a null policy while checking the document for ambiguity.
func Check(data []byte, allowed NullPolicy) bool {
	if !utf8.Valid(data) {
		return false
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	if !uniqueValue(d, nil, allowed) {
		return false
	}
	_, err := d.Token()
	return err == io.EOF
}

func uniqueValue(d *json.Decoder, path []string, allowed NullPolicy) bool {
	token, err := d.Token()
	if err != nil {
		return false
	}
	delim, container := token.(json.Delim)
	if !container {
		return token != nil || allowed == nil || allowed(path)
	}
	if len(path) >= 100 {
		return false
	}
	seen := make(map[string]bool)
	path = append(path, "[]")
	for d.More() {
		if delim == '{' {
			key, err := d.Token()
			name, ok := key.(string)
			// Contract property names are ASCII. Normalize after JSON escape decoding.
			name = strings.Map(foldRune, name)
			if err != nil || !ok || seen[name] {
				return false
			}
			seen[name] = true
			path[len(path)-1] = name
		}
		if !uniqueValue(d, path, allowed) {
			return false
		}
	}
	_, err = d.Token()
	return err == nil
}

// Use the smallest rune in the SimpleFold cycle, matching encoding/json.
func foldRune(r rune) rune {
	if r < 128 {
		if r >= 'a' && r <= 'z' {
			return r - ('a' - 'A')
		}
		return r
	}
	for {
		next := unicode.SimpleFold(r)
		if next <= r {
			return next
		}
		r = next
	}
}
