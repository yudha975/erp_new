package payroll

import (
	"axerp/internal/modules/finance"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"axerp/internal/platform/audit"
	"axerp/internal/platform/db"
)

var (
	ErrNotFound    = errors.New("payroll: not found")
	ErrConflict    = errors.New("payroll: conflict")
	ErrAlreadyRun  = errors.New("payroll: run already finalized")
	ErrNoEmployees = errors.New("payroll: no employees in period")
	ErrSystemRow   = errors.New("payroll: built-in component is protected")
)

type Store struct {
	DB *db.DB
	// Ledger books salary payments into the right money book (owner wallet or
	// operational cash). Optional so the payroll module stays usable alone.
	Ledger finance.Ledger
}

func ledgerActor(a ActorInfo) finance.Actor {
	return finance.Actor{ID: a.ID, Name: a.Name}
}

type ActorInfo struct {
	ID        *int64
	Name      string
	IP        string
	UserAgent string
}

type Component struct {
	ID           int64
	Code         string
	Name         string
	Kind         string
	Calc         string
	PercentOf    string
	Rate         float64
	Amount       int64
	SortOrder    int
	IsSystem     bool
	Active       bool
	AppliesToAll bool
	Assignments  int
}

type Assignment struct {
	ID            int64
	ComponentID   int64
	EmployeeID    int64
	EmployeeNo    string
	EmployeeNm    string
	Amount        int64
	Rate          float64
	EffectiveFrom time.Time
}

type Item struct {
	ID           int64
	EmployeeID   int64
	EmployeeNo   string
	EmployeeName string
	Department   string
	Position     string
	BaseSalary   int64
	Lines        []Line
	Gross        int64
	Deductions   int64
	Net          int64
	Warnings     []string
}

type Run struct {
	ID              int64
	Period          string
	Status          string
	Notes           string
	EmployeeCount   int
	TotalGross      int64
	TotalDeductions int64
	TotalNet        int64
	PaidCount       int
	PaidTotal       int64
	CreatedAt       time.Time
	FinalizedAt     *time.Time
	Items           []Item
}

type Adjustment struct {
	ID         int64
	EmployeeID int64
	EmployeeNm string
	Label      string
	Kind       string
	Amount     int64
	Note       string
}

// ---------------------------------------------------------------- components

func (s *Store) ListComponents(ctx context.Context, tenantID int64) ([]Component, error) {
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) ([]Component, error) {
		rows, err := q.Query(ctx, `
			SELECT c.id, c.code, c.name, c.kind, c.calc, coalesce(c.percent_of, ''), c.rate, c.amount::bigint,
			       c.sort_order, c.is_system, c.active, c.applies_to_all,
			       (SELECT count(*) FROM employee_components ec WHERE ec.component_id = c.id)
			FROM payroll_components c
			ORDER BY c.kind, c.sort_order, c.id`)
		if err != nil {
			return nil, err
		}
		defer rows.Close()

		var out []Component
		for rows.Next() {
			var c Component
			if err := rows.Scan(&c.ID, &c.Code, &c.Name, &c.Kind, &c.Calc, &c.PercentOf, &c.Rate, &c.Amount,
				&c.SortOrder, &c.IsSystem, &c.Active, &c.AppliesToAll, &c.Assignments); err != nil {
				return nil, err
			}
			out = append(out, c)
		}
		return out, rows.Err()
	})
}

