package transport

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/DADAFSAF/water/internal/catalog"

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
	if !decodeWithNulls(w, r, &q, observationNull) || !q.valid() {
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
	return len(s) <= 256 && model.ValidIdentityText(s)
}

func (q memberRequest) valid() bool {
	return memberText(q.Snapshot) && catalog.ValidMemberKeys(q.MemberKeys) && catalog.ValidMemberKeys(q.GroupKeys) && memberIdentity(q.Group, q.GroupKey, q.GroupKeys) && memberText(q.Measure) && memberText(q.Unit) &&
		memberTime(q.At) && memberTime(q.ValueAt) && memberTime(q.Cutoff) && q.Complete != nil &&
		q.Links != nil && q.Samples != nil
}

func memberIdentity(id string, key []model.KeyPart, names []string) bool {
	if names == nil {
		return memberText(id) && key == nil
	}
	if id != "" || len(key) != len(names) {
		return false
	}
	for i, k := range key {
		if names[i] != k.Name || !memberText(k.Value) {
			return false
		}
	}
	return true
}

func memberRef(kind, id string, key []model.KeyPart) model.ObjectRef {
	if key == nil {
		key = []model.KeyPart{{Name: "id", Value: id}}
	}
	return model.ObjectRef{Namespace: "caller", TypeCode: kind, Key: key}
}

func (q memberRequest) membershipLink(l source.MemberLink) (observation.Link, error) {
	if !memberIdentity(l.Member, l.MemberKey, q.MemberKeys) || !memberText(l.ID) || !memberText(l.Evidence) || l.Revision < 1 || l.Revision > 2147483647 ||
		!memberTime(l.From) || !memberTime(l.Available) {
		return observation.Link{}, errors.New("invalid relation record")
	}
	row := observation.Link{Fact: observation.Fact{Source: "caller", Name: "member_of", Subject: memberRef("member", l.Member, l.MemberKey),
		ID: l.ID, Revision: l.Revision, Occurred: time.UnixMicro(*l.From), Available: time.UnixMicro(*l.Available),
		Evidence: l.Evidence, Retracted: l.Retracted}}
	if l.Retracted {
		if l.Group != "" || l.GroupKey != nil || l.Until != nil {
			return observation.Link{}, errors.New("withdrawal carries a target or expiry")
		}
		return row, nil
	}
	if !memberIdentity(l.Group, l.GroupKey, q.GroupKeys) {
		return observation.Link{}, errors.New("missing group")
	}
	target := memberRef("group", l.Group, l.GroupKey)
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
		Group: memberRef("group", q.Group, q.GroupKey), At: time.UnixMicro(*q.At), Cutoff: time.UnixMicro(*q.Cutoff), Complete: *q.Complete,
		Relation: semantic.Relation{
			Forward: semantic.Direction{Namespace: "caller", TypeCode: "member", Name: "member_of"},
			Inverse: semantic.Direction{Namespace: "caller", TypeCode: "group", Name: "members"},
		},
	}
	links := make([]observation.Link, 0, len(q.Links))
	for _, l := range q.Links {
		if memberTime(l.Available) && *l.Available > *q.Cutoff {
			continue
		}
		row, err := q.membershipLink(l)
		if err != nil {
			return memberResponse{}, err
		}
		links = append(links, row)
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
		if memberTime(s.Available) && *s.Available > *q.Cutoff {
			continue
		}
		if !memberTime(s.Available) || !memberIdentity(s.Member, s.MemberKey, q.MemberKeys) || !memberText(s.Evidence) || !memberText(s.Unit) || len(s.Value) == 0 || len(s.Value) > 64 {
			return nil, errors.New("invalid sample")
		}
		values = append(values, model.Thing{Ref: memberRef("member", s.Member, s.MemberKey), Properties: map[string]model.Value{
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
		id, _ := l.Subject.Index()
		selected[id] = true
		from, available := l.Occurred.UnixMicro(), l.Available.UnixMicro()
		row := source.MemberLink{Group: q.Group, GroupKey: q.GroupKey, ID: l.ID, Revision: l.Revision, From: &from, Available: &available, Evidence: l.Evidence}
		if q.MemberKeys == nil {
			row.Member = l.Subject.Key[0].Value
		} else {
			row.MemberKey = l.Subject.Key
		}
		if !l.Until.IsZero() {
			until := l.Until.UnixMicro()
			row.Until = &until
		}
		out.Links = append(out.Links, row)
	}
	// Finite decimal inputs can be added exactly at their maximum scale.
	scale := 0
	for _, s := range q.Samples {
		if *s.Available > *q.Cutoff {
			continue
		}
		id, _ := memberRef("member", s.Member, s.MemberKey).Index()
		if selected[id] {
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
