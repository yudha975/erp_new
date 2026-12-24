-- 0001_identity: tenancy, users, roles/permissions, audit, settings, sequences.
-- The migration runner wraps each file in a transaction.

-- ---------------------------------------------------------------- tenants
CREATE TABLE tenants (
    id         bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    name       text NOT NULL,
    slug       text NOT NULL UNIQUE,
    domain     text,
    status     text NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'suspended')),
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);

-- ---------------------------------------------------------------- users
CREATE TABLE users (
    id                   bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id            bigint NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    username             text NOT NULL,
    email                text,
    phone                text,
    name                 text NOT NULL,
    initials             text,
    password_hash        text NOT NULL,
    is_active            boolean NOT NULL DEFAULT true,
    is_platform_admin    boolean NOT NULL DEFAULT false,
    must_change_password boolean NOT NULL DEFAULT false,
    last_login_at        timestamptz,
    created_at           timestamptz NOT NULL DEFAULT now(),
    updated_at           timestamptz NOT NULL DEFAULT now(),
    deleted_at           timestamptz
);
CREATE UNIQUE INDEX users_tenant_username_uidx ON users (tenant_id, lower(username)) WHERE deleted_at IS NULL;

-- ---------------------------------------------------------------- roles
CREATE TABLE roles (
    id          bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id   bigint NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    code        text NOT NULL,
    name        text NOT NULL,
    description text,
    is_system   boolean NOT NULL DEFAULT false,
    created_at  timestamptz NOT NULL DEFAULT now(),
    updated_at  timestamptz NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, code)
);

-- Permission catalog: code-defined in the app, upserted by the seed command.
CREATE TABLE permissions (
    key        text PRIMARY KEY,
    module     text NOT NULL,
    label      text NOT NULL,
    sort_order int NOT NULL DEFAULT 0
);

CREATE TABLE role_permissions (
    tenant_id      bigint NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    role_id        bigint NOT NULL REFERENCES roles (id) ON DELETE CASCADE,
    permission_key text NOT NULL REFERENCES permissions (key) ON DELETE CASCADE,
    PRIMARY KEY (role_id, permission_key)
);

CREATE TABLE user_roles (
    tenant_id bigint NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    user_id   bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    role_id   bigint NOT NULL REFERENCES roles (id) ON DELETE CASCADE,
    PRIMARY KEY (user_id, role_id)
);

-- Per-user overrides on top of roles (grant adds, deny wins).
CREATE TABLE user_permissions (
    tenant_id      bigint NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    user_id        bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    permission_key text NOT NULL REFERENCES permissions (key) ON DELETE CASCADE,
    effect         text NOT NULL CHECK (effect IN ('grant', 'deny')),
    PRIMARY KEY (user_id, permission_key)
);

