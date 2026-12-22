package source

import "testing"

func TestPageLimitAndCoverageAreIndependent(t *testing.T) {
	q := Query{ObjectID: "R", StartUS: 0, EndUS: 10, AsOfUS: 10, Limit: 1}
	complete := true
	page := Page{ObjectID: "R", Existence: "unknown", Items: []Record{}, Coverage: Coverage{Complete: &complete}}
	if err := page.Validate(q, false); err != nil {
		t.Fatal(err)
	}
	start := int64(0)
	page.Items = append(page.Items, Record{ID: "event", ObjectID: "R", Revision: 1, Occurred: &start, Available: &start})
	page.Next = "more"
	if err := page.Validate(q, false); err != nil {
		t.Fatal(err)
	}
	q.Cursor = "more"
	if page.Validate(q, false) == nil {
		t.Fatal("accepted a stalled cursor")
	}
	q.Cursor = ""
	complete = false
	if page.Validate(q, false) == nil {
		t.Fatal("accepted incomplete coverage without a reason")
	}
	page.Coverage.Reason = "source gap"
	if err := page.Validate(q, false); err != nil {
		t.Fatal(err)
	}
	page.Items = append(page.Items, page.Items[0])
	if page.Validate(q, false) == nil {
		t.Fatal("accepted more than the requested limit")
	}
}

func TestMissingPartitionCannotProveAbsence(t *testing.T) {
	complete := true
	p := Page{ObjectID: "X", Existence: "absent", Items: []Record{}, Coverage: Coverage{Complete: &complete, MissingPartitions: []string{"p"}}}
	if err := p.Validate(Query{ObjectID: "X", EndUS: 10, AsOfUS: 10, Limit: 1}, true); err == nil {
		t.Fatal("accepted absence despite missing partition")
	}
}
