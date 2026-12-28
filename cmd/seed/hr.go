package main

import (
	"context"
	"fmt"

	"axerp/internal/platform/db"
)

// HR master data + employees. Idempotent: safe to run on every deploy.

type departmentSeed struct {
	Name string
	Code string
}

type positionSeed struct {
	Name       string
	Department string
}

type shiftSeed struct {
	Name         string
	Start        string
	End          string
	GraceMinutes int
	WorkDays     string
}

type employeeSeed struct {
	Username    string // links to the seeded login ("" = no account)
	Name        string
	Nickname    string
	Position    string
	Department  string
	Type        string
	JoinDate    string
	BaseSalary  int64
	Shift       string
	Status      string
	Phone       string
	BankAccount string
}

// seedHRMaster installs departments, positions and shifts.
func seedHRMaster(ctx context.Context, d *db.DB, tenantID int64) error {
	departments := []departmentSeed{
		{"Operasional", "OPS"},
		{"NOC", "NOC"},
		{"Keuangan", "FIN"},
		{"HR & Umum", "HRD"},
		{"Sales & Marketing", "SLS"},
	}
	for _, dep := range departments {
		if _, err := d.Pool.Exec(ctx, `
			INSERT INTO departments (tenant_id, name, code) VALUES ($1, $2, $3)
			ON CONFLICT (tenant_id, name) DO NOTHING`, tenantID, dep.Name, dep.Code); err != nil {
			return err
		}
	}

	positions := []positionSeed{
		{"Teknisi Lapangan", "Operasional"},
		{"Koordinator Teknisi", "Operasional"},
		{"Staff NOC", "NOC"},
		{"Admin / Customer Service", "HR & Umum"},
		{"HR & Payroll Staff", "HR & Umum"},
		{"Staff Keuangan", "Keuangan"},
		{"Sales", "Sales & Marketing"},
		{"Manajer Operasional", "Operasional"},
	}
	for _, pos := range positions {
		if _, err := d.Pool.Exec(ctx, `
			INSERT INTO positions (tenant_id, name, department_id)
			VALUES ($1, $2, (SELECT id FROM departments WHERE tenant_id = $1 AND name = $3))
			ON CONFLICT (tenant_id, name) DO NOTHING`, tenantID, pos.Name, pos.Department); err != nil {
			return err
		}
	}

	shifts := []shiftSeed{
		{"Pagi", "08:00", "17:00", 10, "1,2,3,4,5"},
		{"Siang", "13:00", "22:00", 10, "1,2,3,4,5,6"},
		{"Malam", "22:00", "07:00", 10, "1,2,3,4,5,6,7"},
		{"Lapangan", "08:30", "17:30", 20, "1,2,3,4,5,6"},
	}
	for _, sh := range shifts {
		if _, err := d.Pool.Exec(ctx, `
			INSERT INTO shifts (tenant_id, name, start_time, end_time, grace_minutes, work_days, active)
			VALUES ($1, $2, $3::time, $4::time, $5, $6, true)
			ON CONFLICT (tenant_id, name) DO NOTHING`,
			tenantID, sh.Name, sh.Start, sh.End, sh.GraceMinutes, sh.WorkDays); err != nil {
			return err
		}
	}

	return nil
}

