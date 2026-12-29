package transport

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"
	_ "time/tzdata"

	"github.com/DADAFSAF/water/internal/budget"
	"github.com/DADAFSAF/water/internal/catalog"
	queryplan "github.com/DADAFSAF/water/internal/query"
	"github.com/DADAFSAF/water/internal/source"
	"github.com/DADAFSAF/water/internal/source/registry"
)

const currentCountPattern = "POST /v1/projects/{project}/definitions/{definition}/counts/{dataset}"
const boundCountPattern = "POST /v1/projects/{project}/publications/{publication}/counts/{dataset}"

type countWindow struct {
	Start  optionalMicros `json:"start_us"`
	End    optionalMicros `json:"end_us"`
	Cutoff optionalMicros `json:"as_of_us"`
	Day    queryLabel     `json:"day"`
	Zone   queryLabel     `json:"time_zone"`
}

func (w countWindow) resolve(project string, started time.Time) (source.AggregateQuery, error) {
	q := source.AggregateQuery{Project: project, AsOfUS: started.UnixMicro(), QueriedAtUS: started.UnixMicro()}
	if w.Cutoff.value != nil {
		q.AsOfUS = *w.Cutoff.value
	}
	if w.Day == "" {
		if w.Zone != "" || w.Start.value == nil || w.End.value == nil || w.Cutoff.value == nil || *w.Start.value >= *w.End.value {
			return q, errors.New("invalid explicit count window")
		}
		q.StartUS, q.EndUS = *w.Start.value, *w.End.value
		return q, nil
	}
	if w.Start.value != nil || w.End.value != nil || w.Zone == "" || w.Zone == "Local" || len(w.Zone) > 128 {
		return q, errors.New("invalid business date query")
	}
	zone, err := time.LoadLocation(string(w.Zone))
	if err != nil {
		return q, err
	}
	period, err := queryplan.BusinessWindow(string(w.Day), zone, started)
	if err != nil {
		return q, err
	}
	q.StartUS, q.EndUS, _ = period.Bounds()
	return q, nil
}

const currentCountDetailsPattern = currentCountPattern + "/details"

type countReadRequest struct {
	RequireComplete   queryOption[*bool] `json:"require_complete"`
	StructureAtUS     optionalMicros     `json:"structure_at_us"`
	AssignmentAtEvent queryOption[bool]  `json:"assignment_at_event"`
	countWindow
	GroupBy     queryLabel                      `json:"group_by"`
	Slice       queryOption[map[string]*string] `json:"slice"`
	Module      queryLabel                      `json:"module_id"`
	Endpoint    queryLabel                      `json:"endpoint_id"`
	Outcome     queryLabel                      `json:"outcome"`
	MinDuration optionalMicros                  `json:"min_duration_us"`
	Page        queryOption[*int]               `json:"page"`
	PageSize    queryOption[*int]               `json:"page_size"`
}

func (d Directory) readBoundCount(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	var input countReadRequest
	target := targetFor(r)
	details := r.Pattern == currentCountDetailsPattern
	if !target.valid() || !catalog.ValidDataset(r.PathValue("dataset")) || !decode(w, r, &input) || !input.valid(details) {
		fail(w, r, "invalid count query", 400)
		return
	}
	if !input.validAssignment() {
		fail(w, r, "choose one attribution clock with as_of_us", 400)
		return
	}
	if r.Pattern != trendPattern && (input.GroupBy != "" || input.Slice.value != nil) {
		fail(w, r, "dimensions require trend", 400)
		return
	}
	if input.RequireComplete.value != nil && (details || r.Pattern == trendPattern) {
		fail(w, r, "require_complete is only valid for count summaries", 400)
		return
	}
	if r.Pattern == trendPattern && input.Day == "" {
		fail(w, r, "trend requires a business day", 400)
		return
	}
	if target.definition != "" && input.Cutoff.value == nil {
		cutoff := started.UnixMicro()
		input.Cutoff.value = &cutoff
	}
	q, err := input.resolve(target.project, started)
	if err != nil {
		fail(w, r, "invalid count query", 400)
		return
	}
	q.StructureAtUS = input.StructureAtUS.value
	q.AssignmentAtEvent = input.AssignmentAtEvent.value
	q.Filters = input.filters()
	q.RequireComplete = input.RequireComplete.value != nil && *input.RequireComplete.value
	ctx, cancel := context.WithTimeout(r.Context(), budget.Query)
	defer cancel()
	if d.matchDirectory(ctx, w, r, q.Filters) {
		if pub, ok := d.pinRead(ctx, w, r, target, started); ok {
			d.count(ctx, w, r, pub, q, input)
		}
	}
}

