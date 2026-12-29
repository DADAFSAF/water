//go:build integration

package integration

import (
	"context"
	"errors"
	"strconv"
	"sync/atomic"
	"testing"

	"github.com/DADAFSAF/water/internal/catalog"
	"github.com/DADAFSAF/water/internal/source"
	"github.com/DADAFSAF/water/internal/source/registry"
	"github.com/DADAFSAF/water/internal/storage/postgres"
	"github.com/DADAFSAF/water/internal/transport"
)

// FakeSource is installed only by these tests. It has no production adapter config.
type FakeSource struct{ calls atomic.Int32 }

// Read serves a fixed event pair and a separate single-record elapsed fixture.
func (f *FakeSource) Read(_ context.Context, q source.Query) (source.Page, error) {
	f.calls.Add(1)
	id, next, at, rev := "001", "next", int64(0), 1
	if q.Cursor == "next" {
		id, next, at, rev = "002", "", 1, 2
	}
	if q.ObjectID == "x" {
		id, next, at = "fixture-end", "", 121000000
	}
	return source.Page{ObjectID: q.ObjectID, Existence: "present", Items: []source.Record{{ID: id, ObjectID: q.ObjectID, Occurred: &at, Available: &at, Revision: rev}}, Next: next, Coverage: source.Coverage{Complete: new(true)}}, nil
}

// ReadSnapshot exposes the sample only at its inclusive visibility cut.
func (f *FakeSource) ReadSnapshot(_ context.Context, q source.SnapshotQuery) (source.Snapshot, error) {
	f.calls.Add(1)
	s := source.Snapshot{ObjectID: q.ObjectID, History: true}
	if q.AsOfUS >= 36180000000 {
		s.Observation = &source.SnapshotObservation{ID: "001", Revision: 1, State: "up", Observed: new(int64(36000000000)), Available: new(int64(36180000000))}
	}
	return s, nil
}

// Aggregate returns independent totals, including an unknown-only interval.
func (f *FakeSource) Aggregate(_ context.Context, q source.AggregateQuery) (source.AggregatePage, error) {
	f.calls.Add(1)
	p := source.AggregatePage{Coverage: source.Coverage{Complete: new(true)}}
	if m := q.Filters["module_id"]; m != "" {
		p.Groups = []source.AggregateGroup{{Count: new(map[string]int64{"1": 60, "2": 40}[m])}}
		return p, nil
	}
	s := &source.Statistics{Known: new(int64(80)), Unknown: new(int64(20)), Failed: new(int64(10)), FailureRate: new("0.125")}
	total := int64(100)
	if q.StartUS == 2 {
		total = 20
		s.Known = new(int64)
		s.Failed = new(int64)
		s.FailureRate = nil
	}
	p.Groups = []source.AggregateGroup{{Count: &total, Statistics: s}}
	return p, nil
}

func (f *FakeSource) adapter(mode string) registry.Adapter {
	a := registry.Adapter{Name: "fake"}
	if mode == "all" || mode == "observations" {
		a.Observation = func(string, catalog.SourceBinding) (source.ObservationReader, error) { return f, nil }
	}
	if mode == "all" || mode == "snapshot" {
		a.Snapshot = func(string, catalog.SourceBinding, bool) (source.SnapshotReader, error) { return f, nil }
	}
	if mode == "all" || mode == "aggregate" {
		a.Aggregate = func(string, catalog.SourceBinding) (source.AggregateReader, error) { return f, nil }
	}
	return a
}

type contractStore struct{ transport.BindingStore }

const fixturePub = "11111111-1111-4111-8111-111111111111"

// ReadSourceBinding checks the exact publication before resolving a test binding.
func (contractStore) ReadSourceBinding(_ context.Context, p, pub, name string) (catalog.PublishedSourceBinding, error) {
	if p != "P" || pub != fixturePub || name != "events" {
		return catalog.PublishedSourceBinding{}, errors.New("wrong binding")
	}
	return catalog.PublishedSourceBinding{ID: "binding-1", Digest: "digest-1", SourceBinding: catalog.SourceBinding{Adapter: "fake", Dataset: name, SourceRef: "fixture", Version: "v1"}}, nil
}

func TestSourceOperationMatrix(t *testing.T) {
	for _, mode := range []string{"all", "observations", "snapshot", "aggregate"} {
		t.Run(mode, func(t *testing.T) {
			f := new(FakeSource)
			reg, err := registry.New(f.adapter(mode))
			requireDirectorySQL(t, err)
			d := transport.Directory{Bindings: contractStore{}, Sources: reg}
			h := adapterHTTP(d, postgres.Store{})
			const base = contractRoot + "publications/" + fixturePub + "/"
			rows := h.call(t, adapterToken, "POST", base+"source-capabilities", map[string]any{"datasets": []string{"events"}}, 200)
			ops := contractOperations(t, rows, "events")
			if f.calls.Load() != 0 {
				t.Fatal("metadata invoked a reader")
			}
			for _, tc := range []struct {
				op, path string
				input    map[string]any
			}{
				{"observations", "observations", map[string]any{"object_id": "0001", "start_us": 0, "end_us": 10, "as_of_us": 5, "limit": 1}},
				{"snapshot", "snapshots", map[string]any{"object_id": "0001", "at_us": 36060000000, "as_of_us": 36180000000}},
				{"aggregate", "counts", map[string]any{"start_us": 0, "end_us": 10, "as_of_us": 5}},
			} {
				allowed := mode == "all" || mode == tc.op
				code, status, reads := tc.op+"_unsupported", 422, int32(0)
				if allowed {
					code, status, reads = "supported", 200, 1
				}
				row := ops[tc.op].(map[string]any)
				if row["supported"] != allowed || row["code"] != code {
					t.Fatal(tc.op, row)
				}
				before := f.calls.Load()
				v := h.call(t, adapterToken, "POST", base+tc.path+"/events", tc.input, status)
				if f.calls.Load()-before != reads {
					t.Fatal(tc.op, v)
				}
				if allowed {
					checkSourceResponse(t, v, tc.op)
				} else if v["code"] != code {
					t.Fatal("operation and metadata disagree", tc.op, v)
				}
			}
		})
	}
}