-- ---------------------------------------------------------------- audit
CREATE TABLE audit_logs (
    id          bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id   bigint NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    actor_id    bigint REFERENCES users (id) ON DELETE SET NULL,
    actor_name  text,
    action      text NOT NULL,
    entity_type text NOT NULL,
    entity_id   text,
    summary     text,
    before      jsonb,
    after       jsonb,
    ip          text,
    user_agent  text,
    created_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX audit_logs_tenant_created_idx ON audit_logs (tenant_id, created_at DESC);

-- ---------------------------------------------------------------- settings
CREATE TABLE settings (
    tenant_id  bigint NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    key        text NOT NULL,
    value      jsonb NOT NULL DEFAULT '{}'::jsonb,
    updated_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (tenant_id, key)
);

CREATE TABLE number_sequences (
    tenant_id    bigint NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    code         text NOT NULL,
    prefix       text NOT NULL,
    padding      int NOT NULL DEFAULT 4,
    next_number  bigint NOT NULL DEFAULT 1,
    reset_yearly boolean NOT NULL DEFAULT true,
    PRIMARY KEY (tenant_id, code)
);

-- ---------------------------------------------------------------- global tables
-- Session store (alexedwards/scs). Global by design: read before a tenant is known.
CREATE TABLE sessions (
    token  text PRIMARY KEY,
    data   bytea NOT NULL,
    expiry timestamptz NOT NULL
);
CREATE INDEX sessions_expiry_idx ON sessions (expiry);

-- Login throttling; also global because it runs pre-authentication.
CREATE TABLE login_attempts (
    id         bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    username   text NOT NULL,
    ip         text,
    success    boolean NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX login_attempts_username_idx ON login_attempts (lower(username), created_at DESC);

-- ---------------------------------------------------------------- RLS
-- Every tenant-scoped table filters on current_setting('app.tenant_id'), which
-- the app sets per transaction via db.WithTenant. Unset => NULL => no rows.
CREATE OR REPLACE FUNCTION current_tenant() RETURNS bigint
    LANGUAGE sql STABLE AS $$
    SELECT NULLIF(current_setting('app.tenant_id', true), '')::bigint
$$;

ALTER TABLE users            ENABLE ROW LEVEL SECURITY;
ALTER TABLE roles            ENABLE ROW LEVEL SECURITY;
ALTER TABLE role_permissions ENABLE ROW LEVEL SECURITY;
ALTER TABLE user_roles       ENABLE ROW LEVEL SECURITY;
ALTER TABLE user_permissions ENABLE ROW LEVEL SECURITY;
ALTER TABLE audit_logs       ENABLE ROW LEVEL SECURITY;
ALTER TABLE settings         ENABLE ROW LEVEL SECURITY;
ALTER TABLE number_sequences ENABLE ROW LEVEL SECURITY;

CREATE POLICY users_tenant ON users
    USING (tenant_id = current_tenant()) WITH CHECK (tenant_id = current_tenant());
CREATE POLICY roles_tenant ON roles
    USING (tenant_id = current_tenant()) WITH CHECK (tenant_id = current_tenant());
CREATE POLICY role_permissions_tenant ON role_permissions
    USING (tenant_id = current_tenant()) WITH CHECK (tenant_id = current_tenant());
CREATE POLICY user_roles_tenant ON user_roles
    USING (tenant_id = current_tenant()) WITH CHECK (tenant_id = current_tenant());
CREATE POLICY user_permissions_tenant ON user_permissions
    USING (tenant_id = current_tenant()) WITH CHECK (tenant_id = current_tenant());
CREATE POLICY audit_logs_tenant ON audit_logs
    USING (tenant_id = current_tenant()) WITH CHECK (tenant_id = current_tenant());
CREATE POLICY settings_tenant ON settings
    USING (tenant_id = current_tenant()) WITH CHECK (tenant_id = current_tenant());
CREATE POLICY number_sequences_tenant ON number_sequences
    USING (tenant_id = current_tenant()) WITH CHECK (tenant_id = current_tenant());

-- ---------------------------------------------------------------- grants
GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA public TO erp_app;
REVOKE INSERT, UPDATE, DELETE ON permissions FROM erp_app; -- catalog is read-only
GRANT EXECUTE ON FUNCTION current_tenant() TO erp_app;

-- ---------------------------------------------------------------- auth lookup
-- Pre-authentication username lookup. SECURITY DEFINER so it runs as the table
-- owner: the identity tables use plain ENABLE ROW LEVEL SECURITY (no FORCE), so
-- the owner can read them for this single, narrow purpose while the runtime role
-- (erp_app, never the owner) stays fully policy-constrained.
CREATE OR REPLACE FUNCTION auth_lookup_user(p_username text)
    RETURNS TABLE (
        id                   bigint,
        tenant_id            bigint,
        username             text,
        name                 text,
        initials             text,
        password_hash        text,
        is_active            boolean,
        must_change_password boolean
    )
    LANGUAGE sql
    SECURITY DEFINER
    SET search_path = public
AS $$
SELECT u.id, u.tenant_id, u.username, u.name, coalesce(u.initials, ''),
       u.password_hash, u.is_active, u.must_change_password
FROM users u
WHERE lower(u.username) = lower(p_username)
  AND u.deleted_at IS NULL
ORDER BY u.id
LIMIT 1
$$;

GRANT EXECUTE ON FUNCTION auth_lookup_user(text) TO erp_app;
