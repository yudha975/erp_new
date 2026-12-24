// Package fees owns the commission ledger: what the company owes each person for work
// they brought in, and what has been paid out.
//
// A fee is an entitlement, not a payslip line (client decision, 3 Oct 2026): it
// accumulates, it is drawn down in parts, and it never appears on a salary slip. The
// balance is always derived — entitlement minus the payout lines that settle it — so it
// cannot drift the way a stored running total would.
package fees

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"axerp/internal/modules/finance"
	"axerp/internal/platform/audit"
	"axerp/internal/platform/db"
)

var (
	ErrNotFound    = errors.New("fees: not found")
	ErrBadAmount   = errors.New("fees: nominal tidak valid")
	ErrOverBalance = errors.New("fees: melebihi saldo fee yang tersedia")
	ErrNotPending  = errors.New("fees: pengajuan ini sudah diproses")
	ErrNotApproved = errors.New("fees: pengajuan belum disetujui Admin/CS")
	ErrNotOwner    = errors.New("fees: pencairan hanya boleh diselesaikan Owner")
	ErrNoOpenFees  = errors.New("fees: tidak ada fee yang bisa dicairkan")
)

type Store struct {
	DB *db.DB
	// Ledger books the payout into the operational cash book.
	Ledger finance.Ledger
}

type ActorInfo struct {
	ID        int64
	Name      string
	IP        string
	UserAgent string
	// IsOwner marks the actor as Superadmin/Owner: only they release a payout.
	IsOwner bool
}

// Fee is one entitlement: a commission the company owes.
type Fee struct {
	ID          int64
	EmployeeID  int64
	Employee    string
	SourceType  string
	SourceID    *int64
	Period      string
	Description string
	Amount      int64
	// Paid is what payout lines have settled; Remaining is what is still owed. A fee
	// settled through payroll before this ledger existed reports Remaining 0.
	Paid      int64
	Remaining int64
	Status    string
	CreatedAt time.Time
}

// Payout is one disbursement of money to a person, covering one or more fees.
type Payout struct {
	ID          int64
	EmployeeID  int64
	Employee    string
	Amount      int64
	Status      string
	Method      string
	RequestedBy string
	ApprovedBy  string
	ApprovedAt  *time.Time
	PaidAt      *time.Time
	Note        string
	CreatedAt   time.Time
	// Fees lists what this payout settles, for the detail view.
	Fees []PayoutFee
}

type PayoutFee struct {
	FeeID       int64
	Description string
	Amount      int64
}

// Balance is one person's position: entitled (still open), drawn, outstanding.
type Balance struct {
	EmployeeID  int64
	EmployeeNo  string
	Employee    string
	Position    string
	Entitled    int64
	Drawn       int64
	Outstanding int64
	// Pending counts payouts waiting for approval, which are already reserved.
	Pending int64
}

// Summary is everything the self-service page shows for one person.
type Summary struct {
	Balance Balance
	Fees    []Fee
	Payouts []Payout
}

// Balances lists every person with an open entitlement, newest money first.
func (s *Store) Balances(ctx context.Context, tenantID int64) ([]Balance, error) {
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) ([]Balance, error) {
		rows, err := q.Query(ctx, `
			SELECT e.id, e.employee_no, e.name, coalesce(p.name, ''),
			       coalesce(agg.entitled, 0)::bigint,
			       coalesce(agg.drawn, 0)::bigint,
			       (coalesce(agg.entitled, 0) - coalesce(agg.drawn, 0))::bigint,
			       coalesce(agg.pending, 0)::bigint
			FROM employees e
			LEFT JOIN positions p ON p.id = e.position_id
			LEFT JOIN LATERAL (
				SELECT sum(f.amount)::bigint AS entitled,
				       (SELECT coalesce(sum(l.amount), 0)::bigint
				        FROM fee_payout_lines l JOIN freelance_fees lf ON lf.id = l.fee_id
				        WHERE lf.employee_id = e.id AND lf.status = 'open') AS drawn,
				       (SELECT coalesce(sum(fp.amount), 0)::bigint
				        FROM fee_payouts fp
				        WHERE fp.employee_id = e.id AND fp.status IN ('pending', 'approved')) AS pending
				FROM freelance_fees f
				WHERE f.employee_id = e.id AND f.status = 'open'
			) agg ON true
			WHERE e.deleted_at IS NULL AND coalesce(agg.entitled, 0) > 0
			ORDER BY (coalesce(agg.entitled, 0) - coalesce(agg.drawn, 0)) DESC, e.name`)
		if err != nil {
			return nil, err
		}
		defer rows.Close()

		var out []Balance
		for rows.Next() {
			var b Balance
			if err := rows.Scan(&b.EmployeeID, &b.EmployeeNo, &b.Employee, &b.Position,
				&b.Entitled, &b.Drawn, &b.Outstanding, &b.Pending); err != nil {
				return nil, err
			}
			out = append(out, b)
		}
		return out, rows.Err()
	})
}

