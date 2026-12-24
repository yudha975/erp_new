package payroll

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"axerp/internal/platform/audit"
	"axerp/internal/platform/db"
)

// Payment records that a payslip was actually paid, and — critically — which
// wallet the money left. Owner-funded salaries never touch operational petty
// cash, and vice versa (plan decision: payroll hits Keuangan Owner).
type Payment struct {
	ID            int64
	EmployeeID    int64
	EmployeeNo    string
	EmployeeNm    string
	Amount        int64
	PaidOn        time.Time
	Method        string
	FundingSource string
	Reference     string
	Note          string
	ProofID       *int64
	RecordedBy    string
	CreatedAt     time.Time
}

type PaymentInput struct {
	EmployeeID    int64
	Amount        int64 // 0 = use the item's net pay
	PaidOn        time.Time
	Method        string
	FundingSource string
	Reference     string
	Note          string
	ProofID       *int64
}

// RecordPayment stores or updates one employee's payment for a period.
func (s *Store) RecordPayment(ctx context.Context, tenantID int64, actor ActorInfo, period string, in PaymentInput) error {
	return s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		runID, status, err := runForPeriod(ctx, q, period)
		if err != nil {
			return err
		}
		if status != "final" {
			return fmt.Errorf("%w: payroll harus ditutup sebelum pembayaran dicatat", ErrNotFinal)
		}

		amount := in.Amount
		if amount <= 0 {
			if err := q.QueryRow(ctx, `
				SELECT net::bigint FROM payroll_items WHERE run_id = $1 AND employee_id = $2`,
				runID, in.EmployeeID).Scan(&amount); err != nil {
				if errors.Is(err, pgx.ErrNoRows) {
					return ErrNotFound
				}
				return err
			}
		}

		var paymentID int64
		if err := q.QueryRow(ctx, `
			INSERT INTO payroll_payments (tenant_id, run_id, employee_id, amount, paid_on, method,
			                              funding_source, reference, proof_id, note, recorded_by)
			VALUES ($1, $2, $3, $4::numeric, $5::date, $6, $7, NULLIF($8, ''), $9, NULLIF($10, ''), $11)
			ON CONFLICT (run_id, employee_id) DO UPDATE
			SET amount = EXCLUDED.amount, paid_on = EXCLUDED.paid_on, method = EXCLUDED.method,
			    funding_source = EXCLUDED.funding_source, reference = EXCLUDED.reference,
			    proof_id = EXCLUDED.proof_id, note = EXCLUDED.note, recorded_by = EXCLUDED.recorded_by
			RETURNING id`,
			tenantID, runID, in.EmployeeID, amount, in.PaidOn.Format("2006-01-02"), in.Method,
			in.FundingSource, in.Reference, in.ProofID, in.Note, actor.ID).Scan(&paymentID); err != nil {
			return err
		}

		// The expense lands in the book the money came from (owner wallet by
		// default, operational cash when funded from there).
		if s.Ledger != nil {
			var employeeName string
			if err := q.QueryRow(ctx, `SELECT name FROM employees WHERE id = $1`, in.EmployeeID).
				Scan(&employeeName); err != nil {
				return err
			}
			if err := s.Ledger.PostPayrollPaymentInTx(ctx, q, tenantID, paymentID, amount, in.PaidOn,
				in.FundingSource, employeeName, in.Reference, ledgerActor(actor)); err != nil {
				return err
			}
		}

		return audit.Record(ctx, q, audit.Entry{
			TenantID: tenantID, ActorID: actor.ID, ActorName: actor.Name,
			Action: "payroll.payment", EntityType: "payroll_run", EntityID: period,
			Summary: fmt.Sprintf("Mencatat pembayaran gaji karyawan %d sebesar %s (%s, sumber dana %s)",
				in.EmployeeID, rupiah(amount), methodLabel(in.Method), fundingLabel(in.FundingSource)),
			After: map[string]any{
				"employee_id": in.EmployeeID, "amount": amount, "paid_on": in.PaidOn.Format("2006-01-02"),
				"method": in.Method, "funding_source": in.FundingSource, "reference": in.Reference,
			},
			IP: actor.IP, UserAgent: actor.UserAgent,
		})
	})
}

