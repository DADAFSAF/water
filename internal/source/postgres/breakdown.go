package postgres

import (
	"context"
	"database/sql"
	"errors"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/DADAFSAF/water/internal/source"
)

// Breakdown selects only logical names in the pinned dataset mapping.
type Breakdown struct {
	GroupBy string
	Slice   map[string]*string
}

// ChangeGroup keeps SQL NULL separate from an empty label.
type ChangeGroup struct {
	Value    *string `json:"value"`
	Previous int64   `json:"previous"`
	Current  int64   `json:"current"`
	Delta    int64   `json:"delta"`
}

func publishedDimensions(fields map[string]string) map[string]string {
	dims := map[string]string{}
	for key, column := range fields {
		name, ok := strings.CutPrefix(key, "dimension_")
		if ok && identifier.MatchString(name) && identifier.MatchString(column) {
			dims[name] = column
		}
	}
	return dims
}

func (r *trendRead) selectDimensions(b Breakdown, t *Trend) error {
	dims := r.reader.dimensions
	t.Dimensions = append([]string{}, slices.Sorted(maps.Keys(dims))...)
	if b.GroupBy != "" && dims[b.GroupBy] == "" {
		return source.ErrAggregateFilterUnsupported
	}
	r.deps.add("dimension_"+b.GroupBy, dims[b.GroupBy], "trend")
	for _, name := range slices.Sorted(maps.Keys(b.Slice)) {
		r.deps.add("dimension_"+name, dims[name], "trend")
		if dims[name] == "" {
			return source.ErrAggregateFilterUnsupported
		}
		// A whole-day summary does not carry these extra predicates.
		r.reader.summary = ""
		if b.Slice[name] == nil {
			r.from += " AND " + quote(dims[name]) + " IS NULL"
			continue
		}
		r.args = append(r.args, *b.Slice[name])
		r.from += " AND " + quote(dims[name]) + "::text=$" + strconv.Itoa(4+len(r.args))
	}
	return nil
}

const maxGroups = 200

func (r trendRead) breakdown(ctx context.Context, name string, t *Trend) error {
	if name == "" {
		return nil
	}
	if t.Delta == nil {
		t.GroupReason = t.Reason
		return nil
	}
	groups := map[sql.NullString]*ChangeGroup{}
	for _, p := range []*TrendPoint{&t.Previous, &t.Current} {
		if err := r.collectGroups(ctx, r.reader.dimensions[name], p, p == &t.Current, groups); err != nil {
			return err
		}
		if len(groups) > maxGroups {
			t.GroupReason = "group_limit"
			return nil
		}
	}
	for _, g := range groups {
		g.Delta = g.Current - g.Previous
		t.Groups = append(t.Groups, *g)
	}
	slices.SortFunc(t.Groups, func(a, b ChangeGroup) int {
		if a.Value == nil {
			if b.Value == nil {
				return 0
			}
			return 1
		}
		if b.Value == nil {
			return -1
		}
		return strings.Compare(*a.Value, *b.Value)
	})
	return nil
}

func (r trendRead) collectGroups(ctx context.Context, column string, p *TrendPoint, current bool, groups map[sql.NullString]*ChangeGroup) error {
	args := append([]any{r.query.Project, p.Start, p.End, r.query.AsOfUS}, r.args...)
	query := r.prefix + "SELECT " + quote(column) + "::text,count(*)" + r.from + " GROUP BY 1 LIMIT " + strconv.Itoa(maxGroups+1)
	rows, err := r.tx.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	var total int64
	for rows.Next() {
		var key sql.NullString
		var count int64
		if err := rows.Scan(&key, &count); err != nil {
			return err
		}
		g := groups[key]
		if g == nil {
			g = &ChangeGroup{}
			if key.Valid {
				g.Value = &key.String
			}
			groups[key] = g
		}
		if current {
			g.Current = count
		} else {
			g.Previous = count
		}
		total += count
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if len(groups) <= maxGroups && total != *p.Count {
		return errors.New("group total differs from trend count")
	}
	return nil
}
