// Package workflow executes finite, versioned analyses on one read-only snapshot.
package workflow

import (
	"errors"
	"regexp"
	"slices"

	"github.com/DADAFSAF/water/internal/core/analysis"

	"github.com/DADAFSAF/water/internal/core/model"
	"github.com/DADAFSAF/water/internal/core/semantic"
)

// Plan is frozen with its HTTP binding; references must point backwards.
type Plan struct {
	Metrics         MetricCapabilities `json:"metric_capabilities,omitempty"`
	TimeZone        string             `json:"time_zone,omitempty"`
	EntityKeys      []string           `json:"entity_keys,omitempty"`
	Path            []Hop              `json:"relation_path,omitempty"`
	StateSources    []string           `json:"state_sources,omitempty"`
	Roles           []string           `json:"time_roles"`
	Default         string             `json:"default_role,omitempty"`
	RequireComplete bool               `json:"require_complete,omitempty"`
	Relation        *semantic.Relation `json:"relation,omitempty"`
	Steps           []Step             `json:"steps"`
}

// Step declares an operator, its evidence requirements and optional stop condition.
type Step struct {
	Period    string               `json:"period,omitempty"`
	Rule      *analysis.Conversion `json:"conversion,omitempty"`
	Required  []string             `json:"required_evidence,omitempty"`
	Optional  []string             `json:"optional_evidence,omitempty"`
	When      *Condition           `json:"when,omitempty"`
	ID        string               `json:"id"`
	Op        string               `json:"op"`
	Property  string               `json:"property,omitempty"`
	Type      string               `json:"type,omitempty"`
	Kind      model.Kind           `json:"kind,omitempty"`
	Unit      string               `json:"unit,omitempty"`
	BoundUnit string               `json:"bound_unit,omitempty"`
	Authority string               `json:"authority,omitempty"`
	Inputs    []string             `json:"inputs,omitempty"`
	Requires  string               `json:"requires,omitempty"`
	Stop      bool                 `json:"stop_on_gap,omitempty"`
}

var name = regexp.MustCompile("^[A-Za-z0-9_.-]{1,96}$")

func (s Step) scalar() model.Scalar { return model.Scalar{Code: s.Type, Kind: s.Kind, Unit: s.Unit} }
func (p Plan) roles() semantic.TimeRoles {
	return semantic.TimeRoles{Allowed: p.Roles, Default: p.Default}
}

// Resolve selects a declared role before opening the source.
func (p Plan) Resolve(role string) (string, error) { return p.roles().Resolve(role) }

// Valid rejects ambiguous step identities, cycles and incompatible operands at publication.
func (p *Plan) Valid() bool {
	if p == nil {
		return true
	}
	if len(p.Steps) == 0 || len(p.Steps) > 16 || len(p.Roles) > 16 {
		return false
	}
	if !p.validRoles() || !p.validPath() || (p.EntityKeys != nil && !validNames(p.EntityKeys)) {
		return false
	}
	return p.validSteps() && p.validSources() && p.validCapabilities()
}

func (p Plan) validRoles() bool {
	if _, err := p.Resolve(""); err != nil {
		var choose *semantic.RoleRequired
		if !errors.As(err, &choose) {
			return false
		}
	}
	for _, role := range p.Roles {
		if !name.MatchString(role) {
			return false
		}
	}
	if p.Relation != nil && p.Relation.Validate() != nil {
		return false
	}
	return true
}

func (p Plan) validSteps() bool {
	seen := map[string]Step{}
	for _, s := range p.Steps {
		if s.aggregatesKey(p.EntityKeys) || !name.MatchString(s.ID) || seen[s.ID].ID != "" || !s.valid(seen, p.Relation != nil || len(p.Path) > 0) {
			return false
		}
		seen[s.ID] = s
	}
	return true
}

func (s Step) aggregates() bool {
	return s.Op == "sum" || s.Op == "average" || s.Op == "scope_total"
}

func (s Step) aggregatesKey(keys []string) bool {
	return s.aggregates() && slices.Contains(keys, s.Property)
}

func (s Step) valid(seen map[string]Step, relation bool) bool {
	if s.Requires != "" && seen[s.Requires].ID == "" || !s.validFlow(seen) || s.Op != "state" && s.Authority != "" {
		return false
	}
	if s.aggregates() || s.Op == "state" {
		scalar := s.scalar()
		if !name.MatchString(s.Property) || scalar.Validate() != nil {
			return false
		}
		if s.Op == "state" {
			return s.BoundUnit == ""
		}
		return scalar.Numeric() && scalar.AcceptsBoundUnit(s.BoundUnit) && (s.Op != "scope_total" || relation)
	}
	if s.BoundUnit != "" || s.Type != "" || s.Kind != "" || s.Unit != "" || s.Property != "" {
		return false
	}
	return s.Op == "coverage" || s.Op == "compare" || s.Op == "decompose" || s.Op == "distinct" || s.Op == "timeline" ||
		(s.Op == "relations" && relation) ||
		(s.Op == "ratio" && ratioValid(s.Inputs, seen))
}

func ratioValid(inputs []string, seen map[string]Step) bool {
	if len(inputs) != 2 {
		return false
	}
	a, b := seen[inputs[0]], seen[inputs[1]]
	allowed := []string{"sum", "average", "distinct", "scope_total"}
	return a.Period == b.Period && slices.Contains(allowed, a.Op) && slices.Contains(allowed, b.Op) && a.Unit == b.Unit && a.Type == b.Type && a.Kind == b.Kind
}

func (p Plan) validSources() bool {
	if len(p.StateSources) == 0 {
		return true
	}
	if len(p.StateSources) > 3 {
		return false
	}
	seen := map[string]bool{}
	for _, id := range p.StateSources {
		if !name.MatchString(id) || seen[id] {
			return false
		}
		seen[id] = true
	}
	return slices.ContainsFunc(p.Steps, func(s Step) bool { return s.Op == "state" })
}

// Includes checks an optional operator before the source is accessed.
func (p Plan) Includes(op string) bool {
	return slices.ContainsFunc(p.Steps, func(s Step) bool { return s.Op == op })
}
