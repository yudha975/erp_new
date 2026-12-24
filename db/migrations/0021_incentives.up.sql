-- 0021_incentives: bonuses, the fee ledger with partial payouts, and same-day claims.
--
-- Three client decisions drive this migration:
--   * a bonus is a dated grant that becomes one earning line on one payslip;
--   * a commission fee is a separate payout — it accumulates, is drawn down in parts,
--     and never appears on a payslip;
--   * an approved claim is reimbursed the same day, so it stops being a payroll line.
--
-- Money is never deleted: payouts are voided and the row stays visible.

-- ---------------------------------------------------------------- bonuses
CREATE TABLE bonuses (
    id          bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id   bigint NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    employee_id bigint NOT NULL REFERENCES employees (id) ON DELETE CASCADE,
    kind        text NOT NULL CHECK (kind IN ('thr', 'annual', 'ad_hoc', 'other')),
    label       text NOT NULL,
    -- The payroll period the bonus is paid with (YYYY-MM). It becomes an earning
    -- line when that run is generated, and cannot be added to a closed run.
    period      text NOT NULL,
    amount      numeric(14, 2) NOT NULL CHECK (amount > 0),
    note        text,
    status      text NOT NULL DEFAULT 'scheduled'
                CHECK (status IN ('scheduled', 'paid', 'cancelled')),
    created_by  bigint REFERENCES users (id) ON DELETE SET NULL,
    created_at  timestamptz NOT NULL DEFAULT now(),
    updated_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX bonuses_period_idx   ON bonuses (tenant_id, period, status);
CREATE INDEX bonuses_employee_idx ON bonuses (tenant_id, employee_id, period DESC);

-- ---------------------------------------------------------------- fee ledger
-- A fee used to be either 'scheduled' (about to be paid through payroll) or 'paid'
-- (paid through payroll). It is now an entitlement that stays open until it is drawn
-- down on the Fee page: 'settled' is kept only for rows already paid through payroll
-- before this change, so their history stays legible.
ALTER TABLE freelance_fees
    ADD COLUMN voided_at   timestamptz,
    ADD COLUMN voided_by   bigint REFERENCES users (id) ON DELETE SET NULL,
    ADD COLUMN void_reason text;

ALTER TABLE freelance_fees DROP CONSTRAINT freelance_fees_status_check;
UPDATE freelance_fees SET status = 'open' WHERE status = 'scheduled';
UPDATE freelance_fees SET status = 'settled' WHERE status = 'paid';
ALTER TABLE freelance_fees
    ALTER COLUMN status SET DEFAULT 'open',
    ADD CONSTRAINT freelance_fees_status_check CHECK (status IN ('open', 'settled', 'void'));

-- One payout of money to a person. A payout can settle several entitlements at once
-- (the lines below), which is what makes a partial withdrawal of a balance work: the
-- service allocates it across the oldest open fees.
CREATE TABLE fee_payouts (
    id                  bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id           bigint NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    employee_id         bigint NOT NULL REFERENCES employees (id) ON DELETE CASCADE,
    amount              numeric(14, 2) NOT NULL CHECK (amount > 0),
    -- pending  : staff asked, Admin/CS has not looked at it yet
    -- approved : Admin/CS approved, waiting for the Owner (nothing paid yet)
    -- paid     : Owner approved, cash left the operational book
    -- rejected : refused at either step; cancelled: withdrawn by the requester
    status              text NOT NULL DEFAULT 'pending'
                        CHECK (status IN ('pending', 'approved', 'paid', 'rejected', 'cancelled')),
    method              text NOT NULL DEFAULT 'transfer'
                        CHECK (method IN ('transfer', 'cash', 'other')),
    requested_by        bigint REFERENCES users (id) ON DELETE SET NULL,
    approved_by         bigint REFERENCES users (id) ON DELETE SET NULL,
    approved_at         timestamptz,
    paid_at             timestamptz,
    cash_transaction_id bigint REFERENCES cash_transactions (id) ON DELETE SET NULL,
    note                text,
    -- The approval request that carried this, so the Pengajuan inbox and this row
    -- are the same thing viewed twice.
    request_id          bigint REFERENCES approval_requests (id) ON DELETE SET NULL,
    voided_at           timestamptz,
    voided_by           bigint REFERENCES users (id) ON DELETE SET NULL,
    void_reason         text,
    created_at          timestamptz NOT NULL DEFAULT now(),
    updated_at          timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX fee_payouts_employee_idx ON fee_payouts (tenant_id, employee_id, created_at DESC);
CREATE INDEX fee_payouts_status_idx   ON fee_payouts (tenant_id, status, created_at DESC);

-- Which entitlements a payout settles, and how much of each. The remaining balance of
-- a fee is derived (amount minus its lines), never stored, so it cannot drift.
CREATE TABLE fee_payout_lines (
    id         bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id  bigint NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    payout_id  bigint NOT NULL REFERENCES fee_payouts (id) ON DELETE CASCADE,
    fee_id     bigint NOT NULL REFERENCES freelance_fees (id) ON DELETE CASCADE,
    amount     numeric(14, 2) NOT NULL CHECK (amount > 0)
);
CREATE INDEX fee_payout_lines_payout_idx ON fee_payout_lines (tenant_id, payout_id);
CREATE INDEX fee_payout_lines_fee_idx    ON fee_payout_lines (tenant_id, fee_id);

-- ---------------------------------------------------------------- claims
-- A claim is reimbursed at final approval instead of waiting for a payroll run, so it
-- needs the same money link a bill payment has. paid_period stays for the rows that
-- were reimbursed through payroll before this change.
ALTER TABLE claims
    ADD COLUMN paid_at             timestamptz,
    ADD COLUMN paid_by             bigint REFERENCES users (id) ON DELETE SET NULL,
    ADD COLUMN cash_transaction_id bigint REFERENCES cash_transactions (id) ON DELETE SET NULL;

-- ---------------------------------------------------------------- RLS
CREATE POLICY bonuses_tenant ON bonuses
    USING (tenant_id = current_tenant()) WITH CHECK (tenant_id = current_tenant());
CREATE POLICY fee_payouts_tenant ON fee_payouts
    USING (tenant_id = current_tenant()) WITH CHECK (tenant_id = current_tenant());
CREATE POLICY fee_payout_lines_tenant ON fee_payout_lines
    USING (tenant_id = current_tenant()) WITH CHECK (tenant_id = current_tenant());

ALTER TABLE bonuses          ENABLE ROW LEVEL SECURITY;
ALTER TABLE fee_payouts      ENABLE ROW LEVEL SECURITY;
ALTER TABLE fee_payout_lines ENABLE ROW LEVEL SECURITY;

-- ---------------------------------------------------------------- grants
GRANT SELECT, INSERT, UPDATE, DELETE ON bonuses, fee_payouts, fee_payout_lines TO erp_app;

-- ---------------------------------------------------------------- permissions
INSERT INTO permissions (key, module, label, sort_order) VALUES
    ('hr.bonus.view',   'SDM', 'Lihat bonus & THR', 73),
    ('hr.bonus.manage', 'SDM', 'Beri bonus & THR', 74),
    ('hr.fee.view',     'SDM', 'Lihat komisi & fee seluruh staf', 75),
    ('hr.fee.manage',   'SDM', 'Catat komisi & cairkan fee', 76),
    ('hr.fee.approve',  'SDM', 'Setujui pencairan fee (Admin/CS)', 77)
ON CONFLICT (key) DO UPDATE
SET module = EXCLUDED.module, label = EXCLUDED.label, sort_order = EXCLUDED.sort_order;

-- Owner sees everything; HR and Admin/CS see every staff member's bonus and fee.
INSERT INTO role_permissions (tenant_id, role_id, permission_key)
SELECT r.tenant_id, r.id, p.key
FROM roles r
CROSS JOIN (VALUES
    ('hr.bonus.view'), ('hr.bonus.manage'),
    ('hr.fee.view'), ('hr.fee.manage'), ('hr.fee.approve')
) AS p(key)
WHERE r.code IN ('owner', 'hr_admin', 'admin_cs')
ON CONFLICT (role_id, permission_key) DO NOTHING;
