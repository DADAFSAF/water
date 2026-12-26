package workflow

import (
	"slices"

	"github.com/DADAFSAF/water/internal/core/analysis"
	"github.com/DADAFSAF/water/internal/source"
)

func (p Plan) zone() string {
	if p.TimeZone == "" {
		return "UTC"
	}
	return p.TimeZone
}

func prefix(name string, b analysis.Period, start, end, cutoff int64) (int64, error) {
	if b.CoveredUntil == nil {
		if b.Complete {
			return end - start, nil
		}
		return 0, nil
	}
	t := *b.CoveredUntil
	if t < start || t > end || t > cutoff {
		return 0, source.MissingField("periods."+name+".covered_until_us", "watermark within period and no later than cutoff")
	}
	if b.Complete != (t == end) {
		return 0, source.MissingField("periods."+name+".complete", "true exactly when the watermark reaches the period end")
	}
	return t - start, nil
}

// ReferencesPeriod restricts both wire decoding and watermark checks to
// declared inputs. A supplemental state binding has no numeric plan.
func (p *Plan) ReferencesPeriod(name string) bool {
	return p != nil && name != "" && slices.ContainsFunc(p.Steps, func(s Step) bool { return s.Period == name })
}

func (e *execution) referencedPeriod(name string) analysis.Period {
	if e.plan.ReferencesPeriod(name) {
		return e.data.Periods[name]
	}
	return analysis.Period{}
}

// alignPeriods narrows only two-period operators. The raw snapshot and
// unrelated steps keep their original windows and coverage.
func (e *execution) alignPeriods() error {
	a, b := e.referencedPeriod("previous"), e.referencedPeriod("current")
	if a.CoveredUntil == nil && b.CoveredUntil == nil {
		return nil
	}
	start, end := *e.req.Start, *e.req.End
	mid := start + (end-start)/2
	left, err := prefix("previous", a, start, mid, *e.req.Cutoff)
	if err != nil {
		return err
	}
	right, err := prefix("current", b, mid, end, *e.req.Cutoff)
	if err != nil {
		return err
	}
	span := analysis.CommonSpan(mid-start, end-mid, left, right)
	if !e.plan.Includes("compare") || span == 0 || mid-start != end-mid || span == mid-start || !e.ordinaryRowsCovered() || e.strict() {
		return nil
	}
	if a.Zone != e.plan.zone() || b.Zone != a.Zone || a.Anchor != e.report.Request.Role || b.Anchor != a.Anchor {
		return nil
	}
	e.aligned = span
	return nil
}

func (e *execution) alignedInput(id string) bool {
	return e.aligned > 0 && e.comparisonInput(id)
}

func (e *execution) comparisonInput(id string) bool {
	for _, step := range e.plan.Steps {
		if step.Op == "compare" && slices.Contains(step.Inputs, id) {
			return true
		}
	}
	return false
}

func (e *execution) basis(s Step) analysis.Period {
	b := e.data.Periods[s.Period]
	if e.alignedInput(s.ID) {
		b.Complete = true
	}
	return b
}

// A comparison prerequisite checks the two inputs, not unrelated full-period sums.
func (e *execution) coverageReady(id string) bool {
	for _, s := range e.plan.Steps {
		if s.Op == "compare" && (s.Requires == id || slices.Contains(s.Required, id)) {
			// Every validated pair uses the same previous/current window.
			return e.ordinaryRowsCovered() && (e.aligned > 0 || e.data.Periods["previous"].Complete && e.data.Periods["current"].Complete)
		}
	}
	return e.fullCoverage()
}