func (s *Store) SaveComponent(ctx context.Context, tenantID int64, actor ActorInfo, c Component) error {
	return s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		if c.ID == 0 {
			if err := q.QueryRow(ctx, `
				INSERT INTO payroll_components (tenant_id, code, name, kind, calc, percent_of, rate, amount, sort_order, active, applies_to_all)
				VALUES ($1, $2, $3, $4, $5, NULLIF($6, ''), $7, $8::numeric, $9, $10, $11)
				RETURNING id`,
				tenantID, c.Code, c.Name, c.Kind, c.Calc, c.PercentOf, c.Rate, c.Amount, c.SortOrder, c.Active, c.AppliesToAll).Scan(&c.ID); err != nil {
				return mapConflict(err)
			}
			return audit.Record(ctx, q, audit.Entry{
				TenantID: tenantID, ActorID: actor.ID, ActorName: actor.Name,
				Action: "payroll.component.create", EntityType: "payroll_component", EntityID: fmt.Sprint(c.ID),
				Summary: "Menambah komponen payroll " + c.Name, IP: actor.IP, UserAgent: actor.UserAgent,
			})
		}

		var isSystem bool
		if err := q.QueryRow(ctx, `SELECT is_system FROM payroll_components WHERE id = $1`, c.ID).Scan(&isSystem); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		if isSystem && c.Calc != CalcFixed {
			return ErrSystemRow
		}

		if _, err := q.Exec(ctx, `
			UPDATE payroll_components
			SET name = $2, kind = $3, calc = $4, percent_of = NULLIF($5, ''), rate = $6,
			    amount = $7::numeric, sort_order = $8, active = $9, applies_to_all = $10, updated_at = now()
			WHERE id = $1`,
			c.ID, c.Name, c.Kind, c.Calc, c.PercentOf, c.Rate, c.Amount, c.SortOrder, c.Active, c.AppliesToAll); err != nil {
			return mapConflict(err)
		}
		return audit.Record(ctx, q, audit.Entry{
			TenantID: tenantID, ActorID: actor.ID, ActorName: actor.Name,
			Action: "payroll.component.update", EntityType: "payroll_component", EntityID: fmt.Sprint(c.ID),
			Summary: "Memperbarui komponen payroll " + c.Name, After: c, IP: actor.IP, UserAgent: actor.UserAgent,
		})
	})
}

func (s *Store) DeleteComponent(ctx context.Context, tenantID, id int64, actor ActorInfo) error {
	return s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		var isSystem bool
		if err := q.QueryRow(ctx, `SELECT is_system FROM payroll_components WHERE id = $1`, id).Scan(&isSystem); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		if isSystem {
			return ErrSystemRow
		}
		if _, err := q.Exec(ctx, `DELETE FROM payroll_components WHERE id = $1`, id); err != nil {
			return err
		}
		return audit.Record(ctx, q, audit.Entry{
			TenantID: tenantID, ActorID: actor.ID, ActorName: actor.Name,
			Action: "payroll.component.delete", EntityType: "payroll_component", EntityID: fmt.Sprint(id),
			Summary: "Menghapus komponen payroll", IP: actor.IP, UserAgent: actor.UserAgent,
		})
	})
}

func (s *Store) ListAssignments(ctx context.Context, tenantID, componentID int64) ([]Assignment, error) {
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) ([]Assignment, error) {
		rows, err := q.Query(ctx, `
			SELECT ec.id, ec.component_id, ec.employee_id, e.employee_no, e.name,
			       ec.amount::bigint, ec.rate, ec.effective_from
			FROM employee_components ec
			JOIN employees e ON e.id = ec.employee_id
			WHERE ($1 = 0 OR ec.component_id = $1)
			ORDER BY e.name, ec.effective_from DESC`, componentID)
		if err != nil {
			return nil, err
		}
		defer rows.Close()

		var out []Assignment
		for rows.Next() {
			var a Assignment
			if err := rows.Scan(&a.ID, &a.ComponentID, &a.EmployeeID, &a.EmployeeNo, &a.EmployeeNm,
				&a.Amount, &a.Rate, &a.EffectiveFrom); err != nil {
				return nil, err
			}
			out = append(out, a)
		}
		return out, rows.Err()
	})
}

func (s *Store) SaveAssignment(ctx context.Context, tenantID int64, actor ActorInfo, a Assignment) error {
	return s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		if _, err := q.Exec(ctx, `
			INSERT INTO employee_components (tenant_id, employee_id, component_id, amount, rate, effective_from)
			VALUES ($1, $2, $3, $4::numeric, $5, $6::date)`,
			tenantID, a.EmployeeID, a.ComponentID, a.Amount, a.Rate, a.EffectiveFrom.Format("2006-01-02")); err != nil {
			return err
		}
		return audit.Record(ctx, q, audit.Entry{
			TenantID: tenantID, ActorID: actor.ID, ActorName: actor.Name,
			Action: "payroll.assignment.create", EntityType: "employee_component", EntityID: fmt.Sprint(a.EmployeeID),
			Summary: fmt.Sprintf("Menetapkan komponen payroll ke karyawan (komponen %d, nilai %d, rate %.2f)",
				a.ComponentID, a.Amount, a.Rate),
			IP: actor.IP, UserAgent: actor.UserAgent,
		})
	})
}

