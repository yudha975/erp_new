-- 0009_customers: internet packages, customer database, technical data,
-- prospects and CSV import staging.
--
-- The customer record is split in two: administrative data (visible to CS) and
-- customer_technical (IP/PPPoE/router + coverage), so visibility can be
-- permission-gated and the coverage decision keeps who/when.

CREATE EXTENSION IF NOT EXISTS pg_trgm;

CREATE TABLE packages (
    id            bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id     bigint NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    name          text NOT NULL,
    speed_mbps    int,
    monthly_price numeric(14, 2) NOT NULL DEFAULT 0,
    notes         text,
    active        boolean NOT NULL DEFAULT true,
    created_at    timestamptz NOT NULL DEFAULT now(),
    updated_at    timestamptz NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, name)
);

CREATE TABLE customers (
    id             bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id      bigint NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    code           text NOT NULL,
    name           text NOT NULL,
    phone          text,
    email          text,
    address        text,
    village        text,
    city           text,
    package_id     bigint REFERENCES packages (id) ON DELETE SET NULL,
    status         text NOT NULL DEFAULT 'aktif' CHECK (status IN ('aktif', 'suspend', 'berhenti')),
    shareloc_url   text,
    shareloc_lat   double precision,
    shareloc_lng   double precision,
    house_photo_id bigint REFERENCES files (id) ON DELETE SET NULL,
    installed_at   date,
    notes          text,
    created_by     bigint REFERENCES users (id) ON DELETE SET NULL,
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now(),
    deleted_at     timestamptz,
    UNIQUE (tenant_id, code)
);
CREATE INDEX customers_phone_idx ON customers (tenant_id, phone);
CREATE INDEX customers_status_idx ON customers (tenant_id, status);
CREATE INDEX customers_package_idx ON customers (tenant_id, package_id);
-- Trigram indexes back the autocomplete used by ticketing (M8) and sales (M9).
CREATE INDEX customers_name_trgm_idx ON customers USING gin (lower(name) gin_trgm_ops);
CREATE INDEX customers_address_trgm_idx ON customers USING gin (lower(address) gin_trgm_ops);

CREATE TABLE customer_technical (
    customer_id         bigint PRIMARY KEY REFERENCES customers (id) ON DELETE CASCADE,
    tenant_id           bigint NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    ip_address          text,
    pppoe_user          text,
    pppoe_pass          text,
    router              text,
    modem_sn            text,
    odp_port            text,
    coverage_status     text NOT NULL DEFAULT 'prospect'
                        CHECK (coverage_status IN ('covered', 'prospect')),
    coverage_note       text,
    coverage_checked_by bigint REFERENCES users (id) ON DELETE SET NULL,
    coverage_checked_at timestamptz,
    updated_at          timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX customer_technical_coverage_idx ON customer_technical (tenant_id, coverage_status);

-- Not-covered leads, kept for network expansion.
CREATE TABLE prospects (
    id            bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id     bigint NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    name          text NOT NULL,
    phone         text,
    address       text,
    shareloc_url  text,
    shareloc_lat  double precision,
    shareloc_lng  double precision,
    reason        text,
    follow_up     text NOT NULL DEFAULT 'baru'
                  CHECK (follow_up IN ('baru', 'dihubungi', 'tertarik', 'batal')),
    notes         text,
    created_by    bigint REFERENCES users (id) ON DELETE SET NULL,
    created_at    timestamptz NOT NULL DEFAULT now(),
    updated_at    timestamptz NOT NULL DEFAULT now()
);

-- CSV imports are staged so the preview can show per-row errors and the commit
-- runs as one transaction (no half-imported files).
CREATE TABLE customer_imports (
    id          bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id   bigint NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    filename    text NOT NULL DEFAULT '',
    status      text NOT NULL DEFAULT 'preview' CHECK (status IN ('preview', 'applied', 'cancelled')),
    rows        jsonb NOT NULL DEFAULT '[]'::jsonb,
    total_rows  int NOT NULL DEFAULT 0,
    valid_rows  int NOT NULL DEFAULT 0,
    error_rows  int NOT NULL DEFAULT 0,
    created_by  bigint REFERENCES users (id) ON DELETE SET NULL,
    created_at  timestamptz NOT NULL DEFAULT now(),
    applied_at  timestamptz
);
CREATE INDEX customer_imports_status_idx ON customer_imports (tenant_id, status, created_at DESC);

-- ------------------------------------------------------------------ RLS
CREATE POLICY packages_tenant ON packages
    USING (tenant_id = current_tenant()) WITH CHECK (tenant_id = current_tenant());
CREATE POLICY customers_tenant ON customers
    USING (tenant_id = current_tenant()) WITH CHECK (tenant_id = current_tenant());
CREATE POLICY customer_technical_tenant ON customer_technical
    USING (tenant_id = current_tenant()) WITH CHECK (tenant_id = current_tenant());
CREATE POLICY prospects_tenant ON prospects
    USING (tenant_id = current_tenant()) WITH CHECK (tenant_id = current_tenant());
CREATE POLICY customer_imports_tenant ON customer_imports
    USING (tenant_id = current_tenant()) WITH CHECK (tenant_id = current_tenant());

ALTER TABLE packages           ENABLE ROW LEVEL SECURITY;
ALTER TABLE customers          ENABLE ROW LEVEL SECURITY;
ALTER TABLE customer_technical ENABLE ROW LEVEL SECURITY;
ALTER TABLE prospects          ENABLE ROW LEVEL SECURITY;
ALTER TABLE customer_imports   ENABLE ROW LEVEL SECURITY;

-- ------------------------------------------------------------------ grants
GRANT SELECT, INSERT, UPDATE, DELETE ON
    packages, customers, customer_technical, prospects, customer_imports TO erp_app;
