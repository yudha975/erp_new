-- 0023: reimburse the claims that were approved before payouts moved out of payroll.
--
-- Until now an approved claim was paid by whichever payroll run covered its month, and
-- closing that run stamped paid_period. Claims are now reimbursed at approval instead,
-- and payroll no longer touches them — so an already-approved claim would wait forever
-- for a run that will never pick it up. Two rows were in that state (Rp 25.000 and
-- Rp 75.000). This posts the reimbursement each of them is owed, dated at the moment it
-- was approved and attributed to the person who approved it, exactly as the new
-- approval path would have.
INSERT INTO cash_transactions (tenant_id, trx_date, direction, category_id, amount,
                               description, ref_type, ref_id, created_by)
SELECT c.tenant_id,
       coalesce(r.decided_at, now())::date,
       'out',
       cat.id,
       c.amount,
       'Reimbursement klaim — ' || e.name || ' (' || c.category || ' — ' || c.description || ')',
       'claim',
       c.id,
       act.actor_id
FROM claims c
JOIN employees e ON e.id = c.employee_id
JOIN approval_requests r ON r.request_type = 'claim' AND r.ref_id = c.id AND r.status = 'approved'
JOIN cash_categories cat
  ON cat.tenant_id = c.tenant_id AND cat.scope = 'operational' AND cat.direction = 'out'
 AND cat.name = 'Reimbursement'
LEFT JOIN LATERAL (
    SELECT a.actor_id FROM approval_actions a
    WHERE a.request_id = r.id AND a.action = 'approve'
    ORDER BY a.id DESC LIMIT 1
) act ON true
WHERE c.paid_at IS NULL
  AND c.paid_period IS NULL;

-- Link the claims to the rows just written, so both sides agree.
UPDATE claims c
SET paid_at = t.trx_date::timestamptz,
    cash_transaction_id = t.id
FROM cash_transactions t
WHERE t.ref_type = 'claim'
  AND t.ref_id = c.id
  AND t.voided_at IS NULL
  AND c.paid_at IS NULL
  AND c.paid_period IS NULL;
