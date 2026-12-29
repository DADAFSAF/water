package postgres

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"

	"github.com/DADAFSAF/water/internal/catalog"
	"github.com/DADAFSAF/water/internal/jsoncheck"
)

func datasetDigest(b catalog.DatasetBinding) string {
	data, _ := json.Marshal(b)
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

func publishDatasetBinding(ctx context.Context, tx *sql.Tx, version, scope string, b catalog.DatasetBinding, digest string) error {
	mapping, err := json.Marshal(b.DatasetMapping)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO bindings(version_id,scope_ref,dataset_code,source_ref,adapter,resource_ref,mapping,capabilities,digest)
 VALUES($1,$2,$3,$4,$5,$6,$7,'{"read_only":true}',$8)`,
		version, scope, b.Dataset, b.Source, b.Adapter, b.Resource, mapping, digest)
	return err
}

// ReadDatasetBinding resolves an immutable PG or ES mapping within the publication scope.
func (s Store) ReadDatasetBinding(ctx context.Context, scope, pub, dataset string) (catalog.PublishedDatasetBinding, error) {
	row, err := s.readStoredBinding(ctx, scope, pub, dataset)
	if err != nil {
		return catalog.PublishedDatasetBinding{}, err
	}
	if row.http != nil {
		return catalog.PublishedDatasetBinding{}, catalog.ErrBindingNotFound
	}
	return catalog.PublishedDatasetBinding{ID: row.id, Digest: row.digest, DatasetBinding: row.dataset}, nil
}

func restoreDataset(b *catalog.DatasetBinding, mapping []byte, digest string) bool {
	return jsoncheck.Decode(mapping, &b.DatasetMapping, jsoncheck.NonNull) && b.Validate() == nil && datasetDigest(*b) == digest
}
