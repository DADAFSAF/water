package query

import (
	"context"
	"errors"
	"testing"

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
	if !errors.Is(err, context.Canceled) || calls != 1 || pages.Count != 1 {
		t.Fatal(calls, pages, err)
	}
	_, err = ReadObservationPages(ctx, reader, source.Query{}, 3)
	if !errors.Is(err, context.Canceled) || calls != 1 {
		t.Fatal(calls, err)
	}
}