func (s *Store) DeleteAssignment(ctx context.Context, tenantID, id int64, actor ActorInfo) error {
	return s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		tag, err := q.Exec(ctx, `DELETE FROM employee_components WHERE id = $1`, id)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		return audit.Record(ctx, q, audit.Entry{
			TenantID: tenantID, ActorID: actor.ID, ActorName: actor.Name,
			Action: "payroll.assignment.delete", EntityType: "employee_component", EntityID: fmt.Sprint(id),
			Summary: "Menghapus penetapan komponen payroll", IP: actor.IP, UserAgent: actor.UserAgent,
		})
	})
}

// ---------------------------------------------------------------- runs

func (s *Store) ListRuns(ctx context.Context, tenantID int64, limit, offset int) ([]Run, error) {
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) ([]Run, error) {
		rows, err := q.Query(ctx, `
			SELECT id, period, status, coalesce(notes, ''), employee_count,
			       total_gross::bigint, total_deductions::bigint, total_net::bigint, created_at, finalized_at
			FROM payroll_runs ORDER BY period DESC
			LIMIT CASE WHEN $1 > 0 THEN $1 ELSE NULL END OFFSET $2`, limit, offset)
		if err != nil {
			return nil, err
		}
		defer rows.Close()

		var out []Run
		for rows.Next() {
			var r Run
			if err := rows.Scan(&r.ID, &r.Period, &r.Status, &r.Notes, &r.EmployeeCount,
				&r.TotalGross, &r.TotalDeductions, &r.TotalNet, &r.CreatedAt, &r.FinalizedAt); err != nil {
				return nil, err
			}
			out = append(out, r)
		}
		return out, rows.Err()
	})
}

func (s *Store) GetRun(ctx context.Context, tenantID int64, period string) (Run, error) {
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) (Run, error) {
		var run Run
		err := q.QueryRow(ctx, `
			SELECT r.id, r.period, r.status, coalesce(r.notes, ''), r.employee_count,
			       r.total_gross::bigint, r.total_deductions::bigint, r.total_net::bigint, r.created_at, r.finalized_at,
			       (SELECT count(*) FROM payroll_payments p WHERE p.run_id = r.id),
			       (SELECT coalesce(sum(p.amount), 0)::bigint FROM payroll_payments p WHERE p.run_id = r.id)
			FROM payroll_runs r WHERE r.period = $1`, period).
			Scan(&run.ID, &run.Period, &run.Status, &run.Notes, &run.EmployeeCount,
				&run.TotalGross, &run.TotalDeductions, &run.TotalNet, &run.CreatedAt, &run.FinalizedAt,
				&run.PaidCount, &run.PaidTotal)
		if errors.Is(err, pgx.ErrNoRows) {
			return Run{}, ErrNotFound
		}
		if err != nil {
			return Run{}, err
		}

		rows, err := q.Query(ctx, `
			SELECT id, employee_id, employee_no, employee_name, department, position,
			       base_salary::bigint, lines, gross::bigint, deductions::bigint, net::bigint, warnings
			FROM payroll_items WHERE run_id = $1 ORDER BY employee_name`, run.ID)
		if err != nil {
			return Run{}, err
		}
		defer rows.Close()

		for rows.Next() {
			var item Item
			var lines, warnings []byte
			if err := rows.Scan(&item.ID, &item.EmployeeID, &item.EmployeeNo, &item.EmployeeName, &item.Department,
				&item.Position, &item.BaseSalary, &lines, &item.Gross, &item.Deductions, &item.Net, &warnings); err != nil {
				return Run{}, err
			}
			_ = json.Unmarshal(lines, &item.Lines)
			_ = json.Unmarshal(warnings, &item.Warnings)
			run.Items = append(run.Items, item)
		}
		return run, rows.Err()
	})
}

