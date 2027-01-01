package postgres

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
)

const operationNamespace = "_water_operation_configuration"
const operationKind = "operation_configuration"

// SaveOperationConfig writes an explicitly saved non-project operation configuration.
func (s Store) SaveOperationConfig(ctx context.Context, key, actor string, value json.RawMessage) error {
	var id string
	err := s.DB.QueryRowContext(ctx, `INSERT INTO definitions(namespace,code,kind,owner_ref,draft)
		VALUES($1,$2,$3,$4,$5)
		ON CONFLICT(namespace,code) DO UPDATE SET draft=excluded.draft,
		draft_rev=definitions.draft_rev+1,updated_at=now() WHERE definitions.kind=$3
		RETURNING id`, operationNamespace, key, operationKind, actor, value).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return errors.New("operation configuration key conflicts with an existing definition")
	}
	return err
}

// ReadOperationConfig returns only records written by the non-project configuration API.
func (s Store) ReadOperationConfig(ctx context.Context, key string) (json.RawMessage, error) {
	var value json.RawMessage
	err := s.DB.QueryRowContext(ctx, `SELECT draft FROM definitions WHERE namespace=$1 AND code=$2 AND kind=$3`,
		operationNamespace, key, operationKind).Scan(&value)
	return value, err
}
