package postgres

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"

	"github.com/DADAFSAF/water/internal/catalog"
	"github.com/DADAFSAF/water/internal/source"
)

// ElapsedPage reads one object's visible history. Applying the ordinary detail
// window in SQL would resurrect a record corrected out of the window.
func (r *CountRegistry) ElapsedPage(ctx context.Context, project string, dataset catalog.DatasetBinding, q source.Query) (source.Page, error) {
	r = r.resolved()
	reader, err := r.ResolveElapsed(project, dataset)
	if err != nil {
		return source.Page{}, err
	}
	return reader.Read(ctx, q)
}

type elapsedReader struct {
	registry *CountRegistry
	plan     elapsedPlan
}

// ResolveElapsed prepares the registered query once. Only Read may open a business transaction.
func (r *CountRegistry) ResolveElapsed(project string, dataset catalog.DatasetBinding) (source.ObservationReader, error) {
	r = r.resolved()
	if !dataset.SupportsElapsed() {
		return nil, catalog.ErrInvalidBinding
	}
	plan, err := r.elapsedPlan(project, dataset)
	if err != nil {
		return nil, err
	}
	return elapsedReader{r, plan}, nil
}

// Read executes the validated elapsed projection in the caller's budget.
func (r elapsedReader) Read(ctx context.Context, q source.Query) (source.Page, error) {
	if !q.Valid() || q.Cursor != "" {
		return source.Page{}, catalog.ErrInvalidBinding
	}
	return r.registry.readElapsed(ctx, r.plan, q)
}

type elapsedPlan struct {
	sql, project string
	dataset      catalog.DatasetBinding
	physical     Binding
}

func (r *CountRegistry) elapsedPlan(project string, dataset catalog.DatasetBinding) (elapsedPlan, error) {
	b, err := dataset.SelectTemplate("elapsed")
	if err != nil {
		return elapsedPlan{}, err
	}
	t := b.Query
	request := contractRequest(t.Filters)
	plan, physical, err := r.templatePlan(project, b, t.Fields, t.Filters, request)
	if err != nil {
		return elapsedPlan{}, err
	}
	if plan.SQL != t.Generated {
		return elapsedPlan{}, catalog.ErrInvalidBinding
	}
	columns, _, err := projection(Template{Mode: "detail", Fields: t.Fields, Filters: t.Filters}, physical, request)
	if err != nil {
		return elapsedPlan{}, err
	}
	visible := quote(physical.AvailableUS)
	statement := "SELECT " + columns + " FROM " + quote(physical.Schema) + "." + quote(physical.Relation) +
		" WHERE " + projectPredicate(physical.Project, physical.dedicated) + " AND " + quote(b.Fields["object_id"]) + "=$2 AND (" + visible + " <= $3 OR " + visible + " IS NULL) LIMIT $4"
	return elapsedPlan{sql: statement, project: project, dataset: b, physical: physical}, nil
}

func (r *CountRegistry) readElapsed(ctx context.Context, plan elapsedPlan, q source.Query) (source.Page, error) {
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return source.Page{}, err
	}
	defer func() { _ = tx.Rollback() }()
	deps := templateDependencies(plan.dataset)
	for i, d := range deps {
		switch d.field {
		case "object_id", "record_id":
			deps[i].expected = "text"
		case "revision":
			deps[i].expected = "integer"
		case "retracted", "coverage_complete":
			deps[i].expected = "boolean"
		}
	}
	checks := relationChecks{{plan.physical.Relation, deps}}
	if err := checks.check(ctx, tx, plan.physical.Schema, plan.dataset.Dataset); err != nil {
		return source.Page{}, err
	}
	rows, err := tx.QueryContext(ctx, plan.sql, plan.project, q.ObjectID, q.AsOfUS, q.Limit+1)
	if err != nil {
		return source.Page{}, err
	}
	defer func() { _ = rows.Close() }()
	page, err := elapsedHistory(rows, q)
	if err != nil {
		return source.Page{}, err
	}
	return page, tx.Commit()
}

type elapsedRevision struct {
	source.Record
	covered bool
}

func elapsedHistory(rows *sql.Rows, q source.Query) (source.Page, error) {
	var history []elapsedRevision
	latest := map[string]int{}
	for rows.Next() {
		if len(history) >= q.Limit {
			return source.Page{}, errors.New("elapsed history exceeds limit")
		}
		var item elapsedRevision
		if err := rows.Scan(&item.ObjectID, &item.ID, &item.Revision, &item.Occurred, &item.Available, &item.Retracted, &item.covered); err != nil {
			return source.Page{}, err
		}
		if item.ObjectID != q.ObjectID || item.Occurred == nil || item.Available == nil || item.Revision < 1 || strings.TrimSpace(item.ID) == "" || *item.Available > q.AsOfUS {
			return source.Page{}, errors.New("invalid elapsed history")
		}
		history = append(history, item)
		latest[item.ID] = max(latest[item.ID], item.Revision)

	}
	if err := rows.Err(); err != nil {
		return source.Page{}, err
	}
	return elapsedWindow(history, latest, q)
}

func elapsedWindow(history []elapsedRevision, latest map[string]int, q source.Query) (source.Page, error) {
	complete := len(history) > 0
	page := source.Page{ObjectID: q.ObjectID, Existence: "unknown", Items: []source.Record{}, Coverage: source.Coverage{Complete: &complete}}
	type version struct {
		id     string
		number int
	}
	seen := map[version]elapsedRevision{}
	for _, item := range history {
		key := version{item.ID, item.Revision}
		if prev, ok := seen[key]; ok && (*prev.Occurred != *item.Occurred || *prev.Available != *item.Available || prev.Retracted != item.Retracted || prev.covered != item.covered) {
			return source.Page{}, source.ErrElapsedConflict
		}
		seen[key] = item
		if latest[item.ID] != item.Revision {
			continue
		}
		complete = complete && item.covered
		if *item.Occurred >= q.StartUS && *item.Occurred < q.EndUS {
			page.Items = append(page.Items, item.Record)
		}
	}
	if !complete {
		page.Coverage.Reason = "coverage_unconfirmed"
	}
	slices.SortFunc(page.Items, func(a, b source.Record) int {
		if n := cmp.Compare(*a.Occurred, *b.Occurred); n != 0 {
			return n
		}
		return cmp.Compare(a.ID, b.ID)
	})
	if err := page.Validate(q, false); err != nil {
		return source.Page{}, err
	}
	return page, nil
}
