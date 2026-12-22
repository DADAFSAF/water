package postgres

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/DADAFSAF/water/internal/task"
)

func (c historyConfig) readSnapshot(ctx context.Context, db SnapshotDB, keys []string, in task.Request) ([]task.Change, *task.TrackCoverage, error) {
	plan, err := c.plan(keys, in.Values, *in.Cutoff)
	if err != nil {
		return nil, nil, err
	}
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = tx.Rollback() }()
	coverage, err := c.readTrackCoverage(ctx, tx, keys, in, plan.Args)
	if err != nil || coverage == nil {
		return nil, coverage, err
	}
	rows, err := tx.QueryContext(ctx, plan.SQL, plan.Args...)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = rows.Close() }()
	changes, err := c.scan(rows)
	if err != nil {
		return nil, nil, err
	}
	return changes, coverage, tx.Commit()
}

func (c historyConfig) readTrackCoverage(ctx context.Context, tx *sql.Tx, keys []string, in task.Request, args []any) (*task.TrackCoverage, error) {
	where := []string{quote(c.Binding.Project) + "=$1", "(available_at_us <= $2 OR available_at_us IS NULL)"}
	for i, key := range keys {
		where = append(where, fmt.Sprintf("%s=$%d", quote(c.Keys[key]), i+3))
	}
	where = append(where, fmt.Sprintf("window_start_us=$%d AND window_end_us=$%d", len(args)+1, len(args)+2))
	// A missing clock cannot be ordered against any known witness. Keep it
	// ahead of dated rows, and read at most two rows to detect a tied latest.
	latest := "SELECT initial_state,complete,evidence_ref,available_at_us IS NOT NULL AS dated FROM " + quote(c.Binding.Schema) + "." + quote(c.CoverageRelation) + " WHERE " +
		strings.Join(where, " AND ") + " ORDER BY available_at_us DESC NULLS FIRST FETCH FIRST 1 ROW WITH TIES"
	statement := "SELECT initial_state,complete,evidence_ref,dated FROM (" + latest + ") AS witnesses LIMIT 2"
	rows, err := tx.QueryContext(ctx, statement, append(args, *in.Start, *in.End)...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		return nil, rows.Err()
	}
	var initial, evidence sql.NullString
	var complete sql.NullBool
	var dated bool
	if err := rows.Scan(&initial, &complete, &evidence, &dated); err != nil {
		return nil, err
	}
	if !dated || strings.TrimSpace(evidence.String) == "" || !complete.Valid || strings.TrimSpace(initial.String) == "" || rows.Next() {
		return nil, task.ErrInvalidTrackCoverage
	}
	return &task.TrackCoverage{Initial: initial.String, Complete: complete.Bool, Evidence: evidence.String}, rows.Err()
}
