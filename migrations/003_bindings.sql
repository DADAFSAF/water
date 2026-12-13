CREATE TABLE bindings (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    created_at timestamptz NOT NULL DEFAULT now(),
    version_id uuid NOT NULL REFERENCES definition_versions, scope_ref text NOT NULL,
    dataset_code text NOT NULL, source_ref text NOT NULL, adapter text NOT NULL,
    resource_ref text NOT NULL, mapping jsonb NOT NULL, capabilities jsonb NOT NULL,
    digest text NOT NULL, UNIQUE(version_id,scope_ref,dataset_code,source_ref)
);
CREATE INDEX ON bindings(source_ref,resource_ref);
