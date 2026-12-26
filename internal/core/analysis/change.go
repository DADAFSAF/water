package analysis

import (
	"bytes"
	"encoding/json"
	"errors"
	"math/big"
	"strings"
)

// Period describes the source's actual basis for one half of a paired window.
type Period struct {
	missingUnit  bool
	CoveredUntil *int64 `json:"covered_until_us,omitempty"`
	Additive     bool   `json:"additive"`
	Metric       string `json:"metric"`
	Version      string `json:"version"`
	Unit         string `json:"unit"`
	Grain        string `json:"grain"`
	Members      string `json:"members"`
	Identity     string `json:"identity"`
	Dedup        string `json:"dedup_key"`
	Dimension    string `json:"dimension"`
	Anchor       string `json:"time_anchor"`
	Zone         string `json:"time_zone"`
	Maturity     string `json:"maturity"`
	Complete     bool   `json:"complete"`
}

// MatchesUnit distinguishes an explicitly dimensionless period from an omitted unit.
func (p Period) MatchesUnit(unit string) bool { return !p.missingUnit && p.Unit == unit }

// ErrPeriodCompleteness means the source supplied a watermark but no
// explicit completeness assertion to check it against.
var ErrPeriodCompleteness = errors.New("missing period completeness for watermark")

// UnmarshalJSON distinguishes an omitted assertion from explicit false
// and an unknown unit from an explicitly dimensionless one.
func (p *Period) UnmarshalJSON(data []byte) error {
	type period Period
	var wire struct {
		period
		Unit     *string `json:"unit"`
		Complete *bool   `json:"complete"`
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&wire); err != nil {
		return err
	}
	if wire.CoveredUntil != nil && wire.Complete == nil {
		return ErrPeriodCompleteness
	}
	*p = Period(wire.period)
	p.Complete = wire.Complete != nil && *wire.Complete
	p.missingUnit = wire.Unit == nil
	if !p.missingUnit {
		p.Unit = *wire.Unit
	}
	return nil
}

// MarshalJSON keeps an unknown unit distinct from an explicit dimensionless
// unit when a report is saved and later replayed.
func (p Period) MarshalJSON() ([]byte, error) {
	type period Period
	if !p.missingUnit {
		return json.Marshal(period(p))
	}
	return json.Marshal(struct {
		period
		Unit *string `json:"unit"`
	}{period: period(p)})
}

// Conversion is a published exact scale between two versions of a single metric.
type Conversion struct {
	Version     string `json:"version"`
	Metric      string `json:"metric"`
	Grain       string `json:"grain"`
	From        string `json:"from_version"`
	To          string `json:"to_version"`
	Numerator   int64  `json:"numerator"`
	Denominator int64  `json:"denominator"`
}

// Change preserves both raw inputs, even on an incompatible basis.
type Change struct {
	Previous  *big.Rat    `json:"previous"`
	Current   *big.Rat    `json:"current"`
	Before    Period      `json:"previous_basis"`
	After     Period      `json:"current_basis"`
	Converted *big.Rat    `json:"converted,omitempty"`
	Applied   *Conversion `json:"applied,omitempty"`
	Delta     *big.Rat    `json:"delta,omitempty"`
	Percent   *big.Rat    `json:"percent,omitempty"`
	Issues    []string    `json:"issues,omitempty"`
}

