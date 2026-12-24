package payroll

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"axerp/internal/platform/audit"
	"axerp/internal/platform/db"
)

var (
	ErrBonusBadAmount = errors.New("payroll: nominal bonus tidak valid")
	ErrBonusNotFound  = errors.New("payroll: bonus tidak ditemukan")
	ErrBonusClosed    = errors.New("payroll: payroll periode ini sudah ditutup")
	ErrBonusPaid      = errors.New("payroll: bonus ini sudah dibayarkan")
)

// BonusKinds are the grants the page offers. The amount is always typed by the owner:
// there is no rate or formula, which is a client decision (3 Oct 2026).
var BonusKinds = map[string]string{
	"thr":    "THR",
	"annual": "Bonus Tahunan",
	"ad_hoc": "Bonus Insidental",
	"other":  "Lain-lain",
}

// BonusKindLabel is the display name of a kind.
func BonusKindLabel(kind string) string {
	if label, ok := BonusKinds[kind]; ok {
		return label
	}
	return kind
}

// Bonus is one grant, waiting to become a payslip line.
type Bonus struct {
	ID         int64
	EmployeeID int64
	EmployeeNo string
	Employee   string
	Department string
	Kind       string
	Label      string
	Period     string
	Amount     int64
	Note       string
	Status     string
	CreatedBy  string
}

// GrantBonus records one bonus for each named employee. A batch shares a label, kind and
// period but every person gets their own row, so cancelling or tracing one of them never
// touches the others.
func (s *Store) GrantBonus(ctx context.Context, tenantID int64, employeeIDs []int64,
	kind, label, period, note string, amount int64, actor ActorInfo) (int, error) {
	if amount <= 0 || len(employeeIDs) == 0 || period == "" {
		return 0, ErrBonusBadAmount
	}
	if BonusKindLabel(kind) == kind && kind != "" {
		// unknown kind falls through to the label; only an empty one is rejected
	}
	if label == "" {
		label = BonusKindLabel(kind) + " " + period
	}

	granted := 0
	err := s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		// A closed run must not receive a bonus: its payslips are already issued.
		var status string
		err := q.QueryRow(ctx, `SELECT status FROM payroll_runs WHERE period = $1`, period).Scan(&status)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			// No run yet — the bonus waits for the run to be generated.
		case err != nil:
			return err
		case status == "final":
			return ErrBonusClosed
		}

		for _, employeeID := range employeeIDs {
			if _, err := q.Exec(ctx, `
				INSERT INTO bonuses (tenant_id, employee_id, kind, label, period, amount, note, created_by)
				VALUES ($1, $2, $3, $4, $5, $6::numeric, NULLIF($7, ''), $8)`,
				tenantID, employeeID, kind, label, period, amount, note, actor.ID); err != nil {
				return err
			}
			granted++
		}

		return audit.Record(ctx, q, audit.Entry{
			TenantID: tenantID, ActorID: actor.ID, ActorName: actor.Name,
			Action: "payroll.bonus.grant", EntityType: "payroll_period", EntityID: period,
			Summary: fmt.Sprintf("Memberi %s %s kepada %d karyawan", label, rupiah(amount), granted),
			After: map[string]any{
				"amount": amount, "kind": kind, "period": period, "employees": granted,
			},
			IP: actor.IP, UserAgent: actor.UserAgent,
		})
	})
	return granted, err
}

// ListBonuses returns the grants for a period (or every period when empty) and, when
// employeeID is set, only that person's — which is what the self-service view uses.
func (s *Store) ListBonuses(ctx context.Context, tenantID int64, period string, employeeID int64) ([]Bonus, error) {
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) ([]Bonus, error) {
		rows, err := q.Query(ctx, `
			SELECT b.id, b.employee_id, e.employee_no, e.name, coalesce(d.name, ''),
			       b.kind, b.label, b.period, b.amount::bigint, coalesce(b.note, ''),
			       b.status, coalesce(u.name, 'Sistem')
			FROM bonuses b
			JOIN employees e ON e.id = b.employee_id
			LEFT JOIN departments d ON d.id = e.department_id
			LEFT JOIN users u ON u.id = b.created_by
			WHERE ($1 = '' OR b.period = $1)
			  AND ($2 = 0 OR b.employee_id = $2)
			ORDER BY b.period DESC, e.name, b.id`, period, employeeID)
		if err != nil {
			return nil, err
		}
		defer rows.Close()

		var out []Bonus
		for rows.Next() {
			var b Bonus
			if err := rows.Scan(&b.ID, &b.EmployeeID, &b.EmployeeNo, &b.Employee, &b.Department,
				&b.Kind, &b.Label, &b.Period, &b.Amount, &b.Note, &b.Status, &b.CreatedBy); err != nil {
				return nil, err
			}
			out = append(out, b)
		}
		return out, rows.Err()
	})
}

// CancelBonus removes a grant that has not been paid yet. A paid bonus is history: it
// already printed on a payslip, so it is left alone.
func (s *Store) CancelBonus(ctx context.Context, tenantID, id int64, actor ActorInfo) error {
	return s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		var (
			status string
			label  string
			period string
		)
		err := q.QueryRow(ctx, `
			SELECT status, label, period FROM bonuses WHERE id = $1 FOR UPDATE`, id).
			Scan(&status, &label, &period)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrBonusNotFound
		}
		if err != nil {
			return err
		}
		if status == "paid" {
			return ErrBonusPaid
		}
		if status == "cancelled" {
			return nil
		}
		if _, err := q.Exec(ctx, `
			UPDATE bonuses SET status = 'cancelled', updated_at = now() WHERE id = $1`, id); err != nil {
			return err
		}
		return audit.Record(ctx, q, audit.Entry{
			TenantID: tenantID, ActorID: actor.ID, ActorName: actor.Name,
			Action: "payroll.bonus.cancel", EntityType: "bonus", EntityID: fmt.Sprint(id),
			Summary: fmt.Sprintf("Membatalkan %s periode %s", label, period),
			IP:      actor.IP, UserAgent: actor.UserAgent,
		})
	})
}

// EmployeeChoice is one row of an employee picker.
type EmployeeChoice struct {
	ID           int64
	EmployeeNo   string
	Name         string
	DepartmentID int64
	Department   string
}

// EmployeeChoices lists active employees for the grant form's picker.
func (s *Store) EmployeeChoices(ctx context.Context, tenantID int64) ([]EmployeeChoice, error) {
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) ([]EmployeeChoice, error) {
		rows, err := q.Query(ctx, `
			SELECT e.id, e.employee_no, e.name, coalesce(e.department_id, 0), coalesce(d.name, '')
			FROM employees e LEFT JOIN departments d ON d.id = e.department_id
			WHERE e.deleted_at IS NULL AND e.status <> 'berhenti'
			ORDER BY d.name NULLS FIRST, e.name`)
		if err != nil {
			return nil, err
		}
		defer rows.Close()

		var out []EmployeeChoice
		for rows.Next() {
			var c EmployeeChoice
			if err := rows.Scan(&c.ID, &c.EmployeeNo, &c.Name, &c.DepartmentID, &c.Department); err != nil {
				return nil, err
			}
			out = append(out, c)
		}
		return out, rows.Err()
	})
}
