-- Local development bootstrap for Homebrew PostgreSQL 16.
-- Run as the superuser (yudha):  psql -d postgres -f db/setup_local.sql
--
-- Creates the two-role split the plan requires:
--   erp_owner — owns the schema/tables, runs migrations and seeding
--   erp_app   — runtime role; NOT the table owner, so RLS policies apply to it
-- (Decision: tenant_id + PostgreSQL Row-Level Security, plan §6.1)

DO $$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'erp_owner') THEN
    CREATE ROLE erp_owner LOGIN PASSWORD 'erp_owner_dev';
  END IF;
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'erp_app') THEN
    CREATE ROLE erp_app LOGIN PASSWORD 'erp_app_dev';
  END IF;
END
$$;

SELECT 'CREATE DATABASE axerp OWNER erp_owner'
WHERE NOT EXISTS (SELECT FROM pg_database WHERE datname = 'axerp')\gexec

\connect axerp

ALTER SCHEMA public OWNER TO erp_owner;

-- Extensions are cluster-wide objects and only a superuser may create them. Migration
-- 0009 needs pg_trgm for customer search; without this line a fresh install fails there
-- with "permission denied to create extension".
CREATE EXTENSION IF NOT EXISTS pg_trgm;

GRANT USAGE ON SCHEMA public TO erp_app;

-- Future tables created by erp_owner are reachable by the runtime role.
ALTER DEFAULT PRIVILEGES FOR ROLE erp_owner IN SCHEMA public
  GRANT SELECT, INSERT, UPDATE, DELETE ON TABLES TO erp_app;
ALTER DEFAULT PRIVILEGES FOR ROLE erp_owner IN SCHEMA public
  GRANT USAGE, SELECT ON SEQUENCES TO erp_app;

SELECT current_database() AS connected_to, current_user AS as_user;
