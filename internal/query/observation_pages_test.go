package query

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/DADAFSAF/water/internal/source"
)

type pageReader func(context.Context, source.Query) (source.Page, error)

func (r pageReader) Read(ctx context.Context, q source.Query) (source.Page, error) { return r(ctx, q) }

func TestObservationPagesBoundAndPartialEvidence(t *testing.T) {
	complete := true
	first := source.Page{ObjectID: "a", Existence: "present", Coverage: source.Coverage{Complete: &complete},
		Snapshot: "fixed", Items: []source.Record{{ID: "one"}}, Next: "next"}
	for _, tc := range []struct {
		name         string
		limit        int
		successor    source.Page
		failure      error
		reads, pages int
		next         string
		want         error
	}{
		{"limit", 1, source.Page{}, nil, 1, 1, "next", nil},
		{"snapshot-change", 3, source.Page{ObjectID: "a", Existence: "present", Coverage: first.Coverage, Snapshot: "new"}, nil, 2, 1, "next", ErrObservationPageDrift},
		{"cursor-cycle", 3, source.Page{ObjectID: "a", Existence: "present", Coverage: first.Coverage, Snapshot: "fixed", Next: "next"}, nil, 2, 1, "next", ErrObservationPageDrift},
		{"timeout", 3, source.Page{}, context.DeadlineExceeded, 2, 1, "next", context.DeadlineExceeded},
		{"complete", 3, source.Page{ObjectID: "a", Existence: "present", Coverage: first.Coverage, Snapshot: "fixed", Items: []source.Record{{ID: "two"}}}, nil, 2, 2, "", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			q := source.Query{ObjectID: "a", StartUS: 1, EndUS: 4, AsOfUS: 5, Limit: 1}
			reader := pageReader(func(_ context.Context, got source.Query) (source.Page, error) {
				calls++
				expected := q
				if calls > 1 {
					expected.Cursor = "next"
				}
				if got != expected {
					t.Fatalf("scope changed: %+v", got)
				}
				if calls == 1 {
					return first, nil
				}
				return tc.successor, tc.failure
			})
			got, err := ReadObservationPages(t.Context(), reader, q, tc.limit)
			if !errors.Is(err, tc.want) || calls != tc.reads || got.Count != tc.pages ||
				got.Page == nil || got.Page.Next != tc.next || len(got.Page.Items) != tc.pages || got.Page.Items[0].ID != "one" {
				t.Errorf("pages=%+v, reads=%d, err=%v", got, calls, err)
			}
		})
	}
}

func TestCancelledReadDoesNotRequestNextPage(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	complete := true
	calls := 0
	reader := pageReader(func(context.Context, source.Query) (source.Page, error) {
		calls++
		cancel()
		return source.Page{Snapshot: "same", Next: "next", Coverage: source.Coverage{Complete: &complete}}, nil
	})
	pages, err := ReadObservationPages(ctx, reader, source.Query{}, 3)
	if !errors.Is(err, context.Canceled) || calls != 1 || pages.Count != 0 || pages.Page != nil {
		t.Fatal(calls, pages, err)
	}
	_, err = ReadObservationPages(ctx, reader, source.Query{}, 3)
	if !errors.Is(err, context.Canceled) || calls != 1 {
		t.Fatal(calls, err)
	}
}

