-- Undo only what this migration wrote: claims carry no other 'claim' cash rows, and a
-- reimbursement posted since would have stamped paid_at through the approval path.
UPDATE claims SET paid_at = NULL, cash_transaction_id = NULL
WHERE paid_period IS NULL
  AND cash_transaction_id IN (SELECT id FROM cash_transactions WHERE ref_type = 'claim');

DELETE FROM cash_transactions WHERE ref_type = 'claim';
