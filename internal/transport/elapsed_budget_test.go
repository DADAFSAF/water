package transport

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/DADAFSAF/water/internal/budget"
	"github.com/DADAFSAF/water/internal/catalog"
	waterquery "github.com/DADAFSAF/water/internal/query"
	"github.com/DADAFSAF/water/internal/source"
)

type delayedBinding struct {
	BindingStore
	calls atomic.Int32
}

func (s *delayedBinding) ReadSourceBinding(ctx context.Context, _, _, dataset string) (catalog.PublishedSourceBinding, error) {
	s.calls.Add(1)
	if dataset == "end" {
		<-ctx.Done()
		return catalog.PublishedSourceBinding{}, ctx.Err()
	}
	return catalog.PublishedSourceBinding{ID: "start-binding", SourceBinding: catalog.SourceBinding{Dataset: "start"}}, nil
}

func TestElapsedBindingTimeoutPreservesOtherSide(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store := new(delayedBinding)
		d := Directory{Bindings: store}
		ctx, cancel := context.WithTimeout(t.Context(), budget.Query)
		defer cancel()
		var calls atomic.Int32
		load := func(side elapsedSide, _ catalog.SourceBinding) elapsedSide {
			calls.Add(1)
			side.Pages = 1
			side.Page = &source.Page{ObjectID: "object"}
			return side
		}
		read := func(dataset string) elapsedSide {
			return readElapsedSide(ctx, dataset, func(name string) (catalog.PublishedSourceBinding, error) {
				if ctx.Err() != nil {
					return catalog.PublishedSourceBinding{}, ctx.Err()
				}
				return d.Bindings.ReadSourceBinding(ctx, "demo", "pub", name)
			}, load)
		}
		start := time.Now()
		result := evaluateElapsed(catalog.ElapsedSpec{Start: "start", End: "end"}, source.Query{ObjectID: "object"}, read)
		if time.Since(start) != 50*time.Second || result.Reason != "incomplete_evidence" || result.Elapsed != nil || result.Value != nil {
			t.Fatal(result)
		}
		if result.Start.Binding != "start-binding" || result.Start.Page == nil || result.Start.Page.ObjectID != "object" || result.Start.Reason != "" || result.End.Reason != "source_timeout" {
			t.Fatal(result.Start, result.End)
		}
		after := read("start")
		if after.Reason != "source_timeout" || store.calls.Load() != 2 || calls.Load() != 1 {
			t.Fatalf("late side %+v, bindings %d, business reads %d", after, store.calls.Load(), calls.Load())
		}
	})
}

func TestElapsedReadClassificationAfterSharedDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), budget.Query)
		defer cancel()
		complete := true
		at := int64(1)
		page := &source.Page{
			ObjectID: "object", Existence: "present",
			Coverage: source.Coverage{Complete: &complete},
			Items:    []source.Record{{ID: "paid", Revision: 1, Occurred: &at, Available: &at}},
		}
		accepted := waterquery.ObservationPages{Page: page, Count: 1}
		// The start read has returned. The shared clock expires before the
		// caller classifies it, while the end read actually hits the deadline.
		<-ctx.Done()
		for _, tc := range []struct {
			err    error
			reason string
		}{
			{nil, ""},
			{context.DeadlineExceeded, "source_timeout"},
			{context.Canceled, "source_timeout"},
			{source.ErrElapsedConflict, "conflicting_revision"},
			{waterquery.ErrObservationPageDrift, "page_snapshot_changed"},
			{errors.New("source failed"), "source_failed"},
		} {
			side := elapsedReadResult(elapsedSide{Dataset: "start"}, accepted, tc.err, 1)
			if side.Reason != tc.reason || side.Page != page || side.Pages != 1 || (tc.err == nil && side.at != at) {
				t.Fatalf("read error %v: got %+v, want reason %q and accepted evidence", tc.err, side, tc.reason)
			}
		}
	})
}

type bindingCompletedAtDeadline struct{ BindingStore }

