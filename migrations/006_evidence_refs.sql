CREATE TABLE evidence_refs (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    created_at timestamptz NOT NULL DEFAULT now(),
    run_id uuid NOT NULL REFERENCES runs, step_code text NOT NULL, artifact_key text NOT NULL,
    source_ref text, coverage jsonb NOT NULL, artifact_ref text NOT NULL, digest text NOT NULL,
    expires_at timestamptz, UNIQUE(run_id,step_code,artifact_key)
);
CREATE INDEX ON evidence_refs(expires_at);