// RecordAllPayments marks every still-unpaid payslip of the period as paid — the
// normal case when one bank batch covers the whole payroll.
func (s *Store) RecordAllPayments(ctx context.Context, tenantID int64, actor ActorInfo, period string, in PaymentInput) (int, error) {
	count := 0
	err := s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		runID, status, err := runForPeriod(ctx, q, period)
		if err != nil {
			return err
		}
		if status != "final" {
			return fmt.Errorf("%w: payroll harus ditutup sebelum pembayaran dicatat", ErrNotFinal)
		}

		rows, err := q.Query(ctx, `
			SELECT i.employee_id FROM payroll_items i
			WHERE i.run_id = $1 AND i.net > 0
			  AND NOT EXISTS (SELECT 1 FROM payroll_payments p WHERE p.run_id = i.run_id AND p.employee_id = i.employee_id)`,
			runID)
		if err != nil {
			return err
		}
		defer rows.Close()

		var employeeIDs []int64
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err != nil {
				return err
			}
			employeeIDs = append(employeeIDs, id)
		}
		if err := rows.Err(); err != nil {
			return err
		}

		for _, employeeID := range employeeIDs {
			var (
				amount       int64
				employeeName string
			)
			if err := q.QueryRow(ctx, `
				SELECT i.net::bigint, e.name FROM payroll_items i
				JOIN employees e ON e.id = i.employee_id
				WHERE i.run_id = $1 AND i.employee_id = $2`,
				runID, employeeID).Scan(&amount, &employeeName); err != nil {
				return err
			}

			// ErrNoRows here means the period was already paid for this employee,
			// so the ledger entry exists too and must not be booked twice.
			var paymentID int64
			err := q.QueryRow(ctx, `
				INSERT INTO payroll_payments (tenant_id, run_id, employee_id, amount, paid_on, method,
				                              funding_source, reference, note, recorded_by)
				VALUES ($1, $2, $3, $4::numeric, $5::date, $6, $7, NULLIF($8, ''), NULLIF($9, ''), $10)
				ON CONFLICT (run_id, employee_id) DO NOTHING
				RETURNING id`,
				tenantID, runID, employeeID, amount, in.PaidOn.Format("2006-01-02"), in.Method,
				in.FundingSource, in.Reference, in.Note, actor.ID).Scan(&paymentID)
			if errors.Is(err, pgx.ErrNoRows) {
				continue
			}
			if err != nil {
				return err
			}

			if s.Ledger != nil {
				if err := s.Ledger.PostPayrollPaymentInTx(ctx, q, tenantID, paymentID, amount, in.PaidOn,
					in.FundingSource, employeeName, in.Reference, ledgerActor(actor)); err != nil {
					return err
				}
			}
			count++
		}

		if count == 0 {
			return nil
		}
		return audit.Record(ctx, q, audit.Entry{
			TenantID: tenantID, ActorID: actor.ID, ActorName: actor.Name,
			Action: "payroll.payment.bulk", EntityType: "payroll_run", EntityID: period,
			Summary: fmt.Sprintf("Menandai %d pembayaran gaji lunas (%s, sumber dana %s)",
				count, methodLabel(in.Method), fundingLabel(in.FundingSource)),
			IP: actor.IP, UserAgent: actor.UserAgent,
		})
	})
	return count, err
}

// DeletePayment reverses a payment record (wrong date, wrong amount, bounce).
func (s *Store) DeletePayment(ctx context.Context, tenantID, id int64, actor ActorInfo) error {
	return s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		var (
			period     string
			employeeNo string
			amount     int64
		)
		if err := q.QueryRow(ctx, `
			SELECT r.period, e.employee_no, p.amount::bigint
			FROM payroll_payments p
			JOIN payroll_runs r ON r.id = p.run_id
			JOIN employees e ON e.id = p.employee_id
			WHERE p.id = $1`, id).Scan(&period, &employeeNo, &amount); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}

		if s.Ledger != nil {
			if err := s.Ledger.VoidPayrollPaymentInTx(ctx, q, tenantID, id,
				"Catatan pembayaran gaji dibatalkan"); err != nil {
				return err
			}
		}
		if _, err := q.Exec(ctx, `DELETE FROM payroll_payments WHERE id = $1`, id); err != nil {
			return err
		}
		return audit.Record(ctx, q, audit.Entry{
			TenantID: tenantID, ActorID: actor.ID, ActorName: actor.Name,
			Action: "payroll.payment.delete", EntityType: "payroll_run", EntityID: period,
			Summary: fmt.Sprintf("Membatalkan catatan pembayaran %s sebesar %s", employeeNo, rupiah(amount)),
			IP:      actor.IP, UserAgent: actor.UserAgent,
		})
	})
}

