-- 0005_payroll: components, periods, runs, computed items, adjustments.
--
-- Money model: everything is IDR whole rupiah (numeric with 2 decimals in the
-- database, scanned as int64). Payroll items snapshot their computed lines so a
-- finalized payslip never changes when components or salaries are edited later.

CREATE TABLE payroll_components (
    id          bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id   bigint NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    code        text NOT NULL,
    name        text NOT NULL,
    kind        text NOT NULL CHECK (kind IN ('earning', 'deduction')),
    calc        text NOT NULL DEFAULT 'fixed' CHECK (calc IN ('fixed', 'percent', 'manual')),
    percent_of  text CHECK (percent_of IN ('base', 'gross')),
    rate        numeric(6, 3) NOT NULL DEFAULT 0,
    amount      numeric(14, 2) NOT NULL DEFAULT 0,
    sort_order  int NOT NULL DEFAULT 0,
    is_system   boolean NOT NULL DEFAULT false, -- basic salary is built in, not editable away
    active      boolean NOT NULL DEFAULT true,
    created_at  timestamptz NOT NULL DEFAULT now(),
    updated_at  timestamptz NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, code)
);

-- Per-employee values for a component (amount and/or rate), effective-dated.
CREATE TABLE employee_components (
    id             bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id      bigint NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    employee_id    bigint NOT NULL REFERENCES employees (id) ON DELETE CASCADE,
    component_id   bigint NOT NULL REFERENCES payroll_components (id) ON DELETE CASCADE,
    amount         numeric(14, 2) NOT NULL DEFAULT 0,
    rate           numeric(6, 3) NOT NULL DEFAULT 0,
    effective_from date NOT NULL DEFAULT CURRENT_DATE,
    effective_to   date,
    created_at     timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX employee_components_lookup_idx ON employee_components (tenant_id, employee_id, effective_from DESC);

CREATE TABLE payroll_periods (
    id           bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id    bigint NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    period       text NOT NULL, -- YYYY-MM
    status       text NOT NULL DEFAULT 'draft' CHECK (status IN ('draft', 'final')),
    finalized_at timestamptz,
    finalized_by bigint REFERENCES users (id) ON DELETE SET NULL,
    created_at   timestamptz NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, period)
);

CREATE TABLE payroll_runs (
    id               bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id        bigint NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    period           text NOT NULL,
    status           text NOT NULL DEFAULT 'draft' CHECK (status IN ('draft', 'final')),
    notes            text,
    employee_count   int NOT NULL DEFAULT 0,
    total_gross      numeric(16, 2) NOT NULL DEFAULT 0,
    total_deductions numeric(16, 2) NOT NULL DEFAULT 0,
    total_net        numeric(16, 2) NOT NULL DEFAULT 0,
    created_by       bigint REFERENCES users (id) ON DELETE SET NULL,
    created_at       timestamptz NOT NULL DEFAULT now(),
    finalized_at     timestamptz,
    finalized_by     bigint REFERENCES users (id) ON DELETE SET NULL,
    UNIQUE (tenant_id, period)
);

CREATE TABLE payroll_items (
    id             bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id      bigint NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    run_id         bigint NOT NULL REFERENCES payroll_runs (id) ON DELETE CASCADE,
    employee_id    bigint NOT NULL REFERENCES employees (id) ON DELETE CASCADE,
    employee_no    text NOT NULL,
    employee_name  text NOT NULL,
    department     text NOT NULL DEFAULT '',
    position       text NOT NULL DEFAULT '',
    base_salary    numeric(14, 2) NOT NULL DEFAULT 0,
    lines          jsonb NOT NULL DEFAULT '[]'::jsonb,
    gross          numeric(16, 2) NOT NULL DEFAULT 0,
    deductions     numeric(16, 2) NOT NULL DEFAULT 0,
    net            numeric(16, 2) NOT NULL DEFAULT 0,
    warnings       jsonb NOT NULL DEFAULT '[]'::jsonb,
    created_at     timestamptz NOT NULL DEFAULT now(),
    UNIQUE (run_id, employee_id)
);
CREATE INDEX payroll_items_employee_idx ON payroll_items (tenant_id, employee_id);

