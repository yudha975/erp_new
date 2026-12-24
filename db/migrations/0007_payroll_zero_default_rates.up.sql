-- 0007: statutory rates ship at 0%.
--
-- PPh and BPJS were seeded at 2,5% and 1% as examples, which silently changed
-- take-home pay before anyone had configured them. They now default to 0 so the
-- numbers only appear once HR sets them deliberately.
-- Scoped to the seeded values so an intentional edit is never overwritten.
UPDATE payroll_components
SET rate = 0, updated_at = now()
WHERE code IN ('pph', 'bpjs') AND rate IN (2.5, 1);
