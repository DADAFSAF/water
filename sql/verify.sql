-- Read-only check after installation or restore. Run in the target database.
DO $water_check$
DECLARE
    missing text;
BEGIN
    SELECT string_agg(required.name, ', ' ORDER BY required.name) INTO missing
    FROM unnest(ARRAY[
        'definitions', 'definition_versions', 'bindings', 'publications',
        'runs', 'evidence_refs', 'audit_events', 'modules', 'endpoints', 'water_migrations'
    ]) AS required(name)
    WHERE NOT EXISTS (
        SELECT 1 FROM pg_catalog.pg_tables
        WHERE schemaname = 'public' AND tablename = required.name
    );
    IF missing IS NOT NULL THEN
        RAISE EXCEPTION 'Missing Water tables: %', missing;
    END IF;
    IF pg_get_serial_sequence('public.modules', 'id') IS NULL
       OR pg_get_serial_sequence('public.endpoints', 'id') IS NULL
       OR to_regclass('public.publications_one_open') IS NULL THEN
        RAISE EXCEPTION 'Missing Water identity sequence or publication index';
    END IF;
END;
$water_check$;

SELECT current_database() AS database_name, name, digest
FROM public.water_migrations ORDER BY name;
