package workflow

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/DADAFSAF/water/internal/core/model"
	"github.com/DADAFSAF/water/internal/core/observation"
	"github.com/DADAFSAF/water/internal/core/semantic"
)

func instant(n int64) *int64 { return &n }
func confirmed(v bool) *bool { return &v }
func fixture() (semantic.Definition, Request, Snapshot) {
	return semantic.Definition{Namespace: "P", Subject: "group", Identity: []string{"id"}, Axis: "phase", Start: "open", Target: "closed"},
		Request{Object: "G", Start: instant(0), End: instant(10), At: instant(9), Cutoff: instant(20), Role: "finish"},
		Snapshot{Complete: confirmed(true), Rows: []Row{}}
}

func row(id, group, n string) Row {
	return Row{Source: "s", ID: id, Entity: "a", Revision: 1, Group: group, Available: instant(10), Times: map[string]*int64{"finish": instant(9), "start": instant(-1)},
		Values: map[string]model.Value{"x": {TypeCode: "qty", Text: n, Unit: "kg"}, "secret": {Text: "hidden"}}}
}

func measure(id, op string) Step {
	return Step{ID: id, Op: op, Property: "x", Kind: "decimal", Type: "qty", Unit: "kg"}
}

func TestWindowRatioAndDistinct(t *testing.T) {
	d, q, data := fixture()
	p := Plan{Roles: []string{"start", "finish"}, Steps: []Step{measure("sum", "sum"), measure("avg", "average"), {ID: "n", Op: "distinct"}, {ID: "rate", Op: "ratio", Inputs: []string{"avg", "sum"}}}}
	a, b := row("1", "first", "1.25"), row("2", "next", "2.75")
	later := row("2", "next", "20")
	later.Revision = 2
	later.Available = instant(21)
	later.Times["finish"] = instant(10)
	data.Rows = []Row{later, a, b, a}
	out, err := p.Run(t.Context(), d, q, data)
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range []string{"4", "2", "1", "1/2"} {
		if v := out.Results[i].Value; v == nil || v.RatString() != want {
			t.Fatal(i, v)
		}
	}
	if len(out.Records) != 2 || len(out.Records[0].Values) != 1 || len(out.Results[2].Groups) != 2 {
		t.Fatal(out)
	}
	q.Cutoff = instant(21)
	out, err = p.Run(t.Context(), d, q, data)
	if err != nil || len(out.Records) != 1 || out.Records[0].ID != "1" {
		t.Fatal(out, err)
	}
	q.Role = "start"
	out, err = p.Run(t.Context(), d, q, data)
	if err != nil || out.Results[2].Value.Sign() != 0 || out.Results[0].Value != nil {
		t.Fatal(out, err)
	}
}

func TestGapsAndDependencies(t *testing.T) {
	d, q, data := fixture()
	sum := measure("sum", "sum")
	p := Plan{Roles: []string{"finish"}, Steps: []Step{sum, {ID: "ratio", Op: "ratio", Inputs: []string{"sum", "sum"}, Stop: true}, {ID: "n", Op: "distinct"}}}
	data.Rows = []Row{row("1", "A", "0")}
	out, err := p.Run(t.Context(), d, q, data)
	if err != nil || out.Results[1].Reason != "zero_denominator" || !out.Results[2].Skipped {
		t.Fatal(out, err)
	}
	p.RequireComplete = true
	data.Complete = confirmed(false)
	out, err = p.Run(t.Context(), d, q, data)
	if err != nil || out.Results[0].Value != nil || out.Results[1].Reason != "operand_unavailable" {
		t.Fatal(out, err)
	}
	data.Rows = append(data.Rows, row("1", "A", "9"))
	if _, err = p.Run(t.Context(), d, q, data); err == nil {
		t.Fatal("accepted conflict")
	}
	p.Steps[0].Requires = "n"
	if p.Valid() {
		t.Fatal("accepted cycle")
	}
	p.Steps[0] = sum
	p.Steps[1].Inputs = []string{"sum", "n"}
	if p.Valid() {
		t.Fatal("accepted forward reference")
	}
}

func ref(kind, id string) model.ObjectRef {
	return model.ObjectRef{Namespace: "P", TypeCode: kind, Key: []model.KeyPart{{Name: "id", Value: id}}}
}

func fact(src string) observation.Fact {
	return observation.Fact{Source: src, Subject: ref("group", "G"), ID: "1", Name: "status", Evidence: "e", Revision: 1, Occurred: time.UnixMicro(3), Available: time.UnixMicro(10)}
}

