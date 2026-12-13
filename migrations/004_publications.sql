CREATE TABLE publications (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    created_at timestamptz NOT NULL DEFAULT now(),
    definition_id uuid NOT NULL, version_id uuid NOT NULL, scope_ref text NOT NULL,
    effective_from timestamptz NOT NULL, effective_to timestamptz,
    action text NOT NULL CHECK(action IN ('publish','rollback')), actor_ref text NOT NULL,
    FOREIGN KEY(definition_id,version_id) REFERENCES definition_versions(definition_id,id),
    CHECK(effective_to>effective_from)
);
CREATE UNIQUE INDEX publications_one_open ON publications(definition_id,scope_ref) WHERE effective_to IS NULL;
CREATE INDEX ON publications(definition_id,scope_ref,effective_from);
