package query

import (
	"context"
	"errors"
	"reflect"

	"github.com/DADAFSAF/water/internal/source"
)

// ErrObservationPageDrift means a follow-up page is not part of the same read.
var ErrObservationPageDrift = errors.New("observation page changed scope, coverage, or snapshot")

// ObservationPages keeps the accepted evidence, including a partially read snapshot.
type ObservationPages struct {
	Page  *source.Page
	Count int
}

// ReadObservationPages follows a bounded number of cursors only within the
// snapshot declared by the first page. A legacy page without a snapshot is
// still readable, but its cursor cannot be followed for elapsed computation.
func ReadObservationPages(ctx context.Context, reader source.ObservationReader, q source.Query, maxPages int) (ObservationPages, error) {
	first, err := readPage(ctx, reader, q)
	if err != nil {
		return ObservationPages{}, err
	}
	result := ObservationPages{Page: &first, Count: 1}
	if first.Snapshot == "" || first.Coverage.Complete == nil || !*first.Coverage.Complete {
		return result, nil
	}
	cursors := make(map[string]bool)
	for result.Count < maxPages && first.Next != "" {
		if cursors[first.Next] {
			return result, ErrObservationPageDrift
		}
		q.Cursor = first.Next
		cursors[q.Cursor] = true
		next, err := readPage(ctx, reader, q)
		if err != nil {
			return result, err
		}
		if !sameRead(first, next) || cursors[next.Next] {
			return result, ErrObservationPageDrift
		}
		first.Items = append(first.Items, next.Items...)
		first.Next = next.Next
		result.Count++
	}
	return result, nil
}

func readPage(ctx context.Context, reader source.ObservationReader, q source.Query) (source.Page, error) {
	if err := ctx.Err(); err != nil {
		return source.Page{}, err
	}
	page, err := reader.Read(ctx, q)
	// A reader may finish decoding after cancellation. Accept the page only
	// while the shared budget is live, before merging it with earlier pages.
	if cause := ctx.Err(); cause != nil {
		return source.Page{}, cause
	}
	return page, err
}

func sameRead(first, next source.Page) bool {
	// Complete pages allow either an omitted partition list or an empty
	// array. Normalize the local copies only, retaining the original evidence.
	if len(first.Coverage.MissingPartitions) == 0 && len(next.Coverage.MissingPartitions) == 0 {
		first.Coverage.MissingPartitions, next.Coverage.MissingPartitions = nil, nil
	}
	return first.ObjectID == next.ObjectID && first.Existence == next.Existence &&
		first.Snapshot == next.Snapshot &&
		reflect.DeepEqual(first.SnapshotAsOf, next.SnapshotAsOf) &&
		reflect.DeepEqual(first.ObservedMax, next.ObservedMax) &&
		next.Coverage.Complete != nil && *next.Coverage.Complete &&
		reflect.DeepEqual(first.Coverage, next.Coverage)
}
