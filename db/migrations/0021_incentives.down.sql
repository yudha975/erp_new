ALTER TABLE claims
    DROP COLUMN IF EXISTS paid_at,
    DROP COLUMN IF EXISTS paid_by,
    DROP COLUMN IF EXISTS cash_transaction_id;

DROP TABLE IF EXISTS fee_payout_lines;
DROP TABLE IF EXISTS fee_payouts;

UPDATE freelance_fees SET status = 'scheduled' WHERE status = 'open';
UPDATE freelance_fees SET status = 'paid' WHERE status = 'settled';
ALTER TABLE freelance_fees DROP CONSTRAINT freelance_fees_status_check;
ALTER TABLE freelance_fees
    ALTER COLUMN status SET DEFAULT 'scheduled',
    ADD CONSTRAINT freelance_fees_status_check CHECK (status IN ('scheduled', 'paid')),
    DROP COLUMN IF EXISTS voided_at,
    DROP COLUMN IF EXISTS voided_by,
    DROP COLUMN IF EXISTS void_reason;

DROP TABLE IF EXISTS bonuses;

DELETE FROM role_permissions WHERE permission_key IN
    ('hr.bonus.view', 'hr.bonus.manage', 'hr.fee.view', 'hr.fee.manage', 'hr.fee.approve');
DELETE FROM permissions WHERE key IN
    ('hr.bonus.view', 'hr.bonus.manage', 'hr.fee.view', 'hr.fee.manage', 'hr.fee.approve');
