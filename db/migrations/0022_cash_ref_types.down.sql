ALTER TABLE cash_transactions DROP CONSTRAINT cash_transactions_ref_type_check;
ALTER TABLE cash_transactions
    ADD CONSTRAINT cash_transactions_ref_type_check
    CHECK (ref_type IN ('manual', 'so_payment', 'bill', 'payroll', 'owner_injection',
                        'reimbursement', 'other'));
