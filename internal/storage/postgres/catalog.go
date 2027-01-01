package postgres

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/DADAFSAF/water/internal/catalog"
	"github.com/DADAFSAF/water/internal/core/semantic"
)

// Store requires a live metadata database connection.
type Store struct {
	DB                *sql.DB
	ValidateSources   func(catalog.BoundDraft) error
	ValidateTemplates func(catalog.BoundDraft) error
}

var _ catalog.Store = Store{}

// Save stores the validated lifecycle source. Revision zero creates a draft.
func (s Store) Save(ctx context.Context, actor, code string, src []byte, rev int64) (string, error) {
	return s.saveDraft(ctx, actor, code, draft{YAML: string(src)}, rev, false)
}

// SaveBound stores the declaration and its project-scoped HTTP binding draft together.
func (s Store) SaveBound(ctx context.Context, actor, code string, src []byte, rev int64, bindings catalog.BoundDraft) (string, error) {
	if err := bindings.Validate(); err != nil {
		return "", err
	}
	return s.saveDraft(ctx, actor, code, draft{YAML: string(src), Bindings: &bindings}, rev, false)
}

// SaveProjectDraft manages only drafts originally bound to the supplied project.
func (s Store) SaveProjectDraft(ctx context.Context, actor, code string, src []byte, rev int64, bindings catalog.BoundDraft) (string, error) {
	if err := bindings.Validate(); err != nil {
		return "", err
	}
	return s.saveDraft(ctx, actor, code, draft{YAML: string(src), Bindings: &bindings}, rev, true)
}

func (s Store) saveDraft(ctx context.Context, actor, code string, value draft, rev int64, projectOnly bool) (string, error) {
	d, err := validateDeclaration(value, projectOnly)
	if err != nil {
		return "", err
	}
	if actor == "" || code == "" || rev < 0 || d.Namespace == operationNamespace {
		return "", errors.New("invalid draft metadata")
	}
	data, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	var id string
	if rev == 0 {
		err = s.DB.QueryRowContext(ctx, `INSERT INTO definitions(namespace,code,kind,owner_ref,draft)
		  VALUES($1,$2,'lifecycle',$3,$4) ON CONFLICT DO NOTHING RETURNING id`, d.Namespace, code, actor, data).Scan(&id)
	} else {
		err = s.DB.QueryRowContext(ctx, `UPDATE definitions SET draft=draft || $1::jsonb,draft_rev=draft_rev+1,updated_at=now()
		   WHERE namespace=$2 AND code=$3 AND draft_rev=$4 AND
		   ($1::jsonb->'bindings' IS NULL OR (NOT $5::boolean AND draft->'bindings' IS NULL) OR draft->'bindings'->>'scope'=$1::jsonb->'bindings'->>'scope')
		   RETURNING id`, data, d.Namespace, code, rev, projectOnly).Scan(&id)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return "", catalog.ErrConflict
	}
	return id, err
}

// Switch changes the active version and records its audit event atomically.
func (s Store) Switch(ctx context.Context, c catalog.Change) (string, error) {
	return s.switchPublication(ctx, c, false)
}

// SwitchProjectDraft changes a publication only for a draft bound to its project.
func (s Store) SwitchProjectDraft(ctx context.Context, c catalog.Change) (string, error) {
	return s.switchPublication(ctx, c, true)
}

func (s Store) switchPublication(ctx context.Context, c catalog.Change, projectOnly bool) (pub string, err error) {
	if c.Scope == "" || c.Actor == "" || c.RequestID == "" {
		return "", errors.New("missing publication context")
	}
	tx, e := s.DB.BeginTx(ctx, nil)
	if e != nil {
		return "", e
	}
	defer func() {
		if rollbackErr := tx.Rollback(); rollbackErr != nil && !errors.Is(rollbackErr, sql.ErrTxDone) {
			err = errors.Join(err, rollbackErr)
		}
	}()
	pub, err = s.switchVersion(ctx, tx, c, projectOnly)
	if err != nil {
		return "", err
	}
	if err = tx.Commit(); err != nil {
		return "", errors.Join(catalog.ErrPublicationUnconfirmed, err)
	}
	return pub, nil
}