func checkSourceResponse(t *testing.T, v map[string]any, op string) {
	t.Helper()
	if v["binding_id"] != "binding-1" || v["binding_digest"] != "digest-1" || v["publication_id"] != fixturePub {
		t.Fatal(v)
	}
	switch op {
	case "aggregate":
		if v["count"] != float64(100) || v["statistics"].(map[string]any)["failure_rate"] != "0.125" {
			t.Fatal(v)
		}
	case "snapshot":
		if v["observation"].(map[string]any)["record_id"] != "001" {
			t.Fatal(v)
		}
	case "observations":
		if v["page"].(map[string]any)["items"].([]any)[0].(map[string]any)["record_id"] != "001" {
			t.Fatal(v)
		}
	}
}

func matchesRecord(r source.Record, i int) bool {
	return r.ObjectID == "0001" && r.ID == []string{"001", "002"}[i] && r.Revision == i+1 && r.Occurred != nil && *r.Occurred == int64(i) && r.Available != nil && *r.Available == int64(i)
}

func observationContract(t *testing.T, r source.ObservationReader, unknown bool) {
	t.Helper()
	q := source.Query{ObjectID: "0001", StartUS: 0, EndUS: 10, AsOfUS: 5, Limit: 1}
	for i := range 2 {
		p, err := r.Read(t.Context(), q)
		requireDirectorySQL(t, err)
		if len(p.Items) != 1 || !matchesRecord(p.Items[0], i) || (p.Next != "") != (i == 0) {
			t.Fatal(i, p)
		}
		if p.Coverage.Complete == nil || *p.Coverage.Complete == unknown || unknown && p.Coverage.Reason != "index_window_coverage_unverified" {
			t.Fatal(p.Coverage)
		}
		bad := p.Items[0]
		bad.ID = strconv.Itoa(i + 1)
		if matchesRecord(bad, i) {
			t.Fatal("lost leading zeros undetected")
		}
		q.Cursor = p.Next
	}
}

func snapshotContract(t *testing.T, r source.SnapshotReader) {
	t.Helper()
	q := source.SnapshotQuery{ObjectID: "0001", AtUS: new(int64(36060000000)), AsOfUS: 36120000000}
	early, err := r.ReadSnapshot(t.Context(), q)
	requireDirectorySQL(t, err)
	q.AsOfUS = 36180000000
	late, err := r.ReadSnapshot(t.Context(), q)
	requireDirectorySQL(t, err)
	if !matchesSnapshots(early, late) || matchesSnapshots(late, early) {
		t.Fatal(early, late)
	}
}

func matchesSnapshots(early, late source.Snapshot) bool {
	v := late.Observation
	return early.History && early.Observation == nil && late.History && v != nil &&
		v.ID == "001" && v.Revision == 1 && v.State == "up" && v.Observed != nil &&
		*v.Observed == 36000000000 && v.Available != nil && *v.Available == 36180000000
}

func matchesRate(s *source.Statistics) bool {
	if s == nil || s.Known == nil || s.Unknown == nil || s.Failed == nil || s.FailureRate == nil {
		return false
	}
	v, err := strconv.ParseFloat(*s.FailureRate, 64)
	return err == nil && *s.Known == 80 && *s.Unknown == 20 && *s.Failed == 10 && v == 0.125
}

func aggregateContract(t *testing.T, r source.AggregateReader) {
	t.Helper()
	q := source.AggregateQuery{Project: "P", StartUS: 0, EndUS: 3, AsOfUS: 5}
	for i, want := range []int64{60, 40} {
		q.Filters = map[string]string{"module_id": strconv.Itoa(i + 1)}
		p, err := r.Aggregate(t.Context(), q)
		requireDirectorySQL(t, err)
		if len(p.Groups) != 1 || *p.Groups[0].Count != want || p.Coverage.Complete == nil || !*p.Coverage.Complete {
			t.Fatal(i, p)
		}
	}
	q.Filters = nil
	p, err := r.Aggregate(t.Context(), q)
	requireDirectorySQL(t, err)
	if len(p.Groups) != 1 || *p.Groups[0].Count != 100 || !matchesRate(p.Groups[0].Statistics) {
		t.Fatal(p)
	}
	bad := *p.Groups[0].Statistics
	bad.FailureRate = new("0.10")
	if matchesRate(&bad) {
		t.Fatal("accepted total as denominator")
	}
	q.StartUS = 2
	p, err = r.Aggregate(t.Context(), q)
	requireDirectorySQL(t, err)
	if len(p.Groups) != 1 || *p.Groups[0].Count != 20 || *p.Groups[0].Statistics.Known != 0 || p.Groups[0].Statistics.FailureRate != nil {
		t.Fatal(p)
	}
}

func TestFixtureContracts(t *testing.T) {
	f := new(FakeSource)
	observationContract(t, f, false)
	snapshotContract(t, f)
	aggregateContract(t, f)
	if f.calls.Load() != 8 {
		t.Fatal(f.calls.Load())
	}
}
