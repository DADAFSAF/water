package postgres

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/DADAFSAF/water/internal/catalog"
)

const releaseColumns = `p.id,p.version_id,v.draft_rev,p.effective_to IS NULL,p.action,p.effective_from`

// ReleaseHistory pages through activations, including repeated use of a version.
func (s Store) ReleaseHistory(ctx context.Context, scope, definition, before string, limit int) ([]catalog.Release, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT `+releaseColumns+`
 FROM publications p JOIN definition_versions v ON v.id=p.version_id
 WHERE p.scope_ref=$1 AND p.definition_id=$2 AND (NULLIF($3,'') IS NULL OR
 (p.effective_from,p.id)<(SELECT effective_from,id FROM publications
 WHERE scope_ref=$1 AND definition_id=$2 AND id=NULLIF($3,'')::uuid))
 ORDER BY p.effective_from DESC,p.id DESC LIMIT $4`, scope, definition, before, limit)
	return collectDirectory(rows, err, func(row directoryRows, r *catalog.Release) error {
		var at time.Time
		err := row.Scan(&r.Publication, &r.Version, &r.Revision, &r.Active, &r.Action, &at)
		r.From = at.UnixMicro()
		return err
	})
}

// ReadRelease reads only the named scoped publication, never the mutable draft.
func (s Store) ReadRelease(ctx context.Context, scope, definition, pub string) (catalog.ReleaseSnapshot, error) {
	var r catalog.ReleaseSnapshot
	var at time.Time
	var raw []byte
	err := s.DB.QueryRowContext(ctx, `SELECT `+releaseColumns+`,v.body
 FROM publications p JOIN definition_versions v ON v.id=p.version_id
 WHERE p.scope_ref=$1 AND p.definition_id=$2 AND p.id=$3`, scope, definition, pub).
		Scan(&r.Publication, &r.Version, &r.Revision, &r.Active, &r.Action, &at, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return r, catalog.ErrBindingNotFound
	}
	if err != nil {
		return r, err
	}
	r.Declaration = raw
	r.From = at.UnixMicro()
	r.Scope = scope
	err = loadReleaseBindings(ctx, s.DB, &r)
	if err == nil {
		err = r.Validate()
	}
	return r, err
}

// rollbackVersion checks the immutable target under the definition lock.
// Use the transaction connection even when the metadata pool has only one slot.
func (s Store) rollbackVersion(ctx context.Context, tx *sql.Tx, c catalog.Change, projectOnly bool) (string, error) {
	var target catalog.ReleaseSnapshot
	target.Scope = c.Scope
	err := tx.QueryRowContext(ctx, `SELECT p.version_id,v.body
 FROM publications p JOIN definition_versions v ON v.id=p.version_id
 WHERE p.definition_id=$1 AND p.scope_ref=$2 AND p.version_id=$3
 AND p.effective_to IS NOT NULL LIMIT 1`, c.Definition, c.Scope, c.RollbackTo).
		Scan(&target.Version, &target.Declaration)
	if err != nil {
		return "", err
	}
	if err := loadReleaseBindings(ctx, tx, &target); err != nil {
		return "", err
	}
	// The lifecycle-only Store API also permits definitions without any sources.
	if projectOnly || target.Elapsed != nil || len(target.HTTP)+len(target.Datasets) != 0 {
		if err := target.Validate(); err != nil {
			return "", err
		}
		if err := s.validatePublication(target.BoundDraft); err != nil {
			return "", err
		}
	}
	return activate(ctx, tx, c, target.Version)
}

type releaseReader interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func loadReleaseBindings(ctx context.Context, db releaseReader, r *catalog.ReleaseSnapshot) error {
	var body struct {
		Elapsed *catalog.ElapsedSpec `json:"elapsed"`
	}
	if err := json.Unmarshal(r.Declaration, &body); err != nil {
		return err
	}
	r.Elapsed = body.Elapsed
	r.HTTP = []catalog.HTTPBinding{}
	rows, err := db.QueryContext(ctx, `SELECT dataset_code,adapter,source_ref,resource_ref,mapping,digest,
 capabilities->'read_only'='true'::jsonb FROM bindings WHERE version_id=$1 AND scope_ref=$2 ORDER BY dataset_code LIMIT 65`, r.Version, r.Scope)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		if err = appendBinding(rows, &r.BoundDraft); err != nil {
			return err
		}
	}
	return rows.Err()
}

func appendBinding(row directoryRows, d *catalog.BoundDraft) error {
	var b catalog.DatasetBinding
	var mapping []byte
	var digest string
	var readOnly bool
	if err := row.Scan(&b.Dataset, &b.Adapter, &b.Source, &b.Resource, &mapping, &digest, &readOnly); err != nil {
		return err
	}
	if !readOnly {
		return catalog.ErrInvalidBinding
	}
	if b.Adapter == "http" {
		return appendHTTP(d, b, mapping, digest)
	}
	if json.Unmarshal(mapping, &b.DatasetMapping) != nil || datasetDigest(b) != digest {
		return catalog.ErrInvalidBinding
	}
	d.Datasets = append(d.Datasets, b)
	return nil
}

func appendHTTP(d *catalog.BoundDraft, b catalog.DatasetBinding, mapping []byte, digest string) error {
	h := catalog.HTTPBinding{Dataset: b.Dataset, Service: b.Source, Path: b.Resource}
	if restoreHTTP(&h, mapping, digest) != nil {
		return catalog.ErrInvalidBinding
	}
	d.HTTP = append(d.HTTP, h)
	return nil
}