// GenerateRun (re)computes every employee's lines for a period. Only drafts can
// be regenerated — a finalized run is immutable.
func (s *Store) GenerateRun(ctx context.Context, tenantID int64, actor ActorInfo, period string, rules Rules) (Run, error) {
	loc := jakarta()
	start, end, err := PeriodBounds(period, loc)
	if err != nil {
		return Run{}, err
	}

	err = s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		var status string
		if err := q.QueryRow(ctx, `SELECT status FROM payroll_runs WHERE period = $1`, period).Scan(&status); err == nil && status == "final" {
			return ErrAlreadyRun
		} else if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}

		employees, err := periodEmployees(ctx, q, start, end)
		if err != nil {
			return err
		}
		if len(employees) == 0 {
			return ErrNoEmployees
		}

		globalComponents, assignedByEmployee, err := componentInputs(ctx, q, start, end)
		if err != nil {
			return err
		}
		attendanceByEmployee, err := attendanceCounts(ctx, q, start, end)
		if err != nil {
			return err
		}
		installmentsByEmployee, err := dueInstallments(ctx, q, period)
		if err != nil {
			return err
		}
		// Bonuses are the only extra earning on a slip. A reimbursement is paid the day
		// it is approved and a commission is paid on the Fee page, so neither is pulled
		// into the run any more (client decision, 3 Oct 2026).
		bonusesByEmployee, err := bonusesForPeriod(ctx, q, period)
		if err != nil {
			return err
		}
		adjustmentsByEmployee, err := adjustments(ctx, q, period)
		if err != nil {
			return err
		}

		var runID int64
		if err := q.QueryRow(ctx, `
			INSERT INTO payroll_runs (tenant_id, period, status, created_by)
			VALUES ($1, $2, 'draft', $3)
			ON CONFLICT (tenant_id, period) DO UPDATE SET created_by = EXCLUDED.created_by
			RETURNING id`, tenantID, period, actor.ID).Scan(&runID); err != nil {
			return err
		}
		if _, err := q.Exec(ctx, `DELETE FROM payroll_items WHERE run_id = $1`, runID); err != nil {
			return err
		}

		var (
			count                          int
			totalGross, totalDed, totalNet int64
		)
		for _, emp := range employees {
			counts := attendanceByEmployee[emp.ID]
			input := Input{
				Employee: EmployeeInput{
					ID: emp.ID, Name: emp.Name, BaseSalary: emp.BaseSalary,
					JoinDate: emp.JoinDate, EndDate: emp.EndDate,
					HasBankAccount: emp.BankAccount != "",
					HasAttendance:  counts.total > 0,
				},
				Components:   mergeComponents(globalComponents, assignedByEmployee[emp.ID]),
				LateDays:     counts.late,
				AbsentDays:   counts.absent,
				Installments: installmentsByEmployee[emp.ID],
				Bonuses:      bonusesByEmployee[emp.ID],
				Adjustments:  adjustmentsByEmployee[emp.ID],
				Rules:        rules,
				PeriodStart:  start,
				PeriodEnd:    end,
			}
			result := Compute(input)

			linesJSON, _ := json.Marshal(result.Lines)
			warningsJSON, _ := json.Marshal(result.Warnings)
			if _, err := q.Exec(ctx, `
				INSERT INTO payroll_items (tenant_id, run_id, employee_id, employee_no, employee_name,
				                           department, position, base_salary, lines, gross, deductions, net, warnings)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8::numeric, $9, $10::numeric, $11::numeric, $12::numeric, $13)`,
				tenantID, runID, emp.ID, emp.EmployeeNo, emp.Name, emp.Department, emp.Position,
				emp.BaseSalary, linesJSON, result.Gross, result.Deductions, result.Net, warningsJSON); err != nil {
				return err
			}

			count++
			totalGross += result.Gross
			totalDed += result.Deductions
			totalNet += result.Net
		}

		if _, err := q.Exec(ctx, `
			UPDATE payroll_runs
			SET employee_count = $2, total_gross = $3::numeric, total_deductions = $4::numeric,
			    total_net = $5::numeric
			WHERE id = $1`, runID, count, totalGross, totalDed, totalNet); err != nil {
			return err
		}

		return audit.Record(ctx, q, audit.Entry{
			TenantID: tenantID, ActorID: actor.ID, ActorName: actor.Name,
			Action: "payroll.generate", EntityType: "payroll_run", EntityID: period,
			Summary: fmt.Sprintf("Menghitung payroll %s untuk %d karyawan (netto %s)", period, count, rupiah(totalNet)),
			After:   map[string]any{"period": period, "employees": count, "gross": totalGross, "deductions": totalDed, "net": totalNet},
			IP:      actor.IP, UserAgent: actor.UserAgent,
		})
	})
	if err != nil {
		return Run{}, err
	}
	return s.GetRun(ctx, tenantID, period)
}

