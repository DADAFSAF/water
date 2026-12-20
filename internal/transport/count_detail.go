package transport

import (
	"context"
	"errors"
	"net/http"

	"github.com/DADAFSAF/water/internal/source"
)

type detailRead struct {
	publication, dataset string
	query                source.AggregateQuery
	page, size           int
}

func readStatisticsDetails(ctx context.Context, w http.ResponseWriter, r *http.Request, reader source.StatisticsDetailReader, read detailRead) {
	if reader == nil || !reader.SupportsDetails() {
		fail(w, r, source.ErrStatisticsDetailsUnsupported.Error(), 422)
		return
	}
	page, err := reader.StatisticsDetails(ctx, read.query, read.page, read.size)
	switch {
	case ctx.Err() != nil || errors.Is(err, context.DeadlineExceeded):
		fail(w, r, "statistics detail source timeout", 504)
	case fieldFailure(w, r, err):
		return
	case errors.Is(err, source.ErrAggregateFilterUnsupported):
		fail(w, r, "invalid or unsupported aggregate filter", 422)
	case err != nil:
		fail(w, r, "statistics detail source failed", 502)
	default:
		q := read.query
		window := observationWindow{AsOf: q.AsOfUS, QueriedAt: q.QueriedAtUS, Start: q.StartUS, End: q.EndUS}
		writeRun(w, 200, struct {
			StructureAtUS     *int64 `json:"structure_at_us,omitempty"`
			AssignmentAtEvent bool   `json:"assignment_at_event,omitempty"`
			observationWindow
			Publication string `json:"publication_id"`
			Dataset     string `json:"dataset"`
			Page        int    `json:"page"`
			source.StatisticsDetailPage
		}{q.StructureAtUS, q.AssignmentAtEvent, window, read.publication, read.dataset, read.page, page})
	}
}