// Summary returns one person's fees and payouts. An employeeID of 0 means everyone,
// which is what the HR page uses.
func (s *Store) Summary(ctx context.Context, tenantID, employeeID int64) (Summary, error) {
	var out Summary
	err := s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		entitlements, err := listFees(ctx, q, employeeID)
		if err != nil {
			return err
		}
		out.Fees = entitlements
		for _, f := range entitlements {
			if f.Status == "open" {
				out.Balance.Entitled += f.Amount
				out.Balance.Drawn += f.Paid
			}
		}
		out.Balance.Outstanding = out.Balance.Entitled - out.Balance.Drawn

		payouts, err := listPayouts(ctx, q, employeeID, "")
		if err != nil {
			return err
		}
		out.Payouts = payouts
		for _, p := range payouts {
			if p.Status == "pending" || p.Status == "approved" {
				out.Balance.Pending += p.Amount
			}
		}
		return nil
	})
	return out, err
}

func listFees(ctx context.Context, q db.Querier, employeeID int64) ([]Fee, error) {
	rows, err := q.Query(ctx, `
		SELECT f.id, f.employee_id, e.name, f.source_type, f.source_id, f.period,
		       f.description, f.amount::bigint,
		       coalesce((SELECT sum(l.amount) FROM fee_payout_lines l WHERE l.fee_id = f.id), 0)::bigint,
		       f.status, f.created_at
		FROM freelance_fees f
		JOIN employees e ON e.id = f.employee_id
		WHERE ($1 = 0 OR f.employee_id = $1)
		  AND f.status <> 'void'
		ORDER BY f.id DESC`, employeeID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []Fee
	for rows.Next() {
		var f Fee
		if err := rows.Scan(&f.ID, &f.EmployeeID, &f.Employee, &f.SourceType, &f.SourceID,
			&f.Period, &f.Description, &f.Amount, &f.Paid, &f.Status, &f.CreatedAt); err != nil {
			return nil, err
		}
		// A fee settled through payroll has no payout lines here; its balance is closed.
		if f.Status == "settled" {
			f.Paid, f.Remaining = f.Amount, 0
		} else {
			f.Remaining = f.Amount - f.Paid
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

func listPayouts(ctx context.Context, q db.Querier, employeeID int64, status string) ([]Payout, error) {
	rows, err := q.Query(ctx, `
		SELECT p.id, p.employee_id, e.name, p.amount::bigint, p.status, p.method,
		       coalesce(rq.name, ''), coalesce(ap.name, ''), p.approved_at, p.paid_at,
		       coalesce(p.note, ''), p.created_at
		FROM fee_payouts p
		JOIN employees e ON e.id = p.employee_id
		LEFT JOIN users rq ON rq.id = p.requested_by
		LEFT JOIN users ap ON ap.id = p.approved_by
		WHERE ($1 = 0 OR p.employee_id = $1)
		  AND ($2 = '' OR p.status = $2)
		  AND p.voided_at IS NULL
		ORDER BY p.id DESC`, employeeID, status)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []Payout
	for rows.Next() {
		var p Payout
		if err := rows.Scan(&p.ID, &p.EmployeeID, &p.Employee, &p.Amount, &p.Status, &p.Method,
			&p.RequestedBy, &p.ApprovedBy, &p.ApprovedAt, &p.PaidAt, &p.Note, &p.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()

	for i := range out {
		lines, err := payoutLines(ctx, q, out[i].ID)
		if err != nil {
			return nil, err
		}
		out[i].Fees = lines
	}
	return out, nil
}

func payoutLines(ctx context.Context, q db.Querier, payoutID int64) ([]PayoutFee, error) {
	rows, err := q.Query(ctx, `
		SELECT l.fee_id, f.description, l.amount::bigint
		FROM fee_payout_lines l JOIN freelance_fees f ON f.id = l.fee_id
		WHERE l.payout_id = $1 ORDER BY l.id`, payoutID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []PayoutFee
	for rows.Next() {
		var l PayoutFee
		if err := rows.Scan(&l.FeeID, &l.Description, &l.Amount); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// AddEntitlement records a fee the company owes someone — a commission the owner typed
// by hand, or a correction. The amount is never computed: no percentage rule exists.
func (s *Store) AddEntitlement(ctx context.Context, tenantID, employeeID, amount int64,
	description, period string, sourceID *int64, actor ActorInfo) error {
	if amount <= 0 || employeeID == 0 {
		return ErrBadAmount
	}
	if period == "" {
		period = time.Now().Format("2006-01")
	}
	return s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		var id int64
		if err := q.QueryRow(ctx, `
			INSERT INTO freelance_fees (tenant_id, employee_id, source_type, source_id,
			                            period, amount, description, status)
			VALUES ($1, $2, 'manual', $3, $4, $5::numeric, $6, 'open')
			RETURNING id`,
			tenantID, employeeID, sourceID, period, amount, description).Scan(&id); err != nil {
			return err
		}
		return audit.Record(ctx, q, audit.Entry{
			TenantID: tenantID, ActorID: &actor.ID, ActorName: actor.Name,
			Action: "fee.entitlement", EntityType: "freelance_fee", EntityID: fmt.Sprint(id),
			Summary: fmt.Sprintf("Mencatat fee %s untuk karyawan #%d", rupiah(amount), employeeID),
			After:   map[string]any{"amount": amount, "description": description},
			IP:      actor.IP, UserAgent: actor.UserAgent,
		})
	})
}

// RequestPayout asks for part (or all) of a balance. The payout lines are written now,
// which is what reserves the money: a second request can only take what is left.
func (s *Store) RequestPayout(ctx context.Context, tenantID, employeeID, amount int64,
	note string, actor ActorInfo) (int64, error) {
	if amount <= 0 || employeeID == 0 {
		return 0, ErrBadAmount
	}

	var payoutID int64
	err := s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		type openFee struct {
			id        int64
			remaining int64
		}
		var open []openFee

		rows, err := q.Query(ctx, `
			SELECT f.id,
			       (f.amount - coalesce((SELECT sum(l.amount) FROM fee_payout_lines l WHERE l.fee_id = f.id), 0))::bigint
			FROM freelance_fees f
			WHERE f.employee_id = $1 AND f.status = 'open'
			ORDER BY f.id
			FOR UPDATE`, employeeID)
		if err != nil {
			return err
		}
		for rows.Next() {
			var f openFee
			if err := rows.Scan(&f.id, &f.remaining); err != nil {
				rows.Close()
				return err
			}
			open = append(open, f)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		if len(open) == 0 {
			return ErrNoOpenFees
		}

		var available int64
		for _, f := range open {
			available += f.remaining
		}
		if amount > available {
			return ErrOverBalance
		}

		if err := q.QueryRow(ctx, `
			INSERT INTO fee_payouts (tenant_id, employee_id, amount, status, requested_by, note)
			VALUES ($1, $2, $3::numeric, 'pending', $4, NULLIF($5, ''))
			RETURNING id`, tenantID, employeeID, amount, actor.ID, note).Scan(&payoutID); err != nil {
			return err
		}

		// Oldest fees first, so a partial withdrawal clears the earliest debt.
		left := amount
		for _, f := range open {
			if left == 0 {
				break
			}
			take := f.remaining
			if take > left {
				take = left
			}
			if _, err := q.Exec(ctx, `
				INSERT INTO fee_payout_lines (tenant_id, payout_id, fee_id, amount)
				VALUES ($1, $2, $3, $4::numeric)`, tenantID, payoutID, f.id, take); err != nil {
				return err
			}
			left -= take
		}

		return audit.Record(ctx, q, audit.Entry{
			TenantID: tenantID, ActorID: &actor.ID, ActorName: actor.Name,
			Action: "fee.payout.request", EntityType: "fee_payout", EntityID: fmt.Sprint(payoutID),
			Summary: fmt.Sprintf("Mengajukan pencairan fee %s", rupiah(amount)),
			After:   map[string]any{"amount": amount, "employee_id": employeeID},
			IP:      actor.IP, UserAgent: actor.UserAgent,
		})
	})
	return payoutID, err
}

// ApprovePayout is the Admin/CS step: the request is checked but no money moves yet.
func (s *Store) ApprovePayout(ctx context.Context, tenantID, payoutID int64, actor ActorInfo) error {
	return s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		status, err := payoutStatus(ctx, q, payoutID)
		if err != nil {
			return err
		}
		if status != "pending" {
			return ErrNotPending
		}
		return s.updatePayoutStatus(ctx, q, tenantID, payoutID, actor,
			"fee.payout.approve", "Menyetujui pencairan fee (Admin/CS)")
	})
}

// PayPayout is the Owner step: the money leaves operational cash here, in the same
// transaction that marks the payout paid, so a half-applied payout is impossible.
func (s *Store) PayPayout(ctx context.Context, tenantID, payoutID int64, method string, actor ActorInfo) error {
	if !actor.IsOwner {
		return ErrNotOwner
	}
	if s.Ledger == nil {
		return errors.New("fees: ledger tidak tersedia")
	}
	if method == "" {
		method = "transfer"
	}

	return s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		var (
			status string
			amount int64
			name   string
			paid   *time.Time
		)
		err := q.QueryRow(ctx, `
			SELECT p.status, p.amount::bigint, e.name, p.paid_at
			FROM fee_payouts p JOIN employees e ON e.id = p.employee_id
			WHERE p.id = $1 FOR UPDATE OF p`, payoutID).Scan(&status, &amount, &name, &paid)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		// Paying twice would double the cash-out; the status is the guard.
		if status == "paid" || paid != nil {
			return ErrNotPending
		}
		if status != "approved" {
			return ErrNotApproved
		}

		now := time.Now()
		if err := s.Ledger.PostFeePayoutInTx(ctx, q, tenantID, payoutID, amount, now, name, "",
			finance.Actor{ID: &actor.ID, Name: actor.Name}); err != nil {
			return err
		}
		cashID, err := s.Ledger.CashTransactionIDForRef(ctx, q, tenantID, "fee_payout", payoutID)
		if err != nil {
			return err
		}

		if _, err := q.Exec(ctx, `
			UPDATE fee_payouts
			SET status = 'paid', method = $2, paid_at = $3, cash_transaction_id = NULLIF($4, 0),
			    updated_at = now()
			WHERE id = $1`, payoutID, method, now, cashID); err != nil {
			return err
		}

		return audit.Record(ctx, q, audit.Entry{
			TenantID: tenantID, ActorID: &actor.ID, ActorName: actor.Name,
			Action: "fee.payout.pay", EntityType: "fee_payout", EntityID: fmt.Sprint(payoutID),
			Summary: fmt.Sprintf("Mencairkan fee %s untuk %s dari kas operasional", rupiah(amount), name),
			After:   map[string]any{"amount": amount, "method": method, "cash_transaction_id": cashID},
			IP:      actor.IP, UserAgent: actor.UserAgent,
		})
	})
}

// RejectPayout refuses a request and releases the fees it had reserved.
func (s *Store) RejectPayout(ctx context.Context, tenantID, payoutID int64, reason string, actor ActorInfo) error {
	return s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		status, err := payoutStatus(ctx, q, payoutID)
		if err != nil {
			return err
		}
		if status != "pending" && status != "approved" {
			return ErrNotPending
		}
		if _, err := q.Exec(ctx, `DELETE FROM fee_payout_lines WHERE payout_id = $1`, payoutID); err != nil {
			return err
		}
		if _, err := q.Exec(ctx, `
			UPDATE fee_payouts SET status = 'rejected', note = NULLIF($2, ''), updated_at = now()
			WHERE id = $1`, payoutID, reason); err != nil {
			return err
		}
		return audit.Record(ctx, q, audit.Entry{
			TenantID: tenantID, ActorID: &actor.ID, ActorName: actor.Name,
			Action: "fee.payout.reject", EntityType: "fee_payout", EntityID: fmt.Sprint(payoutID),
			Summary: "Menolak pengajuan pencairan fee: " + reason,
			IP:      actor.IP, UserAgent: actor.UserAgent,
		})
	})
}

