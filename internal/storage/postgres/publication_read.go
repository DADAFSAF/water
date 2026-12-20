package postgres

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/DADAFSAF/water/internal/catalog"
)

// ActivePublication resolves the publication that covers at in the requested scope.
func (s Store) ActivePublication(ctx context.Context, scope, definition string, at time.Time) (string, error) {
	var id string
	err := s.DB.QueryRowContext(ctx, `SELECT id FROM publications
 WHERE scope_ref=$1 AND definition_id=$2 AND effective_from<=$3
 AND (effective_to IS NULL OR effective_to>$3)
 ORDER BY effective_from DESC LIMIT 1`, scope, definition, at).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", catalog.ErrNoActivePublication
	}
	return id, err
}

// ListElapsedPublications returns the project's elapsed versions in reverse publication order.
func (s Store) ListElapsedPublications(ctx context.Context, scope, before string, limit int) ([]catalog.ElapsedPublication, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT p.id,p.definition_id,d.code,v.version_no,p.effective_from,p.effective_to
    FROM publications p
    JOIN definition_versions v ON v.id=p.version_id
    JOIN definitions d ON d.id=p.definition_id
    WHERE p.scope_ref=$1 AND v.body->'elapsed' IS NOT NULL AND v.body->'elapsed'<>'null'::jsonb
    AND (NULLIF($2,'') IS NULL OR (p.effective_from,p.id)<(
      SELECT anchor.effective_from,anchor.id FROM publications anchor
      JOIN definition_versions av ON av.id=anchor.version_id
      WHERE anchor.id=NULLIF($2,'')::uuid AND anchor.scope_ref=$1
        AND av.body->'elapsed' IS NOT NULL AND av.body->'elapsed'<>'null'::jsonb))
    ORDER BY p.effective_from DESC,p.id DESC LIMIT $3`, scope, before, limit)
	return collectDirectory(rows, err, func(row directoryRows, p *catalog.ElapsedPublication) error {
		return row.Scan(&p.ID, &p.Definition, &p.Code, &p.Version, &p.From, &p.To)
	})
}