func (i countReadRequest) validAssignment() bool {
	if i.StructureAtUS.value == nil && !i.AssignmentAtEvent.value {
		return true
	}
	return i.Cutoff.value != nil && (i.StructureAtUS.value == nil || !i.AssignmentAtEvent.value)
}

func (i countReadRequest) valid(details bool) bool {
	if i.MinDuration.value != nil && (i.Module == "" || i.Endpoint == "" || *i.MinDuration.value < 0) {
		return false
	}
	if i.Outcome != "" && i.Outcome != "failed" && i.Outcome != "succeeded" && i.Outcome != "unknown" {
		return false
	}
	if !details {
		return i.Page.value == nil && i.PageSize.value == nil
	}
	return i.Page.value != nil && *i.Page.value >= 1 && *i.Page.value <= 1000000 && i.PageSize.value != nil && *i.PageSize.value >= 1 && *i.PageSize.value <= 200
}

func (i countReadRequest) filters() map[string]string {
	filters := make(map[string]string, 4)
	for k, v := range map[string]string{"module_id": string(i.Module), "endpoint_id": string(i.Endpoint), "outcome": string(i.Outcome)} {
		if v != "" {
			filters[k] = v
		}
	}
	if i.MinDuration.value != nil {
		filters["min_duration_us"] = strconv.FormatInt(*i.MinDuration.value, 10)
	}
	return filters
}

func (d Directory) count(ctx context.Context, w http.ResponseWriter, r *http.Request, pub string, q source.AggregateQuery, input countReadRequest) {
	dataset := r.PathValue("dataset")
	binding, err := d.publishedSource(ctx, q.Project, pub, dataset)
	if queryBindingFailure(ctx, w, r, err) {
		return
	}
	reader, err := d.Sources.Aggregate(q.Project, binding.SourceBinding)
	if errors.Is(err, registry.ErrAggregateUnsupported) {
		unsupportedOperation(w, r, err)
		return
	}
	if queryBindingFailure(ctx, w, r, err) {
		return
	}
	if r.Pattern == trendPattern {
		zone, _ := time.LoadLocation(string(input.Zone))
		deliverTrend(ctx, w, r, reader, q, trendContext{pub, zone, string(input.GroupBy), input.Slice.value})
		return
	}
	details, hasDetails := reader.(source.StatisticsDetailReader)
	if input.Page.value != nil {
		readStatisticsDetails(ctx, w, r, details, detailRead{publication: pub, dataset: dataset, query: q, page: *input.Page.value, size: *input.PageSize.value})
		return
	}
	page, err := reader.Aggregate(ctx, q)
	switch {
	case ctx.Err() != nil || errors.Is(err, context.DeadlineExceeded):
		fail(w, r, "aggregate source timeout", 504)
	case fieldFailure(w, r, err):
		return
	case errors.Is(err, source.ErrAssignmentConflict):
		fail(w, r, source.ErrAssignmentConflict.Error(), 422)
	case errors.Is(err, source.ErrAggregateFilterUnsupported):
		fail(w, r, "invalid or unsupported aggregate filter", 422)
	case err != nil || len(page.Groups) != 1 || page.Groups[0].Count == nil:
		fail(w, r, "aggregate source failed", 502)
	default:
		writeRun(w, 200, struct {
			Assignment  *source.AssignmentSummary `json:"assignment,omitempty"`
			Publication string                    `json:"publication_id"`
			Binding     string                    `json:"binding_id"`
			Digest      string                    `json:"binding_digest"`
			Dataset     string                    `json:"dataset"`
			QueriedAt   int64                     `json:"queried_at_us"`
			Start       int64                     `json:"start_us"`
			End         int64                     `json:"end_us"`
			AsOf        int64                     `json:"as_of_us"`
			Statistics  *source.Statistics        `json:"statistics,omitempty"`
			Count       int64                     `json:"count"`
			Coverage    source.Coverage           `json:"coverage"`
			Details     bool                      `json:"details_supported,omitempty"`
		}{page.Assignment, pub, binding.ID, binding.Digest, dataset, q.QueriedAtUS, q.StartUS, q.EndUS, q.AsOfUS, page.Groups[0].Statistics, *page.Groups[0].Count, page.Coverage, hasDetails && details.SupportsDetails()})
	}
}
