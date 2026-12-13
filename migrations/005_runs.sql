CREATE TABLE runs (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    created_at timestamptz NOT NULL DEFAULT now(),
    parent_id uuid REFERENCES runs, publication_id uuid NOT NULL REFERENCES publications,
    actor_ref text NOT NULL, kind text NOT NULL, as_of timestamptz NOT NULL,
    request_snapshot jsonb NOT NULL, source_snapshots jsonb NOT NULL DEFAULT '{}',
    status text NOT NULL, finished_at timestamptz CHECK(finished_at>=created_at)
);
CREATE INDEX ON runs(parent_id);
CREATE INDEX ON runs(publication_id,created_at);
