CREATE TABLE definitions (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    created_at timestamptz NOT NULL DEFAULT now(),
    namespace text NOT NULL, code text NOT NULL, kind text NOT NULL, owner_ref text NOT NULL,
    draft jsonb NOT NULL, draft_rev bigint NOT NULL DEFAULT 1 CHECK(draft_rev>0),
    updated_at timestamptz NOT NULL DEFAULT now(), UNIQUE(namespace,code)
);

