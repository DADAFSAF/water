package postgres

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"

	"github.com/DADAFSAF/water/internal/catalog"
)

// GenerateTemplate renders a scoped detail baseline using a registered resource.
func (r *CountRegistry) GenerateTemplate(scope string, b catalog.DatasetBinding, fields, filters []string) (string, error) {
	r = r.resolved()
	plan, _, err := r.templatePlan(scope, b, fields, filters, contractRequest(filters))
	return plan.SQL, err
}

func contractRequest(filters []string) Request {
	start, end := int64(0), int64(1)
	values := make(map[string]string, len(filters))
	for _, name := range filters {
		values[name] = ""
	}
	return Request{StartUS: &start, EndUS: &end, AsOfUS: &end, Filters: values, Page: 1, PageSize: 1}
}

func (r *CountRegistry) templatePlan(scope string, b catalog.DatasetBinding, fields, filters []string, q Request) (Plan, Binding, error) {
	if b.Adapter != "postgres" || b.Validate() != nil || q.AsOfUS == nil {
		return Plan{}, Binding{}, catalog.ErrInvalidBinding
	}
	v, ok := r.resource(scope, b)
	if !ok {
		return Plan{}, Binding{}, ErrAggregateUnconfigured
	}
	if v.Dedicated != (b.Fields["project_id"] == catalog.DedicatedScope) {
		return Plan{}, Binding{}, catalog.ErrProjectMapping
	}
	binding := Binding{dedicated: v.Dedicated, Dataset: b.Dataset, ProjectID: scope, Schema: v.Schema, Relation: v.Relation, Project: b.Fields["project_id"],
		TimeUS: b.Fields["occurred_at_us"], AvailableUS: b.Fields["available_at_us"], RowKey: b.Fields["record_id"], Columns: b.Fields}
	if binding.AvailableUS == "" || binding.TimeUS == binding.RowKey {
		return Plan{}, Binding{}, catalog.ErrInvalidBinding
	}
	q.ProjectID = scope
	plan, err := Generate(Template{Dataset: b.Dataset, Mode: "detail", Fields: fields, Filters: filters}, binding, q)
	if err != nil {
		return Plan{}, Binding{}, catalog.ErrInvalidBinding
	}
	return plan, binding, nil
}

// ValidateTemplates checks every confirmed SQL before a publication is written.
func (r *CountRegistry) ValidateTemplates(d catalog.BoundDraft) error {
	for _, b := range d.Datasets {
		if b.Validate() != nil {
			return catalog.ErrInvalidBinding
		}
		named := b.Named
		b.Named = nil
		for _, t := range named {
			r = r.resolved()
			candidate := b
			candidate.Query = &t.QueryTemplate
			if _, err := r.confirmedPlan(d.Scope, candidate, contractRequest(t.Filters)); err != nil {
				return err
			}
		}
		if b.Query != nil {
			r = r.resolved()
			if _, err := r.confirmedPlan(d.Scope, b, contractRequest(b.Query.Filters)); err != nil {
				return err
			}
		}
	}
	return nil
}

func (r *CountRegistry) confirmedPlan(scope string, b catalog.DatasetBinding, q Request) (Plan, error) {
	t := b.Query
	if t == nil {
		return Plan{}, catalog.ErrInvalidBinding
	}
	plan, binding, err := r.templatePlan(scope, b, t.Fields, t.Filters, q)
	if err != nil {
		return Plan{}, err
	}
	if plan.SQL != t.Generated || !allowedOrder(plan.SQL, t.SQL, binding, t.Fields) {
		return Plan{}, catalog.ErrInvalidBinding
	}
	plan.SQL = t.SQL
	return plan, nil
}

// The only editable grammar is ASC or DESC for either declared sort key.
func allowedOrder(base, edited string, b Binding, fields []string) bool {
	when, key := sortColumn(b, fields, b.TimeUS), sortColumn(b, fields, b.RowKey)
	a := " ORDER BY " + when + " DESC, " + key + " DESC"
	head, tail, ok := strings.Cut(base, a)
	if !ok {
		return false
	}
	for _, first := range []string{"ASC", "DESC"} {
		for _, second := range []string{"ASC", "DESC"} {
			if edited == head+" ORDER BY "+when+" "+first+", "+key+" "+second+tail {
				return true
			}
		}
	}
	return false
}

// QueryTemplate executes a confirmed template in a read-only source transaction.
func (r *CountRegistry) QueryTemplate(ctx context.Context, scope string, b catalog.DatasetBinding, q Request) ([][]any, error) {
	r = r.resolved()
	plan, err := r.confirmedPlan(scope, b, q)
	if err != nil {
		return nil, err
	}
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	v := r.resources[countKey{scope, b.Source, b.Resource, b.Version}]
	checks := relationChecks{{v.Relation, templateDependencies(b)}}
	if err := checks.check(ctx, tx, v.Schema, b.Dataset); err != nil {
		return nil, err
	}
	records, err := readTemplate(ctx, tx, plan, b.Query.Fields, q.PageSize)
	if err != nil {
		return nil, err
	}
	return records, tx.Commit()
}

func readTemplate(ctx context.Context, tx *sql.Tx, p Plan, fields []string, max int) (_ [][]any, err error) {
	rows, err := tx.QueryContext(ctx, p.SQL, p.Args...)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	columns, err := rows.Columns()
	if err != nil || !slices.Equal(columns, fields) {
		return nil, catalog.ErrInvalidBinding
	}
	out := make([][]any, 0)
	for rows.Next() {
		if len(out) >= max {
			return nil, catalog.ErrInvalidBinding
		}
		values := make([]any, len(fields))
		dest := make([]any, len(fields))
		for i := range values {
			dest[i] = &values[i]
		}
		if err := rows.Scan(dest...); err != nil {
			return nil, err
		}
		out = append(out, values)
	}
	return out, rows.Err()
}
