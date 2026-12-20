package postgres

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/DADAFSAF/water/internal/catalog"
)

func datasetDigest(b catalog.DatasetBinding) string {
	data, _ := json.Marshal(b)
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

func publishDatasetBinding(ctx context.Context, tx *sql.Tx, version, scope string, b catalog.DatasetBinding) error {
	mapping, err := json.Marshal(b.DatasetMapping)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO bindings(version_id,scope_ref,dataset_code,source_ref,adapter,resource_ref,mapping,capabilities,digest)
 VALUES($1,$2,$3,$4,$5,$6,$7,'{"read_only":true}',$8)
 ON CONFLICT (version_id,scope_ref,dataset_code,source_ref) DO NOTHING`,
		version, scope, b.Dataset, b.Source, b.Adapter, b.Resource, mapping, datasetDigest(b))
	return err
}

// ReadDatasetBinding resolves an immutable PG or ES mapping within the publication scope.
func (s Store) ReadDatasetBinding(ctx context.Context, scope, pub, dataset string) (catalog.PublishedDatasetBinding, error) {
	var b catalog.PublishedDatasetBinding
	var mapping []byte
	var matches int
	err := s.DB.QueryRowContext(ctx, `SELECT b.id,b.dataset_code,b.adapter,b.source_ref,b.resource_ref,b.mapping,b.digest,count(*) OVER ()
 FROM publications p JOIN bindings b ON b.version_id=p.version_id AND b.scope_ref=p.scope_ref
 WHERE p.scope_ref=$1 AND p.id=$2 AND b.dataset_code=$3 LIMIT 1`, scope, pub, dataset).
		Scan(&b.ID, &b.Dataset, &b.Adapter, &b.Source, &b.Resource, &mapping, &b.Digest, &matches)
	if errors.Is(err, sql.ErrNoRows) {
		return catalog.PublishedDatasetBinding{}, catalog.ErrBindingNotFound
	}
	if err != nil {
		return catalog.PublishedDatasetBinding{}, err
	}
	if matches != 1 {
		return catalog.PublishedDatasetBinding{}, catalog.ErrInvalidBinding
	}
	if b.Adapter == "http" {
		return catalog.PublishedDatasetBinding{}, catalog.ErrBindingNotFound
	}
	if json.Unmarshal(mapping, &b.DatasetMapping) != nil || b.Validate() != nil || datasetDigest(b.DatasetBinding) != b.Digest {
		return catalog.PublishedDatasetBinding{}, catalog.ErrInvalidBinding
	}
	return b, nil
}