func TestStateAndHistory(t *testing.T) {
	d, q, data := fixture()
	a, b := fact("one"), fact("two")
	a.Value = &model.Value{TypeCode: "label", Text: "on"}
	b.Value = &model.Value{TypeCode: "label", Text: "off"}
	data.Facts = []observation.Fact{a, b}
	ev := observation.Event{Object: "G", ID: "a", Revision: 1, State: "open", Occurred: time.UnixMicro(3), Available: time.UnixMicro(11)}
	change := ev
	change.Revision = 2
	change.Occurred = time.UnixMicro(10)
	change.Available = time.UnixMicro(21)
	data.Events = []observation.Event{change, ev}
	p := Plan{Roles: []string{"finish"}, Steps: []Step{{ID: "state", Op: "state", Property: "status", Type: "label", Kind: "text"}, {ID: "events", Op: "timeline"}}}
	out, err := p.Run(t.Context(), d, q, data)
	if err != nil || out.Results[0].Reason != "state_conflict" || len(out.Results[1].History.IDs) != 1 {
		t.Fatal(out, err)
	}
	p.Steps[0].Authority = "two"
	q.Cutoff = instant(21)
	out, err = p.Run(t.Context(), d, q, data)
	if err != nil || out.Results[0].State.Value.Text != "off" || len(out.Results[1].History.IDs) != 0 {
		t.Fatal(out, err)
	}
}

func TestScopeAndEffectiveLinks(t *testing.T) {
	d, q, data := fixture()
	rel := semantic.Relation{Forward: semantic.Direction{Name: "contains", Namespace: "P", TypeCode: "group", Min: 1}, Inverse: semantic.Direction{Name: "belongs", Namespace: "P", TypeCode: "item"}}
	target := ref("item", "A")
	f := fact("source")
	f.Name = "contains"
	f.Target = &target
	data.Links = []observation.Link{{Fact: f, Until: time.UnixMicro(10)}}
	a := row("1", "A", "3")
	total := row("2", "", "8")
	total.Total = new("G")
	p := Plan{Roles: []string{"finish"}, Relation: &rel, Steps: []Step{{ID: "links", Op: "relations"}, measure("total", "scope_total")}}
	p.Steps[1].Requires = "links"
	for _, tc := range []struct {
		at   int64
		rows []Row
		want string
	}{
		{9, []Row{a}, "missing source total for requested scope"}, {9, []Row{a, total}, ""},
		{10, []Row{a, total}, "prerequisite_unavailable"},
	} {
		q.At = instant(tc.at)
		data.Rows = tc.rows
		out, err := p.Run(t.Context(), d, q, data)
		if err != nil || out.Results[1].Reason != tc.want {
			t.Fatal(out, err)
		}
		if tc.want == "" && out.Results[1].Value.RatString() != "8" {
			t.Fatal(out)
		}
	}
	other := total
	other.ID = "3"
	q.At = instant(9)
	data.Rows = []Row{a, total, other}
	out, err := p.Run(t.Context(), d, q, data)
	if err != nil || out.Results[1].Value != nil || len(out.Records) != 3 {
		t.Fatal(out, err)
	}
}

func TestAnalysisDoesNotInventEmptyCoverage(t *testing.T) {
	d, q, data := fixture()
	p := Plan{Roles: []string{"finish"}, Steps: []Step{{ID: "n", Op: "distinct"}}}
	data.Rows = nil
	if _, err := p.Run(t.Context(), d, q, data); err == nil {
		t.Fatal("missing rows accepted as empty")
	}
	r := row("1", "g", "1")
	r.Times = nil
	data.Rows = []Row{r}
	out, err := p.Run(t.Context(), d, q, data)
	if err != nil || out.MissingTime != 1 || out.Complete || out.Results[0].Value != nil {
		t.Fatal(out, err)
	}
	r.Revision = 2
	r.Retracted = true
	data.Rows = append(data.Rows, r)
	out, err = p.Run(t.Context(), d, q, data)
	if err != nil || !out.Complete || out.Results[0].Value.Sign() != 0 {
		t.Fatal(out, err)
	}
}

