-- 0010_inventory: item master, stock movements, stock opname, company assets.
--
-- Stock is never edited directly: items.stock_qty is the cached balance and
-- stock_movements is the ledger. Every movement updates the balance inside the
-- same transaction with a row lock, and a negative balance is impossible because
-- the update is guarded (`WHERE stock_qty >= qty`). A consistency check
-- (stock_qty = sum of movements) is part of the test suite.

CREATE TABLE item_categories (
    id         bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id  bigint NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    name       text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, name)
);

CREATE TABLE units (
    id         bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id  bigint NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    name       text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, name)
);

CREATE TABLE items (
    id           bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id    bigint NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    sku          text NOT NULL,
    name         text NOT NULL,
    category_id  bigint REFERENCES item_categories (id) ON DELETE SET NULL,
    unit_id      bigint REFERENCES units (id) ON DELETE SET NULL,
    min_qty      numeric(14, 2) NOT NULL DEFAULT 0,
    stock_qty    numeric(14, 2) NOT NULL DEFAULT 0 CHECK (stock_qty >= 0),
    cost         numeric(14, 2) NOT NULL DEFAULT 0,
    warehouse    text,
    notes        text,
    active       boolean NOT NULL DEFAULT true,
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    deleted_at   timestamptz,
    UNIQUE (tenant_id, sku)
);
CREATE INDEX items_name_idx ON items (tenant_id, lower(name));
CREATE INDEX items_low_stock_idx ON items (tenant_id, active) WHERE deleted_at IS NULL;

CREATE TABLE stock_movements (
    id         bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id  bigint NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    item_id    bigint NOT NULL REFERENCES items (id) ON DELETE CASCADE,
    direction  text NOT NULL CHECK (direction IN ('in', 'out')),
    qty        numeric(14, 2) NOT NULL CHECK (qty > 0),
    unit_cost  numeric(14, 2),
    ref_type   text NOT NULL DEFAULT 'manual'
               CHECK (ref_type IN ('purchase', 'wo', 'ticket', 'opname', 'adjustment', 'return', 'manual')),
    ref_id     bigint,
    note       text,
    actor_id   bigint REFERENCES users (id) ON DELETE SET NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX stock_movements_item_idx ON stock_movements (tenant_id, item_id, id DESC);
CREATE INDEX stock_movements_created_idx ON stock_movements (tenant_id, created_at DESC);

CREATE TABLE stock_opnames (
    id          bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id   bigint NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    code        text NOT NULL,
    status      text NOT NULL DEFAULT 'draft' CHECK (status IN ('draft', 'approved', 'cancelled')),
    note        text,
    total_items int NOT NULL DEFAULT 0,
    diff_items  int NOT NULL DEFAULT 0,
    created_by  bigint REFERENCES users (id) ON DELETE SET NULL,
    created_at  timestamptz NOT NULL DEFAULT now(),
    approved_by bigint REFERENCES users (id) ON DELETE SET NULL,
    approved_at timestamptz,
    UNIQUE (tenant_id, code)
);

CREATE TABLE stock_opname_lines (
    id          bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id   bigint NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    opname_id   bigint NOT NULL REFERENCES stock_opnames (id) ON DELETE CASCADE,
    item_id     bigint NOT NULL REFERENCES items (id) ON DELETE CASCADE,
    system_qty  numeric(14, 2) NOT NULL,
    counted_qty numeric(14, 2),
    note        text,
    UNIQUE (opname_id, item_id)
);
CREATE INDEX stock_opname_lines_opname_idx ON stock_opname_lines (tenant_id, opname_id);

-- ---------------------------------------------------------------- assets
CREATE TABLE asset_categories (
    id         bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id  bigint NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    name       text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, name)
);

