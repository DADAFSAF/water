package workflow

import (
	"testing"
	"time"

	"github.com/DADAFSAF/water/internal/core/model"
	"github.com/DADAFSAF/water/internal/core/observation"
	"github.com/DADAFSAF/water/internal/core/semantic"
)

func pair(a, b string) []model.KeyPart {
	return []model.KeyPart{{Name: "site", Value: a}, {Name: "id", Value: b}}
}

func TestCompositeSelection(t *testing.T) {
	d, q, data := fixture()
	d.Identity = []string{"site", "id"}
	q.Object = ""
	q.Key = pair("A|B", "C")
	p := Plan{EntityKeys: d.Identity, Roles: []string{"finish"}, Steps: []Step{measure("sum", "sum"), {ID: "n", Op: "distinct"}, {ID: "events", Op: "timeline"}}}
	first := row("same", "X", "2")
	first.Key = q.Key
	first.Entity = ""
	first.EntityKey = pair("A|B", "C")
	other := first
	other.EntityKey = pair("A", "B|C")
	corrected := first
	corrected.Revision = 2
	corrected.Values = map[string]model.Value{"x": {TypeCode: "qty", Text: "3", Unit: "kg"}}
	data.Rows = []Row{first, corrected, other, first}
	data.Events = []observation.Event{{Object: `{"Namespace":"P","TypeCode":"group","Key":[{"Name":"site","Value":"A|B"},{"Name":"id","Value":"C"}]}`, ID: "a", Revision: 1, State: "open", Occurred: time.UnixMicro(1), Available: time.UnixMicro(2)}}
	out, err := p.Run(t.Context(), d, q, data)
	if err != nil {
		t.Fatal(err)
	}
	if out.Results[0].Value.RatString() != "5" || out.Results[1].Value.RatString() != "2" || len(out.Results[2].History.IDs) != 1 {
		t.Fatal(out)
	}
	corrected.Revision++
	corrected.Retracted = true
	data.Rows = append(data.Rows, corrected)
	out, err = p.Run(t.Context(), d, q, data)
	if err != nil || out.Results[0].Value.RatString() != "2" {
		t.Fatal(out, err)
	}
	data.Rows[0].Key = pair("B", "C")
	if _, err = p.Run(t.Context(), d, q, data); err == nil {
		t.Fatal("foreign row accepted")
	}
}

func hop(a, b, via string) Hop {
	return Hop{Via: via, Keys: []string{"id"}, Relation: semantic.Relation{
		Forward: semantic.Direction{Namespace: "P", Name: a + "-" + b, TypeCode: a, Min: 1},
		Inverse: semantic.Direction{Namespace: "P", Name: b + "-" + a, TypeCode: b}}}
}

func edge(name string, from, to model.ObjectRef) observation.Link {
	f := fact("service")
	f.Subject = from
	f.Name = name
	f.Target = &to
	return observation.Link{Fact: f}
}

func TestHistoricalPath(t *testing.T) {
	d, q, data := fixture()
	a, b, c := ref("group", "G"), ref("B", "b"), ref("C", "old")
	p := Plan{Roles: []string{"finish"}, Path: []Hop{hop("group", "B", "group-B"), hop("B", "C", "B-C")}, Steps: []Step{{ID: "links", Op: "relations"}, measure("total", "scope_total")}}
	total := row("t", "", "9")
	total.Total = new("G")
	data.Rows = []Row{total}
	ab, bc := edge("group-B", a, b), edge("B-C", b, c)
	changed := edge("B-C", b, ref("C", "new"))
	changed.Available = time.UnixMicro(21)
	changed.Revision = 2
	changed.Until = time.UnixMicro(10)
	future := edge("unknown", a, b)
	future.Available = time.UnixMicro(22)
	data.Links = []observation.Link{changed, ab, bc, future}
	for _, tc := range []struct {
		at, cut     int64
		target, gap string
	}{
		{9, 20, "old", ""}, {9, 21, "new", ""}, {10, 21, "", "missing_link"}, {9, 20, "old", ""},
	} {
		q.At = instant(tc.at)
		q.Cutoff = instant(tc.cut)
		out, err := p.Run(t.Context(), d, q, data)
		if err != nil || len(out.Path) != 2 {
			t.Fatal(out, err)
		}
		step := out.Path[1]
		if step.Gap != tc.gap || step.Position != 2 {
			t.Fatal(step)
		}
		if tc.gap == "" && (step.To.Key[0].Value != tc.target || out.Results[1].Value.RatString() != "9") {
			t.Fatal(out)
		}
		if tc.gap != "" && out.Results[1].Value != nil {
			t.Fatal("computed unresolved total")
		}
	}
	q.Cutoff = instant(22)
	if _, err := p.Run(t.Context(), d, q, data); err == nil {
		t.Fatal("unknown visible relation accepted")
	}
	q.Cutoff = instant(20)
	duplicate := edge("B-C", b, ref("C", "other"))
	duplicate.ID = "another"
	data.Links = append(data.Links, duplicate)
	out, err := p.Run(t.Context(), d, q, data)
	if err != nil || out.Path[1].Gap != "multiple_links" || out.Results[1].Value != nil {
		t.Fatal(out, err)
	}
}

