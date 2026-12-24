-- 0013_sales: sales orders, their payments, and the work orders they convert to.
--
-- The PRD flow: a sales order is raised for a new/existing customer, coverage is
-- decided manually (Google Maps check), and only a covered order converts into a
-- work order. Conversion is idempotent — a unique index on sales_orders.wo_id
-- plus the customer link means a double click cannot create two customers or two
-- work orders.

CREATE TABLE sales_orders (
    id              bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id       bigint NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    number          text NOT NULL,
    -- Draft customer data: an order can be raised before the customer exists.
    customer_id     bigint REFERENCES customers (id) ON DELETE SET NULL,
    customer_name   text NOT NULL,
    customer_phone  text,
    customer_address text,
    shareloc_url    text,
    shareloc_lat    double precision,
    shareloc_lng    double precision,
    package_id      bigint REFERENCES packages (id) ON DELETE SET NULL,
    payment_type    text NOT NULL DEFAULT 'tunai'
                    CHECK (payment_type IN ('dp', 'tunai', 'tempo', 'installment')),
    dp_amount       numeric(14, 2) NOT NULL DEFAULT 0,
    total_amount    numeric(14, 2) NOT NULL DEFAULT 0,
    status          text NOT NULL DEFAULT 'pending'
                    CHECK (status IN ('pending', 'aktif', 'cancelled', 'prospek')),
    -- Coverage is an admin decision made after checking the map; who/when is kept.
    coverage_status text NOT NULL DEFAULT 'prospect' CHECK (coverage_status IN ('covered', 'prospect')),
    coverage_note   text,
    coverage_checked_by bigint REFERENCES users (id) ON DELETE SET NULL,
    coverage_checked_at timestamptz,
    technician_note text,
    notes           text,
    wo_id           bigint, -- set on conversion; unique below
    created_by      bigint REFERENCES users (id) ON DELETE SET NULL,
    created_at      timestamptz NOT NULL DEFAULT now(),
    updated_at      timestamptz NOT NULL DEFAULT now(),
    converted_at    timestamptz,
    cancelled_at    timestamptz,
    UNIQUE (tenant_id, number)
);
CREATE INDEX sales_orders_status_idx ON sales_orders (tenant_id, status, created_at DESC);
CREATE INDEX sales_orders_customer_idx ON sales_orders (tenant_id, customer_id);
-- One work order per sales order, enforced by the database.
CREATE UNIQUE INDEX sales_orders_wo_uidx ON sales_orders (tenant_id, wo_id) WHERE wo_id IS NOT NULL;

CREATE TABLE so_payments (
    id            bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id     bigint NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    so_id         bigint NOT NULL REFERENCES sales_orders (id) ON DELETE CASCADE,
    kind          text NOT NULL DEFAULT 'dp' CHECK (kind IN ('dp', 'installment', 'settlement')),
    amount        numeric(14, 2) NOT NULL,
    paid_at       date NOT NULL DEFAULT CURRENT_DATE,
    method        text NOT NULL DEFAULT 'transfer' CHECK (method IN ('transfer', 'cash', 'other')),
    proof_file_id bigint REFERENCES files (id) ON DELETE SET NULL,
    note          text,
    recorded_by   bigint REFERENCES users (id) ON DELETE SET NULL,
    created_at    timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX so_payments_so_idx ON so_payments (tenant_id, so_id, paid_at DESC);

CREATE TABLE work_orders (
    id             bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id      bigint NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    number         text NOT NULL,
    so_id          bigint REFERENCES sales_orders (id) ON DELETE SET NULL,
    customer_id    bigint NOT NULL REFERENCES customers (id) ON DELETE CASCADE,
    type           text NOT NULL DEFAULT 'instalasi' CHECK (type IN ('instalasi', 'perbaikan')),
    status         text NOT NULL DEFAULT 'pending'
                   CHECK (status IN ('pending', 'aktif', 'cancelled', 'done')),
    scheduled_at   timestamptz,
    install_notes  text,
    tested_at      timestamptz,
    activated_at   timestamptz,
    activated_by   bigint REFERENCES users (id) ON DELETE SET NULL,
    cancelled_at   timestamptz,
    created_by     bigint REFERENCES users (id) ON DELETE SET NULL,
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, number)
);
CREATE INDEX work_orders_status_idx ON work_orders (tenant_id, status, created_at DESC);
CREATE INDEX work_orders_customer_idx ON work_orders (tenant_id, customer_id);

