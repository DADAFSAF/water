package postgres

import (
	"context"
	"database/sql"
	"errors"

	"github.com/DADAFSAF/water/internal/catalog"
)

// A single metadata snapshot covers the selected row and the frozen directory.
// Old versions without binding_digests retain their per-row validation.
const readStoredBindingSQL = `
SELECT COALESCE(b.id::text,''),$3::text,COALESCE(b.adapter,''),COALESCE(b.source_ref,''),
 COALESCE(b.resource_ref,''),b.mapping,COALESCE(b.digest,''),
 COALESCE(b.capabilities->'read_only'='true'::jsonb AND (
 NOT (v.validation ? 'binding_digests') OR
 (SELECT count(*)=count(DISTINCT x.dataset_code)
    AND jsonb_object_agg(x.dataset_code,x.digest)=v.validation->'binding_digests'
  FROM bindings x WHERE x.version_id=p.version_id AND x.scope_ref=p.scope_ref)
 ),false),count(*) OVER ()
FROM publications p JOIN definition_versions v ON v.id=p.version_id
LEFT JOIN bindings b ON b.version_id=p.version_id AND b.scope_ref=p.scope_ref AND b.dataset_code=$3
WHERE p.scope_ref=$1 AND p.id=$2
 AND (b.id IS NOT NULL OR (v.validation->'binding_digests') ? $3) LIMIT 1`

type storedBinding struct {
	id, digest string
	http       *catalog.HTTPBinding
	dataset    catalog.DatasetBinding
}

func (s Store) readStoredBinding(ctx context.Context, scope, pub, dataset string) (storedBinding, error) {
	var row storedBinding
	var b catalog.DatasetBinding
	var mapping []byte
	var intact bool
	var matches int
	err := s.DB.QueryRowContext(ctx, readStoredBindingSQL, scope, pub, dataset).Scan(&row.id, &b.Dataset, &b.Adapter, &b.Source, &b.Resource, &mapping, &row.digest, &intact, &matches)
	if errors.Is(err, sql.ErrNoRows) {
		return storedBinding{}, catalog.ErrBindingNotFound
	}
	if err != nil {
		return storedBinding{}, err
	}
	if !intact || matches != 1 {
		return storedBinding{}, catalog.ErrBindingIntegrity
	}
	return row.restore(b, mapping)
}

// restore applies identical legacy checks to one lookup and a complete release.
func (row storedBinding) restore(b catalog.DatasetBinding, mapping []byte) (storedBinding, error) {
	switch b.Adapter {
	case "http":
		row.http = &catalog.HTTPBinding{Dataset: b.Dataset, Service: b.Source, Path: b.Resource}
		if restoreHTTP(row.http, mapping, row.digest) != nil {
			return storedBinding{}, catalog.ErrBindingIntegrity
		}
	case "postgres", "elasticsearch":
		if !restoreDataset(&b, mapping, row.digest) {
			return storedBinding{}, catalog.ErrBindingIntegrity
		}
		row.dataset = b
	default:
		return storedBinding{}, catalog.ErrUnknownAdapter
	}
	return row, nil
}

// ReadSourceBinding converts the verified legacy representation without rehashing it.
func (s Store) ReadSourceBinding(ctx context.Context, scope, pub, dataset string) (catalog.PublishedSourceBinding, error) {
	row, err := s.readStoredBinding(ctx, scope, pub, dataset)
	if err != nil {
		return catalog.PublishedSourceBinding{}, err
	}
	var b catalog.SourceBinding
	if row.http != nil {
		b, err = row.http.SourceBinding()
	} else {
		b, err = row.dataset.SourceBinding()
	}
	if err != nil {
		return catalog.PublishedSourceBinding{}, err
	}
	return catalog.PublishedSourceBinding{ID: row.id, Digest: row.digest, SourceBinding: b}, nil
}