// CancelPayout lets the requester withdraw their own request while it is pending.
func (s *Store) CancelPayout(ctx context.Context, tenantID, payoutID, employeeID int64, actor ActorInfo) error {
	return s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		var (
			status   string
			ownerEmp int64
		)
		err := q.QueryRow(ctx, `SELECT status, employee_id FROM fee_payouts WHERE id = $1 FOR UPDATE`,
			payoutID).Scan(&status, &ownerEmp)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if status != "pending" || ownerEmp != employeeID {
			return ErrNotPending
		}
		if _, err := q.Exec(ctx, `DELETE FROM fee_payout_lines WHERE payout_id = $1`, payoutID); err != nil {
			return err
		}
		if _, err := q.Exec(ctx, `
			UPDATE fee_payouts SET status = 'cancelled', updated_at = now() WHERE id = $1`, payoutID); err != nil {
			return err
		}
		return audit.Record(ctx, q, audit.Entry{
			TenantID: tenantID, ActorID: &actor.ID, ActorName: actor.Name,
			Action: "fee.payout.cancel", EntityType: "fee_payout", EntityID: fmt.Sprint(payoutID),
			Summary: "Membatalkan pengajuan pencairan fee",
			IP:      actor.IP, UserAgent: actor.UserAgent,
		})
	})
}

