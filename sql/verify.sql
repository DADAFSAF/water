-- Read-only check after installation or restore. Run in the target database.
DO $water_check$
DECLARE
    missing text;
    directory_name text;
    seq regclass;
    next_id numeric;
    highest_id bigint;
    upper_id bigint;
    reference_column text;
    referenced_table regclass;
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
    IF NOT EXISTS (SELECT 1 FROM pg_catalog.pg_constraint WHERE conrelid='public.endpoints'::regclass
                   AND conname='endpoint_attributes_check' AND contype='c' AND convalidated) THEN
        RAISE EXCEPTION 'Missing endpoint type migration';
    END IF;
    -- Compare the stored predicate from migration 010, not just its name.
    IF NOT EXISTS (
        SELECT 1 FROM pg_catalog.pg_constraint
        WHERE conrelid = 'public.endpoints'::regclass AND conname = 'endpoint_attributes_check'
          AND pg_get_expr(conbin, conrelid) =
              $expr$((attributes IS NULL) OR ((type_publication_id IS NOT NULL) AND (jsonb_typeof(attributes) = 'object'::text)))$expr$
    ) THEN
        RAISE EXCEPTION 'Invalid endpoint attributes check';
    END IF;
    FOR reference_column, referenced_table IN
        VALUES ('module_id', 'public.modules'::regclass),
               ('type_publication_id', 'public.publications'::regclass)
    LOOP
        IF NOT EXISTS (
            SELECT 1 FROM pg_catalog.pg_constraint c
            JOIN pg_catalog.pg_attribute src ON src.attrelid = c.conrelid
                AND src.attname = reference_column AND c.conkey = ARRAY[src.attnum]
            JOIN pg_catalog.pg_attribute dst ON dst.attrelid = c.confrelid
                AND dst.attname = 'id' AND c.confkey = ARRAY[dst.attnum]
            WHERE c.contype = 'f' AND c.convalidated
              AND c.conrelid = 'public.endpoints'::regclass AND c.confrelid = referenced_table
              AND c.confdeltype = 'a' AND c.confupdtype = 'a'
              AND (reference_column <> 'module_id' OR src.attnotnull)
        ) THEN
            RAISE EXCEPTION 'Invalid endpoint reference: %', reference_column;
        END IF;
    END LOOP;

    -- A same-named ordinary index does not enforce one active publication.
    IF NOT EXISTS (
        SELECT 1 FROM pg_catalog.pg_index i
        WHERE i.indexrelid = to_regclass('public.publications_one_open')
          AND i.indrelid = 'public.publications'::regclass
          AND i.indisunique AND i.indisvalid AND i.indisready
          AND i.indnkeyatts = 2
          AND pg_get_indexdef(i.indexrelid, 1, false) = 'definition_id'
          AND pg_get_indexdef(i.indexrelid, 2, false) = 'scope_ref'
          AND pg_get_expr(i.indpred, i.indrelid) = '(effective_to IS NULL)'
    ) THEN
        RAISE EXCEPTION 'Invalid active publication index';
    END IF;

    -- Check a quiescent restore target before cutover. Never advance a sequence.
    FOREACH directory_name IN ARRAY ARRAY['modules', 'endpoints'] LOOP
        IF NOT EXISTS (
            SELECT 1 FROM pg_catalog.pg_attribute
            WHERE attrelid = ('public.' || directory_name)::regclass
              AND attname = 'id' AND attidentity = 'a' AND NOT attisdropped
        ) THEN
            RAISE EXCEPTION 'Invalid Water identity column: %', directory_name;
        END IF;
        seq := pg_get_serial_sequence('public.' || directory_name, 'id')::regclass;
        SELECT seqmax INTO upper_id FROM pg_catalog.pg_sequence
        WHERE seqrelid = seq AND seqincrement = 1 AND NOT seqcycle;
        IF NOT FOUND THEN
            RAISE EXCEPTION 'Invalid Water identity sequence: %', directory_name;
        END IF;
        EXECUTE format('SELECT last_value::numeric + CASE WHEN is_called THEN 1 ELSE 0 END FROM %s', seq)
            INTO next_id;
        EXECUTE format('SELECT max(id) FROM public.%I', directory_name) INTO highest_id;
        IF next_id <= coalesce(highest_id, 0) THEN
            RAISE EXCEPTION 'Water identity sequence behind: %', directory_name;
        END IF;
        IF next_id > upper_id THEN
            RAISE EXCEPTION 'Water identity sequence exhausted: %', directory_name;
        END IF;
    END LOOP;
END;
$water_check$;

SELECT current_database() AS database_name, name, digest
FROM public.water_migrations ORDER BY name;