func (s *Store) ListPayments(ctx context.Context, tenantID int64, period string) ([]Payment, error) {
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) ([]Payment, error) {
		rows, err := q.Query(ctx, `
			SELECT p.id, p.employee_id, e.employee_no, e.name, p.amount::bigint, p.paid_on, p.method,
			       p.funding_source, coalesce(p.reference, ''), coalesce(p.note, ''), p.proof_id,
			       coalesce(u.name, 'Sistem'), p.created_at
			FROM payroll_payments p
			JOIN payroll_runs r ON r.id = p.run_id
			JOIN employees e ON e.id = p.employee_id
			LEFT JOIN users u ON u.id = p.recorded_by
			WHERE r.period = $1
			ORDER BY p.paid_on DESC, e.name`, period)
		if err != nil {
			return nil, err
		}
		defer rows.Close()

		var out []Payment
		for rows.Next() {
			var p Payment
			if err := rows.Scan(&p.ID, &p.EmployeeID, &p.EmployeeNo, &p.EmployeeNm, &p.Amount, &p.PaidOn,
				&p.Method, &p.FundingSource, &p.Reference, &p.Note, &p.ProofID, &p.RecordedBy, &p.CreatedAt); err != nil {
				return nil, err
			}
			out = append(out, p)
		}
		return out, rows.Err()
	})
}

// PaymentForItem finds the payment of the payslip's employee in the same run.
func (s *Store) PaymentForItem(ctx context.Context, tenantID, itemID int64) (Payment, bool, error) {
	var (
		payment Payment
		found   bool
	)
	err := s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		var p Payment
		err := q.QueryRow(ctx, `
			SELECT p.id, p.employee_id, e.employee_no, e.name, p.amount::bigint, p.paid_on, p.method,
			       p.funding_source, coalesce(p.reference, ''), coalesce(p.note, ''), p.proof_id,
			       coalesce(u.name, 'Sistem'), p.created_at
			FROM payroll_items i
			JOIN payroll_payments p ON p.run_id = i.run_id AND p.employee_id = i.employee_id
			JOIN employees e ON e.id = p.employee_id
			LEFT JOIN users u ON u.id = p.recorded_by
			WHERE i.id = $1`, itemID).
			Scan(&p.ID, &p.EmployeeID, &p.EmployeeNo, &p.EmployeeNm, &p.Amount, &p.PaidOn, &p.Method,
				&p.FundingSource, &p.Reference, &p.Note, &p.ProofID, &p.RecordedBy, &p.CreatedAt)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		payment, found = p, true
		return nil
	})
	return payment, found, err
}

// BankExportRow is one line of the mass-transfer file handed to the bank.
type BankExportRow struct {
	EmployeeNo  string
	Name        string
	BankAccount string
	Amount      int64
	Remark      string
}

// BankExportRows lists unpaid payslips ready to be transferred.
func (s *Store) BankExportRows(ctx context.Context, tenantID int64, period string) ([]BankExportRow, error) {
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) ([]BankExportRow, error) {
		rows, err := q.Query(ctx, `
			SELECT i.employee_no, i.employee_name, coalesce(e.bank_account, ''), i.net::bigint
			FROM payroll_items i
			JOIN payroll_runs r ON r.id = i.run_id
			JOIN employees e ON e.id = i.employee_id
			WHERE r.period = $1 AND i.net > 0
			ORDER BY i.employee_name`, period)
		if err != nil {
			return nil, err
		}
		defer rows.Close()

		var out []BankExportRow
		for rows.Next() {
			var row BankExportRow
			if err := rows.Scan(&row.EmployeeNo, &row.Name, &row.BankAccount, &row.Amount); err != nil {
				return nil, err
			}
			row.Remark = "Gaji " + periodLabel(period) + " " + row.EmployeeNo
			out = append(out, row)
		}
		return out, rows.Err()
	})
}

// ---------------------------------------------------------------- helpers

var ErrNotFinal = errors.New("payroll: run is not finalized")

func runForPeriod(ctx context.Context, q db.Querier, period string) (int64, string, error) {
	var (
		runID  int64
		status string
	)
	if err := q.QueryRow(ctx, `SELECT id, status FROM payroll_runs WHERE period = $1`, period).Scan(&runID, &status); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return 0, "", ErrNotFound
		}
		return 0, "", err
	}
	return runID, status, nil
}

func methodLabel(method string) string {
	switch method {
	case "cash":
		return "tunai"
	case "other":
		return "lainnya"
	default:
		return "transfer"
	}
}

func fundingLabel(source string) string {
	if source == "operational" {
		return "kas operasional"
	}
	return "keuangan owner"
}

// MethodLabel and FundingLabel expose the labels to the UI.
func MethodLabel(method string) string  { return methodLabel(method) }
func FundingLabel(source string) string { return fundingLabel(source) }

func periodLabel(period string) string {
	months := map[string]string{
		"01": "Januari", "02": "Februari", "03": "Maret", "04": "April", "05": "Mei", "06": "Juni",
		"07": "Juli", "08": "Agustus", "09": "September", "10": "Oktober", "11": "November", "12": "Desember",
	}
	if len(period) != 7 {
		return period
	}
	month, ok := months[period[5:]]
	if !ok {
		return period
	}
	return month + " " + period[:4]
}
