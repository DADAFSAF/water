package migrations

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"embed"
	"errors"
	"fmt"
)

//go:embed *.sql
var files embed.FS

// Apply verifies existing migrations and applies missing ones atomically.
func Apply(ctx context.Context, db *sql.DB) (err error) {
	tx, e := db.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer func() {
		if rollbackErr := tx.Rollback(); rollbackErr != nil && !errors.Is(rollbackErr, sql.ErrTxDone) {
			err = errors.Join(err, rollbackErr)
		}
	}()
	if _, e = tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock(87432901)"); e != nil {
		return e
	}
	if _, e = tx.ExecContext(ctx, "CREATE TABLE IF NOT EXISTS water_migrations(name text PRIMARY KEY,digest text NOT NULL)"); e != nil {
		return e
	}
	if err := applyFiles(ctx, tx); err != nil {
		return err
	}
	return tx.Commit()
}
func applyFiles(ctx context.Context, tx *sql.Tx) error {
	entries, e := files.ReadDir(".")
	if e != nil {
		return e
	}
	for _, f := range entries {
		name := f.Name()
		if err := applyFile(ctx, tx, name); err != nil {
			return err
		}
	}
	return nil
}
func applyFile(ctx context.Context, tx *sql.Tx, name string) error {
	data, e := files.ReadFile(name)
	if e != nil {
		return e
	}
	sum := fmt.Sprintf("%x", sha256.Sum256(data))
	var saved string
	e = tx.QueryRowContext(ctx, "SELECT digest FROM water_migrations WHERE name=$1", name).Scan(&saved)
	if e == nil {
		if sum != saved {
			return fmt.Errorf("migration changed: %s", name)
		}
		return nil
	}
	if !errors.Is(e, sql.ErrNoRows) {
		return e
	}
	if _, e = tx.ExecContext(ctx, string(data)); e != nil {
		return fmt.Errorf("%s: %w", name, e)
	}

	_, e = tx.ExecContext(ctx, "INSERT INTO water_migrations VALUES ($1,$2)", name, sum)
	return e
}
