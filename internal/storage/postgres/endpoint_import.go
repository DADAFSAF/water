package postgres

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"

	"github.com/DADAFSAF/water/internal/catalog"
)

// ImportEndpoints serializes imports for one module and rechecks conflicts
// inside the write transaction. Preview never allocates endpoint IDs.
func (s Store) ImportEndpoints(ctx context.Context, b catalog.EndpointBatch) ([]catalog.EndpointDecision, error) {
	if err := b.Validate(); err != nil {
		return nil, err
	}
	tx, err := s.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: !b.Apply, Isolation: sql.LevelReadCommitted})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	if err = checkParent(ctx, tx, b); err != nil {
		return nil, err
	}
	result, blocked, err := inspectEndpoints(ctx, tx, b)
	if err != nil {
		return nil, err
	}
	if b.Apply && !blocked {
		if err = insertEndpoints(ctx, tx, b, result); err != nil {
			return nil, err
		}
	}
	return result, tx.Commit()
}

func checkParent(ctx context.Context, tx *sql.Tx, b catalog.EndpointBatch) error {
	query := "SELECT active_from,active_to FROM modules WHERE project_id=$1 AND id=$2"
	if b.Apply {
		query += " FOR UPDATE"
	}
	var parent catalog.Period
	if err := tx.QueryRowContext(ctx, query, b.Project, b.Module).Scan(&parent.From, &parent.To); err != nil {
		return directoryError(err)
	}
	if b.From.Before(parent.From) || (b.To != nil && !b.From.Before(*b.To)) ||
		(parent.To != nil && (b.To == nil || b.To.After(*parent.To))) {
		return catalog.ErrDirectoryPeriod
	}
	return nil
}

func inspectEndpoints(ctx context.Context, tx *sql.Tx, b catalog.EndpointBatch) ([]catalog.EndpointDecision, bool, error) {
	result := make([]catalog.EndpointDecision, len(b.Items))
	keys := make([]string, len(b.Items))
	index := map[string]int{}
	for i, item := range b.Items {
		result[i] = catalog.EndpointDecision{EndpointSpec: item, Status: "new"}
		keys[i] = item.RouteKey()
		index[keys[i]] = i
	}
	rows, err := tx.QueryContext(ctx, `SELECT route,min(id) FROM (
 SELECT id,upper(btrim(method))||' '||regexp_replace(path,'[{][^/{}]+[}]','{}','g') AS route
 FROM endpoints WHERE module_id=$1 AND (active_to IS NULL OR active_to>$2)
 AND ($3::timestamptz IS NULL OR active_from<$3)
 ) e WHERE route=ANY($4::text[]) GROUP BY route`, b.Module, b.From, b.To, keys)
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = rows.Close() }()
	blocked := false
	for rows.Next() {
		var key string
		var id int64
		if err := rows.Scan(&key, &id); err != nil {
			return nil, false, err
		}
		i := index[key]
		result[i].Status = "conflict"
		result[i].ID = strconv.FormatInt(id, 10)
		blocked = true
	}
	return result, blocked, rows.Err()
}

func insertEndpoints(ctx context.Context, tx *sql.Tx, b catalog.EndpointBatch, result []catalog.EndpointDecision) error {
	body, err := json.Marshal(b.Items)
	if err != nil {
		return err
	}
	rows, err := tx.QueryContext(ctx, `INSERT INTO endpoints(module_id,name,description,method,path,active_from,active_to)
 SELECT $1,item->>'name',item->>'description',item->>'method',item->>'path',$2,$3
 FROM jsonb_array_elements($4::jsonb) WITH ORDINALITY AS input(item,pos) ORDER BY pos
 RETURNING method,path,id`, b.Module, b.From, b.To, string(body))
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	byKey := map[string]string{}
	for rows.Next() {
		var item catalog.EndpointSpec
		var id int64
		if err := rows.Scan(&item.Method, &item.Path, &id); err != nil {
			return err
		}
		byKey[item.RouteKey()] = strconv.FormatInt(id, 10)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for i, item := range result {
		id := byKey[item.RouteKey()]
		if id == "" {
			return errors.New("missing created endpoint")
		}
		result[i].ID = id
		result[i].Status = "created"
	}
	return nil
}