func TestSnapshotVisibilityBeforePayload(t *testing.T) {
	d, q, data := fixture()
	p := Plan{Roles: []string{"finish"}, Steps: []Step{measure("total", "sum"), {ID: "status", Op: "state", Property: "status", Kind: "decimal", Type: "qty"}, {ID: "history", Op: "timeline"}}}
	future := time.UnixMicro(21)
	data.Rows = []Row{row("1", "g", "2"), {Available: instant(21)}}
	data.Facts = []observation.Fact{{Available: future}}
	data.Events = []observation.Event{{Available: future}}
	for _, cut := range []int64{20, 21, 20} {
		q.Cutoff = instant(cut)
		got, err := p.Run(t.Context(), d, q, data)
		if cut == 21 {
			if err == nil {
				t.Fatal("invalid visible payload accepted")
			}
			continue
		}
		if err != nil || len(got.Records) != 1 || got.Results[0].Value.RatString() != "2" {
			t.Fatal(got, err)
		}
	}
	data.Rows[1].Available = nil
	if _, err := p.Run(t.Context(), d, q, data); err == nil {
		t.Fatal("undated row hidden")
	}
}

func TestStateComparisonKeepsEvidence(t *testing.T) {
	d, q, data := fixture()
	a, b := fact("one"), fact("two")
	a.Value = &model.Value{TypeCode: "qty", Text: "001", Unit: "kg"}
	b.Value = &model.Value{TypeCode: "qty", Text: "+1.00", Unit: "kg"}
	data.Facts = []observation.Fact{a, b}
	p := Plan{Roles: []string{"finish"}, Steps: []Step{{ID: "state", Op: "state", Property: "status", Kind: "decimal", Type: "qty", Unit: "kg"}}}
	got, err := p.Run(t.Context(), d, q, data)
	if err != nil {
		t.Fatal(err)
	}
	s := got.Results[0].State
	if s.Conflict || s.Value == nil || s.Value.Text != "1" || len(s.Evidence) != 2 || s.Evidence[0].Value.Text != "001" || s.Evidence[1].Value.Text != "+1.00" {
		t.Fatal(s)
	}
	b.Value.Unit = "g"
	if _, err := p.Run(t.Context(), d, q, data); !errors.Is(err, ErrStateValue) {
		t.Fatal(err)
	}
}

func TestExplicitNullStateUnit(t *testing.T) {
	d, q, data := fixture()
	p := Plan{Roles: []string{"finish"}, Steps: []Step{{ID: "state", Op: "state", Property: "status", Kind: "decimal", Type: "qty", Unit: "kg"}}}
	a, b := fact("one"), fact("two")
	a.Value = &model.Value{TypeCode: "qty", Null: true}
	b.Value = &model.Value{TypeCode: "qty", Null: true, Unit: "kg"}
	data.Facts = []observation.Fact{a, b}
	got, err := p.Run(t.Context(), d, q, data)
	if err != nil || got.Results[0].Reason != "explicit_null" || got.Results[0].State.Conflict || got.Results[0].State.Evidence[0].Value.Unit != "" {
		t.Fatal(got, err)
	}
	b.Value.Unit = "lb"
	if _, err := p.Run(t.Context(), d, q, data); !errors.Is(err, ErrStateValue) {
		t.Fatal("accepted incompatible unit", err)
	}
}

func TestHistoricalStateIsolation(t *testing.T) {
	d, q, data := fixture()
	p := Plan{Roles: []string{"finish"}, Steps: []Step{{ID: "state", Op: "state", Property: "status", Kind: "decimal", Type: "qty", Unit: "kg"}}}
	first := fact("one")
	first.Value = &model.Value{TypeCode: "qty", Text: "01.00", Unit: "kg"}
	fix := first
	fix.Revision, fix.Available = 2, time.UnixMicro(21)
	fix.Value = &model.Value{TypeCode: "qty", Text: "02.00", Unit: "kg"}
	data.Facts = []observation.Fact{fix, first, first}
	for _, tc := range []struct {
		name     string
		cut      int64
		want     string
		revision int
	}{
		{"before", 20, "1", 1}, {"after", 21, "2", 2}, {"replay", 20, "1", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			request := q
			request.Cutoff = instant(tc.cut)
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			if got, err := p.Run(ctx, d, request, data); !errors.Is(err, context.Canceled) || len(got.Results) != 0 {
				t.Fatal(got, err)
			}
			got, err := p.Run(t.Context(), d, request, data)
			if err != nil {
				t.Fatal(err)
			}
			s := got.Results[0].State
			if s.Value == nil || s.Value.Text != tc.want || len(s.Evidence) != 1 || s.Evidence[0].Revision != tc.revision {
				t.Fatal(s)
			}
			s.Evidence[0].Value.Text = "changed"
			if first.Value.Text != "01.00" || fix.Value.Text != "02.00" {
				t.Fatal("evidence aliases source")
			}
		})
	}
}