func TestObservationProgressDrift(t *testing.T) {
	complete := true
	at, observed := int64(9), int64(5)
	page := source.Page{ObjectID: "A", Existence: "present", Snapshot: "S", SnapshotAsOf: &at, ObservedMax: &observed, Coverage: source.Coverage{Complete: &complete}, Next: "next"}
	for _, key := range []string{"at", "max", "missing", "same"} {
		reader := pageReader(func(_ context.Context, q source.Query) (source.Page, error) {
			p := page
			if q.Cursor != "" {
				p.Next = ""
				changed := int64(6)
				switch key {
				case "at":
					p.SnapshotAsOf = &changed
				case "max":
					p.ObservedMax = &changed
				case "missing":
					p.ObservedMax = nil
				case "same":
					other := observed
					p.ObservedMax = &other
				}
			}
			return p, nil
		})
		pages, err := ReadObservationPages(t.Context(), reader, source.Query{AsOfUS: at}, 3)
		if key == "same" {
			if err != nil || pages.Count != 2 {
				t.Fatal(key, pages, err)
			}
		} else if !errors.Is(err, ErrObservationPageDrift) || pages.Count != 1 || pages.Page.Next != "next" {
			t.Fatal(key, pages, err)
		}
	}
}

func TestElapsedCoverageAcrossPages(t *testing.T) {
	yes, no := true, false
	for _, tc := range []struct {
		name          string
		first, second source.Coverage
		ok            bool
	}{
		{"empty then omitted", source.Coverage{Complete: &yes, MissingPartitions: []string{}}, source.Coverage{Complete: &yes}, true},
		{"omitted then empty", source.Coverage{Complete: &yes}, source.Coverage{Complete: &yes, MissingPartitions: []string{}}, true},
		{"zero watermark then omitted", source.Coverage{Complete: &yes, WatermarkUS: new(int64)}, source.Coverage{Complete: &yes}, false},
		{"changed reason", source.Coverage{Complete: &yes}, source.Coverage{Complete: &yes, Reason: "different"}, false},
		{"lost partition", source.Coverage{Complete: &yes}, source.Coverage{Complete: &no, Reason: "partial", MissingPartitions: []string{"p"}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reader := pageReader(func(_ context.Context, q source.Query) (source.Page, error) {
				p := source.Page{Snapshot: "S", Coverage: tc.first, Next: "next"}
				if q.Cursor != "" {
					p.Coverage = tc.second
					p.Next = ""
				}
				return p, nil
			})
			got, err := ReadObservationPages(t.Context(), reader, source.Query{}, 3)
			if tc.ok {
				if err != nil || got.Count != 2 || got.Page.Next != "" {
					t.Fatal(got, err)
				}
			} else if !errors.Is(err, ErrObservationPageDrift) || got.Count != 1 || got.Page.Next != "next" {
				t.Fatal(got, err)
			}
		})
	}
}

func TestElapsedLateSuccessfulPage(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		complete := true
		for _, late := range []int{1, 2, 3} {
			ctx, cancel := context.WithTimeout(t.Context(), 50*time.Second)
			calls := 0
			reader := pageReader(func(ctx context.Context, q source.Query) (source.Page, error) {
				calls++
				p := source.Page{ObjectID: "id", Existence: "present", Snapshot: "fixed", Coverage: source.Coverage{Complete: &complete}, Items: []source.Record{{ID: "event", Revision: calls}}}
				if calls == late {
					<-ctx.Done()
				} else {
					p.Next = q.Cursor + "x"
				}
				return p, nil
			})
			got, err := ReadObservationPages(ctx, reader, source.Query{}, 3)
			cancel()
			if !errors.Is(err, context.DeadlineExceeded) || calls != late || got.Count != late-1 {
				t.Fatal(late, calls, got, err)
			}
			if late == 1 && got.Page != nil || late > 1 && (got.Page == nil || len(got.Page.Items) != late-1 || got.Page.Next == "") {
				t.Fatal(late, got)
			}
			calls = 0
			recovered, err := ReadObservationPages(t.Context(), pageReader(func(context.Context, source.Query) (source.Page, error) {
				calls++
				return source.Page{ObjectID: "id", Snapshot: "fresh", Coverage: source.Coverage{Complete: &complete}}, nil
			}), source.Query{}, 3)
			if err != nil || calls != 1 || recovered.Count != 1 || recovered.Page.Snapshot != "fresh" {
				t.Fatal(recovered, err)
			}
		}
	})
}
