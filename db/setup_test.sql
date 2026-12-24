-- Bootstrap for the isolation test database (Homebrew PostgreSQL 16).
-- Run as the superuser (yudha):  psql -d postgres -f db/setup_test.sql
--
-- Same two-role split as db/setup_local.sql, but for a throwaway database that the
-- automated isolation suite can seed, break and rewrite without touching dev data.
-- erp_app must NOT own the tables, otherwise its own RLS policies would be skipped.

SELECT 'CREATE DATABASE axerp_test OWNER erp_owner'
WHERE NOT EXISTS (SELECT FROM pg_database WHERE datname = 'axerp_test')\gexec

\connect axerp_test

ALTER SCHEMA public OWNER TO erp_owner;

-- Extensions are cluster-wide objects and must be created by a superuser; the
-- migration that needs pg_trgm then finds it already present.
CREATE EXTENSION IF NOT EXISTS pg_trgm;
GRANT USAGE ON SCHEMA public TO erp_app;

ALTER DEFAULT PRIVILEGES FOR ROLE erp_owner IN SCHEMA public
  GRANT SELECT, INSERT, UPDATE, DELETE ON TABLES TO erp_app;
ALTER DEFAULT PRIVILEGES FOR ROLE erp_owner IN SCHEMA public
  GRANT USAGE, SELECT ON SEQUENCES TO erp_app;

SELECT current_database() AS connected_to, current_user AS as_user;
