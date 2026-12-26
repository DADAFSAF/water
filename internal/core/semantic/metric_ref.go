package semantic

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/DADAFSAF/water/internal/core/model"
)

// ConditionRef names a declared property and a typed equality value.
type ConditionRef struct {
	Property string
	Equals   model.Value
}

// MetricRef declares the counting grain and a path for its conditions.
// An empty path applies conditions to the fact type itself.
type MetricRef struct {
	Code       string
	Schema     SchemaRef
	FactType   string
	FactKeys   []string
	Path       []string
	Conditions []ConditionRef
}

// BoundMetric holds validated references to an exact ontology snapshot.
type BoundMetric struct {
	schema     Ontology
	definition MetricRef
}

func (o Ontology) acceptsFact(m MetricRef) bool {
	t, ok := o.types[m.FactType]
	return ok && strings.TrimSpace(m.Code) != "" && m.Schema == o.ref && slices.Equal(m.FactKeys, t.keys)
}

// BindMetric validates references against the supplied version snapshot.
func (o Ontology) BindMetric(m MetricRef) (BoundMetric, error) {
	if !o.acceptsFact(m) {
		return BoundMetric{}, errors.New("invalid metric schema or fact key")
	}
	target, err := o.pathTarget(m.FactType, m.Path)
	if err != nil {
		return BoundMetric{}, err
	}
	if err := validateConditions(o.types[target], m.Conditions); err != nil {
		return BoundMetric{}, err
	}
	return BoundMetric{schema: o, definition: m.clone()}, nil
}

func (o Ontology) pathTarget(from string, path []string) (string, error) {
	for _, step := range path {
		edge, ok := o.paths[step]
		if !ok || edge.from != from {
			return "", fmt.Errorf("invalid metric path step %q", step)
		}
		from = edge.to
	}
	return from, nil
}

func validateConditions(t objectType, conditions []ConditionRef) error {
	for _, cond := range conditions {
		p, ok := t.properties[cond.Property]
		if !ok {
			return fmt.Errorf("unknown condition property %q", cond.Property)
		}
		if _, gap := p.Type.Parse(cond.Equals, ""); gap != "" && gap != model.NullValue {
			return fmt.Errorf("invalid condition on %q: %s", cond.Property, gap)
		}
	}
	return nil
}

// FactIdentity gives the declared grouping key for a fact in this metric,
// independently of display properties and the number of matched relations.
func (m BoundMetric) FactIdentity(fact model.ObjectRef) (string, error) {
	if fact.TypeCode != m.definition.FactType {
		return "", errors.New("unexpected metric fact type")
	}
	if _, err := m.schema.identityType(fact); err != nil {
		return "", err
	}
	return fact.Index()
}

// Definition returns an independent copy of the pinned metric declaration.
func (m BoundMetric) Definition() MetricRef { return m.definition.clone() }

func (m MetricRef) clone() MetricRef {
	m.FactKeys = slices.Clone(m.FactKeys)
	m.Path = slices.Clone(m.Path)
	m.Conditions = slices.Clone(m.Conditions)
	return m
}
