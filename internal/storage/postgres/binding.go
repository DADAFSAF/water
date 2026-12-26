package postgres

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/DADAFSAF/water/internal/catalog"
	"github.com/DADAFSAF/water/internal/jsoncheck"
	"github.com/DADAFSAF/water/internal/source"
	"github.com/DADAFSAF/water/internal/workflow"
)

type draft struct {
	YAML     string              `json:"yaml"`
	Bindings *catalog.BoundDraft `json:"bindings,omitempty"`
}

func bindingDigest(b catalog.HTTPBinding) string {
	// Omitted optional declarations preserve the original binding digest.
	data, _ := json.Marshal(b)
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

func publishBindings(ctx context.Context, tx *sql.Tx, version string, bindings catalog.BoundDraft, reused bool, digests map[string]string) error {
	if reused {
		// After rollback a new activation must reuse exactly the frozen set.
		// In particular, never fill a missing historical row from the draft.
		stored := catalog.ReleaseSnapshot{BoundDraft: catalog.BoundDraft{Scope: bindings.Scope, Elapsed: bindings.Elapsed}}
		stored.Version = version
		if err := loadVersionBindings(ctx, tx, &stored, digests); err != nil {
			return err
		}
		return stored.Validate()
	}
	if err := publishHTTPBindings(ctx, tx, version, bindings, digests); err != nil {
		return err
	}
	for _, b := range bindings.Datasets {
		if err := publishDatasetBinding(ctx, tx, version, bindings.Scope, b, digests[b.Dataset]); err != nil {
			return err
		}
	}
	return nil
}

func bindingDigests(d *catalog.BoundDraft) map[string]string {
	if d == nil {
		return map[string]string{}
	}
	out := make(map[string]string, len(d.HTTP)+len(d.Datasets))
	for _, b := range d.HTTP {
		out[b.Dataset] = bindingDigest(b)
	}
	for _, b := range d.Datasets {
		out[b.Dataset] = datasetDigest(b)
	}
	return out
}

type httpMapping struct {
	Contract  string                 `json:"contract"`
	MemberSum *catalog.MemberSumSpec `json:"member_sum,omitempty"`
	Analysis  *workflow.Plan         `json:"analysis,omitempty"`
}

func restoreHTTP(b *catalog.HTTPBinding, raw []byte, digest string) error {
	var mapping httpMapping
	if !jsoncheck.Decode(raw, &mapping, catalog.BindingNull) {
		return catalog.ErrInvalidBinding
	}
	b.Contract, b.MemberSum, b.Analysis = mapping.Contract, mapping.MemberSum, mapping.Analysis
	if !b.Valid() || bindingDigest(*b) != digest {
		return catalog.ErrInvalidBinding
	}
	return nil
}

func publishHTTPBindings(ctx context.Context, tx *sql.Tx, version string, bindings catalog.BoundDraft, digests map[string]string) error {
	for _, b := range bindings.HTTP {
		mapping, err := json.Marshal(httpMapping{b.Contract, b.MemberSum, b.Analysis})
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO bindings(version_id,scope_ref,dataset_code,source_ref,adapter,resource_ref,mapping,capabilities,digest)
  VALUES($1,$2,$3,$4,'http',$5,$6::jsonb,'{"read_only":true}',$7)`,
			version, bindings.Scope, b.Dataset, b.Service, b.Path, string(mapping), digests[b.Dataset])
		if err != nil {
			return err
		}
	}
	return nil
}

// Only the selected digest is checked on a data read. Full release reads
// additionally validate that no other dataset was lost or added.
const bindingIntegritySQL = `COALESCE(b.capabilities->'read_only'='true'::jsonb
 AND (NOT (v.validation ? 'binding_digests')
 OR v.validation->'binding_digests'->>b.dataset_code=b.digest),false)`

// ReadHTTPBinding resolves one dataset against a publication in its original scope.
func (s Store) ReadHTTPBinding(ctx context.Context, scope, pub, dataset string) (catalog.PublishedHTTPBinding, error) {
	var b catalog.PublishedHTTPBinding
	var matches int
	var intact bool
	var adapter string
	var mapping []byte
	err := s.DB.QueryRowContext(ctx, `SELECT b.id,b.dataset_code,b.source_ref,b.resource_ref,b.mapping,b.digest,`+bindingIntegritySQL+`,count(*) OVER (),b.adapter
    FROM publications p JOIN definition_versions v ON v.id=p.version_id JOIN bindings b ON b.version_id=p.version_id AND b.scope_ref=p.scope_ref
    WHERE p.scope_ref=$1 AND p.id=$2 AND b.dataset_code=$3 LIMIT 1`, scope, pub, dataset).
		Scan(&b.ID, &b.Dataset, &b.Service, &b.Path, &mapping, &b.Digest, &intact, &matches, &adapter)
	if errors.Is(err, sql.ErrNoRows) {
		return catalog.PublishedHTTPBinding{}, catalog.ErrBindingNotFound
	}
	if err != nil {
		return catalog.PublishedHTTPBinding{}, err
	}
	if !intact || matches != 1 {
		return catalog.PublishedHTTPBinding{}, catalog.ErrInvalidBinding
	}
	if adapter != "http" {
		return catalog.PublishedHTTPBinding{}, source.ErrObservationUnsupported
	}
	if restoreHTTP(&b.HTTPBinding, mapping, b.Digest) != nil {
		return catalog.PublishedHTTPBinding{}, catalog.ErrInvalidBinding
	}
	return b, nil
}

// ReadElapsedSpec resolves elapsed-time roles by immutable publication and scope.
func (s Store) ReadElapsedSpec(ctx context.Context, scope, pub string) (catalog.ElapsedSpec, error) {
	var data []byte
	err := s.DB.QueryRowContext(ctx, `SELECT v.body->'elapsed'
  FROM publications p JOIN definition_versions v ON p.version_id=v.id
  WHERE p.scope_ref=$1 AND p.id=$2`, scope, pub).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && len(data) == 0) {
		return catalog.ElapsedSpec{}, catalog.ErrElapsedNotFound
	}
	if err != nil {
		return catalog.ElapsedSpec{}, err
	}
	return parseElapsed(data)
}

// ReadProjectDraft reads a project's bound draft and open publication together.
func (s Store) ReadProjectDraft(ctx context.Context, scope, code string) (catalog.ProjectDraft, error) {
	var result catalog.ProjectDraft
	var raw []byte
	err := s.DB.QueryRowContext(ctx, `SELECT d.id,d.draft_rev,d.draft,COALESCE(p.id::text,''),COALESCE(v.draft_rev,0)
 FROM definitions d LEFT JOIN publications p
 ON p.definition_id=d.id AND p.scope_ref=$1 AND p.effective_to IS NULL
 LEFT JOIN definition_versions v ON v.id=p.version_id
 WHERE d.namespace=$1 AND d.code=$2 AND d.draft->'bindings'->>'scope'=$1`, scope, code).
		Scan(&result.Definition, &result.Revision, &raw, &result.ActivePublication, &result.ActiveRevision)
	if errors.Is(err, sql.ErrNoRows) {
		return result, catalog.ErrProjectDraftNotFound
	}
	if err != nil {
		return result, err
	}
	var stored draft
	if !decodeStoredDraft(raw, &stored) || stored.Bindings == nil {
		return result, catalog.ErrInvalidBinding
	}
	result.YAML, result.BoundDraft = stored.YAML, *stored.Bindings
	return result, nil
}

func parseElapsed(data []byte) (catalog.ElapsedSpec, error) {
	var spec catalog.ElapsedSpec
	if !jsoncheck.Decode(data, &spec, jsoncheck.NonNull) || !spec.Valid() {
		return catalog.ElapsedSpec{}, catalog.ErrInvalidBinding
	}
	return spec, nil
}

func decodeStoredDraft(raw []byte, dst *draft) bool {
	ok := jsoncheck.Decode(raw, dst, func(path []string) bool {
		// Historical PG/ES-only drafts encoded a nil HTTP slice as JSON null.
		return len(path) == 2 && path[0] == "BINDINGS" && path[1] == "HTTP" || catalog.BindingNull(path)
	})
	if !ok || dst.Bindings == nil {
		return ok
	}
	if dst.Bindings.HTTP == nil {
		dst.Bindings.HTTP = []catalog.HTTPBinding{}
	}
	return dst.Bindings.Validate() == nil
}
