package postgres

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/DADAFSAF/water/internal/catalog"
)

// CreateModule registers a module under a project reference checked by the caller.
func (s Store) CreateModule(ctx context.Context, module catalog.Module) (int64, error) {
	var id int64
	err := s.DB.QueryRowContext(ctx, `INSERT INTO modules(project_id,name,active_from,active_to)
		VALUES ($1,$2,$3,$4) RETURNING id`, module.ProjectID, module.Name, module.From, module.To).Scan(&id)
	return id, err
}

// A publication is immutable. The scoped lookup pins its schema even if the
// active definition switches before insertion. The directory ID is the sole key.
func (s Store) endpointAttributes(ctx context.Context, project string, e catalog.Endpoint) (any, error) {
	if e.TypePublication == "" && e.Attributes == nil {
		return nil, nil
	}
	if e.TypePublication == "" {
		return nil, catalog.ErrEndpointType
	}
	d, err := s.Read(ctx, project, e.TypePublication)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			err = catalog.ErrEndpointType
		}
		return nil, err
	}
	if len(d.Identity) != 1 || d.PropertyGroups.ValidateAttributes(e.Attributes) != nil {
		return nil, catalog.ErrEndpointType
	}
	if len(e.Attributes) == 0 {
		return nil, nil
	}
	return json.Marshal(e.Attributes)
}

// CreateEndpoint registers an endpoint within its parent module's effective interval.
func (s Store) CreateEndpoint(ctx context.Context, project string, endpoint catalog.Endpoint) (int64, error) {
	attrs, err := s.endpointAttributes(ctx, project, endpoint)
	if err != nil {
		return 0, err
	}
	var id sql.NullInt64
	err = s.DB.QueryRowContext(ctx, `WITH parent AS (
   SELECT id,active_from,active_to FROM modules WHERE project_id=$1 AND id=$2
 ), created AS (
   INSERT INTO endpoints(module_id,name,description,method,path,active_from,active_to,type_publication_id,attributes)
   SELECT id,$3,$4,$5,$6,$7,$8,NULLIF($9,'')::uuid,$10::jsonb FROM parent
   WHERE $7>=active_from AND ($8::timestamptz IS NULL OR $8>$7)
     AND (active_to IS NULL OR ($8 IS NOT NULL AND $8<=active_to))
   RETURNING id
 )
 SELECT created.id FROM parent LEFT JOIN created ON true`,
		project, endpoint.ModuleID, endpoint.Name, endpoint.Description, endpoint.Method, endpoint.Path, endpoint.From, endpoint.To, endpoint.TypePublication, attrs).Scan(&id)
	if err != nil {
		return 0, directoryError(err)
	}
	if !id.Valid {
		return 0, catalog.ErrDirectoryPeriod
	}
	return id.Int64, nil
}

// ReadModule looks up a module within a project.
func (s Store) ReadModule(ctx context.Context, project string, id int64) (catalog.Module, error) {
	var module catalog.Module
	err := scanModule(s.DB.QueryRowContext(ctx, `SELECT id,project_id,name,active_from,active_to
		FROM modules WHERE project_id=$1 AND id=$2`, project, id), &module)
	return module, directoryError(err)
}

// EndpointModule resolves an endpoint even when the caller omitted its parent.
func (s Store) EndpointModule(ctx context.Context, project string, id int64) (int64, error) {
	var module int64
	err := s.DB.QueryRowContext(ctx, `SELECT e.module_id FROM endpoints e JOIN modules m ON m.id=e.module_id WHERE m.project_id=$1 AND e.id=$2`, project, id).Scan(&module)
	return module, directoryError(err)
}

// ReadEndpoint checks project and module ownership before returning the endpoint.
func (s Store) ReadEndpoint(ctx context.Context, project string, moduleID, id int64) (catalog.Endpoint, error) {
	var endpoint catalog.Endpoint
	err := scanEndpoint(s.DB.QueryRowContext(ctx, `SELECT e.id,e.module_id,e.name,e.description,e.method,e.path,e.active_from,e.active_to,COALESCE(e.type_publication_id::text,''),e.attributes
		FROM endpoints e JOIN modules m ON m.id=e.module_id
		WHERE m.project_id=$1 AND e.module_id=$2 AND e.id=$3`, project, moduleID, id), &endpoint)
	return endpoint, directoryError(err)
}

// RenameModule updates the display name while retaining ownership and identity.
func (s Store) RenameModule(ctx context.Context, project string, id int64, name string) error {
	return directoryError(s.DB.QueryRowContext(ctx, `UPDATE modules SET name=$3,updated_at=now()
		WHERE project_id=$1 AND id=$2 RETURNING id`, project, id, name).Scan(&id))
}

// RenameEndpoint updates the display name without moving the endpoint.
func (s Store) RenameEndpoint(ctx context.Context, project string, moduleID, id int64, name string) error {
	return directoryError(s.DB.QueryRowContext(ctx, `UPDATE endpoints e SET name=$4,updated_at=now() FROM modules m
		WHERE m.id=e.module_id AND m.project_id=$1 AND e.module_id=$2 AND e.id=$3 RETURNING e.id`,
		project, moduleID, id, name).Scan(&id))
}

func directoryError(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return catalog.ErrDirectoryNotFound
	}
	return err
}

type directoryRows interface {
	Scan(...any) error
}

func scanModule(row directoryRows, m *catalog.Module) error {
	return row.Scan(&m.ID, &m.ProjectID, &m.Name, &m.From, &m.To)
}

func scanEndpoint(row directoryRows, e *catalog.Endpoint) error {
	var raw []byte
	if err := row.Scan(&e.ID, &e.ModuleID, &e.Name, &e.Description, &e.Method, &e.Path, &e.From, &e.To, &e.TypePublication, &raw); err != nil {
		return err
	}
	if raw != nil {
		return json.Unmarshal(raw, &e.Attributes)
	}
	return nil
}

// ListModules returns up to limit modules after an ID, ordered by ID.
func (s Store) ListModules(ctx context.Context, project string, after int64, limit int) ([]catalog.Module, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT id,project_id,name,active_from,active_to FROM modules
        WHERE project_id=$1 AND id>$2 ORDER BY id LIMIT $3`, project, after, limit)
	return collectDirectory(rows, err, scanModule)
}

// ListEndpoints checks the parent module and returns its endpoints in ID order.
func (s Store) ListEndpoints(ctx context.Context, project string, module, after int64, limit int) ([]catalog.Endpoint, error) {
	if _, err := s.ReadModule(ctx, project, module); err != nil {
		return nil, err
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT e.id,e.module_id,e.name,e.description,e.method,e.path,e.active_from,e.active_to,COALESCE(e.type_publication_id::text,''),e.attributes
        FROM endpoints e JOIN modules m ON m.id=e.module_id
        WHERE m.project_id=$1 AND e.module_id=$2 AND e.id>$3 ORDER BY e.id LIMIT $4`, project, module, after, limit)
	return collectDirectory(rows, err, scanEndpoint)
}

func collectDirectory[T any](rows *sql.Rows, err error, scan func(directoryRows, *T) error) ([]T, error) {
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	items := make([]T, 0)
	for rows.Next() {
		var item T
		if err := scan(rows, &item); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}
