-- 0015_finance: operational cash book, recurring bills, and the owner's own money.
--
-- Two separate books, on purpose (client decision): the operational cash book is
-- company money, while the owner's book is private. The only bridge between them
-- is an injection, which writes both sides in one transaction and links them, so
-- a half-applied injection is impossible.
--
-- Money is never deleted here: rows are voided (voided_at/by/reason) and the
-- original stays visible in the ledger.

-- Categories keep reporting readable without free-text chaos. Scope separates the
-- two books; direction keeps an income category out of an expense form.
CREATE TABLE cash_categories (
    id         bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id  bigint NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    scope      text NOT NULL DEFAULT 'operational'
               CHECK (scope IN ('operational', 'owner')),
    direction  text NOT NULL CHECK (direction IN ('in', 'out')),
    name       text NOT NULL,
    sort_order int NOT NULL DEFAULT 0,
    active     boolean NOT NULL DEFAULT true,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, scope, direction, name)
);
CREATE INDEX cash_categories_scope_idx ON cash_categories (tenant_id, scope, direction, sort_order);

-- The operational ledger. ref_type/ref_id point at whatever produced the entry
-- (a sales order payment, a bill payment, a payroll payment, an owner injection),
-- which is what makes voiding reversible: void the source and you void this row.
CREATE TABLE cash_transactions (
    id             bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id      bigint NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    trx_date       date NOT NULL DEFAULT CURRENT_DATE,
    direction      text NOT NULL CHECK (direction IN ('in', 'out')),
    category_id    bigint REFERENCES cash_categories (id) ON DELETE SET NULL,
    amount         numeric(14, 2) NOT NULL CHECK (amount > 0),
    description    text,
    ref_type       text NOT NULL DEFAULT 'manual'
                   CHECK (ref_type IN ('manual', 'so_payment', 'bill', 'payroll', 'owner_injection', 'reimbursement', 'other')),
    ref_id         bigint,
    proof_file_id  bigint REFERENCES files (id) ON DELETE SET NULL,
    voided_at      timestamptz,
    voided_by      bigint REFERENCES users (id) ON DELETE SET NULL,
    void_reason    text,
    created_by     bigint REFERENCES users (id) ON DELETE SET NULL,
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX cash_trx_date_idx ON cash_transactions (tenant_id, trx_date DESC, id DESC);
CREATE INDEX cash_trx_open_idx ON cash_transactions (tenant_id, direction, trx_date) WHERE voided_at IS NULL;
CREATE INDEX cash_trx_ref_idx ON cash_transactions (tenant_id, ref_type, ref_id);

-- Recurring company bills (listrik, internet, sewa, air). due_day is the day of
-- the month the bill falls due; reminders are sent remind_days before and on the
-- day itself.
CREATE TABLE bills (
    id          bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id   bigint NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    name        text NOT NULL,
    vendor      text,
    amount      numeric(14, 2) NOT NULL DEFAULT 0 CHECK (amount >= 0),
    due_day     int NOT NULL CHECK (due_day BETWEEN 1 AND 31),
    recurrence  text NOT NULL DEFAULT 'monthly' CHECK (recurrence IN ('monthly', 'quarterly', 'yearly')),
    -- Anchor month for quarterly/yearly bills (the plan's "recurrence").
    start_month int NOT NULL DEFAULT 1 CHECK (start_month BETWEEN 1 AND 12),
    category_id bigint REFERENCES cash_categories (id) ON DELETE SET NULL,
    remind_days int NOT NULL DEFAULT 3 CHECK (remind_days BETWEEN 0 AND 30),
    active      boolean NOT NULL DEFAULT true,
    notes       text,
    created_by  bigint REFERENCES users (id) ON DELETE SET NULL,
    created_at  timestamptz NOT NULL DEFAULT now(),
    updated_at  timestamptz NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, name)
);
CREATE INDEX bills_active_idx ON bills (tenant_id, active, due_day);

-- One payment per bill per period, and the cash-out it created. The unique key is
-- what stops a double click from paying the same month twice.
CREATE TABLE bill_payments (
    id                  bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id           bigint NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    bill_id             bigint NOT NULL REFERENCES bills (id) ON DELETE CASCADE,
    period_start        date NOT NULL,
    amount              numeric(14, 2) NOT NULL CHECK (amount > 0),
    paid_at             date NOT NULL DEFAULT CURRENT_DATE,
    method              text NOT NULL DEFAULT 'transfer' CHECK (method IN ('transfer', 'cash', 'other')),
    proof_file_id       bigint REFERENCES files (id) ON DELETE SET NULL,
    cash_transaction_id bigint REFERENCES cash_transactions (id) ON DELETE SET NULL,
    note                text,
    created_by          bigint REFERENCES users (id) ON DELETE SET NULL,
    created_at          timestamptz NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, bill_id, period_start)
);
CREATE INDEX bill_payments_bill_idx ON bill_payments (tenant_id, bill_id, period_start DESC);