// VoidPayout reverses a payout that has already been paid: the cash-out is voided and
// the fees it settled become payable again.
func (s *Store) VoidPayout(ctx context.Context, tenantID, payoutID int64, reason string, actor ActorInfo) error {
	if s.Ledger == nil {
		return errors.New("fees: ledger tidak tersedia")
	}
	return s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		status, err := payoutStatus(ctx, q, payoutID)
		if err != nil {
			return err
		}
		if status != "paid" {
			return ErrNotPending
		}
		if err := s.Ledger.VoidFeePayoutInTx(ctx, q, tenantID, payoutID, reason); err != nil {
			return err
		}
		if _, err := q.Exec(ctx, `DELETE FROM fee_payout_lines WHERE payout_id = $1`, payoutID); err != nil {
			return err
		}
		if _, err := q.Exec(ctx, `
			UPDATE fee_payouts
			SET status = 'cancelled', voided_at = now(), voided_by = $2,
			    void_reason = NULLIF($3, ''), updated_at = now()
			WHERE id = $1`, payoutID, actor.ID, reason); err != nil {
			return err
		}
		return audit.Record(ctx, q, audit.Entry{
			TenantID: tenantID, ActorID: &actor.ID, ActorName: actor.Name,
			Action: "fee.payout.void", EntityType: "fee_payout", EntityID: fmt.Sprint(payoutID),
			Summary: "Membatalkan pencairan fee yang sudah dibayar: " + reason,
			IP:      actor.IP, UserAgent: actor.UserAgent,
		})
	})
}