-- Manual additions made while a run is still a draft (bonus, correction, ...).
CREATE TABLE payroll_adjustments (
    id          bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id   bigint NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    run_id      bigint NOT NULL REFERENCES payroll_runs (id) ON DELETE CASCADE,
    employee_id bigint NOT NULL REFERENCES employees (id) ON DELETE CASCADE,
    label       text NOT NULL,
    kind        text NOT NULL CHECK (kind IN ('earning', 'deduction')),
    amount      numeric(14, 2) NOT NULL,
    note        text,
    created_by  bigint REFERENCES users (id) ON DELETE SET NULL,
    created_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX payroll_adjustments_run_idx ON payroll_adjustments (tenant_id, run_id, employee_id);

-- Freelance fees are written by the ticket/work-order modules (M8/M9) and paid
-- through the same payroll run, so freelancers share one payout process.
CREATE TABLE freelance_fees (
    id          bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id   bigint NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    employee_id bigint NOT NULL REFERENCES employees (id) ON DELETE CASCADE,
    source_type text NOT NULL DEFAULT 'ticket',
    source_id   bigint,
    period      text NOT NULL, -- YYYY-MM the fee is paid in
    amount      numeric(14, 2) NOT NULL,
    description text NOT NULL DEFAULT '',
    status      text NOT NULL DEFAULT 'scheduled' CHECK (status IN ('scheduled', 'paid')),
    created_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX freelance_fees_period_idx ON freelance_fees (tenant_id, employee_id, status, period);

-- Marks a claim as reimbursed in a payroll period so it can never be paid twice.
ALTER TABLE claims ADD COLUMN paid_period text;

-- ---------------------------------------------------------------- RLS
CREATE POLICY payroll_components_tenant ON payroll_components
    USING (tenant_id = current_tenant()) WITH CHECK (tenant_id = current_tenant());
CREATE POLICY employee_components_tenant ON employee_components
    USING (tenant_id = current_tenant()) WITH CHECK (tenant_id = current_tenant());
CREATE POLICY payroll_periods_tenant ON payroll_periods
    USING (tenant_id = current_tenant()) WITH CHECK (tenant_id = current_tenant());
CREATE POLICY payroll_runs_tenant ON payroll_runs
    USING (tenant_id = current_tenant()) WITH CHECK (tenant_id = current_tenant());
CREATE POLICY payroll_items_tenant ON payroll_items
    USING (tenant_id = current_tenant()) WITH CHECK (tenant_id = current_tenant());
CREATE POLICY payroll_adjustments_tenant ON payroll_adjustments
    USING (tenant_id = current_tenant()) WITH CHECK (tenant_id = current_tenant());
CREATE POLICY freelance_fees_tenant ON freelance_fees
    USING (tenant_id = current_tenant()) WITH CHECK (tenant_id = current_tenant());

ALTER TABLE payroll_components   ENABLE ROW LEVEL SECURITY;
ALTER TABLE employee_components  ENABLE ROW LEVEL SECURITY;
ALTER TABLE payroll_periods      ENABLE ROW LEVEL SECURITY;
ALTER TABLE payroll_runs         ENABLE ROW LEVEL SECURITY;
ALTER TABLE payroll_items        ENABLE ROW LEVEL SECURITY;
ALTER TABLE payroll_adjustments  ENABLE ROW LEVEL SECURITY;
ALTER TABLE freelance_fees       ENABLE ROW LEVEL SECURITY;

-- ------------------------------------------------------------------ grants
GRANT SELECT, INSERT, UPDATE, DELETE ON
    payroll_components, employee_components, payroll_periods,
    payroll_runs, payroll_items, payroll_adjustments, freelance_fees TO erp_app;
