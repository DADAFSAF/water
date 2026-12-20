package transport

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/DADAFSAF/water/internal/core/analysis"
	"github.com/DADAFSAF/water/internal/core/metric"
	"github.com/DADAFSAF/water/internal/core/model"
	"github.com/DADAFSAF/water/internal/core/observation"
	"github.com/DADAFSAF/water/internal/core/semantic"
	"github.com/DADAFSAF/water/internal/source"
)

const memberSumPattern = "POST /v1/queries/member-sum"

type memberRequest source.MemberSnapshot

type memberResponse struct {
	source.MemberScope
	Origin   string                `json:"origin"`
	Links    []source.MemberLink   `json:"links"`
	Samples  []source.MemberSample `json:"samples"`
	Expected *int                  `json:"expected"`
	Valid    int                   `json:"valid"`
	Gaps     map[model.Gap]int     `json:"gaps"`
	Total    *string               `json:"total"`
}

func sumMembers(w http.ResponseWriter, r *http.Request) {
	var q memberRequest
	if !decode(w, r, &q) || !q.valid() {
		fail(w, r, "invalid member snapshot", 400)
		return
	}
	result, err := q.calculate()
	if err != nil {
		fail(w, r, "invalid or ambiguous membership or sample", 422)
		return
	}
	writeRun(w, 200, result)
}

func memberTime(v *int64) bool {
	return v != nil && *v >= -9007199254740991 && *v <= 9007199254740991
}

func memberText(s string) bool {
	return len(s) > 0 && len(s) <= 256 && strings.TrimSpace(s) == s
}

func (q memberRequest) valid() bool {
	return memberText(q.Snapshot) && memberText(q.Group) && memberText(q.Measure) && memberText(q.Unit) &&
		memberTime(q.At) && memberTime(q.ValueAt) && memberTime(q.Cutoff) && q.Complete != nil &&
		q.Links != nil && q.Samples != nil
}

func memberRef(kind, id string) model.ObjectRef {
	return model.ObjectRef{Namespace: "caller", TypeCode: kind, Key: []model.KeyPart{{Name: "id", Value: id}}}
}

func membershipLink(l source.MemberLink) (observation.Link, error) {
	if !memberText(l.Member) || !memberText(l.ID) || !memberText(l.Evidence) || l.Revision < 1 || l.Revision > 2147483647 ||
		!memberTime(l.From) || !memberTime(l.Available) {
		return observation.Link{}, errors.New("invalid relation record")
	}
	row := observation.Link{Fact: observation.Fact{Source: "caller", Name: "member_of", Subject: memberRef("member", l.Member),
		ID: l.ID, Revision: l.Revision, Occurred: time.UnixMicro(*l.From), Available: time.UnixMicro(*l.Available),
		Evidence: l.Evidence, Retracted: l.Retracted}}
	if l.Retracted {
		if l.Group != "" || l.Until != nil {
			return observation.Link{}, errors.New("withdrawal carries a target or expiry")
		}
		return row, nil
	}
	if !memberText(l.Group) {
		return observation.Link{}, errors.New("missing group")
	}
	target := memberRef("group", l.Group)
	row.Target = &target
	if l.Until != nil {
		if !memberTime(l.Until) || *l.Until <= *l.From {
			return observation.Link{}, errors.New("invalid expiry")
		}
		row.Until = time.UnixMicro(*l.Until)
	}
	return row, nil
}

func (q memberRequest) calculate() (memberResponse, error) {
	selection := analysis.Membership{
		Group: memberRef("group", q.Group), At: time.UnixMicro(*q.At), Cutoff: time.UnixMicro(*q.Cutoff), Complete: *q.Complete,
		Relation: semantic.Relation{
			Forward: semantic.Direction{Namespace: "caller", TypeCode: "member", Name: "member_of"},
			Inverse: semantic.Direction{Namespace: "caller", TypeCode: "group", Name: "members"},
		},
	}
	links := make([]observation.Link, len(q.Links))
	for i, l := range q.Links {
		row, err := membershipLink(l)
		if err != nil {
			return memberResponse{}, err
		}
		links[i] = row
	}
	values, err := q.values()
	if err != nil {
		return memberResponse{}, err
	}
	measure := metric.Measure{Property: "value", Type: model.Scalar{Code: "quantity", Kind: model.Decimal, Unit: q.Unit}, Allowed: []metric.Operation{metric.Sum}}
	total, err := selection.Sum(links, values, measure)
	if err != nil {
		return memberResponse{}, err
	}
	return q.response(total), nil
}

func (q memberRequest) values() ([]model.Thing, error) {
	var values []model.Thing
	for _, s := range q.Samples {
		if !memberTime(s.Available) || !memberText(s.Member) || !memberText(s.Evidence) || !memberText(s.Unit) || len(s.Value) == 0 || len(s.Value) > 64 {
			return nil, errors.New("invalid sample")
		}
		if *s.Available > *q.Cutoff {
			continue
		}
		values = append(values, model.Thing{Ref: memberRef("member", s.Member), Properties: map[string]model.Value{
			"value": {TypeCode: "quantity", Text: s.Value, Unit: s.Unit},
		}})
	}
	return values, nil
}

func (q memberRequest) response(total analysis.MemberTotal) memberResponse {
	r := total.Result
	out := memberResponse{MemberScope: q.MemberScope, Origin: "caller", Expected: r.Expected, Valid: r.Valid, Gaps: r.Gaps,
		Links: []source.MemberLink{}, Samples: []source.MemberSample{}}
	selected := make(map[string]bool)
	for _, l := range total.Links {
		id := l.Subject.Key[0].Value
		selected[id] = true
		from, available := l.Occurred.UnixMicro(), l.Available.UnixMicro()
		row := source.MemberLink{Member: id, Group: q.Group, ID: l.ID, Revision: l.Revision, From: &from, Available: &available, Evidence: l.Evidence}
		if !l.Until.IsZero() {
			until := l.Until.UnixMicro()
			row.Until = &until
		}
		out.Links = append(out.Links, row)
	}
	// Finite decimal inputs can be added exactly at their maximum scale.
	scale := 0
	for _, s := range q.Samples {
		if selected[s.Member] && *s.Available <= *q.Cutoff {
			out.Samples = append(out.Samples, s)
			_, fraction, _ := strings.Cut(s.Value, ".")
			scale = max(scale, len(fraction))
		}
	}
	if r.Value != nil {
		text := r.Value.FloatString(scale)
		out.Total = &text
	}
	return out
}
