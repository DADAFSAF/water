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

func (s *delayedBinding) ReadHTTPBinding(ctx context.Context, _, _, dataset string) (catalog.PublishedHTTPBinding, error) {
	s.calls.Add(1)
	if dataset == "end" {
		<-ctx.Done()
		return catalog.PublishedHTTPBinding{}, ctx.Err()
	}
	return catalog.PublishedHTTPBinding{ID: "start-binding"}, nil
}

func TestElapsedBindingTimeoutPreservesOtherSide(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store := new(delayedBinding)
		d := Directory{Bindings: store}
		ctx, cancel := context.WithTimeout(t.Context(), budget.Query)
		defer cancel()
		var calls atomic.Int32
		load := func(side elapsedSide, _ catalog.HTTPBinding) elapsedSide {
			calls.Add(1)
			side.Pages = 1
			side.Page = &source.Page{ObjectID: "object"}
			return side
		}
		read := func(dataset string) elapsedSide {
			return d.readElapsedSide(ctx, "demo", "pub", dataset, source.Query{}, load)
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

func (bindingCompletedAtDeadline) ReadHTTPBinding(ctx context.Context, _, _, _ string) (catalog.PublishedHTTPBinding, error) {
	<-ctx.Done()
	return catalog.PublishedHTTPBinding{
		ID: "bound-id", Digest: "bound-digest",
		HTTPBinding: catalog.HTTPBinding{Service: "mall", Contract: "v1"},
	}, nil
}

func TestElapsedBindingEvidenceAtDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := Directory{Bindings: bindingCompletedAtDeadline{}}
		ctx, cancel := context.WithTimeout(t.Context(), budget.Query)
		defer cancel()
		side := d.readElapsedSide(ctx, "demo", "pub", "receipt", source.Query{}, func(side elapsedSide, _ catalog.HTTPBinding) elapsedSide {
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

func (pgBindingAtDeadline) ReadHTTPBinding(context.Context, string, string, string) (catalog.PublishedHTTPBinding, error) {
	return catalog.PublishedHTTPBinding{}, source.ErrObservationUnsupported
}

func (pgBindingAtDeadline) ReadDatasetBinding(ctx context.Context, _, _, _ string) (catalog.PublishedDatasetBinding, error) {
	<-ctx.Done()
	var b catalog.PublishedDatasetBinding
	b.ID, b.Digest, b.Source, b.Version = "id", "digest", "events", "v1"
	return b, nil
}

func TestPGElapsedBudgetAfterBinding(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := Directory{Bindings: pgBindingAtDeadline{}}
		ctx, cancel := context.WithTimeout(t.Context(), budget.Query)
		defer cancel()
		got := d.readElapsedSide(ctx, "demo", "pub", "start", source.Query{}, nil)
		if got.Reason != "source_timeout" || got.Adapter != "postgres" || got.Binding != "id" || got.Digest != "digest" || got.Service != "events" || got.Contract != "v1" || got.Page != nil {
			t.Fatal(got)
		}
	})
}
