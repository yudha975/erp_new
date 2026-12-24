-- 0008: payroll payment records.
--
-- Closing a run locks the numbers; paying it is a separate, auditable step. Each
-- row records WHICH wallet the money left (funding_source), so an owner-funded
-- salary is never also counted against operational petty cash — and the reverse.

CREATE TABLE payroll_payments (
    id             bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id      bigint NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    run_id         bigint NOT NULL REFERENCES payroll_runs (id) ON DELETE CASCADE,
    employee_id    bigint NOT NULL REFERENCES employees (id) ON DELETE CASCADE,
    amount         numeric(14, 2) NOT NULL,
    paid_on        date NOT NULL DEFAULT CURRENT_DATE,
    method         text NOT NULL DEFAULT 'transfer' CHECK (method IN ('transfer', 'cash', 'other')),
    funding_source text NOT NULL DEFAULT 'owner' CHECK (funding_source IN ('owner', 'operational')),
    reference      text,
    proof_id       bigint REFERENCES files (id) ON DELETE SET NULL,
    note           text,
    recorded_by    bigint REFERENCES users (id) ON DELETE SET NULL,
    created_at     timestamptz NOT NULL DEFAULT now(),
    UNIQUE (run_id, employee_id)
);
CREATE INDEX payroll_payments_run_idx ON payroll_payments (tenant_id, run_id);
CREATE INDEX payroll_payments_employee_idx ON payroll_payments (tenant_id, employee_id, paid_on DESC);

CREATE POLICY payroll_payments_tenant ON payroll_payments
    USING (tenant_id = current_tenant()) WITH CHECK (tenant_id = current_tenant());
ALTER TABLE payroll_payments ENABLE ROW LEVEL SECURITY;

GRANT SELECT, INSERT, UPDATE, DELETE ON payroll_payments TO erp_app;
