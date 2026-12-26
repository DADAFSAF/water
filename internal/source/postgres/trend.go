package postgres

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/DADAFSAF/water/internal/core/analysis"
	"github.com/DADAFSAF/water/internal/core/temporal"
	"github.com/DADAFSAF/water/internal/source"
)

// TrendPoint preserves the observed window, rule and optional source count.
type TrendPoint struct {
	HalfHours  []int64                   `json:"half_hour_counts,omitempty"`
	Assignment *source.AssignmentSummary `json:"assignment,omitempty"`
	Start      int64                     `json:"start_us"`
	End        int64                     `json:"end_us"`
	Version    string                    `json:"version"`
	Count      *int64                    `json:"count"`
	Coverage   source.Coverage           `json:"coverage"`
	Summary    bool                      `json:"summary_only"`
}

// Trend compares the selected day with the preceding local calendar day.
type Trend struct {
	Dimensions  []string      `json:"dimensions"`
	Groups      []ChangeGroup `json:"groups,omitempty"`
	GroupReason string        `json:"group_reason,omitempty"`
	Publication string        `json:"publication_id"`
	Zone        string        `json:"time_zone"`
	AsOf        int64         `json:"as_of_us"`
	Previous    TrendPoint    `json:"previous"`
	Current     TrendPoint    `json:"current"`
	Reason      string        `json:"reason,omitempty"`
	Delta       *int64        `json:"delta,omitempty"`
	Change      *string       `json:"change_percent,omitempty"`
}

type trendRead struct {
	reader countReader
	tx     *sql.Tx
	query  source.AggregateQuery
	statisticsPlan
	summaryDrift error
}

// ErrTrendCalendar means the previous local day cannot be represented by consecutive midnights.
var ErrTrendCalendar = errors.New("previous business day has no valid midnight boundary")

// ReadTrend pins both days to one source snapshot and one published mapping.
func ReadTrend(ctx context.Context, reader source.AggregateReader, q source.AggregateQuery, pub string, zone *time.Location, selection Breakdown) (Trend, error) {
	r, ok := reader.(countReader)
	if !ok || r.project != q.Project || zone == nil || pub == "" || !validTrendQuery(q) {
		return Trend{}, source.ErrAggregateFilterUnsupported
	}
	plan, err := r.factPlan(q, "trend")
	if err != nil {
		return Trend{}, err
	}
	start, err := previousDayStart(q.StartUS, zone)
	if err != nil {
		return Trend{}, err
	}
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return Trend{}, err
	}
	defer func() { _ = tx.Rollback() }()
	t := Trend{Publication: pub, Zone: zone.String(), AsOf: q.AsOfUS,
		Previous: TrendPoint{Start: start, End: q.StartUS, Version: pub},
		Current:  TrendPoint{Start: q.StartUS, End: q.EndUS, Version: pub}}
	read := trendRead{reader: r, tx: tx, query: q, statisticsPlan: plan}
	if err := read.analyze(ctx, selection, &t); err != nil {
		return Trend{}, err
	}
	return t, tx.Commit()
}

func previousDayStart(currentStart int64, zone *time.Location) (int64, error) {
	// Move the calendar date in UTC so a skipped local midnight cannot normalize
	// to a different day before DayWindowUS checks the requested boundaries.
	y, m, d := time.UnixMicro(currentStart).In(zone).Date()
	date := time.Date(y, m, d-1, 0, 0, 0, 0, time.UTC)
	previous, err := temporal.DayWindowUS(date.Format(time.DateOnly), zone)
	if err != nil {
		return 0, ErrTrendCalendar
	}
	start, end, _ := previous.Bounds()
	if end != currentStart {
		return 0, ErrTrendCalendar
	}
	return start, nil
}

func (r trendRead) analyze(ctx context.Context, b Breakdown, t *Trend) error {
	if err := r.selectDimensions(b, t); err != nil {
		return err
	}
	reader := r.reader
	if r.query.Reassign() {
		// Archived counts do not identify the relationship clock or revisions.
		r.reader.summary = ""
		if err := r.assign(reader, r.query); err != nil {
			return err
		}
	}
	if err := r.checkFields(ctx); err != nil {
		return err
	}
	if err := r.populate(ctx, t); err != nil {
		return err
	}
	return r.breakdown(ctx, b.GroupBy, t)
}

