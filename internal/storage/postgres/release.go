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
	return s.ListReleases(ctx, scope, definition, catalog.ReleaseFilter{Before: before, Limit: limit})
}

// ListReleases leaves the original read path independent of audit privileges.
func (s Store) ListReleases(ctx context.Context, scope, definition string, filter catalog.ReleaseFilter) ([]catalog.Release, error) {
	args := []any{scope, definition, filter.Before, filter.Limit}
	query := `SELECT ` + releaseColumns + `
 FROM publications p JOIN definition_versions v ON v.id=p.version_id
 WHERE p.scope_ref=$1 AND p.definition_id=$2 AND (NULLIF($3,'') IS NULL OR
 (p.effective_from,p.id)<(SELECT effective_from,id FROM publications
 WHERE scope_ref=$1 AND definition_id=$2 AND id=NULLIF($3,'')::uuid))
 `
	if filter.RequestID != "" {
		query += ` AND EXISTS (SELECT 1 FROM audit_events a
 WHERE a.request_id=$5 AND a.target_kind='publication' AND a.target_ref=p.id::text
 AND a.actor_ref=p.actor_ref AND a.action=p.action AND a.outcome='ok')`
		args = append(args, filter.RequestID)
	}
	rows, err := s.DB.QueryContext(ctx, query+` ORDER BY p.effective_from DESC,p.id DESC LIMIT $4`, args...)
	return collectDirectory(rows, err, func(row directoryRows, r *catalog.Release) error {
		r.RequestID = filter.RequestID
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
	var raw, frozen []byte
	err := s.DB.QueryRowContext(ctx, `SELECT `+releaseColumns+`,v.body,v.validation->'binding_digests'
 FROM publications p JOIN definition_versions v ON v.id=p.version_id
 WHERE p.scope_ref=$1 AND p.definition_id=$2 AND p.id=$3`, scope, definition, pub).
		Scan(&r.Publication, &r.Version, &r.Revision, &r.Active, &r.Action, &at, &raw, &frozen)
	if errors.Is(err, sql.ErrNoRows) {
		return r, catalog.ErrBindingNotFound
	}
	if err != nil {
		return r, err
	}
	r.Declaration = raw
	r.From = at.UnixMicro()
	r.Scope = scope
	err = loadReleaseBindings(ctx, s.DB, &r, frozen)
	if err == nil {
		err = r.Validate()
	}
	return r, err
}

// rollbackVersion checks the immutable target under the definition lock.
// Use the transaction connection even when the metadata pool has only one slot.
func (s Store) rollbackVersion(ctx context.Context, tx *sql.Tx, c catalog.Change, projectOnly bool) (string, error) {
	var target catalog.ReleaseSnapshot
	var frozen []byte
	target.Scope = c.Scope
	err := tx.QueryRowContext(ctx, `SELECT p.version_id,v.body,v.validation->'binding_digests'
 FROM publications p JOIN definition_versions v ON v.id=p.version_id
 WHERE p.definition_id=$1 AND p.scope_ref=$2 AND p.version_id=$3
 AND p.effective_to IS NOT NULL LIMIT 1`, c.Definition, c.Scope, c.RollbackTo).
		Scan(&target.Version, &target.Declaration, &frozen)
	if err != nil {
		return "", err
	}
	if err := loadReleaseBindings(ctx, tx, &target, frozen); err != nil {
		return "", err
	}
	// The lifecycle-only Store API also permits definitions without any sources.
	if projectOnly || target.Elapsed != nil || len(target.HTTP)+len(target.Datasets) != 0 {
		if err := target.Validate(); err != nil {
			return "", err
		}
		if err := s.validatePublication(target.BoundDraft, c.InterfaceError); err != nil {
			return "", err
		}
	}
	return activate(ctx, tx, c, target.Version)
}

type releaseReader interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func loadReleaseBindings(ctx context.Context, db releaseReader, r *catalog.ReleaseSnapshot, frozen []byte) error {
	var body struct {
		Elapsed json.RawMessage `json:"elapsed"`
	}
	if err := json.Unmarshal(r.Declaration, &body); err != nil {
		return err
	}
	if len(body.Elapsed) > 0 {
		spec, err := parseElapsed(body.Elapsed)
		if err != nil {
			return err
		}
		r.Elapsed = &spec
	}
	// Releases predating the frozen directory retain per-row checks.
	var want map[string]string
	if frozen != nil && (json.Unmarshal(frozen, &want) != nil || want == nil) {
		return catalog.ErrBindingIntegrity
	}
	return loadVersionBindings(ctx, db, r, want)
}

func loadVersionBindings(ctx context.Context, db releaseReader, r *catalog.ReleaseSnapshot, want map[string]string) error {
	r.HTTP = []catalog.HTTPBinding{}
	rows, err := db.QueryContext(ctx, `SELECT dataset_code,adapter,source_ref,resource_ref,mapping,digest,
 COALESCE(capabilities->'read_only'='true'::jsonb,false) FROM bindings WHERE version_id=$1 AND scope_ref=$2 ORDER BY dataset_code LIMIT 65`, r.Version, r.Scope)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		if err = appendBinding(rows, &r.BoundDraft, want); err != nil {
			return err
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if want != nil && len(want) != len(r.HTTP)+len(r.Datasets) {
		return catalog.ErrBindingIntegrity
	}
	return nil
}

func appendBinding(row directoryRows, d *catalog.BoundDraft, want map[string]string) error {
	var b catalog.DatasetBinding
	var mapping []byte
	var digest string
	var readOnly bool
	if err := row.Scan(&b.Dataset, &b.Adapter, &b.Source, &b.Resource, &mapping, &digest, &readOnly); err != nil {
		return err
	}
	if !readOnly || want != nil && want[b.Dataset] != digest {
		return catalog.ErrBindingIntegrity
	}
	verified, err := (storedBinding{digest: digest}).restore(b, mapping)
	if err != nil {
		return err
	}
	if verified.http != nil {
		d.HTTP = append(d.HTTP, *verified.http)
	} else {
		d.Datasets = append(d.Datasets, verified.dataset)
	}
	return nil
}