-- The owner's private book. An injection is the bridge: it records money leaving
-- the owner and creates (and links to) a company cash-in.
CREATE TABLE owner_transactions (
    id                  bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id           bigint NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    trx_date            date NOT NULL DEFAULT CURRENT_DATE,
    type                text NOT NULL CHECK (type IN ('personal_income', 'personal_expense', 'injection')),
    category_id         bigint REFERENCES cash_categories (id) ON DELETE SET NULL,
    amount              numeric(14, 2) NOT NULL CHECK (amount > 0),
    description         text,
    proof_file_id       bigint REFERENCES files (id) ON DELETE SET NULL,
    cash_transaction_id bigint REFERENCES cash_transactions (id) ON DELETE SET NULL,
    -- What produced this entry, so a payroll payment (or a later reimbursement)
    -- can be voided from its own screen and take this row with it.
    ref_type            text NOT NULL DEFAULT 'manual'
                        CHECK (ref_type IN ('manual', 'payroll', 'reimbursement', 'other')),
    ref_id              bigint,
    voided_at           timestamptz,
    voided_by           bigint REFERENCES users (id) ON DELETE SET NULL,
    void_reason         text,
    created_by          bigint REFERENCES users (id) ON DELETE SET NULL,
    created_at          timestamptz NOT NULL DEFAULT now(),
    updated_at          timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX owner_trx_date_idx ON owner_transactions (tenant_id, trx_date DESC, id DESC);
CREATE INDEX owner_trx_ref_idx ON owner_transactions (tenant_id, ref_type, ref_id);

-- Sent reminders, so a daily worker never tells the same person twice. The unique
-- key is the idempotency guard.
CREATE TABLE bill_reminders (
    id          bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id   bigint NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    bill_id     bigint NOT NULL REFERENCES bills (id) ON DELETE CASCADE,
    period_start date NOT NULL,
    kind        text NOT NULL CHECK (kind IN ('upcoming', 'due')),
    created_at  timestamptz NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, bill_id, period_start, kind)
);

-- ------------------------------------------------------------------ RLS
CREATE POLICY cash_categories_tenant ON cash_categories
    USING (tenant_id = current_tenant()) WITH CHECK (tenant_id = current_tenant());
CREATE POLICY cash_transactions_tenant ON cash_transactions
    USING (tenant_id = current_tenant()) WITH CHECK (tenant_id = current_tenant());
CREATE POLICY bills_tenant ON bills
    USING (tenant_id = current_tenant()) WITH CHECK (tenant_id = current_tenant());
CREATE POLICY bill_payments_tenant ON bill_payments
    USING (tenant_id = current_tenant()) WITH CHECK (tenant_id = current_tenant());
CREATE POLICY owner_transactions_tenant ON owner_transactions
    USING (tenant_id = current_tenant()) WITH CHECK (tenant_id = current_tenant());
CREATE POLICY bill_reminders_tenant ON bill_reminders
    USING (tenant_id = current_tenant()) WITH CHECK (tenant_id = current_tenant());

ALTER TABLE cash_categories    ENABLE ROW LEVEL SECURITY;
ALTER TABLE cash_transactions  ENABLE ROW LEVEL SECURITY;
ALTER TABLE bills              ENABLE ROW LEVEL SECURITY;
ALTER TABLE bill_payments      ENABLE ROW LEVEL SECURITY;
ALTER TABLE owner_transactions ENABLE ROW LEVEL SECURITY;
ALTER TABLE bill_reminders     ENABLE ROW LEVEL SECURITY;

-- ------------------------------------------------------------------ grants
GRANT SELECT, INSERT, UPDATE, DELETE ON
    cash_categories, cash_transactions, bills, bill_payments, owner_transactions, bill_reminders TO erp_app;

-- ------------------------------------------------------------------ seed categories
-- Per tenant, so a new tenant starts with a usable chart of accounts. Custom
-- categories can be added from the finance pages.
INSERT INTO cash_categories (tenant_id, scope, direction, name, sort_order)
SELECT t.id, v.scope, v.direction, v.name, v.sort_order
FROM tenants t
CROSS JOIN (VALUES
    ('operational', 'in',  'Pembayaran Pelanggan', 10),
    ('operational', 'in',  'Injeksi Owner',        20),
    ('operational', 'in',  'Penjualan Perangkat',  30),
    ('operational', 'in',  'Pendapatan Lain',      40),
    ('operational', 'out', 'Tagihan Rutin',        10),
    ('operational', 'out', 'Pembelian Barang',     20),
    ('operational', 'out', 'Fee Teknisi & Sales',  30),
    ('operational', 'out', 'Reimbursement',        40),
    ('operational', 'out', 'Transport & Perjalanan', 50),
    ('operational', 'out', 'Biaya Operasional',    60),
    ('operational', 'out', 'Lain-lain',            70),
    ('owner',       'in',  'Pendapatan Owner',     10),
    ('owner',       'in',  'Pencairan Modal',      20),
    ('owner',       'out', 'Pengeluaran Pribadi',  10),
    ('owner',       'out', 'Injeksi ke Perusahaan', 20),
    ('owner',       'out', 'Gaji Karyawan',        30),
    ('owner',       'out', 'Pajak & BPJS',         40)
) AS v(scope, direction, name, sort_order)
ON CONFLICT (tenant_id, scope, direction, name) DO NOTHING;
