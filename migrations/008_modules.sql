CREATE TABLE modules (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    project_id text NOT NULL CHECK (btrim(project_id) <> ''),
    name text NOT NULL CHECK (btrim(name) <> ''),
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    active_from timestamptz NOT NULL,
    active_to timestamptz,
    CHECK (active_to IS NULL OR active_to > active_from)
);
CREATE INDEX ON modules(project_id, id);
