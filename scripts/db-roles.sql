-- Least-privilege database role for the Shazydoc app.
--
-- The app's runtime role (DATABASE_URL) gets read/write on the data tables
-- and nothing else: no DDL, no schema_migrations, and no UPDATE/DELETE on
-- audit_log. Migrations run as the owner role (MIGRATE_DATABASE_URL).
--
-- Run it as the owner role (the one in MIGRATE_DATABASE_URL), connected to the
-- app's database, after the app has booted once with MIGRATE_DATABASE_URL set
-- (so the tables exist). It is safe to run again. See "Database roles" in the
-- README.
--
--   psql "$MIGRATE_DATABASE_URL" -v app=shazydoc_app -f scripts/db-roles.sql
\set ON_ERROR_STOP on
\if :{?app}
\else
  \echo 'usage: psql <owner URL> -v app=<app role> -f scripts/db-roles.sql'
  \quit
\endif

SELECT current_database() AS dbname \gset
GRANT CONNECT ON DATABASE :"dbname" TO :"app";
GRANT USAGE ON SCHEMA public TO :"app";

GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA public TO :"app";
GRANT USAGE, SELECT ON ALL SEQUENCES IN SCHEMA public TO :"app";
-- Tables that later migrations add (created by this same owner role).
ALTER DEFAULT PRIVILEGES IN SCHEMA public GRANT SELECT, INSERT, UPDATE, DELETE ON TABLES TO :"app";
ALTER DEFAULT PRIVILEGES IN SCHEMA public GRANT USAGE, SELECT ON SEQUENCES TO :"app";

REVOKE ALL ON schema_migrations FROM :"app";
-- Append-only: the trigger already refuses changes; this makes it a
-- permission error too.
REVOKE UPDATE, DELETE, TRUNCATE ON audit_log FROM :"app";
