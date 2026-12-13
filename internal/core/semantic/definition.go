package semantic

import (
	"bytes"
	"errors"
	"fmt"
	"io"

	"gopkg.in/yaml.v3"
)

// Definition describes one state axis and its observation boundaries.
type Definition struct {
	Namespace, Subject, Axis, Start, Target string
	Identity                                []string
}

// Parse validates a single lifecycle document and rejects unknown fields.
func Parse(data []byte) (Definition, error) {
	var d Definition
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&d); err != nil {
		return d, err
	}
	if !errors.Is(dec.Decode(new(any)), io.EOF) {
		return d, fmt.Errorf("expected one definition")
	}
	if d.Namespace == "" || d.Subject == "" || len(d.Identity) == 0 {
		return d, fmt.Errorf("identity: require namespace, subject and key fields")
	}
	seen := map[string]bool{}
	for i, k := range d.Identity {
		if k == "" || seen[k] {
			return d, fmt.Errorf("identity[%d]: empty or duplicate key", i)
		}
		seen[k] = true
	}
	if d.Axis == "" || d.Start == "" || d.Target == "" || d.Start == d.Target {
		return d, fmt.Errorf("axis: require distinct start and target")
	}
	return d, nil
}
