-- 0022: cash transactions produced by a claim reimbursement and by a fee payout.
--
-- The ref_type column is a closed list on purpose: it is what makes a cash row
-- traceable to the document that produced it, and what makes voiding symmetric. Two
-- new sources arrived with the incentives work, so the list has to grow with them.
ALTER TABLE cash_transactions DROP CONSTRAINT cash_transactions_ref_type_check;
ALTER TABLE cash_transactions
    ADD CONSTRAINT cash_transactions_ref_type_check
    CHECK (ref_type IN ('manual', 'so_payment', 'bill', 'payroll', 'owner_injection',
                        'reimbursement', 'claim', 'fee_payout', 'other'));