// Collect both periods' dependencies once. A fallback summary matters
// only when a period has neither declared progress nor matching facts.
func (r *trendRead) checkFields(ctx context.Context) error {
	reader := r.reader
	required := reader.statisticsFields(r.deps, r.query, true)
	var fallback relationChecks
	if reader.summary != "" {
		fallback = relationChecks{{reader.summary, auxiliaryFields("daily_summary")}}
	}
	types, err := append(required, fallback...).inspect(ctx, r.tx, reader.schema)
	if err != nil {
		return err
	}
	r.summaryDrift = fallback.validate(types, reader.dataset)
	return required.validate(types, reader.dataset)
}

func (r trendRead) populate(ctx context.Context, t *Trend) error {
	for _, p := range []*TrendPoint{&t.Previous, &t.Current} {
		if err := r.evidence(ctx, p); err != nil {
			return err
		}
	}
	t.align()
	for _, p := range []*TrendPoint{&t.Previous, &t.Current} {
		if p.Summary {
			continue
		}
		args := append([]any{r.query.Project, p.Start, p.End, r.query.AsOfUS}, r.args...)
		n, err := r.readPoint(ctx, p, args, t.Reason == "")
		if err != nil {
			return err
		}
		if n > 0 || t.Reason == "" || (p.Coverage.Complete != nil && *p.Coverage.Complete) {
			p.Count = &n
		}
	}
	if t.Reason == "" && r.targetsDirectory() && (t.Previous.hasGap() || t.Current.hasGap()) {
		t.Reason = "assignment_incomplete"
	}
	t.compare(r.reader.dataset)
	if t.Delta == nil {
		t.Previous.HalfHours = nil
		t.Current.HalfHours = nil
	}
	return nil
}

func (r trendRead) targetsDirectory() bool {
	return r.query.Filters["module_id"] != "" || r.query.Filters["endpoint_id"] != ""
}

func (p TrendPoint) hasGap() bool {
	return p.Assignment != nil && p.Assignment.Missing > 0
}

func (r trendRead) readPoint(ctx context.Context, p *TrendPoint, args []any, aligned bool) (int64, error) {
	if aligned {
		return r.readHalfHours(ctx, p, args)
	}
	if !r.query.Reassign() {
		var n int64
		err := r.tx.QueryRowContext(ctx, "SELECT count(*)"+r.from, args...).Scan(&n)
		return n, err
	}
	// Collect the count and pre-directory gaps from the same aligned facts.
	var raw []byte
	sqlText := r.prefix + "SELECT jsonb_build_object('count',count(*))" + r.extra + r.from
	if err := r.tx.QueryRowContext(ctx, sqlText, args...).Scan(&raw); err != nil {
		return 0, err
	}
	var result countResult
	if err := json.Unmarshal(raw, &result); err != nil {
		return 0, err
	}
	if err := r.validateTrendAssignment(result.Assignment); err != nil {
		return 0, err
	}
	p.Assignment = result.Assignment
	return result.Count, nil
}

func (r trendRead) evidence(ctx context.Context, p *TrendPoint) error {
	p.Coverage.Reason = "window_coverage_unavailable"
	if r.reader.progress != "" {
		var raw []byte
		// Like readCount, use a scalar subquery: no row yields NULL and
		// tied latest declarations fail instead of silently picking one.
		statement := "SELECT (" + r.reader.progressSQL() + ")"
		err := r.tx.QueryRowContext(ctx, statement, r.query.Project, p.Start, p.End, r.query.AsOfUS).Scan(&raw)
		if err != nil {
			return err
		}
		if len(raw) != 0 {
			var info source.WindowProgress
			if err := json.Unmarshal(raw, &info); err != nil {
				return err
			}
			p.Coverage, err = info.Coverage(p.End)
			return err
		}
	}
	if r.reader.summary == "" {
		return nil
	}
	return r.summary(ctx, p)
}

// A summary is a fallback only when the source has no current-rule coverage
// declaration or matching facts. The entire filter set must match.
func (r trendRead) summary(ctx context.Context, p *TrendPoint) error {
	args := append([]any{r.query.Project, p.Start, p.End, r.query.AsOfUS}, r.args...)
	if r.summaryDrift != nil {
		// The usual NOT EXISTS guard cannot run against a broken summary.
		// Check the same filtered facts before treating it as a dependency.
		var found bool
		if err := r.tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1"+r.from+")", args...).Scan(&found); err != nil {
			return err
		}
		if found {
			return nil
		}
		return r.summaryDrift
	}
	return r.readSummary(ctx, p, args)
}

