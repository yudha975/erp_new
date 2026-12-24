-- 0004_requests: the generic approval engine plus leave, claims and kasbon.
--
-- Design: one approval_requests row per submitted request (any type), with the
-- approver chain snapshotted at submit time so later config edits never rewrite
-- history. The typed tables carry the domain payload; the engine only knows
-- request_type + ref_id.

-- Ordered approver chain per request type (role codes), editable in Settings.
CREATE TABLE approval_flows (
    tenant_id    bigint NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    request_type text NOT NULL CHECK (request_type IN ('leave', 'claim', 'kasbon')),
    levels       text[] NOT NULL DEFAULT '{}',
    updated_at   timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (tenant_id, request_type)
);

CREATE TABLE approval_requests (
    id            bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id     bigint NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    request_type  text NOT NULL CHECK (request_type IN ('leave', 'claim', 'kasbon')),
    ref_id        bigint NOT NULL,
    employee_id   bigint NOT NULL REFERENCES employees (id) ON DELETE CASCADE,
    requested_by  bigint REFERENCES users (id) ON DELETE SET NULL,
    flow_snapshot text[] NOT NULL,
    current_level int NOT NULL DEFAULT 1,
    status        text NOT NULL DEFAULT 'pending'
                  CHECK (status IN ('pending', 'approved', 'rejected', 'cancelled')),
    title         text NOT NULL,
    amount        numeric(14, 2),
    submitted_at  timestamptz NOT NULL DEFAULT now(),
    decided_at    timestamptz,
    UNIQUE (tenant_id, request_type, ref_id)
);
CREATE INDEX approval_requests_status_idx ON approval_requests (tenant_id, status, submitted_at DESC);
CREATE INDEX approval_requests_employee_idx ON approval_requests (tenant_id, employee_id, submitted_at DESC);

CREATE TABLE approval_actions (
    id         bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id  bigint NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    request_id bigint NOT NULL REFERENCES approval_requests (id) ON DELETE CASCADE,
    level      int NOT NULL DEFAULT 0,
    actor_id   bigint REFERENCES users (id) ON DELETE SET NULL,
    actor_name text NOT NULL DEFAULT '',
    actor_role text NOT NULL DEFAULT '',
    action     text NOT NULL CHECK (action IN ('submit', 'approve', 'reject', 'cancel')),
    note       text,
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX approval_actions_request_idx ON approval_actions (tenant_id, request_id, id);

-- ---------------------------------------------------------------- leave (cuti)
CREATE TABLE leave_requests (
    id            bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id     bigint NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    employee_id   bigint NOT NULL REFERENCES employees (id) ON DELETE CASCADE,
    leave_type    text NOT NULL CHECK (leave_type IN ('annual', 'special', 'sick', 'unpaid')),
    start_date    date NOT NULL,
    end_date      date NOT NULL,
    days          int NOT NULL,
    reason        text NOT NULL,
    attachment_id bigint REFERENCES files (id) ON DELETE SET NULL,
    created_at    timestamptz NOT NULL DEFAULT now()
);

-- ---------------------------------------------------------------- claims (klaim)
CREATE TABLE claims (
    id           bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id    bigint NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    employee_id  bigint NOT NULL REFERENCES employees (id) ON DELETE CASCADE,
    category     text NOT NULL,
    amount       numeric(14, 2) NOT NULL,
    expense_date date NOT NULL,
    description  text NOT NULL,
    receipt_id   bigint REFERENCES files (id) ON DELETE SET NULL,
    created_at   timestamptz NOT NULL DEFAULT now()
);

-- ---------------------------------------------------------------- kasbon (cash advance)
CREATE TABLE kasbons (
    id                 bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id          bigint NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    employee_id        bigint NOT NULL REFERENCES employees (id) ON DELETE CASCADE,
    principal          numeric(14, 2) NOT NULL,
    tenor_months       int NOT NULL,
    installment_amount numeric(14, 2) NOT NULL,
    purpose            text NOT NULL,
    remaining_amount   numeric(14, 2) NOT NULL DEFAULT 0,
    status             text NOT NULL DEFAULT 'pending'
                       CHECK (status IN ('pending', 'active', 'settled', 'cancelled')),
    created_at         timestamptz NOT NULL DEFAULT now(),
    updated_at         timestamptz NOT NULL DEFAULT now()
);

-- Installments are generated when the kasbon is approved; payroll (M5) marks
-- them deducted as it runs each period.
CREATE TABLE kasbon_installments (
    id          bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id   bigint NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    kasbon_id   bigint NOT NULL REFERENCES kasbons (id) ON DELETE CASCADE,
    employee_id bigint NOT NULL REFERENCES employees (id) ON DELETE CASCADE,
    period      text NOT NULL, -- YYYY-MM
    amount      numeric(14, 2) NOT NULL,
    status      text NOT NULL DEFAULT 'scheduled'
                CHECK (status IN ('scheduled', 'deducted', 'settled')),
    created_at  timestamptz NOT NULL DEFAULT now(),
    UNIQUE (kasbon_id, period)
);
CREATE INDEX kasbon_installments_period_idx ON kasbon_installments (tenant_id, employee_id, status, period);

-- Leave entitlement per employee (default 12 days/year).
ALTER TABLE employees ADD COLUMN annual_leave_quota int NOT NULL DEFAULT 12;

-- ---------------------------------------------------------------- RLS
CREATE POLICY approval_flows_tenant ON approval_flows
    USING (tenant_id = current_tenant()) WITH CHECK (tenant_id = current_tenant());
CREATE POLICY approval_requests_tenant ON approval_requests
    USING (tenant_id = current_tenant()) WITH CHECK (tenant_id = current_tenant());
CREATE POLICY approval_actions_tenant ON approval_actions
    USING (tenant_id = current_tenant()) WITH CHECK (tenant_id = current_tenant());
CREATE POLICY leave_requests_tenant ON leave_requests
    USING (tenant_id = current_tenant()) WITH CHECK (tenant_id = current_tenant());
CREATE POLICY claims_tenant ON claims
    USING (tenant_id = current_tenant()) WITH CHECK (tenant_id = current_tenant());
CREATE POLICY kasbons_tenant ON kasbons
    USING (tenant_id = current_tenant()) WITH CHECK (tenant_id = current_tenant());
CREATE POLICY kasbon_installments_tenant ON kasbon_installments
    USING (tenant_id = current_tenant()) WITH CHECK (tenant_id = current_tenant());

ALTER TABLE approval_flows      ENABLE ROW LEVEL SECURITY;
ALTER TABLE approval_requests   ENABLE ROW LEVEL SECURITY;
ALTER TABLE approval_actions    ENABLE ROW LEVEL SECURITY;
ALTER TABLE leave_requests      ENABLE ROW LEVEL SECURITY;
ALTER TABLE claims              ENABLE ROW LEVEL SECURITY;
ALTER TABLE kasbons             ENABLE ROW LEVEL SECURITY;
ALTER TABLE kasbon_installments ENABLE ROW LEVEL SECURITY;

-- ------------------------------------------------------------------ grants
GRANT SELECT, INSERT, UPDATE, DELETE ON
    approval_flows, approval_requests, approval_actions,
    leave_requests, claims, kasbons, kasbon_installments TO erp_app;
