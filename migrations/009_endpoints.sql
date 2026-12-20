CREATE TABLE endpoints (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    module_id bigint NOT NULL REFERENCES modules(id),
    name text NOT NULL CHECK (btrim(name) <> ''),
    description text NOT NULL,
    method text NOT NULL CHECK (btrim(method) <> ''),
    path text NOT NULL CHECK (btrim(path) <> ''),
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    active_from timestamptz NOT NULL,
    active_to timestamptz,
    CHECK (active_to IS NULL OR active_to > active_from)
);
CREATE INDEX ON endpoints(module_id, id);