func (r trendRead) readSummary(ctx context.Context, p *TrendPoint, args []any) error {
	filters, err := json.Marshal(r.query.Filters)
	if err != nil {
		return err
	}
	statement := "SELECT rule_version, request_count FROM " + quote(r.reader.schema) + "." + quote(r.reader.summary) +
		" WHERE project_id=$1 AND window_start_us=$2 AND window_end_us=$3 AND available_at_us<=$4 AND filters=$" +
		strconv.Itoa(len(args)+1) + "::jsonb AND NOT EXISTS(SELECT 1" + r.from + ") ORDER BY available_at_us DESC FETCH FIRST 1 ROW WITH TIES"
	rows, err := r.tx.QueryContext(ctx, statement, append(args, string(filters))...)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		return rows.Err()
	}
	if err := rows.Scan(&p.Version, &p.Count); err != nil {
		return err
	}
	if rows.Next() || strings.TrimSpace(p.Version) == "" || p.Count == nil || *p.Count < 0 {
		return errors.New("invalid or ambiguous daily summary")
	}
	p.Summary = true
	p.Coverage.Reason = "daily_summary_only"
	return rows.Err()
}

func (p TrendPoint) span() int64 {
	if p.Coverage.Complete != nil && *p.Coverage.Complete {
		return p.End - p.Start
	}
	if p.Coverage.Reason == "watermark_before_window_end" && p.Coverage.WatermarkUS != nil {
		if *p.Coverage.WatermarkUS > p.Start {
			return *p.Coverage.WatermarkUS - p.Start
		}
	}
	return 0
}

func (t *Trend) align() {
	a, b := &t.Previous, &t.Current
	span := analysis.CommonSpan(a.End-a.Start, b.End-b.Start, a.span(), b.span())
	switch {
	case a.Version != b.Version:
		t.Reason = "rule_changed"
	case a.Summary || b.Summary:
		t.Reason = "daily_summary_only"
	case span <= 0:
		t.Reason = "coverage_unconfirmed"
	case a.End-a.Start != b.End-b.Start || a.End-a.Start != int64(24*time.Hour/time.Microsecond):
		t.Reason = "day_length_changed"
	default:
		a.End = a.Start + span
		b.End = b.Start + span
	}
}

// Trends use the same row-count projection and dimension predicates for
// both windows. No alternate time field or distinct count is executed here.
func validTrendQuery(q source.AggregateQuery) bool {
	return (q.Role == "" || q.Role == "occurred_at_us") && q.Group == "" && !q.UnknownOnly && !q.RequireComplete
}

func (t *Trend) compare(dataset string) {
	if t.Reason != "" {
		return
	}
	// align has confirmed a common covered interval. Both counts were read
	// through the same pinned view, filter set, and repeatable-read snapshot.
	point := func(p TrendPoint) analysis.CountPoint {
		return analysis.CountPoint{Value: p.Count, Basis: analysis.CountBasis{
			Metric: dataset, Version: p.Version, Unit: "count", Grain: "row", Members: "same_selection",
			Identity: "source_row", DedupKey: "count_all_rows", Dimension: "total",
			Anchor: "occurred_at_us", Zone: t.Zone, SpanUS: p.End - p.Start, Covered: p.span() >= p.End-p.Start,
		}}
	}
	change := analysis.CompareCounts(point(t.Previous), point(t.Current))
	t.Delta, t.Change = change.Delta, change.Percent
	switch change.BlockedBy {
	case "", "zero_baseline":
		t.Reason = change.BlockedBy
	case "count", "coverage":
		t.Reason = "coverage_unconfirmed"
	default:
		t.Reason = "rule_changed"
	}
}

func (r trendRead) validateTrendAssignment(summary *source.AssignmentSummary) error {
	if r.query.Reassign() && summary == nil {
		return errors.New("missing trend assignment")
	}
	if r.targetsDirectory() && summary != nil && summary.Conflicts > 0 {
		return source.ErrAssignmentConflict
	}
	return nil
}
