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
type Store struct{ DB *sql.DB }

var _ catalog.Store = Store{}

// Save stores the validated lifecycle source. Revision zero creates a draft.
func (s Store) Save(ctx context.Context, actor, code string, src []byte, rev int64) (string, error) {
	d, e := semantic.Parse(src)
	if e != nil {
		return "", e
	}
	if actor == "" || code == "" || rev < 0 {
		return "", errors.New("invalid draft metadata")
	}
	var id string
	if rev == 0 {
		e = s.DB.QueryRowContext(ctx, "INSERT INTO definitions(namespace,code,kind,owner_ref,draft) VALUES($1,$2,'lifecycle',$3,jsonb_build_object('yaml',$4::text)) ON CONFLICT DO NOTHING RETURNING id", d.Namespace, code, actor, string(src)).Scan(&id)
	} else {
		e = s.DB.QueryRowContext(ctx, "UPDATE definitions SET draft=jsonb_build_object('yaml',$1::text),draft_rev=draft_rev+1,updated_at=now() WHERE namespace=$2 AND code=$3 AND draft_rev=$4 RETURNING id", string(src), d.Namespace, code, rev).Scan(&id)
	}
	if errors.Is(e, sql.ErrNoRows) {
		return "", catalog.ErrConflict
	}
	return id, e
}

// Switch changes the active version and records its audit event atomically.
func (s Store) Switch(ctx context.Context, c catalog.Change) (pub string, err error) {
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
	pub, err = switchVersion(ctx, tx, c)
	if err != nil {
		return "", err
	}
	if err = tx.Commit(); err != nil {
		return "", err
	}
	return pub, nil
}

func switchVersion(ctx context.Context, tx *sql.Tx, c catalog.Change) (string, error) {
	raw, err := lockDraft(ctx, tx, c)
	if err != nil {
		return "", err
	}
	version, err := resolveVersion(ctx, tx, c, raw)
	if err != nil {
		return "", err
	}
	return activate(ctx, tx, c, version)
}

func lockDraft(ctx context.Context, tx *sql.Tx, c catalog.Change) (string, error) {
	var rev int64
	var raw string
	e := tx.QueryRowContext(ctx, "SELECT draft_rev,draft->>'yaml' FROM definitions WHERE id=$1 FOR UPDATE", c.Definition).Scan(&rev, &raw)
	if e != nil {
		return "", e
	}
	var current string
	e = tx.QueryRowContext(ctx, "SELECT id FROM publications WHERE definition_id=$1 AND scope_ref=$2 AND effective_to IS NULL", c.Definition, c.Scope).Scan(&current)
	if e != nil && !errors.Is(e, sql.ErrNoRows) {
		return "", e
	}
	if current != c.ExpectedPublication || rev != c.Revision {
		return "", catalog.ErrConflict
	}

	return raw, nil
}

func resolveVersion(ctx context.Context, tx *sql.Tx, c catalog.Change, raw string) (string, error) {
	var version string
	if c.RollbackTo != "" {
		err := tx.QueryRowContext(ctx, "SELECT version_id FROM publications WHERE definition_id=$1 AND scope_ref=$2 AND version_id=$3 AND effective_to IS NOT NULL LIMIT 1", c.Definition, c.Scope, c.RollbackTo).Scan(&version)

		return version, err
	}
	rev := c.Revision
	d, err := semantic.Parse([]byte(raw))
	if err != nil {
		return "", err
	}
	body, err := json.Marshal(d)
	if err != nil {
		return "", err
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(body))
	// One immutable version per draft, reusable across scopes.
	_, e := tx.ExecContext(ctx, "INSERT INTO definition_versions(definition_id,version_no,draft_rev,body,validation,digest,author_ref) VALUES($1,$2,$2,$3,'{\"schema\":true}',$4,$5) ON CONFLICT(definition_id,draft_rev) DO NOTHING", c.Definition, rev, body, digest, c.Actor)
	if e != nil {
		return "", e
	}
	e = tx.QueryRowContext(ctx, "SELECT id FROM definition_versions WHERE definition_id=$1 AND draft_rev=$2 AND digest=$3", c.Definition, rev, digest).Scan(&version)
	return version, e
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
	_, e = tx.ExecContext(ctx, "INSERT INTO audit_events(actor_ref,action,target_kind,target_ref,request_id,outcome,detail) VALUES($1,$2,'publication',$3,$4,'ok',jsonb_build_object('version',$5::text))", c.Actor, action, pub, c.RequestID, version)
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
