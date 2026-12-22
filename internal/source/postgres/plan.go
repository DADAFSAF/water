// Package postgres generates read-only plans from trusted source mappings.
package postgres

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// Template selects logical columns or the count of matching source rows.
type Template struct {
	Dataset string   `yaml:"dataset"`
	Mode    string   `yaml:"mode"`
	Fields  []string `yaml:"fields"`
	Filters []string `yaml:"filters"`
}

// Binding maps one logical dataset to a project-scoped PostgreSQL relation.
// Project, TimeUS and RowKey are physical column names.
type Binding struct {
	dedicated   bool
	Dataset     string            `yaml:"dataset"`
	ProjectID   string            `yaml:"project_id"`
	Schema      string            `yaml:"schema"`
	Relation    string            `yaml:"relation"`
	Project     string            `yaml:"project_column"`
	AvailableUS string            `yaml:"available_us_column,omitempty"`
	TimeUS      string            `yaml:"time_us_column"`
	RowKey      string            `yaml:"row_key"`
	Columns     map[string]string `yaml:"columns"`
}

// Request carries only values. StartUS and EndUS bound a half-open interval.
type Request struct {
	ProjectID string            `yaml:"project_id"`
	StartUS   *int64            `yaml:"start_us"`
	AsOfUS    *int64            `yaml:"as_of_us,omitempty"`
	EndUS     *int64            `yaml:"end_us"`
	Filters   map[string]string `yaml:"filters"`
	Page      int               `yaml:"page"`
	PageSize  int               `yaml:"page_size"`
}

// Plan contains a parameterized SELECT and its caller-owned argument slice.
type Plan struct {
	SQL  string `json:"sql"`
	Args []any  `json:"args"`
}

var identifier = regexp.MustCompile("^[a-zA-Z_][a-zA-Z_0-9]{0,62}$")

func quote(name string) string { return `"` + name + `"` }

func validateNames(names []string, columns map[string]string) error {
	seen := make(map[string]bool, len(names))
	for _, name := range names {
		if seen[name] || !identifier.MatchString(name) || !identifier.MatchString(columns[name]) {
			return fmt.Errorf("invalid, unmapped or duplicate field %q", name)
		}
		seen[name] = true
	}
	return nil
}

func validate(t Template, b Binding, r Request) error {
	if b.Dataset == "" || t.Dataset != b.Dataset || b.ProjectID == "" || b.ProjectID != r.ProjectID {
		return errors.New("dataset or project mismatch")
	}
	if r.StartUS == nil || r.EndUS == nil || *r.StartUS >= *r.EndUS {
		return errors.New("expected start_us < end_us")
	}
	names := []string{b.Schema, b.Relation, b.TimeUS}
	if !b.dedicated {
		names = append(names, b.Project)
	}
	for _, name := range names {
		if !identifier.MatchString(name) {
			return errors.New("invalid binding identifier")
		}
	}
	if len(t.Fields) > 64 || len(t.Filters) > 32 || len(r.Filters) != len(t.Filters) {
		return errors.New("invalid field or filter count")
	}
	if err := validateNames(t.Filters, b.Columns); err != nil {
		return err
	}
	return validateProjection(t, b, r)
}

func validateProjection(t Template, b Binding, r Request) error {
	if b.AvailableUS != "" && (r.AsOfUS == nil || !identifier.MatchString(b.AvailableUS)) {
		return errors.New("invalid visibility cutoff mapping")
	}
	return validateNames(t.Fields, b.Columns)
}

func projection(t Template, b Binding, r Request) (string, string, error) {
	switch t.Mode {
	case "count":
		if len(t.Fields) != 0 || r.Page != 0 || r.PageSize != 0 {
			return "", "", errors.New("count cannot select fields or paginate")
		}
		return "COUNT(*) AS row_count", "", nil
	case "detail":
		if len(t.Fields) == 0 || !identifier.MatchString(b.RowKey) || r.Page < 1 || r.Page > 1000000 || r.PageSize < 1 || r.PageSize > 200 {
			return "", "", errors.New("detail requires fields, row key, page 1..1000000 and page_size 1..200")
		}
		fields := make([]string, 0, len(t.Fields))
		for _, name := range t.Fields {
			fields = append(fields, quote(b.Columns[name])+" AS "+quote(name))
		}
		n := 4 + len(t.Filters)
		if b.AvailableUS != "" {
			n++
		}
		order := fmt.Sprintf(" ORDER BY %s DESC, %s DESC LIMIT $%d OFFSET $%d", sortColumn(b, t.Fields, b.TimeUS), sortColumn(b, t.Fields, b.RowKey), n, n+1)
		return strings.Join(fields, ", "), order, nil
	default:
		return "", "", errors.New("unsupported query mode")
	}
}

// PostgreSQL resolves a bare ORDER BY name against output aliases first.
// Qualify only shadowed keys so existing unambiguous baselines stay identical.
func sortColumn(b Binding, fields []string, key string) string {
	for _, name := range fields {
		if name == key && b.Columns[name] != key {
			return quote(b.Relation) + "." + quote(key)
		}
	}
	return quote(key)
}

// Generate builds a new plan without opening a connection. Callers must authorize
// the project and select the trusted template and binding before invoking it.
func Generate(t Template, b Binding, r Request) (Plan, error) {
	if err := validate(t, b, r); err != nil {
		return Plan{}, err
	}
	fields, suffix, err := projection(t, b, r)
	if err != nil {
		return Plan{}, err
	}
	scope, args, err := queryScope(t, b, r)
	if err != nil {
		return Plan{}, err
	}
	if t.Mode == "detail" {
		args = append(args, r.PageSize, (r.Page-1)*r.PageSize)
	}
	return Plan{SQL: "SELECT " + fields + " FROM " + scope + suffix, Args: args}, nil
}

// Dedicated relations are scoped by registry ownership. Keep $1 for the
// project argument also used by progress queries and shared template layouts.
func projectPredicate(column string, dedicated bool) string {
	if dedicated {
		return "$1::text <> ''"
	}
	return quote(column) + " = $1"
}

func queryScope(t Template, b Binding, r Request) (string, []any, error) {
	args := []any{r.ProjectID, *r.StartUS, *r.EndUS}
	predicates := []string{projectPredicate(b.Project, b.dedicated), quote(b.TimeUS) + " >= $2", quote(b.TimeUS) + " < $3"}
	if b.AvailableUS != "" {
		args = append(args, *r.AsOfUS)
		predicates = append(predicates, quote(b.AvailableUS)+" <= $4")
	}
	for _, name := range t.Filters {
		value, ok := r.Filters[name]
		if !ok {
			return "", nil, fmt.Errorf("missing filter %q", name)
		}
		args = append(args, value)
		predicates = append(predicates, fmt.Sprintf("%s = $%d", quote(b.Columns[name]), len(args)))
	}
	return quote(b.Schema) + "." + quote(b.Relation) + " WHERE " + strings.Join(predicates, " AND "), args, nil
}