func TestReversePath(t *testing.T) {
	d, q, data := fixture()
	d.Subject = "C"
	q.Object = "c"
	p := Plan{Roles: []string{"finish"}, Path: []Hop{hop("B", "C", "C-B"), hop("A", "B", "B-A")}, Steps: []Step{{ID: "links", Op: "relations"}}}
	a, b, c := ref("A", "a"), ref("B", "b"), ref("C", "c")
	data.Links = []observation.Link{edge("A-B", a, b), edge("B-C", b, c)}
	out, err := p.Run(t.Context(), d, q, data)
	if err != nil || len(out.Path) != 2 || out.Path[1].To.TypeCode != "A" {
		t.Fatal(out, err)
	}
	maxOne := 1
	p.Path[1].Relation.Forward.Max = &maxOne
	second := edge("A-B", a, ref("B", "other"))
	second.ID = "another"
	data.Links = append(data.Links, second)
	out, err = p.Run(t.Context(), d, q, data)
	if err != nil || out.Path[1].Gap != "cardinality_conflict" {
		t.Fatal(out, err)
	}
	p.Path[1].Via = "A-B"
	if p.Valid() {
		t.Fatal("disconnected path accepted")
	}
	p.Path[1].Via = "unknown"
	if p.Valid() {
		t.Fatal("unknown direction accepted")
	}
}

func TestCompositeKeyAndPathValidation(t *testing.T) {
	d, q, data := fixture()
	d.Identity = []string{"site", "id"}
	q.Key = pair("A", "C")
	if _, err := q.Subject(d); err == nil {
		t.Fatal("both identity forms accepted")
	}
	q.Object = ""
	for _, bad := range [][]model.KeyPart{pair("", "C"), pair("A", ""), pair("A", "C")[:1]} {
		q.Key = bad
		if _, err := q.Subject(d); err == nil {
			t.Fatal(bad)
		}
	}
	q.Key = pair("A", "C")
	p := Plan{Roles: []string{"finish"}, Steps: []Step{{ID: "count", Op: "distinct"}}, EntityKeys: d.Identity}
	first := row("same", "g", "1")
	first.Entity = ""
	first.Key = q.Key
	first.EntityKey = pair("X", "42")
	next := first
	next.EntityKey = pair("Y", "42")
	data.Rows = []Row{first, next}
	out, err := p.Run(t.Context(), d, q, data)
	if err != nil || out.Results[0].Value.RatString() != "2" {
		t.Fatal(out, err)
	}
	p.EntityKeys = []string{"site", "site"}
	if p.Valid() {
		t.Fatal("repeated identity field accepted")
	}
	p.EntityKeys = nil
	p.Steps = []Step{{ID: "links", Op: "relations"}}
	p.Path = []Hop{hop("group", "B", "group-B")}
	p.Path[0].Keys = []string{"id", "id"}
	if p.Valid() {
		t.Fatal("repeated target field accepted")
	}
}

func TestPathRevisitRequiresSameIdentity(t *testing.T) {
	d, _, _ := fixture()
	d.Identity = []string{"site", "id"}
	p := Plan{Roles: []string{"finish"}, Path: []Hop{hop("group", "B", "group-B"), hop("B", "group", "B-group")}, Steps: []Step{{ID: "links", Op: "relations"}}}
	p.Path[1].Keys = []string{"id", "site"}
	if p.AcceptsRoot(d) {
		t.Fatal("changed key order accepted")
	}
	p.Path[1].Keys = []string{"site", "id"}
	if !p.Valid() || !p.AcceptsRoot(d) {
		t.Fatal("consistent identity refused")
	}
}