// FinalizeRun locks the run and applies its effects: kasbon installments are
// marked deducted, claims reimbursed and freelance fees paid.
func (s *Store) FinalizeRun(ctx context.Context, tenantID int64, actor ActorInfo, period string) (Run, error) {
	err := s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		var (
			runID  int64
			status string
		)
		if err := q.QueryRow(ctx, `SELECT id, status FROM payroll_runs WHERE period = $1 FOR UPDATE`, period).
			Scan(&runID, &status); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		if status == "final" {
			return ErrAlreadyRun
		}

		// Kasbon installments due this period.
		if _, err := q.Exec(ctx, `
			UPDATE kasbon_installments SET status = 'deducted'
			WHERE period = $1 AND status = 'scheduled'`, period); err != nil {
			return err
		}
		if _, err := q.Exec(ctx, `
			UPDATE kasbons k
			SET remaining_amount = GREATEST(0, k.remaining_amount - agg.total),
			    status = CASE WHEN GREATEST(0, k.remaining_amount - agg.total) = 0 THEN 'settled' ELSE k.status END,
			    updated_at = now()
			FROM (
				SELECT kasbon_id, sum(amount) AS total
				FROM kasbon_installments
				WHERE period = $1 AND status = 'deducted'
				GROUP BY kasbon_id
			) agg
			WHERE k.id = agg.kasbon_id`, period); err != nil {
			return err
		}

		// The bonuses printed on this run are done: marking them here is what stops one
		// from appearing on two payslips. Claims and commissions are not part of
		// payroll any more, so closing a run no longer touches them.
		if _, err := q.Exec(ctx, `
			UPDATE bonuses SET status = 'paid', updated_at = now()
			WHERE period = $1 AND status = 'scheduled'`, period); err != nil {
			return err
		}

		if _, err := q.Exec(ctx, `
			UPDATE payroll_runs SET status = 'final', finalized_at = now(), finalized_by = $2
			WHERE id = $1`, runID, actor.ID); err != nil {
			return err
		}
		if _, err := q.Exec(ctx, `
			INSERT INTO payroll_periods (tenant_id, period, status, finalized_at, finalized_by)
			VALUES ($1, $2, 'final', now(), $3)
			ON CONFLICT (tenant_id, period) DO UPDATE
			SET status = 'final', finalized_at = now(), finalized_by = EXCLUDED.finalized_by`,
			tenantID, period, actor.ID); err != nil {
			return err
		}

		return audit.Record(ctx, q, audit.Entry{
			TenantID: tenantID, ActorID: actor.ID, ActorName: actor.Name,
			Action: "payroll.finalize", EntityType: "payroll_run", EntityID: period,
			Summary: "Menutup payroll " + period + " (angsuran kasbon & klaim ditandai lunas)",
			IP:      actor.IP, UserAgent: actor.UserAgent,
		})
	})
	if err != nil {
		return Run{}, err
	}
	return s.GetRun(ctx, tenantID, period)
}

func (s *Store) AddAdjustment(ctx context.Context, tenantID int64, actor ActorInfo, period string, a Adjustment) error {
	return s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		var runID int64
		var status string
		if err := q.QueryRow(ctx, `SELECT id, status FROM payroll_runs WHERE period = $1`, period).Scan(&runID, &status); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		if status == "final" {
			return ErrAlreadyRun
		}
		if _, err := q.Exec(ctx, `
			INSERT INTO payroll_adjustments (tenant_id, run_id, employee_id, label, kind, amount, note, created_by)
			VALUES ($1, $2, $3, $4, $5, $6::numeric, NULLIF($7, ''), $8)`,
			tenantID, runID, a.EmployeeID, a.Label, a.Kind, a.Amount, a.Note, actor.ID); err != nil {
			return err
		}
		return audit.Record(ctx, q, audit.Entry{
			TenantID: tenantID, ActorID: actor.ID, ActorName: actor.Name,
			Action: "payroll.adjustment", EntityType: "payroll_run", EntityID: period,
			Summary: fmt.Sprintf("Menambah %s manual: %s %s", map[string]string{"earning": "penerimaan", "deduction": "potongan"}[a.Kind], a.Label, rupiah(a.Amount)),
			IP:      actor.IP, UserAgent: actor.UserAgent,
		})
	})
}

func (s *Store) DeleteAdjustment(ctx context.Context, tenantID, id int64, actor ActorInfo) error {
	return s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		tag, err := q.Exec(ctx, `DELETE FROM payroll_adjustments WHERE id = $1`, id)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		return nil
	})
}

func (s *Store) ListAdjustments(ctx context.Context, tenantID int64, period string) ([]Adjustment, error) {
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) ([]Adjustment, error) {
		rows, err := q.Query(ctx, `
			SELECT a.id, a.employee_id, e.name, a.label, a.kind, a.amount::bigint, coalesce(a.note, '')
			FROM payroll_adjustments a
			JOIN payroll_runs r ON r.id = a.run_id
			JOIN employees e ON e.id = a.employee_id
			WHERE r.period = $1
			ORDER BY e.name, a.id`, period)
		if err != nil {
			return nil, err
		}
		defer rows.Close()

		var out []Adjustment
		for rows.Next() {
			var a Adjustment
			if err := rows.Scan(&a.ID, &a.EmployeeID, &a.EmployeeNm, &a.Label, &a.Kind, &a.Amount, &a.Note); err != nil {
				return nil, err
			}
			out = append(out, a)
		}
		return out, rows.Err()
	})
}