-- Technicians on a job (a work order can have more than one).
CREATE TABLE wo_technicians (
    tenant_id bigint NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    wo_id     bigint NOT NULL REFERENCES work_orders (id) ON DELETE CASCADE,
    user_id   bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    PRIMARY KEY (wo_id, user_id)
);

-- Materials consumed on the job. Saving a line posts a stock movement out, so the
-- ledger stays the single source of truth.
CREATE TABLE wo_items (
    id         bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id  bigint NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    wo_id      bigint NOT NULL REFERENCES work_orders (id) ON DELETE CASCADE,
    item_id    bigint NOT NULL REFERENCES items (id) ON DELETE CASCADE,
    qty        numeric(14, 2) NOT NULL CHECK (qty > 0),
    note       text,
    created_by bigint REFERENCES users (id) ON DELETE SET NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX wo_items_wo_idx ON wo_items (tenant_id, wo_id);

-- Timeline + photo evidence, same shape as tickets.
CREATE TABLE wo_logs (
    id         bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id  bigint NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    wo_id      bigint NOT NULL REFERENCES work_orders (id) ON DELETE CASCADE,
    actor_id   bigint REFERENCES users (id) ON DELETE SET NULL,
    actor_name text NOT NULL DEFAULT '',
    action     text NOT NULL,
    note       text,
    file_id    bigint REFERENCES files (id) ON DELETE SET NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX wo_logs_wo_idx ON wo_logs (tenant_id, wo_id, id);

-- ------------------------------------------------------------------ RLS
CREATE POLICY sales_orders_tenant ON sales_orders
    USING (tenant_id = current_tenant()) WITH CHECK (tenant_id = current_tenant());
CREATE POLICY so_payments_tenant ON so_payments
    USING (tenant_id = current_tenant()) WITH CHECK (tenant_id = current_tenant());
CREATE POLICY work_orders_tenant ON work_orders
    USING (tenant_id = current_tenant()) WITH CHECK (tenant_id = current_tenant());
CREATE POLICY wo_technicians_tenant ON wo_technicians
    USING (tenant_id = current_tenant()) WITH CHECK (tenant_id = current_tenant());
CREATE POLICY wo_items_tenant ON wo_items
    USING (tenant_id = current_tenant()) WITH CHECK (tenant_id = current_tenant());
CREATE POLICY wo_logs_tenant ON wo_logs
    USING (tenant_id = current_tenant()) WITH CHECK (tenant_id = current_tenant());

ALTER TABLE sales_orders   ENABLE ROW LEVEL SECURITY;
ALTER TABLE so_payments    ENABLE ROW LEVEL SECURITY;
ALTER TABLE work_orders    ENABLE ROW LEVEL SECURITY;
ALTER TABLE wo_technicians ENABLE ROW LEVEL SECURITY;
ALTER TABLE wo_items       ENABLE ROW LEVEL SECURITY;
ALTER TABLE wo_logs        ENABLE ROW LEVEL SECURITY;

-- ------------------------------------------------------------------ grants
GRANT SELECT, INSERT, UPDATE, DELETE ON
    sales_orders, so_payments, work_orders, wo_technicians, wo_items, wo_logs TO erp_app;

-- Document numbering for this tenant.
INSERT INTO number_sequences (tenant_id, code, prefix, padding, reset_yearly)
SELECT t.id, v.code, v.prefix, 6, true
FROM tenants t
CROSS JOIN (VALUES ('sales_order', 'SO'), ('work_order', 'WO')) AS v(code, prefix)
ON CONFLICT (tenant_id, code) DO NOTHING;
