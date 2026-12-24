-- 0006: components that apply to every employee without a per-employee row.
--
-- PPh and BPJS style components are statutory: requiring an explicit assignment
-- for each employee makes them easy to forget and silently omits them from a run.
ALTER TABLE payroll_components ADD COLUMN applies_to_all boolean NOT NULL DEFAULT false;

-- The seeded statutory components apply company-wide.
UPDATE payroll_components SET applies_to_all = true WHERE code IN ('pph', 'bpjs');