// ---------------------------------------------------------------- payslips

func (s *Store) GetItem(ctx context.Context, tenantID, itemID int64) (Item, error) {
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) (Item, error) {
		var item Item
		var lines, warnings []byte
		err := q.QueryRow(ctx, `
			SELECT id, employee_id, employee_no, employee_name, department, position,
			       base_salary::bigint, lines, gross::bigint, deductions::bigint, net::bigint, warnings
			FROM payroll_items WHERE id = $1`, itemID).
			Scan(&item.ID, &item.EmployeeID, &item.EmployeeNo, &item.EmployeeName, &item.Department,
				&item.Position, &item.BaseSalary, &lines, &item.Gross, &item.Deductions, &item.Net, &warnings)
		if errors.Is(err, pgx.ErrNoRows) {
			return Item{}, ErrNotFound
		}
		if err != nil {
			return Item{}, err
		}
		_ = json.Unmarshal(lines, &item.Lines)
		_ = json.Unmarshal(warnings, &item.Warnings)
		return item, nil
	})
}

type Payslip struct {
	Item     Item
	Period   string
	Company  string
	PaidOn   *time.Time
	PaidMeth string
	PaidRef  string
	PaidFund string
}

// IsPaid reports whether the payslip has a recorded payment.
func (p Payslip) IsPaid() bool { return p.PaidOn != nil }

// ListPayslips returns the employee's own payslips (self-service).
// CountRuns mirrors ListRuns.
func (s *Store) CountRuns(ctx context.Context, tenantID int64) (int, error) {
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) (int, error) {
		var total int
		err := q.QueryRow(ctx, `SELECT count(*) FROM payroll_runs`).Scan(&total)
		return total, err
	})
}

// CountPayslips mirrors ListPayslips.
func (s *Store) CountPayslips(ctx context.Context, tenantID, employeeID int64) (int, error) {
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) (int, error) {
		var total int
		err := q.QueryRow(ctx, `
			SELECT count(*) FROM payroll_items i
			JOIN payroll_runs r ON r.id = i.run_id
			WHERE i.employee_id = $1 AND r.status = 'final'`, employeeID).Scan(&total)
		return total, err
	})
}

func (s *Store) ListPayslips(ctx context.Context, tenantID, employeeID int64, limit, offset int) ([]Payslip, error) {
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) ([]Payslip, error) {
		rows, err := q.Query(ctx, `
			SELECT i.id, i.employee_id, i.employee_no, i.employee_name, i.department, i.position,
			       i.base_salary::bigint, i.lines, i.gross::bigint, i.deductions::bigint, i.net::bigint,
			       i.warnings, r.period, p.paid_on, coalesce(p.method, ''), coalesce(p.reference, ''),
			       coalesce(p.funding_source, '')
			FROM payroll_items i
			JOIN payroll_runs r ON r.id = i.run_id
			LEFT JOIN payroll_payments p ON p.run_id = i.run_id AND p.employee_id = i.employee_id
			WHERE i.employee_id = $1 AND r.status = 'final'
			ORDER BY r.period DESC
			LIMIT CASE WHEN $2 > 0 THEN $2 ELSE NULL END OFFSET $3`, employeeID, limit, offset)
		if err != nil {
			return nil, err
		}
		defer rows.Close()

		var out []Payslip
		for rows.Next() {
			var slip Payslip
			var lines, warnings []byte
			if err := rows.Scan(&slip.Item.ID, &slip.Item.EmployeeID, &slip.Item.EmployeeNo, &slip.Item.EmployeeName,
				&slip.Item.Department, &slip.Item.Position, &slip.Item.BaseSalary, &lines,
				&slip.Item.Gross, &slip.Item.Deductions, &slip.Item.Net, &warnings, &slip.Period,
				&slip.PaidOn, &slip.PaidMeth, &slip.PaidRef, &slip.PaidFund); err != nil {
				return nil, err
			}
			_ = json.Unmarshal(lines, &slip.Item.Lines)
			_ = json.Unmarshal(warnings, &slip.Item.Warnings)
			out = append(out, slip)
		}
		return out, rows.Err()
	})
}

