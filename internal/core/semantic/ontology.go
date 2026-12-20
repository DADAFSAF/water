package semantic

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/DADAFSAF/water/internal/core/model"
)

// SchemaRef identifies an exact ontology version.
type SchemaRef struct {
	Namespace, Code, Version string
}

// TypeSpec declares the ordered identity and properties shared by instances.
// Required applies to a complete instance declaration, independently of observations.
type TypeSpec struct {
	Code       string
	Keys       []string
	Properties []PropertySpec
}

// PropertySpec declares a reusable property and whether instances must supply it.
type PropertySpec struct {
	Property
	Required bool
}

// OntologySpec is the input document for one entire schema version.
type OntologySpec struct {
	Ref       SchemaRef
	Types     []TypeSpec
	Relations []Relation
}

type objectType struct {
	keys       []string
	properties map[string]PropertySpec
}

type relationStep struct {
	from, to string
	rule     Relation
}

// Ontology is a validated version snapshot. Construct one with CompileOntology.
type Ontology struct {
	ref   SchemaRef
	types map[string]objectType
	paths map[string]relationStep
}

// CompileOntology validates declarations and copies the input into a read-only index.
func CompileOntology(spec OntologySpec) (Ontology, error) {
	if strings.TrimSpace(spec.Ref.Namespace) == "" || strings.TrimSpace(spec.Ref.Code) == "" || strings.TrimSpace(spec.Ref.Version) == "" || len(spec.Types) == 0 {
		return Ontology{}, errors.New("incomplete ontology version")
	}
	o := Ontology{ref: spec.Ref, types: make(map[string]objectType), paths: make(map[string]relationStep)}
	for _, t := range spec.Types {
		if _, exists := o.types[t.Code]; exists {
			return Ontology{}, fmt.Errorf("duplicate type %q", t.Code)
		}
		indexed, err := compileType(t)
		if err != nil {
			return Ontology{}, fmt.Errorf("type %q: %w", t.Code, err)
		}
		o.types[t.Code] = indexed
	}
	for _, r := range spec.Relations {
		if err := o.addRelation(r); err != nil {
			return Ontology{}, err
		}
	}
	return o, nil
}

func compileType(t TypeSpec) (objectType, error) {
	if strings.TrimSpace(t.Code) == "" || len(t.Keys) == 0 {
		return objectType{}, errors.New("missing type or key")
	}
	typ := objectType{keys: slices.Clone(t.Keys), properties: make(map[string]PropertySpec)}
	for _, p := range t.Properties {
		if err := p.Validate(); err != nil {
			return objectType{}, err
		}
		if _, exists := typ.properties[p.Name]; exists {
			return objectType{}, fmt.Errorf("duplicate property %q", p.Name)
		}
		typ.properties[p.Name] = p
	}
	return typ, typ.validateKeys()
}

func (t objectType) validateKeys() error {
	seen := make(map[string]bool, len(t.keys))
	for _, key := range t.keys {
		p, ok := t.properties[key]
		if !ok || p.Mutability != model.Identity || seen[key] {
			return fmt.Errorf("invalid identity property %q", key)
		}
		seen[key] = true
	}
	for name, p := range t.properties {
		if p.Mutability == model.Identity && !seen[name] {
			return fmt.Errorf("identity property %q missing from key", name)
		}
	}
	return nil
}

func (o Ontology) addRelation(r Relation) error {
	if err := r.Validate(); err != nil {
		return err
	}
	for _, d := range []Direction{r.Forward, r.Inverse} {
		if d.Namespace != o.ref.Namespace {
			return errors.New("relationship endpoint outside ontology namespace")
		}
		if _, ok := o.types[d.TypeCode]; !ok {
			return fmt.Errorf("unknown endpoint type %q", d.TypeCode)
		}
		if _, ok := o.paths[d.Name]; ok {
			return fmt.Errorf("duplicate relationship direction %q", d.Name)
		}
	}
	r = r.clone()
	o.paths[r.Forward.Name] = relationStep{r.Forward.TypeCode, r.Inverse.TypeCode, r}
	o.paths[r.Inverse.Name] = relationStep{r.Inverse.TypeCode, r.Forward.TypeCode, r}
	return nil
}

// ValidateInstance validates a directory or domain instance with the shared declaration.
// Identity properties are supplied by Ref.Key. Omitted optional properties remain absent.
func (o Ontology) ValidateInstance(thing model.Thing) error {
	t, err := o.identityType(thing.Ref)
	if err != nil {
		return err
	}
	return t.validateProperties(thing)
}

func (o Ontology) identityType(ref model.ObjectRef) (objectType, error) {
	t, ok := o.types[ref.TypeCode]
	if ref.Namespace != o.ref.Namespace || !ok || len(t.keys) != len(ref.Key) {
		return objectType{}, errors.New("instance does not match a declared identity")
	}
	for i, k := range ref.Key {
		p := t.properties[t.keys[i]]
		_, gap := p.Type.Parse(model.Value{TypeCode: p.Type.Code, Text: k.Value}, "")
		if k.Name != t.keys[i] || k.Value == "" || gap != "" {
			return objectType{}, fmt.Errorf("invalid instance key %q", k.Name)
		}
	}
	return t, nil
}

func (t objectType) validateProperties(thing model.Thing) error {
	keys := make(map[string]string, len(thing.Ref.Key))
	for _, k := range thing.Ref.Key {
		keys[k.Name] = k.Value
	}
	for name, v := range thing.Properties {
		p, ok := t.properties[name]
		if !ok {
			return fmt.Errorf("unknown property %q", name)
		}
		_, gap := p.Type.Parse(v, "")
		if gap != "" && gap != model.NullValue {
			return fmt.Errorf("property %q: %s", name, gap)
		}
		if key, identity := keys[name]; identity && (v.Null || v.Text != key) {
			return fmt.Errorf("property %q disagrees with identity", name)
		}
	}
	for name, p := range t.properties {
		if p.Required && p.Mutability != model.Identity {
			if _, exists := thing.Properties[name]; !exists {
				return fmt.Errorf("missing required property %q", name)
			}
		}
	}
	return nil
}

// Relation returns a copy of the declared relationship for either direction.
func (o Ontology) Relation(direction string) (Relation, bool) {
	step, ok := o.paths[direction]
	return step.rule.clone(), ok
}
