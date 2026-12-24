package main

import (
	"context"
	"fmt"

	"axerp/internal/platform/db"
)

// seedPayrollComponents installs the component list agreed for this tenant:
// Gaji Pokok comes from each employee record, everything else is configurable.
func seedPayrollComponents(ctx context.Context, d *db.DB, tenantID int64) error {
	type component struct {
		Code         string
		Name         string
		Kind         string
		Calc         string
		PercentOf    string
		Rate         float64
		Amount       int64
		SortOrder    int
		AppliesToAll bool
	}

	components := []component{
		{Code: "pph", Name: "PPh", Kind: "earning", Calc: "percent", PercentOf: "base", Rate: 0, SortOrder: 10, AppliesToAll: true},
		{Code: "bpjs", Name: "BPJS", Kind: "earning", Calc: "percent", PercentOf: "base", Rate: 0, SortOrder: 20, AppliesToAll: true},
		{Code: "tunj_jabatan", Name: "Tunj. Jabatan", Kind: "earning", Calc: "fixed", SortOrder: 30},
		{Code: "tunj_luar_kota", Name: "Tunj. Luar Kota", Kind: "earning", Calc: "fixed", SortOrder: 40},
		{Code: "tunj_transport", Name: "Tunj. Transport", Kind: "earning", Calc: "fixed", SortOrder: 50},
		{Code: "tunj_prestasi", Name: "Tunj. Prestasi", Kind: "earning", Calc: "fixed", SortOrder: 60},
		{Code: "tunj_asuransi", Name: "Tunj. Asuransi", Kind: "earning", Calc: "fixed", SortOrder: 70},
		{Code: "tunj_pendidikan", Name: "Tunj. Pendidikan", Kind: "earning", Calc: "fixed", SortOrder: 80},
	}

	for _, c := range components {
		if _, err := d.Pool.Exec(ctx, `
			INSERT INTO payroll_components (tenant_id, code, name, kind, calc, percent_of, rate, amount, sort_order, active, applies_to_all)
			VALUES ($1, $2, $3, $4, $5, NULLIF($6, ''), $7, $8::numeric, $9, true, $10)
			ON CONFLICT (tenant_id, code) DO NOTHING`,
			tenantID, c.Code, c.Name, c.Kind, c.Calc, c.PercentOf, c.Rate, c.Amount, c.SortOrder, c.AppliesToAll); err != nil {
			return fmt.Errorf("seed component %s: %w", c.Code, err)
		}
	}

	// A couple of example assignments so the first payroll run is not empty.
	type assignment struct {
		ComponentCode string
		Username      string
		Amount        int64
	}
	assignments := []assignment{
		{ComponentCode: "tunj_jabatan", Username: "owner", Amount: 1_500_000},
		{ComponentCode: "tunj_transport", Username: "teknisi", Amount: 400_000},
		{ComponentCode: "tunj_transport", Username: "cs", Amount: 250_000},
		{ComponentCode: "tunj_transport", Username: "hr", Amount: 250_000},
	}

	for _, a := range assignments {
		if _, err := d.Pool.Exec(ctx, `
			INSERT INTO employee_components (tenant_id, employee_id, component_id, amount, effective_from)
			SELECT $1, e.id, c.id, $4::numeric, (e.join_date)
			FROM employees e, payroll_components c
			WHERE e.tenant_id = $1 AND c.tenant_id = $1
			  AND e.user_id = (SELECT id FROM users WHERE tenant_id = $1 AND username = $2)
			  AND c.code = $3
			  AND NOT EXISTS (
				SELECT 1 FROM employee_components x WHERE x.employee_id = e.id AND x.component_id = c.id
			  )`,
			tenantID, a.Username, a.ComponentCode, a.Amount); err != nil {
			return fmt.Errorf("seed assignment %s/%s: %w", a.Username, a.ComponentCode, err)
		}
	}
	return nil
}