// PeriodOf reports which run a payroll item belongs to (payslip authorisation).
func (s *Store) PeriodOf(ctx context.Context, tenantID, itemID int64) (string, error) {
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) (string, error) {
		var period string
		err := q.QueryRow(ctx, `
			SELECT r.period FROM payroll_items i JOIN payroll_runs r ON r.id = i.run_id WHERE i.id = $1`, itemID).Scan(&period)
		if errors.Is(err, pgx.ErrNoRows) {
			return "", ErrNotFound
		}
		return period, err
	})
}

// ---------------------------------------------------------------- data sources

type employeeRow struct {
	ID          int64
	EmployeeNo  string
	Name        string
	Department  string
	Position    string
	BaseSalary  int64
	JoinDate    time.Time
	EndDate     *time.Time
	BankAccount string
}

func periodEmployees(ctx context.Context, q db.Querier, start, end time.Time) ([]employeeRow, error) {
	rows, err := q.Query(ctx, `
		SELECT e.id, e.employee_no, e.name, coalesce(d.name, ''), coalesce(p.name, ''),
		       e.base_salary::bigint, e.join_date, e.end_date, coalesce(e.bank_account, '')
		FROM employees e
		LEFT JOIN departments d ON d.id = e.department_id
		LEFT JOIN positions p ON p.id = e.position_id
		WHERE e.deleted_at IS NULL
		  AND (e.status <> 'resigned' OR (e.end_date IS NOT NULL AND e.end_date >= $1::date))
		  AND e.join_date <= $2::date
		ORDER BY e.name`, start.Format("2006-01-02"), end.Format("2006-01-02"))
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []employeeRow
	for rows.Next() {
		var e employeeRow
		if err := rows.Scan(&e.ID, &e.EmployeeNo, &e.Name, &e.Department, &e.Position,
			&e.BaseSalary, &e.JoinDate, &e.EndDate, &e.BankAccount); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// componentInputs resolves the company-wide components and each employee's
// explicit assignments. Company-wide ones are merged in per employee, with an
// explicit assignment for the same component taking precedence.
func componentInputs(ctx context.Context, q db.Querier, start, end time.Time) ([]ComponentInput, map[int64][]ComponentInput, error) {
	globals, err := globalComponents(ctx, q)
	if err != nil {
		return nil, nil, err
	}
	perEmployee, err := assignedComponents(ctx, q, start, end)
	if err != nil {
		return nil, nil, err
	}
	return globals, perEmployee, nil
}

// mergeComponents appends the company-wide components an employee has no
// explicit assignment for.
func mergeComponents(globals, assigned []ComponentInput) []ComponentInput {
	out := make([]ComponentInput, 0, len(globals)+len(assigned))
	out = append(out, assigned...)

	overridden := map[int64]bool{}
	for _, c := range assigned {
		overridden[c.ComponentID] = true
	}
	for _, g := range globals {
		if g.ComponentID != 0 && overridden[g.ComponentID] {
			continue
		}
		out = append(out, g)
	}
	return out
}

func globalComponents(ctx context.Context, q db.Querier) ([]ComponentInput, error) {
	rows, err := q.Query(ctx, `
		SELECT id, code, name, kind, calc, coalesce(percent_of, ''), sort_order, amount::bigint, rate
		FROM payroll_components
		WHERE active AND applies_to_all
		ORDER BY sort_order, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []ComponentInput
	for rows.Next() {
		var c ComponentInput
		if err := rows.Scan(&c.ComponentID, &c.Code, &c.Name, &c.Kind, &c.Calc, &c.PercentOf, &c.SortOrder,
			&c.Amount, &c.Rate); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func assignedComponents(ctx context.Context, q db.Querier, start, end time.Time) (map[int64][]ComponentInput, error) {
	rows, err := q.Query(ctx, `
		SELECT DISTINCT ON (ec.employee_id, c.id)
		       ec.employee_id, c.id, c.code, c.name, c.kind, c.calc, coalesce(c.percent_of, ''), c.sort_order,
		       ec.amount::bigint, ec.rate, c.amount::bigint, c.rate
		FROM employee_components ec
		JOIN payroll_components c ON c.id = ec.component_id
		WHERE c.active
		  AND ec.effective_from <= $2::date
		  AND (ec.effective_to IS NULL OR ec.effective_to >= $1::date)
		ORDER BY ec.employee_id, c.id, ec.effective_from DESC, ec.id DESC`,
		start.Format("2006-01-02"), end.Format("2006-01-02"))
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := map[int64][]ComponentInput{}
	for rows.Next() {
		var (
			employeeID                    int64
			c                             ComponentInput
			assignmentAmount              int64
			assignmentRate, componentRate float64
		)
		if err := rows.Scan(&employeeID, &c.ComponentID, &c.Code, &c.Name, &c.Kind, &c.Calc, &c.PercentOf, &c.SortOrder,
			&assignmentAmount, &assignmentRate, &c.Amount, &componentRate); err != nil {
			return nil, err
		}
		// The assignment overrides the component default when it sets a value.
		if assignmentAmount > 0 {
			c.Amount = assignmentAmount
		}
		if assignmentRate > 0 {
			c.Rate = assignmentRate
		} else {
			c.Rate = componentRate
		}
		out[employeeID] = append(out[employeeID], c)
	}
	return out, rows.Err()
}

type attendanceCount struct {
	late, absent, total int
}

func attendanceCounts(ctx context.Context, q db.Querier, start, end time.Time) (map[int64]attendanceCount, error) {
	rows, err := q.Query(ctx, `
		SELECT employee_id,
		       count(*) FILTER (WHERE status = 'late')::int,
		       count(*) FILTER (WHERE status = 'absent')::int,
		       count(*)::int
		FROM attendance
		WHERE work_date BETWEEN $1::date AND $2::date
		GROUP BY employee_id`, start.Format("2006-01-02"), end.Format("2006-01-02"))
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := map[int64]attendanceCount{}
	for rows.Next() {
		var (
			employeeID int64
			c          attendanceCount
		)
		if err := rows.Scan(&employeeID, &c.late, &c.absent, &c.total); err != nil {
			return nil, err
		}
		out[employeeID] = c
	}
	return out, rows.Err()
}

func dueInstallments(ctx context.Context, q db.Querier, period string) (map[int64][]InstallmentInput, error) {
	rows, err := q.Query(ctx, `
		SELECT employee_id, kasbon_id, period, amount::bigint
		FROM kasbon_installments
		WHERE period = $1 AND status = 'scheduled'
		ORDER BY kasbon_id`, period)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := map[int64][]InstallmentInput{}
	for rows.Next() {
		var (
			employeeID int64
			inst       InstallmentInput
		)
		if err := rows.Scan(&employeeID, &inst.KasbonID, &inst.Period, &inst.Amount); err != nil {
			return nil, err
		}
		out[employeeID] = append(out[employeeID], inst)
	}
	return out, rows.Err()
}

func bonusesForPeriod(ctx context.Context, q db.Querier, period string) (map[int64][]BonusInput, error) {
	rows, err := q.Query(ctx, `
		SELECT employee_id, kind, label, amount::bigint
		FROM bonuses
		WHERE period = $1 AND status = 'scheduled'
		ORDER BY id`, period)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := map[int64][]BonusInput{}
	for rows.Next() {
		var (
			employeeID int64
			b          BonusInput
		)
		if err := rows.Scan(&employeeID, &b.Kind, &b.Label, &b.Amount); err != nil {
			return nil, err
		}
		out[employeeID] = append(out[employeeID], b)
	}
	return out, rows.Err()
}

func adjustments(ctx context.Context, q db.Querier, period string) (map[int64][]AdjustmentInput, error) {
	rows, err := q.Query(ctx, `
		SELECT a.employee_id, a.label, a.kind, a.amount::bigint, coalesce(a.note, '')
		FROM payroll_adjustments a
		JOIN payroll_runs r ON r.id = a.run_id
		WHERE r.period = $1
		ORDER BY a.id`, period)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := map[int64][]AdjustmentInput{}
	for rows.Next() {
		var (
			employeeID int64
			a          AdjustmentInput
		)
		if err := rows.Scan(&employeeID, &a.Label, &a.Kind, &a.Amount, &a.Note); err != nil {
			return nil, err
		}
		out[employeeID] = append(out[employeeID], a)
	}
	return out, rows.Err()
}

func jakarta() *time.Location {
	loc, err := time.LoadLocation("Asia/Jakarta")
	if err != nil {
		return time.FixedZone("WIB", 7*3600)
	}
	return loc
}

func mapConflict(err error) error {
	var pgErr interface{ SQLState() string }
	if errors.As(err, &pgErr) && pgErr.SQLState() == "23505" {
		return ErrConflict
	}
	return err
}
