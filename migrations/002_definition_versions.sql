CREATE TABLE definition_versions (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    created_at timestamptz NOT NULL DEFAULT now(),
    definition_id uuid NOT NULL REFERENCES definitions, version_no bigint NOT NULL CHECK(version_no>0),
    draft_rev bigint NOT NULL, body jsonb NOT NULL, dependencies jsonb NOT NULL DEFAULT '[]',
    validation jsonb NOT NULL, digest text NOT NULL, author_ref text NOT NULL,
    UNIQUE(definition_id,version_no), UNIQUE(definition_id,draft_rev), UNIQUE(definition_id,id)
);
CREATE INDEX ON definition_versions USING gin(dependencies);