func seedHR(ctx context.Context, d *db.DB, tenantID int64) error {
	if err := seedHRMaster(ctx, d, tenantID); err != nil {
		return err
	}

	employees := []employeeSeed{
		{"owner", "Rizky Pratama", "Rizky", "Manajer Operasional", "Operasional", "permanent", "2023-01-09", 12000000, "Pagi", "active", "081100000001", "BCA 8800112233"},
		{"hr", "Dewi Lestari", "Dewi", "HR & Payroll Staff", "HR & Umum", "permanent", "2023-03-01", 6500000, "Pagi", "active", "081100000002", "BCA 8800112244"},
		{"cs", "Maya Anggraini", "Maya", "Admin / Customer Service", "HR & Umum", "permanent", "2024-02-12", 5200000, "Pagi", "active", "081100000003", "BNI 9911223344"},
		{"teknisi", "Andi Saputra", "Andi", "Teknisi Lapangan", "Operasional", "permanent", "2024-06-03", 5000000, "Lapangan", "active", "081100000004", "BNI 9911223355"},
		{"staff", "Budi Santoso", "Budi", "Staff NOC", "NOC", "contract", "2025-01-06", 4800000, "Siang", "active", "081100000005", "Mandiri 1300099887766"},
		{"freelance", "Joko Susilo", "Joko", "Teknisi Lapangan", "Operasional", "freelance", "2025-04-01", 0, "Lapangan", "active", "081100000006", ""},
		{"", "Siti Nurhaliza", "Siti", "Staff Keuangan", "Keuangan", "permanent", "2024-08-19", 5800000, "Pagi", "active", "081100000007", "Mandiri 1300099887755"},
		{"", "Hendra Wijaya", "Hendra", "Sales", "Sales & Marketing", "contract", "2025-02-17", 4500000, "Pagi", "inactive", "081100000008", "BRI 002201004455669"},
	}

	for _, emp := range employees {
		var userID *int64
		if emp.Username != "" {
			var id int64
			if err := d.Pool.QueryRow(ctx, `SELECT id FROM users WHERE tenant_id = $1 AND username = $2`,
				tenantID, emp.Username).Scan(&id); err == nil {
				userID = &id
			}
		}

		var employeeID int64
		err := d.Pool.QueryRow(ctx, `
			SELECT id FROM employees WHERE tenant_id = $1 AND name = $2 AND deleted_at IS NULL`,
			tenantID, emp.Name).Scan(&employeeID)
		if err != nil {
			employeeNo, err := nextSequence(ctx, d, tenantID, "employee", "EMP", 4)
			if err != nil {
				return err
			}
			if err := d.Pool.QueryRow(ctx, `
				INSERT INTO employees (tenant_id, user_id, employee_no, name, nickname, email, phone,
				                       position_id, department_id, type, join_date, base_salary, status, bank_account)
				VALUES ($1, $2, $3, $4, NULLIF($5, ''),
				        lower(replace($4, ' ', '.')) || '@axnet.id', $6,
				        (SELECT id FROM positions WHERE tenant_id = $1 AND name = $7),
				        (SELECT id FROM departments WHERE tenant_id = $1 AND name = $8),
				        $9, $10::date, $11, $12, NULLIF($13, ''))
				RETURNING id`,
				tenantID, userID, employeeNo, emp.Name, emp.Nickname, emp.Phone,
				emp.Position, emp.Department, emp.Type, emp.JoinDate, emp.BaseSalary, emp.Status, emp.BankAccount).Scan(&employeeID); err != nil {
				return fmt.Errorf("seed employee %s: %w", emp.Name, err)
			}
		} else {
			if _, err := d.Pool.Exec(ctx, `
				UPDATE employees
				SET user_id = coalesce($2, user_id), phone = $3, base_salary = $4,
				    bank_account = coalesce(NULLIF($5, ''), bank_account), updated_at = now()
				WHERE id = $1`, employeeID, userID, emp.Phone, emp.BaseSalary, emp.BankAccount); err != nil {
				return err
			}
		}

		if emp.Shift != "" {
			if _, err := d.Pool.Exec(ctx, `
				INSERT INTO employee_shifts (tenant_id, employee_id, shift_id, effective_from)
				SELECT $1, $2, sh.id, $4::date
				FROM shifts sh
				WHERE sh.tenant_id = $1 AND sh.name = $3
				  AND NOT EXISTS (
					SELECT 1 FROM employee_shifts es
					WHERE es.employee_id = $2 AND es.shift_id = sh.id AND es.effective_to IS NULL
				  )`, tenantID, employeeID, emp.Shift, emp.JoinDate); err != nil {
				return err
			}
		}
	}
	return nil
}

// nextSequence pulls the next document number, creating the sequence row if the
// tenant never seeded it.
func nextSequence(ctx context.Context, d *db.DB, tenantID int64, code, prefix string, padding int) (string, error) {
	if _, err := d.Pool.Exec(ctx, `
		INSERT INTO number_sequences (tenant_id, code, prefix, padding, reset_yearly)
		VALUES ($1, $2, $3, $4, false)
		ON CONFLICT (tenant_id, code) DO NOTHING`, tenantID, code, prefix, padding); err != nil {
		return "", err
	}

	var seqPrefix string
	var pad int
	var number int64
	if err := d.Pool.QueryRow(ctx, `
		UPDATE number_sequences SET next_number = next_number + 1
		WHERE tenant_id = $1 AND code = $2
		RETURNING prefix, padding, next_number - 1`, tenantID, code).Scan(&seqPrefix, &pad, &number); err != nil {
		return "", err
	}
	return fmt.Sprintf("%s-%0*d", seqPrefix, pad, number), nil
}
