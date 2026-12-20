package integration

import (
	"testing"
	"time"

	"github.com/DADAFSAF/water/internal/core/analysis"
	"github.com/DADAFSAF/water/internal/core/metric"
	"github.com/DADAFSAF/water/internal/core/model"
	"github.com/DADAFSAF/water/internal/core/observation"
	"github.com/DADAFSAF/water/internal/core/semantic"
	"github.com/DADAFSAF/water/internal/core/timeline"
)

func TestMembershipAttribution(t *testing.T) {
	group := refFor("group", "id", "G")
	opening, closing := time.UnixMicro(10), time.UnixMicro(20)
	selection := analysis.Membership{Group: group, Relation: relationRule("member", "group"), At: opening, Cutoff: time.UnixMicro(30), Complete: true}
	measure := metric.Measure{Property: "units", Type: model.Scalar{Code: "quantity", Kind: model.Integer}, Allowed: []metric.Operation{metric.Sum}}
	var links []observation.Link
	var values []model.Thing
	for i, id := range []string{"A", "B", "C"} {
		member := refFor("member", "id", id)
		links = append(links, relationRow(member, group, id))
		values = append(values, model.Thing{Ref: member, Properties: map[string]model.Value{"units": {TypeCode: "quantity", Text: []string{"5", "3", "7"}[i]}}})
	}
	links[1].Until = closing
	links[2].Occurred, links[2].Available = closing, closing
	check := func(at time.Time, samples []model.Thing, ids, total string) {
		t.Helper()
		selection.At = at
		got, err := selection.Sum(links, samples, measure)
		if err != nil {
			t.Fatal(err)
		}
		if got.At != at || got.Cutoff != selection.Cutoff || len(got.Links) != 2 {
			t.Fatal(got)
		}
		for i, l := range got.Links {
			if l.Subject.Key[0].Value != ids[i:i+1] || l.Revision != 1 || l.Evidence != "ref-"+ids[i:i+1] {
				t.Fatal(l)
			}
		}
		r := got.Result
		if total == "" {
			if r.Value != nil || r.Complete || r.Gaps[metric.MissingSample] != 1 {
				t.Fatal(r)
			}
		} else if !r.Complete || r.Value == nil || r.Value.RatString() != total {
			t.Fatal(r)
		}
	}
	check(opening, values, "AB", "8")
	check(closing, values, "AC", "12")
	withoutB := []model.Thing{values[0], values[2]}
	check(opening, withoutB, "AB", "")
	check(closing, withoutB, "AC", "12")
	if _, err := selection.Sum(links, append(values, values[0]), measure); err == nil {
		t.Fatal("ambiguous sample counted twice")
	}
	selection.Complete = false
	got, err := selection.Sum(links, values, measure)
	if err != nil || got.Result.Complete || got.Result.Expected != nil || got.Result.Value != nil {
		t.Fatal(got, err)
	}
}

func TestGroupEndsOnlyOnOwnObservation(t *testing.T) {
	at := time.UnixMicro
	d := semantic.Definition{Namespace: "demo", Subject: "group", Identity: []string{"id"}, Start: "open", Target: "closed"}
	events := []observation.Event{
		{Object: "G", ID: "open", Revision: 1, Occurred: at(1), Available: at(1), State: "open"},
		{Object: "B", ID: "exit", Revision: 1, Occurred: at(20), Available: at(20), State: "closed"},
		{Object: "G", ID: "close", Revision: 1, Occurred: at(25), Available: at(26), State: "closed"},
	}
	for _, cut := range []int64{20, 25, 26} {
		h, err := timeline.Build(d, "G", events, observation.Coverage{}, at(cut))
		if err != nil || len(h.Rounds) != 1 {
			t.Fatal(h, err)
		}
		if cut < 26 && !h.Rounds[0].End.IsZero() || cut == 26 && !h.Rounds[0].End.Equal(at(25)) {
			t.Fatal(cut, h)
		}
	}
}
