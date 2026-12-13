\set ON_ERROR_STOP on
-- Run with psql -X -d postgres -f scripts/bootstrap-water.sql.
SELECT 'CREATE DATABASE water TEMPLATE template0 ENCODING ''UTF8'''
WHERE NOT EXISTS (SELECT FROM pg_database WHERE datname = 'water') \gexec
\connect water
BEGIN;
SET LOCAL search_path = public;
SELECT pg_advisory_xact_lock(87432901);
CREATE TABLE IF NOT EXISTS water_migrations(name text PRIMARY KEY, digest text NOT NULL);
CREATE FUNCTION pg_temp.pending(file_name text, expected text) RETURNS boolean LANGUAGE plpgsql AS $$
DECLARE actual text;
BEGIN
    SELECT digest INTO actual FROM public.water_migrations WHERE name = file_name;
    IF NOT FOUND THEN RETURN true; END IF;
    IF actual <> expected THEN RAISE EXCEPTION 'Migration changed: %', file_name; END IF;
    RETURN false;
END $$;

SELECT pg_temp.pending('001_definitions.sql', '17ea06641c113524e8ba9fa57b70b9317901c17d9bd5bd7be2dc218ab9312e6e') AS pending \gset
\if :pending
\ir ../migrations/001_definitions.sql
INSERT INTO water_migrations VALUES ('001_definitions.sql', '17ea06641c113524e8ba9fa57b70b9317901c17d9bd5bd7be2dc218ab9312e6e');
\endif
SELECT pg_temp.pending('002_definition_versions.sql', 'd15ad84b90cc836a6a0ba8f08b218ea9075fc4f9ef85d6d7fdd5714b52f6740c') AS pending \gset
\if :pending
\ir ../migrations/002_definition_versions.sql
INSERT INTO water_migrations VALUES ('002_definition_versions.sql', 'd15ad84b90cc836a6a0ba8f08b218ea9075fc4f9ef85d6d7fdd5714b52f6740c');
\endif
SELECT pg_temp.pending('003_bindings.sql', '927104b3ebc905ed626a6a965507b573f509c443940758dade8da63d78fee044') AS pending \gset
\if :pending
\ir ../migrations/003_bindings.sql
INSERT INTO water_migrations VALUES ('003_bindings.sql', '927104b3ebc905ed626a6a965507b573f509c443940758dade8da63d78fee044');
\endif
SELECT pg_temp.pending('004_publications.sql', '052b0bc6d1c5c834563d5d63f2e1349c080821c4092f90f7e36789dc8559e2fd') AS pending \gset
\if :pending
\ir ../migrations/004_publications.sql
INSERT INTO water_migrations VALUES ('004_publications.sql', '052b0bc6d1c5c834563d5d63f2e1349c080821c4092f90f7e36789dc8559e2fd');
\endif
SELECT pg_temp.pending('005_runs.sql', 'bab53547fe985b77e575a6a7fd67e3697913b4046eba85254cbf59170694d6dd') AS pending \gset
\if :pending
\ir ../migrations/005_runs.sql
INSERT INTO water_migrations VALUES ('005_runs.sql', 'bab53547fe985b77e575a6a7fd67e3697913b4046eba85254cbf59170694d6dd');
\endif
SELECT pg_temp.pending('006_evidence_refs.sql', 'fdb9e52928692d7638d68b210ff17904ec445b8850f0ccf860d9d85304ee6fd8') AS pending \gset
\if :pending
\ir ../migrations/006_evidence_refs.sql
INSERT INTO water_migrations VALUES ('006_evidence_refs.sql', 'fdb9e52928692d7638d68b210ff17904ec445b8850f0ccf860d9d85304ee6fd8');
\endif
SELECT pg_temp.pending('007_audit_events.sql', '0e4ea5a6d2f772ca01237658123501bd690916e9b470b2b9e8b876890e79e437') AS pending \gset
\if :pending
\ir ../migrations/007_audit_events.sql
INSERT INTO water_migrations VALUES ('007_audit_events.sql', '0e4ea5a6d2f772ca01237658123501bd690916e9b470b2b9e8b876890e79e437');
\endif
COMMIT;
