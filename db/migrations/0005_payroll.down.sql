ALTER TABLE claims DROP COLUMN IF EXISTS paid_period;

DROP TABLE IF EXISTS freelance_fees;
DROP TABLE IF EXISTS payroll_adjustments;
DROP TABLE IF EXISTS payroll_items;
DROP TABLE IF EXISTS payroll_runs;
DROP TABLE IF EXISTS payroll_periods;
DROP TABLE IF EXISTS employee_components;
DROP TABLE IF EXISTS payroll_components;
