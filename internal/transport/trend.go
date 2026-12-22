package transport

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/DADAFSAF/water/internal/source"
	pg "github.com/DADAFSAF/water/internal/source/postgres"
)

const trendPattern = currentCountPattern + "/trend"

type trendContext struct {
	publication string
	zone        *time.Location
	group       string
	slice       map[string]*string
}

func deliverTrend(ctx context.Context, w http.ResponseWriter, r *http.Request, reader source.AggregateReader, q source.AggregateQuery, scope trendContext) {
	result, err := pg.ReadTrend(ctx, reader, q, scope.publication, scope.zone, pg.Breakdown{GroupBy: scope.group, Slice: scope.slice})
	switch {
	case ctx.Err() != nil || errors.Is(err, context.DeadlineExceeded):
		fail(w, r, "trend source timeout", 504)
	case errors.Is(err, pg.ErrTrendCalendar):
		fail(w, r, pg.ErrTrendCalendar.Error(), 400)
	case fieldFailure(w, r, err):
		return
	case errors.Is(err, source.ErrAssignmentConflict):
		fail(w, r, err.Error(), 422)
	case errors.Is(err, source.ErrAggregateFilterUnsupported):
		fail(w, r, "unsupported trend filter", 422)
	case err != nil:
		fail(w, r, "trend source failed", 502)
	default:
		writeRun(w, 200, result)
	}
}