func (s Store) switchVersion(ctx context.Context, tx *sql.Tx, c catalog.Change, projectOnly bool) (string, error) {
	raw, err := lockDraft(ctx, tx, c, projectOnly)
	if err != nil {
		return "", err
	}
	if c.RollbackTo != "" {
		return s.rollbackVersion(ctx, tx, c, projectOnly)
	}
	if raw.Bindings != nil {
		if err := s.validatePublication(*raw.Bindings, c.InterfaceError); err != nil {
			return "", err
		}
	}
	digests := bindingDigests(raw.Bindings)
	version, reused, err := resolveVersion(ctx, tx, c, raw, digests)
	if err != nil {
		return "", err
	}
	if raw.Bindings != nil {
		if err := publishBindings(ctx, tx, version, *raw.Bindings, reused, digests); err != nil {
			return "", err
		}
	}
	return activate(ctx, tx, c, version)
}

func (s Store) validatePublication(bindings catalog.BoundDraft, interfaceError error) error {
	if len(bindings.HTTP) > 0 && interfaceError != nil {
		return interfaceError
	}
	if s.ValidateSources != nil {
		if err := s.ValidateSources(bindings); err != nil {
			return err
		}
	}
	return s.validateTemplatePublication(bindings)
}

func lockDraft(ctx context.Context, tx *sql.Tx, c catalog.Change, projectOnly bool) (draft, error) {
	var rev int64
	var raw []byte
	var value draft
	err := tx.QueryRowContext(ctx, "SELECT draft_rev,draft FROM definitions WHERE id=$1 AND (NOT $2::boolean OR draft->'bindings'->>'scope'=$3) FOR UPDATE", c.Definition, projectOnly, c.Scope).Scan(&rev, &raw)
	if err != nil {
		if projectOnly && errors.Is(err, sql.ErrNoRows) {
			err = catalog.ErrProjectDraftNotFound
		}
		return value, err
	}
	var current string
	err = tx.QueryRowContext(ctx, "SELECT id FROM publications WHERE definition_id=$1 AND scope_ref=$2 AND effective_to IS NULL", c.Definition, c.Scope).Scan(&current)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return value, err
	}
	if current != c.ExpectedPublication || rev != c.Revision {
		return value, catalog.ErrConflict
	}
	if c.RollbackTo != "" {
		return value, nil
	}
	if !decodeStoredDraft(raw, &value) || value.Bindings != nil && value.Bindings.Scope != c.Scope {
		return value, catalog.ErrInvalidBinding
	}
	return value, nil
}

func resolveVersion(ctx context.Context, tx *sql.Tx, c catalog.Change, raw draft, digests map[string]string) (string, bool, error) {
	d, err := semantic.Parse([]byte(raw.YAML))
	if err != nil {
		return "", false, err
	}
	if raw.Bindings != nil && !raw.Bindings.AcceptsDefinition(d) {
		return "", false, catalog.ErrInvalidBinding
	}
	snapshot := struct {
		semantic.Definition
		Elapsed *catalog.ElapsedSpec `json:"elapsed,omitempty"`
	}{Definition: d}
	if raw.Bindings != nil {
		snapshot.Elapsed = raw.Bindings.Elapsed
	}
	body, err := json.Marshal(snapshot)
	if err != nil {
		return "", false, err
	}
	return storeVersion(ctx, tx, c, body, digests)
}