func (c *Change) check(a, b Period) {
	for _, f := range []struct{ k, x, y string }{
		{"metric", a.Metric, b.Metric}, {"version", a.Version, b.Version}, {"unit", a.Unit, b.Unit}, {"grain", a.Grain, b.Grain},
		{"members", a.Members, b.Members}, {"identity", a.Identity, b.Identity}, {"dedup_key", a.Dedup, b.Dedup},
		{"dimension", a.Dimension, b.Dimension}, {"time_anchor", a.Anchor, b.Anchor}, {"time_zone", a.Zone, b.Zone}, {"maturity", a.Maturity, b.Maturity},
	} {
		if f.k == "unit" && !a.missingUnit && !b.missingUnit && f.x == "" && f.y == "" {
			continue
		}
		if strings.TrimSpace(f.x) == "" || strings.TrimSpace(f.y) == "" {
			c.Issues = append(c.Issues, "missing_"+f.k)
		} else if f.x != f.y {
			c.Issues = append(c.Issues, f.k)
		}
	}
	if !a.Complete || !b.Complete {
		c.Issues = append(c.Issues, "coverage")
	}
}

func (v *Conversion) matches(a, b Period) bool {
	return v != nil && v.Version != "" && v.Numerator > 0 && v.Denominator > 0 && v.Metric == a.Metric && a.Metric == b.Metric &&
		v.Grain == a.Grain && a.Grain == b.Grain && v.From == a.Version && v.To == b.Version && (a.Version != b.Version || a.Unit != b.Unit)
}

// Compare applies only the supplied frozen rule and never changes membership or grain.
func (c *Change) Compare(rule *Conversion) {
	a, b := c.Before, c.After
	base := c.Previous
	if base == nil || c.Current == nil {
		c.Issues = append(c.Issues, "missing_value")
	}
	convert := rule.matches(a, b) && ((a.Unit == "" && b.Unit == "") || strings.TrimSpace(a.Unit) != "" && strings.TrimSpace(b.Unit) != "")
	// Validate all nonconvertible axes before recording an applied rule.
	if convert {
		a.Unit, a.Version = b.Unit, b.Version
	}
	c.check(a, b)
	if len(c.Issues) != 0 {
		return
	}
	if convert {
		c.Applied = rule
		c.Converted = new(big.Rat).Mul(base, big.NewRat(rule.Numerator, rule.Denominator))
		base = c.Converted
	}
	c.Delta = new(big.Rat).Sub(c.Current, base)
	if base.Sign() != 0 {
		c.Percent = new(big.Rat).Mul(new(big.Rat).Quo(c.Delta, base), big.NewRat(100, 1))
	}
}

// Contribution is a signed absolute change and an optional fraction of net change.
type Contribution struct {
	Previous *big.Rat `json:"previous"`
	Current  *big.Rat `json:"current"`
	Delta    *big.Rat `json:"delta"`
	Share    *big.Rat `json:"share,omitempty"`
}

// Decompose verifies both independent totals and the signed net change.
func (c Change) Decompose(before, after map[string]*big.Rat) (map[string]Contribution, string) {
	if c.Delta == nil {
		return nil, "incomparable"
	}
	out := map[string]Contribution{}
	sumA, sumB, net := new(big.Rat), new(big.Rat), new(big.Rat)
	factor := big.NewRat(1, 1)
	if c.Applied != nil {
		factor.SetFrac64(c.Applied.Numerator, c.Applied.Denominator)
	}
	for k := range before {
		out[k] = Contribution{}
	}
	for k := range after {
		out[k] = Contribution{}
	}
	for k := range out {
		a, b := new(big.Rat), new(big.Rat)
		if before[k] != nil {
			a.Mul(before[k], factor)
		}
		if after[k] != nil {
			b.Set(after[k])
		}
		v := Contribution{Previous: a, Current: b, Delta: new(big.Rat).Sub(b, a)}
		if c.Delta.Sign() != 0 {
			v.Share = new(big.Rat).Quo(v.Delta, c.Delta)
		}
		sumA.Add(sumA, a)
		sumB.Add(sumB, b)
		net.Add(net, v.Delta)
		out[k] = v
	}
	if sumA.Cmp(new(big.Rat).Mul(c.Previous, factor)) != 0 || sumB.Cmp(c.Current) != 0 || net.Cmp(c.Delta) != 0 {
		return nil, "unbalanced_groups"
	}
	return out, ""
}
