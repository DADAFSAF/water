CREATE TABLE audit_events (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    created_at timestamptz NOT NULL DEFAULT now(),
    actor_ref text NOT NULL, action text NOT NULL, target_kind text NOT NULL,
    target_ref text NOT NULL, request_id text NOT NULL, outcome text NOT NULL, detail jsonb NOT NULL
);
CREATE INDEX ON audit_events(request_id);
CREATE INDEX ON audit_events(target_kind,target_ref,created_at);
