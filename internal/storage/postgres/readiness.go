package postgres

import "context"

// CheckReadiness verifies schema and SELECT privileges using the service role.
// Constant-false predicates keep the probe independent of catalog size. A
// publication-only reader still needs access to just the two original tables.
func (s Store) CheckReadiness(ctx context.Context, directory bool) error {
	const publication = `SELECT v.body,p.scope_ref,p.id
        FROM publications p JOIN definition_versions v ON v.id=p.version_id
        WHERE false`
	const catalog = `SELECT p.id,p.scope_ref,p.effective_from,p.effective_to,p.action,
        v.body,v.draft_rev,v.validation,v.version_no,d.namespace,d.code,d.draft,d.draft_rev,
        b.id,b.scope_ref,b.dataset_code,b.source_ref,b.adapter,b.resource_ref,b.mapping,b.capabilities,b.digest,
        m.project_id,m.name,m.active_from,m.active_to,
        e.id,e.name,e.description,e.method,e.path,e.active_from,e.active_to,e.type_publication_id,e.attributes
        FROM publications p
        JOIN definition_versions v ON v.id=p.version_id
        JOIN definitions d ON d.id=p.definition_id AND d.id=v.definition_id
        JOIN bindings b ON b.version_id=v.id
        JOIN modules m ON m.project_id=p.scope_ref
        JOIN endpoints e ON e.module_id=m.id
        WHERE false`
	query := publication
	if directory {
		query = catalog
	}
	_, err := s.DB.ExecContext(ctx, query)
	return err
}