func payoutStatus(ctx context.Context, q db.Querier, payoutID int64) (string, error) {
	var status string
	err := q.QueryRow(ctx, `SELECT status FROM fee_payouts WHERE id = $1 AND voided_at IS NULL`,
		payoutID).Scan(&status)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	return status, err
}

func (s *Store) updatePayoutStatus(ctx context.Context, q db.Querier, tenantID, payoutID int64,
	actor ActorInfo, action, summary string) error {
	if _, err := q.Exec(ctx, `
		UPDATE fee_payouts
		SET status = 'approved', approved_by = $2, approved_at = now(), updated_at = now()
		WHERE id = $1`, payoutID, actor.ID); err != nil {
		return err
	}
	return audit.Record(ctx, q, audit.Entry{
		TenantID: tenantID, ActorID: &actor.ID, ActorName: actor.Name,
		Action: action, EntityType: "fee_payout", EntityID: fmt.Sprint(payoutID),
		Summary: summary, IP: actor.IP, UserAgent: actor.UserAgent,
	})
}

func rupiah(amount int64) string {
	s := fmt.Sprint(amount)
	var out []byte
	for i, c := range []byte(s) {
		if i > 0 && (len(s)-i)%3 == 0 {
			out = append(out, '.')
		}
		out = append(out, c)
	}
	return "Rp " + string(out)
}

// EmployeeChoice is one row of an employee picker.
type EmployeeChoice struct {
	ID         int64
	EmployeeNo string
	Name       string
	Department string
}

// EmployeeChoices lists active employees for the manual-commission form.
func (s *Store) EmployeeChoices(ctx context.Context, tenantID int64) ([]EmployeeChoice, error) {
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) ([]EmployeeChoice, error) {
		rows, err := q.Query(ctx, `
			SELECT e.id, e.employee_no, e.name, coalesce(d.name, '')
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
			if err := rows.Scan(&c.ID, &c.EmployeeNo, &c.Name, &c.Department); err != nil {
				return nil, err
			}
			out = append(out, c)
		}
		return out, rows.Err()
	})
}