func (bindingCompletedAtDeadline) ReadSourceBinding(ctx context.Context, _, _, _ string) (catalog.PublishedSourceBinding, error) {
	<-ctx.Done()
	return catalog.PublishedSourceBinding{
		ID: "bound-id", Digest: "bound-digest",
		SourceBinding: catalog.SourceBinding{Adapter: "http", Dataset: "receipt", SourceRef: "mall", Version: "v1"},
	}, nil
}

func TestElapsedBindingEvidenceAtDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := Directory{Bindings: bindingCompletedAtDeadline{}}
		ctx, cancel := context.WithTimeout(t.Context(), budget.Query)
		defer cancel()
		side := readElapsedSide(ctx, "receipt", func(name string) (catalog.PublishedSourceBinding, error) {
			return d.Bindings.ReadSourceBinding(ctx, "demo", "pub", name)
		}, func(side elapsedSide, _ catalog.SourceBinding) elapsedSide {
			t.Fatal("source read started after the deadline")
			return side
		})
		if side.Dataset != "receipt" || side.Binding != "bound-id" || side.Digest != "bound-digest" ||
			side.Service != "mall" || side.Contract != "v1" || side.Reason != "source_timeout" || side.Page != nil || side.Pages != 0 {
			t.Fatalf("unexpected binding evidence at deadline: %+v", side)
		}
	})
}

type pgBindingAtDeadline struct{ BindingStore }

func TestInterruptedToolBindingEvidence(t *testing.T) {
	b, err := (catalog.HTTPBinding{Dataset: "end", Service: "audit", Path: "/mcp-tools/producer/events", Contract: "v1"}).SourceBinding()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	got := readElapsedSide(ctx, "end", func(string) (catalog.PublishedSourceBinding, error) {
		cancel()
		return catalog.PublishedSourceBinding{ID: "id", Digest: "digest", SourceBinding: b}, nil
	}, nil)
	if got.Adapter != "mcp" || got.Reason != "source_timeout" || got.Binding != "id" || got.Digest != "digest" || got.Page != nil {
		t.Fatal(got)
	}
}

func (pgBindingAtDeadline) ReadSourceBinding(ctx context.Context, _, _, dataset string) (catalog.PublishedSourceBinding, error) {
	<-ctx.Done()
	return catalog.PublishedSourceBinding{ID: "id", Digest: "digest", SourceBinding: catalog.SourceBinding{Dataset: dataset, Adapter: "postgres", SourceRef: "events", Version: "v1"}}, nil
}

func TestPGElapsedBudgetAfterBinding(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := Directory{Bindings: pgBindingAtDeadline{}}
		ctx, cancel := context.WithTimeout(t.Context(), budget.Query)
		defer cancel()
		got := readElapsedSide(ctx, "start", func(name string) (catalog.PublishedSourceBinding, error) {
			return d.Bindings.ReadSourceBinding(ctx, "demo", "pub", name)
		}, nil)
		if got.Reason != "source_timeout" || got.Adapter != "postgres" || got.Binding != "id" || got.Digest != "digest" || got.Service != "events" || got.Contract != "v1" || got.Page != nil {
			t.Fatal(got)
		}
	})
}

func TestElapsedBindingIntegrityBeforeRead(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want string
	}{
		{catalog.ErrBindingIntegrity, "binding_integrity_failed"},
		{nil, "binding_integrity_failed"},
		{catalog.ErrBindingNotFound, "binding_unavailable"},
		{context.DeadlineExceeded, "source_timeout"},
	} {
		side := readElapsedSide(t.Context(), "start", func(string) (catalog.PublishedSourceBinding, error) {
			return catalog.PublishedSourceBinding{ID: "other", SourceBinding: catalog.SourceBinding{Dataset: "end"}}, tc.err
		}, func(elapsedSide, catalog.SourceBinding) elapsedSide { t.Fatal("unexpected read"); return elapsedSide{} })
		if side.Reason != tc.want || side.Binding != "" || side.Page != nil {
			t.Fatal(tc, side)
		}
	}
}
