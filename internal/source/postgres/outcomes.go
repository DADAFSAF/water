package postgres

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/DADAFSAF/water/internal/core/semantic"
)

// OutcomeSpec declares one outcome measure on an already bound fact type.
type OutcomeSpec struct {
	Metric     semantic.BoundMetric
	Roles      semantic.TimeRoles
	Dimensions []string
}

// OutcomeBinding maps logical fields to a source with one row per visible fact.
// Available and Code are logical column names. Success and Failure are source codes.
type OutcomeBinding struct {
	Binding
	Available, Code  string
	Success, Failure []string
}

// OutcomeRequest scopes a read and optionally groups by a declared dimension.
type OutcomeRequest struct {
	Request
	Role, Group string
	AsOfUS      *int64
	UnknownOnly bool
}

// OutcomePlan includes the role and grouping used to generate the SQL.
type OutcomePlan struct {
	plan        Plan
	Role, Group string
}

// GenerateOutcomes builds a parameterized aggregate over one project and window.
// The result columns are group key, total, known, failed and grain validity.
func GenerateOutcomes(spec OutcomeSpec, b OutcomeBinding, r OutcomeRequest) (OutcomePlan, error) {
	role, err := spec.Roles.Resolve(r.Role)
	if err != nil {
		return OutcomePlan{}, err
	}
	definition := spec.Metric.Definition()
	b.TimeUS = b.Columns[role]
	if err := validateOutcome(definition, b, r, spec.Dimensions); err != nil {
		return OutcomePlan{}, err
	}
	t := Template{Dataset: b.Dataset, Mode: "count", Filters: sortedFilters(r.Filters)}
	if err := validate(t, b.Binding, r.Request); err != nil {
		return OutcomePlan{}, err
	}
	if _, _, err := projection(t, b.Binding, r.Request); err != nil {
		return OutcomePlan{}, err
	}
	suffix, args, err := queryScope(t, b.Binding, r.Request)
	if err != nil {
		return OutcomePlan{}, err
	}
	sql, args := outcomeSQL(suffix, args, definition.FactKeys, b, r)
	return OutcomePlan{plan: Plan{SQL: sql, Args: args}, Role: role, Group: r.Group}, nil
}

func sortedFilters(filters map[string]string) []string {
	names := make([]string, 0, len(filters))
	for k := range filters {
		names = append(names, k)
	}
	slices.Sort(names)
	return names
}

func validateOutcome(d semantic.MetricRef, b OutcomeBinding, r OutcomeRequest, dimensions []string) error {
	if d.Code == "" || len(d.FactKeys) == 0 || len(d.Path) != 0 || len(d.Conditions) != 0 || r.AsOfUS == nil {
		return errors.New("outcome query requires a direct fact and a visibility cutoff")
	}
	if err := validateNames(dimensions, b.Columns); err != nil {
		return err
	}
	if r.Group != "" && !slices.Contains(dimensions, r.Group) {
		return errors.New("undeclared grouping dimension")
	}
	for name := range r.Filters {
		if !slices.Contains(dimensions, name) {
			return errors.New("undeclared filter dimension")
		}
	}
	fields := append(slices.Clone(d.FactKeys), b.Available, b.Code)
	if err := validateNames(fields, b.Columns); err != nil {
		return err
	}
	return validateOutcomeCodes(b)
}

func validateOutcomeCodes(b OutcomeBinding) error {
	seen := make(map[string]bool)
	for _, codes := range [][]string{b.Success, b.Failure} {
		if len(codes) == 0 {
			return errors.New("empty outcome mapping")
		}
		for _, code := range codes {
			if seen[code] {
				return errors.New("duplicate or overlapping outcome code")
			}
			seen[code] = true
		}
	}
	return nil
}

func outcomeSQL(suffix string, args []any, factKeys []string, b OutcomeBinding, r OutcomeRequest) (string, []any) {
	first := len(args) + 1
	args = append(args, *r.AsOfUS, slices.Clone(b.Success), slices.Clone(b.Failure))
	keyColumns := make([]string, 0, len(factKeys))
	nonNull := make([]string, 0, len(factKeys))
	for _, key := range factKeys {
		col := quote(b.Columns[key])
		keyColumns = append(keyColumns, col)
		nonNull = append(nonNull, col+" IS NOT NULL")
	}
	group := "NULL::text"
	groupBy := ""
	selectedGroup := "NULL::text"
	if r.Group != "" {
		group = quote(b.Columns[r.Group]) + "::text"
		groupBy = " GROUP BY group_key ORDER BY group_key"
		selectedGroup = "group_key"
	}
	code := quote(b.Columns[b.Code]) + "::text"
	outcome := fmt.Sprintf("CASE WHEN %s = ANY($%d::text[]) THEN 1 WHEN %s = ANY($%d::text[]) THEN 2 ELSE 0 END", code, first+1, code, first+2)
	filter := ""
	if r.UnknownOnly {
		filter = " WHERE outcome=0 OR NOT (SELECT valid FROM grain)"
	}
	source := fmt.Sprintf("SELECT %s AS group_key, ROW(%s) AS fact_key, (%s) AS has_key, %s AS outcome FROM %s AND %s <= $%d",
		group, strings.Join(keyColumns, ", "), strings.Join(nonNull, " AND "), outcome, suffix, quote(b.Columns[b.Available]), first)
	sql := "WITH scoped AS (" + source + "), grain AS (SELECT COUNT(*)=COUNT(DISTINCT fact_key) AND COALESCE(bool_and(has_key),true) AS valid FROM scoped) " +
		"SELECT " + selectedGroup + ", COUNT(*), COUNT(*) FILTER (WHERE outcome<>0), COUNT(*) FILTER (WHERE outcome=2), (SELECT valid FROM grain) " +
		"FROM scoped" + filter + groupBy
	return sql, args
}
