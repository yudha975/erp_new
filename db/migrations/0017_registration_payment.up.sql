-- 0017_registration_payment: a registration payment is its own kind.
--
-- The signup fee is not a DP and not an instalment, so it gets its own payment kind.
-- The "has the registration been paid?" indicator is then derived from these rows
-- instead of being a flag that can drift away from the ledger: a payment recorded as
-- 'registration' means paid, deleting it means unpaid again.

ALTER TABLE so_payments DROP CONSTRAINT IF EXISTS so_payments_kind_check;

ALTER TABLE so_payments ADD CONSTRAINT so_payments_kind_check
    CHECK (kind IN ('registration', 'dp', 'installment', 'settlement'));