// Persist the directory separately from the semantic body, preserving its
// historical digest. An unbound lifecycle definition has an empty directory.
func storeVersion(ctx context.Context, tx *sql.Tx, c catalog.Change, body []byte, frozen map[string]string) (string, bool, error) {
	raw, err := json.Marshal(frozen)
	if err != nil {
		return "", false, err
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(body))
	_, err = tx.ExecContext(ctx, `INSERT INTO definition_versions(definition_id,version_no,draft_rev,body,validation,digest,author_ref)
 VALUES($1,$2,$2,$3,jsonb_build_object('schema',true,'binding_digests',$6::jsonb),$4,$5)
 ON CONFLICT(definition_id,draft_rev) DO NOTHING`, c.Definition, c.Revision, body, digest, c.Actor, raw)
	if err != nil {
		return "", false, err
	}
	var version string
	var reused bool
	err = tx.QueryRowContext(ctx, `SELECT v.id, EXISTS(
 SELECT 1 FROM publications p WHERE p.version_id=v.id AND p.scope_ref=$4)
 FROM definition_versions v WHERE v.definition_id=$1 AND v.draft_rev=$2 AND v.digest=$3
 AND (NOT (v.validation ? 'binding_digests') OR v.validation->'binding_digests'=$5::jsonb)`, c.Definition, c.Revision, digest, c.Scope, raw).Scan(&version, &reused)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, catalog.ErrInvalidBinding
	}
	return version, reused, err
}

func activate(ctx context.Context, tx *sql.Tx, c catalog.Change, version string) (string, error) {
	current := c.ExpectedPublication
	action := "publish"
	if c.RollbackTo != "" {
		action = "rollback"
	}
	var e error
	var at time.Time
	if current != "" {
		e = tx.QueryRowContext(ctx, "UPDATE publications SET effective_to=greatest(clock_timestamp(),effective_from+interval '1 microsecond') WHERE id=$1 AND version_id<>$2 RETURNING effective_to", current, version).Scan(&at)
		if errors.Is(e, sql.ErrNoRows) {
			return "", catalog.ErrConflict
		}
	} else {
		e = tx.QueryRowContext(ctx, "SELECT clock_timestamp()").Scan(&at)
	}
	if e != nil {
		return "", e
	}
	var pub string
	e = tx.QueryRowContext(ctx, "INSERT INTO publications(definition_id,version_id,scope_ref,effective_from,action,actor_ref) VALUES($1,$2,$3,$4,$5,$6) RETURNING id", c.Definition, version, c.Scope, at, action, c.Actor).Scan(&pub)
	if e != nil {
		return "", e
	}
	_, e = tx.ExecContext(ctx, "INSERT INTO audit_events(actor_ref,action,target_kind,target_ref,request_id,outcome,detail) VALUES($1,$2,'publication',$3,$4,'ok',jsonb_build_object('version',$5::text,'sql_templates',COALESCE((SELECT jsonb_agg(jsonb_build_object('dataset',dataset_code,'digest',digest) ORDER BY dataset_code) FROM bindings WHERE version_id=($5::text)::uuid AND scope_ref=$6 AND (mapping ? 'query_template' OR mapping ? 'query_templates')),'[]'::jsonb)))", c.Actor, action, pub, c.RequestID, version, c.Scope)
	if e != nil {
		return "", e
	}

	return pub, nil
}

// Read loads a published snapshot in the supplied scope.
func (s Store) Read(ctx context.Context, scope, pub string) (semantic.Definition, error) {
	var d semantic.Definition
	var body []byte
	e := s.DB.QueryRowContext(ctx, "SELECT v.body FROM publications p JOIN definition_versions v ON p.version_id=v.id WHERE p.scope_ref=$1 AND p.id=$2", scope, pub).Scan(&body)
	if e != nil {
		return d, e
	}
	e = json.Unmarshal(body, &d)
	return d, e
}

func (s Store) validateTemplatePublication(d catalog.BoundDraft) error {
	for _, b := range d.Datasets {
		if !b.HasTemplates() {
			continue
		}
		if s.ValidateTemplates == nil {
			return catalog.ErrInvalidBinding
		}
		return s.ValidateTemplates(d)
	}
	return nil
}

func validateDeclaration(value draft, projectOnly bool) (semantic.Definition, error) {
	d, err := semantic.Parse([]byte(value.YAML))
	if projectOnly && (err != nil || d.Namespace != value.Bindings.Scope) {
		return d, catalog.ErrInvalidProjectDraft
	}
	if err != nil {
		return d, err
	}
	if value.Bindings != nil && !value.Bindings.AcceptsDefinition(d) {
		return d, catalog.ErrInvalidBinding
	}
	return d, nil
}