CREATE TABLE assets (
    id            bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id     bigint NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    code          text NOT NULL,
    name          text NOT NULL,
    category_id   bigint REFERENCES asset_categories (id) ON DELETE SET NULL,
    serial_no     text,
    brand         text,
    purchase_date date,
    cost          numeric(14, 2) NOT NULL DEFAULT 0,
    condition     text NOT NULL DEFAULT 'aktif' CHECK (condition IN ('aktif', 'rusak', 'hilang')),
    warehouse     text,
    customer_id   bigint REFERENCES customers (id) ON DELETE SET NULL,
    wo_id         bigint,
    photo_id      bigint REFERENCES files (id) ON DELETE SET NULL,
    notes         text,
    created_at    timestamptz NOT NULL DEFAULT now(),
    updated_at    timestamptz NOT NULL DEFAULT now(),
    deleted_at    timestamptz,
    UNIQUE (tenant_id, code)
);
CREATE INDEX assets_serial_idx ON assets (tenant_id, serial_no);
CREATE INDEX assets_condition_idx ON assets (tenant_id, condition);
CREATE INDEX assets_customer_idx ON assets (tenant_id, customer_id);

-- Full history of where a device has been installed.
CREATE TABLE asset_assignments (
    id                  bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id           bigint NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    asset_id            bigint NOT NULL REFERENCES assets (id) ON DELETE CASCADE,
    customer_id         bigint REFERENCES customers (id) ON DELETE SET NULL,
    wo_id               bigint,
    assigned_at         timestamptz NOT NULL DEFAULT now(),
    returned_at         timestamptz,
    condition_on_return text,
    note                text,
    actor_id            bigint REFERENCES users (id) ON DELETE SET NULL
);
CREATE INDEX asset_assignments_asset_idx ON asset_assignments (tenant_id, asset_id, assigned_at DESC);

-- ------------------------------------------------------------------ RLS
CREATE POLICY item_categories_tenant ON item_categories
    USING (tenant_id = current_tenant()) WITH CHECK (tenant_id = current_tenant());
CREATE POLICY units_tenant ON units
    USING (tenant_id = current_tenant()) WITH CHECK (tenant_id = current_tenant());
CREATE POLICY items_tenant ON items
    USING (tenant_id = current_tenant()) WITH CHECK (tenant_id = current_tenant());
CREATE POLICY stock_movements_tenant ON stock_movements
    USING (tenant_id = current_tenant()) WITH CHECK (tenant_id = current_tenant());
CREATE POLICY stock_opnames_tenant ON stock_opnames
    USING (tenant_id = current_tenant()) WITH CHECK (tenant_id = current_tenant());
CREATE POLICY stock_opname_lines_tenant ON stock_opname_lines
    USING (tenant_id = current_tenant()) WITH CHECK (tenant_id = current_tenant());
CREATE POLICY asset_categories_tenant ON asset_categories
    USING (tenant_id = current_tenant()) WITH CHECK (tenant_id = current_tenant());
CREATE POLICY assets_tenant ON assets
    USING (tenant_id = current_tenant()) WITH CHECK (tenant_id = current_tenant());
CREATE POLICY asset_assignments_tenant ON asset_assignments
    USING (tenant_id = current_tenant()) WITH CHECK (tenant_id = current_tenant());

ALTER TABLE item_categories      ENABLE ROW LEVEL SECURITY;
ALTER TABLE units                ENABLE ROW LEVEL SECURITY;
ALTER TABLE items                ENABLE ROW LEVEL SECURITY;
ALTER TABLE stock_movements      ENABLE ROW LEVEL SECURITY;
ALTER TABLE stock_opnames        ENABLE ROW LEVEL SECURITY;
ALTER TABLE stock_opname_lines   ENABLE ROW LEVEL SECURITY;
ALTER TABLE asset_categories     ENABLE ROW LEVEL SECURITY;
ALTER TABLE assets               ENABLE ROW LEVEL SECURITY;
ALTER TABLE asset_assignments    ENABLE ROW LEVEL SECURITY;

-- ------------------------------------------------------------------ grants
GRANT SELECT, INSERT, UPDATE, DELETE ON
    item_categories, units, items, stock_movements, stock_opnames, stock_opname_lines,
    asset_categories, assets, asset_assignments TO erp_app;
