package postgres

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"

	"github.com/DADAFSAF/water/internal/task"
	"gopkg.in/yaml.v3"
)

// SnapshotDB opens one read-only source snapshot per task.
type SnapshotDB interface {
	BeginTx(context.Context, *sql.TxOptions) (*sql.Tx, error)
}

type historyConfig struct {
	Client           string            `yaml:"client"`
	Publication      string            `yaml:"publication"`
	Version          string            `yaml:"version"`
	Binding          Binding           `yaml:"binding"`
	Keys             map[string]string `yaml:"keys"`
	CoverageRelation string            `yaml:"coverage_relation,omitempty" json:",omitempty"`
}

const historyLimit = 10000

var publicationUUID = regexp.MustCompile("(?i)^[a-f0-9]{8}(-[a-f0-9]{4}){3}-[a-f0-9]{12}$")

// NewHistory freezes the operator-supplied mapping. No request can supply SQL,
// credentials, a physical identifier or a project override.
func NewHistory(db SnapshotDB, raw string) (*task.History, error) {
	var cfg historyConfig
	dec := yaml.NewDecoder(strings.NewReader(raw))
	dec.KnownFields(true)
	if db == nil || dec.Decode(&cfg) != nil || !errors.Is(dec.Decode(new(any)), io.EOF) || !cfg.valid() {
		return nil, errors.New("invalid evolution source mapping")
	}
	data, err := json.Marshal(cfg)
	if err != nil {
		return nil, err
	}
	history := &task.History{Client: cfg.Client, Scope: cfg.Binding.ProjectID, Publication: cfg.Publication, Dataset: cfg.Binding.Dataset,
		CheckAccess:   func(ctx context.Context) error { return cfg.canRead(ctx, db) },
		BindingDigest: fmt.Sprintf("sha256:%x", sha256.Sum256(data)),
		Read: func(ctx context.Context, keys, values []string, cut int64) ([]task.Change, error) {
			return cfg.read(ctx, db, keys, values, cut)
		}}
	if cfg.CoverageRelation != "" {
		history.ReadSnapshot = func(ctx context.Context, keys []string, in task.Request) ([]task.Change, *task.TrackCoverage, error) {
			return cfg.readSnapshot(ctx, db, keys, in)
		}
	}
	return history, nil
}

// Cache access requires relation-level SELECT. Row-filtered sources cannot
// authorize a historical snapshot from a table privilege alone.
func (c historyConfig) canRead(ctx context.Context, db SnapshotDB) error {
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	const check = `SELECT pg_catalog.has_schema_privilege(n.oid,'USAGE')
 AND pg_catalog.has_table_privilege(c.oid,'SELECT')
 AND NOT pg_catalog.row_security_active(c.oid)
 FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON c.relnamespace=n.oid
 WHERE n.nspname=$1 AND c.relname=$2 AND c.relkind IN ('r','p')`
	var allowed bool
	err = tx.QueryRowContext(ctx, check, c.Binding.Schema, c.Binding.Relation).Scan(&allowed)
	if err == nil && allowed && c.CoverageRelation != "" {
		err = tx.QueryRowContext(ctx, check, c.Binding.Schema, c.CoverageRelation).Scan(&allowed)
	}

	if errors.Is(err, sql.ErrNoRows) || (err == nil && !allowed) {
		return task.ErrUnavailable
	}
	if err != nil {
		return err
	}
	return tx.Commit()
}

func (c historyConfig) valid() bool {
	b := c.Binding
	for _, s := range []string{c.Client, c.Version, b.ProjectID, b.Dataset} {
		if strings.TrimSpace(s) == "" {
			return false
		}
	}
	if !publicationUUID.MatchString(c.Publication) || len(c.Keys) == 0 || len(c.Keys) > 32 {
		return false
	}
	names := []string{b.Schema, b.Relation, b.Project, b.TimeUS}
	for _, name := range names {
		if !identifier.MatchString(name) {
			return false
		}
	}
	if validateNames([]string{"id", "revision", "occurred_at_us", "from", "to"}, b.Columns) != nil {
		return false
	}
	return (c.CoverageRelation == "" || identifier.MatchString(c.CoverageRelation)) && c.validColumns()
}

func (c historyConfig) validColumns() bool {
	b := c.Binding
	allowed := map[string]bool{"id": true, "revision": true, "occurred_at_us": true, "from": true, "to": true, "retracted": true, "order_scope": true, "position": true}
	for name, column := range b.Columns {
		if !allowed[name] || !identifier.MatchString(column) {
			return false
		}
	}
	for key, column := range c.Keys {
		if key == "" || !identifier.MatchString(column) {
			return false
		}
	}
	return (b.Columns["position"] == "") == (b.Columns["order_scope"] == "")
}

// One SELECT sees one snapshot, including every visible revision before the
// event window is applied. Fetch one sentinel row to detect truncated history.
func (c historyConfig) plan(keys, values []string, cut int64) (Plan, error) {
	if len(keys) != len(c.Keys) || len(values) != len(keys) {
		return Plan{}, errors.New("identity mismatch")
	}
	b := c.Binding
	fields := []string{quote(b.TimeUS)}
	for _, name := range []string{"id", "revision", "occurred_at_us", "from", "to", "retracted", "order_scope", "position"} {
		if column := b.Columns[name]; column != "" {
			fields = append(fields, quote(column))
		}
	}
	args := []any{b.ProjectID, cut}
	visible := quote(b.TimeUS)
	filters := []string{quote(b.Project) + " = $1", "(" + visible + " <= $2 OR " + visible + " IS NULL)"}
	for i, key := range keys {
		column, ok := c.Keys[key]
		if !ok {
			return Plan{}, errors.New("unmapped identity")
		}
		args = append(args, values[i])
		filters = append(filters, fmt.Sprintf("%s = $%d", quote(column), len(args)))
	}
	query := fmt.Sprintf("SELECT %s FROM %s.%s WHERE %s LIMIT %d", strings.Join(fields, ", "), quote(b.Schema), quote(b.Relation), strings.Join(filters, " AND "), historyLimit+1)
	return Plan{SQL: query, Args: args}, nil
}

func (c historyConfig) read(ctx context.Context, db SnapshotDB, keys, values []string, cut int64) ([]task.Change, error) {
	plan, err := c.plan(keys, values, cut)
	if err != nil {
		return nil, err
	}
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	rows, err := tx.QueryContext(ctx, plan.SQL, plan.Args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	changes, err := c.scan(rows)
	if err != nil {
		return nil, err
	}
	return changes, tx.Commit()
}

func (c historyConfig) scan(rows *sql.Rows) ([]task.Change, error) {
	changes := make([]task.Change, 0)
	for rows.Next() {
		if len(changes) == historyLimit {
			return nil, task.ErrHistoryLimit
		}
		var change task.Change
		var from, to, scope *string
		dest := []any{&change.Available, &change.ID, &change.Revision, &change.Occurred, &from, &to}
		if c.Binding.Columns["retracted"] != "" {
			dest = append(dest, &change.Retracted)
		}
		if c.Binding.Columns["position"] != "" {
			dest = append(dest, &scope, &change.Position)
		}
		if err := rows.Scan(dest...); err != nil {
			return nil, err
		}
		if from != nil {
			change.From = *from
		}
		if to != nil {
			change.To = *to
		}
		if scope != nil {
			change.Scope = *scope
		}
		changes = append(changes, change)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return changes, nil
}
