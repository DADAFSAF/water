package catalog

import (
	"encoding/json"
	"errors"

	"github.com/DADAFSAF/water/internal/core/model"
	"github.com/DADAFSAF/water/internal/core/semantic"
)

// MemberPath is an explicit selection from the paths of a published binding.
type MemberPath []string

// UnmarshalJSON validates the request shape before resolving a publication.
func (p *MemberPath) UnmarshalJSON(data []byte) error {
	var steps []string
	if err := json.Unmarshal(data, &steps); err != nil {
		return err
	}
	if len(steps) == 0 || len(steps) > 16 {
		return ErrInvalidBinding
	}
	for _, step := range steps {
		if !bindingReference.MatchString(step) {
			return ErrInvalidBinding
		}
	}
	*p = steps
	return nil
}

// MemberRouting declares paths from a member to its group.
// The source resolves each selected path to a bounded membership snapshot.
type MemberRouting struct {
	Member string       `json:"member"`
	Group  string       `json:"group"`
	Edges  []MemberEdge `json:"edges"`
	Paths  [][]string   `json:"paths"`
}

// MemberEdge names both directions so inverse traversal cannot be inferred.
type MemberEdge struct {
	From    string `json:"from"`
	To      string `json:"to"`
	Forward string `json:"forward"`
	Inverse string `json:"inverse"`
}

func (s MemberSumSpec) validPaths() bool {
	_, err := s.ResolvePath("draft", nil)
	var required *semantic.PathRequired
	return err == nil || errors.As(err, &required)
}

// ResolvePath restricts the requested directions to one immutable binding.
func (s MemberSumSpec) ResolvePath(digest string, requested []string) ([]string, error) {
	if !ValidMemberKeys(s.MemberKeys) || !ValidMemberKeys(s.GroupKeys) || (s.Routing == nil && requested != nil) {
		return nil, ErrInvalidBinding
	}
	r := s.Routing
	if r == nil {
		return nil, nil
	}
	spec, err := r.specification(s, digest)
	if err != nil {
		return nil, err
	}
	ontology, err := semantic.CompileOntology(spec)
	if err != nil {
		return nil, err
	}
	metric := semantic.MetricRef{Code: s.Measure, FactType: r.Member, FactKeys: identityKeys(s.MemberKeys), Schema: spec.Ref, Path: requested}
	resolved, err := ontology.BindRelatedMetric(metric, r.Group, r.Paths)
	if err != nil {
		return nil, err
	}
	return resolved.Definition().Path, nil
}

func (r MemberRouting) specification(s MemberSumSpec, digest string) (semantic.OntologySpec, error) {
	if len(r.Edges) > 64 || len(r.Paths) > 32 || !reference(r.Member) || !reference(r.Group) {
		return semantic.OntologySpec{}, ErrInvalidBinding
	}
	for _, p := range r.Paths {
		if len(p) > 16 {
			return semantic.OntologySpec{}, ErrInvalidBinding
		}
	}
	spec := semantic.OntologySpec{Ref: semantic.SchemaRef{Namespace: "membership", Code: s.Measure, Version: digest}}
	types := map[string]bool{}
	for _, e := range r.Edges {
		if !reference(e.From) || !reference(e.To) || !reference(e.Forward) || !reference(e.Inverse) {
			return semantic.OntologySpec{}, ErrInvalidBinding
		}
		types[e.From], types[e.To] = true, true
		spec.Relations = append(spec.Relations, semantic.Relation{
			Forward: semantic.Direction{Namespace: spec.Ref.Namespace, TypeCode: e.From, Name: e.Forward},
			Inverse: semantic.Direction{Namespace: spec.Ref.Namespace, TypeCode: e.To, Name: e.Inverse},
		})
	}
	for code := range types {
		keys := []string{"id"}
		if code == r.Member {
			keys = identityKeys(s.MemberKeys)
		}
		if code == r.Group {
			keys = identityKeys(s.GroupKeys)
		}
		t := semantic.TypeSpec{Code: code, Keys: keys}
		for _, k := range keys {
			prop := semantic.Property{Name: k, Mutability: model.Identity, Type: model.Scalar{Code: "id", Kind: model.Text, Identifier: true}}
			t.Properties = append(t.Properties, semantic.PropertySpec{Property: prop})
		}
		spec.Types = append(spec.Types, t)
	}
	return spec, nil
}

func identityKeys(keys []string) []string {
	if keys == nil {
		return []string{"id"}
	}
	return keys
}

// ValidMemberKeys reserves the legacy scalar ID for an omitted key declaration.
func ValidMemberKeys(keys []string) bool {
	if keys == nil {
		return true
	}
	if len(keys) < 2 {
		return false
	}
	seen := map[string]bool{}
	for _, k := range keys {
		if !reference(k) || seen[k] {
			return false
		}
		seen[k] = true
	}
	return true
}
