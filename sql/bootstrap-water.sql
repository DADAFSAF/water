\set ON_ERROR_STOP on
-- Start in the maintenance database. CREATE DATABASE runs outside the schema transaction.
SELECT 'CREATE DATABASE water TEMPLATE template0 ENCODING ''UTF8'''
WHERE NOT EXISTS (SELECT FROM pg_database WHERE datname = 'water') \gexec
\connect water
\ir schema.sql
\ir verify.sql
