package workflow

import (
	"bytes"
	"encoding/json"
	"errors"
	"slices"
	"time"
)

// MetricCapabilities keeps legacy omitted rules distinct from invalid empty declarations.
type MetricCapabilities []MetricCapability

// UnmarshalJSON rejects null, unknown fields and omitted additivity on explicit policies.
func (c *MetricCapabilities) UnmarshalJSON(data []byte) error {
	var rows []struct {
		Property   string   `json:"property"`
		Operations []string `json:"operations"`
		Additive   *bool    `json:"additive"`
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&rows); err != nil {
		return err
	}
	if len(rows) == 0 || len(rows) > 16 {
		return errors.New("invalid metric capabilities")
	}
	out := make(MetricCapabilities, len(rows))
	for i, row := range rows {
		if row.Additive == nil {
			return errors.New("missing metric additivity")
		}
		out[i] = MetricCapability{Property: row.Property, Operations: row.Operations, Additive: *row.Additive}
	}
	*c = out
	return nil
}

// MetricCapability restricts a published property independently of its numeric representation.
type MetricCapability struct {
	Property   string   `json:"property"`
	Operations []string `json:"operations"`
	Additive   bool     `json:"additive"`
}

func (m MetricCapability) valid() bool {
	if !name.MatchString(m.Property) || len(m.Operations) == 0 {
		return false
	}
	seen := map[string]bool{}
	for _, op := range m.Operations {
		if seen[op] || !slices.Contains([]string{"sum", "average", "scope_total", "ratio", "compare", "decompose"}, op) {
			return false
		}
		if !m.Additive && op != "average" {
			return false
		}
		seen[op] = true
	}
	return (!seen["decompose"] || seen["compare"]) && (!seen["compare"] || seen["sum"]) && (!seen["ratio"] || seen["sum"] || seen["scope_total"])
}

func (p Plan) validCapabilities() bool {
	if p.TimeZone != "" {
		if _, err := time.LoadLocation(p.TimeZone); err != nil || p.TimeZone == "Local" {
			return false
		}
	}
	if p.Metrics == nil {
		return true
	}
	if len(p.Metrics) == 0 || len(p.Metrics) > 16 {
		return false
	}
	rules := map[string]MetricCapability{}
	for _, m := range p.Metrics {
		if !m.valid() || rules[m.Property].Property != "" {
			return false
		}
		rules[m.Property] = m
	}
	refs := map[string]Step{}
	for _, s := range p.Steps {
		if !s.permitted(refs, rules) {
			return false
		}
		refs[s.ID] = s
	}
	return true
}

func (s Step) permitted(refs map[string]Step, rules map[string]MetricCapability) bool {
	allows := func(prop string) bool { return slices.Contains(rules[prop].Operations, s.Op) }
	switch s.Op {
	case "sum", "average", "scope_total":
		return allows(s.Property)
	case "compare":
		return allows(refs[s.Inputs[0]].Property)
	case "decompose":
		return allows(refs[refs[s.Inputs[0]].Inputs[0]].Property)
	case "ratio":
		for _, id := range s.Inputs {
			operand := refs[id]
			if operand.Op != "distinct" && (operand.Op == "average" || !allows(operand.Property)) {
				return false
			}
		}
	}
	return true
}