func TestSingleRelationHonorsRootKeys(t *testing.T) {
	d, q, data := fixture()
	d.Identity = []string{"site", "id"}
	q.Object, q.Key = "", pair("01", "G")
	root := ref("group", "G")
	root.Key = q.Key
	rel := hop("group", "item", "group-item").Relation
	p := Plan{Roles: []string{"finish"}, Relation: &rel, Steps: []Step{{ID: "links", Op: "relations"}}}
	valid := edge("group-item", root, ref("item", "A"))
	wrong := valid
	wrong.Subject.Key = []model.KeyPart{q.Key[1], q.Key[0]}
	wrong.Available = time.UnixMicro(21)
	data.Links = []observation.Link{valid, wrong}
	for _, cut := range []int64{20, 21, 20} {
		q.Cutoff = instant(cut)
		got, err := p.Run(t.Context(), d, q, data)
		if cut == 21 {
			if err == nil {
				t.Fatal("reordered root keys silently dropped")
			}
		} else if err != nil || len(got.Relations.Links) != 1 {
			t.Fatal(got, err)
		}
	}
}

func TestAnalysisEntityIdentity(t *testing.T) {
	d, q, data := fixture()
	p := Plan{Roles: []string{"finish"}, Steps: []Step{{ID: "count", Op: "distinct"}}}
	a := row("1", "g", "1")
	a.Entity = "01"
	b := row("2", "g", "1")
	b.Entity = "1"
	data.Rows = []Row{a, b}
	if got, err := p.Run(t.Context(), d, q, data); err != nil || got.Results[0].Value.RatString() != "2" {
		t.Fatal(got, err)
	}
	for _, id := range []string{" ", " 01", "01 "} {
		data.Rows[1].Entity = id
		if _, err := p.Run(t.Context(), d, q, data); err == nil {
			t.Errorf("accepted entity %q", id)
		}
	}
	data.Rows[1] = b
	data.Rows[1].Key = []model.KeyPart{}
	if _, err := p.Run(t.Context(), d, q, data); err == nil {
		t.Error("accepted unexpected object_key")
	}
}

func TestSingleSelfRelationChecksBothKeys(t *testing.T) {
	d, q, data := fixture()
	rel := semantic.Relation{
		Forward: semantic.Direction{Namespace: "P", TypeCode: "group", Name: "parent"},
		Inverse: semantic.Direction{Namespace: "P", TypeCode: "group", Name: "child"},
	}
	p := Plan{Roles: []string{"finish"}, Relation: &rel, Steps: []Step{{ID: "links", Op: "relations"}}}
	link := edge("parent", ref("group", "G"), ref("group", "other"))
	data.Links = []observation.Link{link}
	if _, err := p.Run(t.Context(), d, q, data); err != nil {
		t.Fatal(err)
	}
	link.Target.Key[0].Name = "not_id"
	if _, err := p.Run(t.Context(), d, q, data); err == nil {
		t.Error("self-link accepted a different target identity")
	}
	rel.Forward.TypeCode = "unrelated"
	if p.AcceptsRoot(d) {
		t.Error("unrelated root accepted")
	}
}

func TestBrokenPathStillChecksVisibleSuffix(t *testing.T) {
	d, q, _ := fixture()
	p, data := scopedFixture()
	bc := data.Links[1]
	wrong := bc.Clone()
	wrong.Subject.Key[0].Name = "other"
	wrong.Available = time.UnixMicro(21)
	data.Links = []observation.Link{wrong}
	for _, cut := range []int64{20, 21, 20} {
		q.Cutoff = instant(cut)
		got, err := p.Run(t.Context(), d, q, data)
		if cut == 21 {
			if err == nil {
				t.Error("unreachable visible key error ignored")
			}
			continue
		}
		if err != nil || len(got.Path) != 1 || got.Path[0].Gap != "missing_link" || !got.Results[1].Skipped || got.Results[2].Value.RatString() != "3" {
			t.Fatal(err, got)
		}
	}
	conflict := bc.Clone()
	conflict.Evidence = "different"
	latest := bc.Clone()
	latest.Revision = 2
	unknown := bc.Clone()
	unknown.Available = time.Time{}
	for _, rows := range [][]observation.Link{{latest, bc, conflict}, {unknown}} {
		data.Links = rows
		if _, err := p.Run(t.Context(), d, q, data); err == nil {
			t.Error("invalid history ignored after path gap")
		}
	}
}

func TestVisibleOldEndpointMustMatchDeclaration(t *testing.T) {
	d, q, _ := fixture()
	p, data := scopedFixture()
	older := data.Links[0].Clone()
	older.Target.TypeCode = "unrelated"
	data.Links[0].Revision = 2
	data.Links = append(data.Links, older)
	if _, err := p.Run(t.Context(), d, q, data); err == nil {
		t.Error("foreign historical endpoint silently accepted")
	}
	p.Relation = &p.Path[0].Relation
	p.Path = nil
	data.Links = []observation.Link{data.Links[0], older}
	if _, err := p.Run(t.Context(), d, q, data); err == nil {
		t.Error("single hop accepted foreign historical endpoint")
	}
}
