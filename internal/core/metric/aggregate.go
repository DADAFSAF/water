// Package metric calculates declared measures and reports their coverage.
package metric

import (
	"errors"
	"math/big"
	"strings"

	"github.com/DADAFSAF/water/internal/core/model"
)

// Operation identifies one explicitly allowed aggregation.
type Operation string

// Supported aggregations over comparable numeric observations.
const (
	Sum     Operation = "sum"
	Average Operation = "average"
)

// Measure declares one property and its allowed operations. No operation is implicit.
type Measure struct {
	Property        string
	Type            model.Scalar
	BoundUnit       string
	Allowed         []Operation
	RequireComplete bool
}

// Population names the sample scope. Nil Expected means the total is unknown.
type Population struct {
	Scope    string
	Expected *int
	Samples  []model.Thing
}

// MissingProperty and MissingSample distinguish a missing field from an absent row.
const (
	MissingProperty model.Gap = "missing_property"
	MissingSample   model.Gap = "missing_sample"
)

// Result owns its counts and exact value. A nil Value means no calculation was possible.
type Result struct {
	Scope     string
	Unit      string
	Operation Operation
	Expected  *int
	Observed  int
	Valid     int
	Gaps      map[model.Gap]int
	Complete  bool
	Value     *big.Rat
}

func (m Measure) validate(op Operation) error {
	if err := m.Type.Validate(); err != nil {
		return err
	}
	if strings.TrimSpace(m.Property) == "" || !m.Type.Numeric() {
		return errors.New("require a numeric non-identity property")
	}
	if !m.Type.AcceptsBoundUnit(m.BoundUnit) {
		return errors.New("incompatible bound unit")
	}
	found := false
	for _, allowed := range m.Allowed {
		if allowed != Average && allowed != Sum {
			return errors.New("unsupported operation")
		}
		found = found || allowed == op
	}
	if !found {
		return errors.New("operation not declared")
	}
	return nil
}

// Aggregate scans a supplied population once. A request can tighten but never
// relax the definition's coverage requirement. Input maps remain untouched.
func (m Measure) Aggregate(p Population, op Operation, requireComplete bool) (Result, error) {
	if err := m.validate(op); err != nil {
		return Result{}, err
	}
	if strings.TrimSpace(p.Scope) == "" || (p.Expected != nil && *p.Expected < len(p.Samples)) {
		return Result{}, errors.New("missing scope or inconsistent population count")
	}
	r := Result{Scope: p.Scope, Unit: m.Type.Unit, Operation: op, Observed: len(p.Samples), Gaps: make(map[model.Gap]int)}
	if p.Expected != nil {
		expected := *p.Expected
		r.Expected = &expected
		if missing := expected - r.Observed; missing > 0 {
			r.Gaps[MissingSample] = missing
		}
	}
	total := new(big.Rat)
	for _, sample := range p.Samples {
		v, present := sample.Properties[m.Property]
		if !present {
			r.Gaps[MissingProperty]++
			continue
		}
		n, gap := m.Type.Parse(v, m.BoundUnit)
		if gap != "" {
			r.Gaps[gap]++
			continue
		}
		total.Add(total, n)
		r.Valid++
	}
	r.Complete = r.Expected != nil && r.Valid == *r.Expected
	if r.Valid == 0 || (!r.Complete && (requireComplete || m.RequireComplete)) {
		return r, nil
	}
	if op == Average {
		total.Quo(total, big.NewRat(int64(r.Valid), 1))
	}
	r.Value = total
	return r, nil
}
