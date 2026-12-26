package semantic

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/DADAFSAF/water/internal/core/model"
	"gopkg.in/yaml.v3"
)

// Definition identifies a subject and optionally describes one state axis.
type Definition struct {
	Namespace, Subject string
	Axis               string `yaml:"axis,omitempty"`
	Start              string `yaml:"start,omitempty"`
	Target             string `yaml:"target,omitempty"`
	Identity           []string
	PropertyGroups     PropertyGroups `json:"property_groups,omitempty" yaml:"property_groups,omitempty"`
	States             []string       `json:",omitempty" yaml:"states,omitempty"`
}

// Parse validates a single lifecycle document and rejects unknown fields.
func Parse(data []byte) (Definition, error) {
	var d Definition
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	var wire struct {
		Namespace, Subject          string
		Identity                    yaml.Node
		PropertyGroups              PropertyGroups `yaml:"property_groups"`
		Axis, Start, Target, States yaml.Node
	}
	if err := dec.Decode(&wire); err != nil {
		return d, err
	}
	if !errors.Is(dec.Decode(new(any)), io.EOF) {
		return d, fmt.Errorf("expected one definition")
	}
	d.PropertyGroups = wire.PropertyGroups
	d.Namespace, d.Subject = wire.Namespace, wire.Subject
	if err := decodeNames(wire.Identity, &d.Identity); err != nil {
		return d, fmt.Errorf("identity: %w", err)
	}
	if err := d.decodeAxis(wire.Axis, wire.Start, wire.Target, wire.States); err != nil {
		return d, err
	}
	return d, d.validate()
}

func (d Definition) validate() error {
	if !model.ValidIdentityText(d.Namespace) || !model.ValidIdentityText(d.Subject) || len(d.Identity) == 0 {
		return fmt.Errorf("identity: require namespace, subject and key fields")
	}
	seen := map[string]bool{}
	for i, k := range d.Identity {
		if !model.ValidIdentityText(k) || seen[k] {
			return fmt.Errorf("identity[%d]: invalid or duplicate key", i)
		}
		seen[k] = true
	}
	if err := d.PropertyGroups.validate(d.Identity); err != nil {
		return err
	}
	return d.validateAxis()
}

// HasAxis reports whether evolution is available for this declaration.
func (d Definition) HasAxis() bool {
	return d.Axis != "" && d.Start != "" && d.Target != "" && d.Start != d.Target
}

// AllowsState preserves two-state definitions when no enumeration was published.
func (d Definition) AllowsState(state string) bool {
	if state == "" {
		return false
	}
	if d.States == nil {
		return state == d.Start || state == d.Target
	}
	return slices.Contains(d.States, state)
}

func (d Definition) validateAxis() error {
	if d.Axis == "" && d.Start == "" && d.Target == "" && d.States == nil {
		return nil
	}
	if !d.HasAxis() || strings.TrimSpace(d.Axis) == "" || strings.TrimSpace(d.Start) == "" || strings.TrimSpace(d.Target) == "" {
		return errors.New("axis: require name and distinct start and target")
	}
	seen := map[string]bool{}
	for _, state := range d.States {
		if strings.TrimSpace(state) == "" || seen[state] {
			return errors.New("axis: empty or duplicate state")
		}
		seen[state] = true
	}
	if !d.AllowsState(d.Start) || !d.AllowsState(d.Target) {
		return errors.New("axis: states must include start and target")
	}
	return nil
}

// Decode optional fields explicitly. YAML otherwise silently treats null as absent.
func (d *Definition) decodeAxis(axis, start, target, states yaml.Node) error {
	for _, field := range []struct {
		node yaml.Node
		dst  *string
	}{
		{axis, &d.Axis}, {start, &d.Start}, {target, &d.Target},
	} {
		if field.node.Kind == 0 {
			continue
		}
		if err := field.node.Decode(field.dst); err != nil {
			return err
		}
		if strings.TrimSpace(*field.dst) == "" {
			return errors.New("axis: empty field")
		}
	}
	if states.Kind == 0 {
		return nil
	}
	return decodeNames(states, &d.States)
}

// YAML skips null entries when decoding directly into []string. Never shorten a key or enumeration.
func decodeNames(node yaml.Node, dst *[]string) error {
	if node.Kind == yaml.AliasNode {
		node = *node.Alias
	}
	if node.Kind != yaml.SequenceNode || len(node.Content) == 0 {
		return errors.New("expected nonempty list")
	}
	if err := node.Decode(dst); err != nil {
		return err
	}
	if len(*dst) != len(node.Content) {
		return errors.New("null list entry")
	}
	return nil
}
