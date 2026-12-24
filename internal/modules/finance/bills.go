package finance

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"axerp/internal/platform/audit"
	"axerp/internal/platform/db"
)

type Bill struct {
	ID           int64
	Name         string
	Vendor       string
	Amount       int64
	DueDay       int
	Recurrence   string
	StartMonth   int
	CategoryID   *int64
	CategoryName string
	RemindDays   int
	Active       bool
	Notes        string
}

// Payment is one settled period of a bill.
type Payment struct {
	ID         int64
	BillID     int64
	BillName   string
	PeriodFrom time.Time
	Amount     int64
	PaidAt     time.Time
	Method     string
	ProofID    *int64
	CashID     *int64
	Note       string
	CreatedBy  string
	CreatedAt  time.Time
}

// BillStatus is one row of the "tagihan rutin" overview: the cycle the bill is
// currently in, when it falls due, and whether that cycle is already paid.
type BillStatus struct {
	Bill
	PeriodStart time.Time
	DueDate     time.Time
	DaysUntil   int
	Paid        bool
	PaidAt      *time.Time
	PaidAmount  int64
}

func (b BillStatus) Overdue() bool { return !b.Paid && b.DaysUntil < 0 }

func (b BillStatus) DueSoon() bool { return !b.Paid && b.DaysUntil >= 0 && b.DaysUntil <= b.RemindDays }

type BillInput struct {
	ID         int64
	Name       string
	Vendor     string
	Amount     int64
	DueDay     int
	Recurrence string
	StartMonth int
	CategoryID *int64
	RemindDays int
	Active     bool
	Notes      string
}

type BillPaymentInput struct {
	BillID  int64
	Period  time.Time
	Amount  int64
	PaidAt  time.Time
	Method  string
	ProofID *int64
	Note    string
}

// Reminder is a notification the worker still has to send for a bill.
type Reminder struct {
	Bill        Bill
	PeriodStart time.Time
	DueDate     time.Time
	DaysUntil   int
	Kind        string // upcoming | due
}

func RecurrenceLabel(r string) string {
	switch r {
	case "quarterly":
		return "Per 3 bulan"
	case "yearly":
		return "Tahunan"
	default:
		return "Bulanan"
	}
}

func MethodLabel(m string) string {
	switch m {
	case "cash":
		return "Tunai"
	case "other":
		return "Lainnya"
	default:
		return "Transfer"
	}
}

// ------------------------------------------------------------------ cycle maths

func monthKey(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, t.Location())
}

func daysInMonth(t time.Time) int {
	return time.Date(t.Year(), t.Month()+1, 0, 0, 0, 0, 0, t.Location()).Day()
}

// isDueMonth reports whether the given month is a billing month for this
// recurrence. monthly bills use every month; quarterly/yearly anchor on
// startMonth.
func isDueMonth(month time.Time, recurrence string, startMonth int) bool {
	if startMonth < 1 || startMonth > 12 {
		startMonth = 1
	}
	switch recurrence {
	case "yearly":
		return int(month.Month()) == startMonth
	case "quarterly":
		return ((int(month.Month())-startMonth)%12+12)%12%3 == 0
	default:
		return true
	}
}

// cycleFor returns the period start (first day of the billing month) and the due
// date of the cycle that `from` falls in. A bill due on the 20th is "this month's
// bill" from the 1st to the end of that month, whether or not the 20th has
// passed — that is what makes "belum dibayar / terlambat" readable.
func cycleFor(dueDay int, recurrence string, startMonth int, from time.Time) (time.Time, time.Time) {
	if dueDay < 1 {
		dueDay = 1
	}
	month := monthKey(from)
	for i := 0; i < 12 && !isDueMonth(month, recurrence, startMonth); i++ {
		month = month.AddDate(0, -1, 0)
	}
	day := dueDay
	if last := daysInMonth(month); day > last {
		day = last
	}
	return month, month.AddDate(0, 0, day-1)
}

// DueLabel is the human wording for how close a bill is to its due date.
func DueLabel(daysUntil int) string {
	switch {
	case daysUntil < 0:
		return fmt.Sprintf("Terlambat %d hari", -daysUntil)
	case daysUntil == 0:
		return "Jatuh tempo hari ini"
	case daysUntil == 1:
		return "Jatuh tempo besok"
	default:
		return fmt.Sprintf("%d hari lagi", daysUntil)
	}
}

// ------------------------------------------------------------------ bills

const billSelect = `
	SELECT b.id, b.name, coalesce(b.vendor, ''), b.amount::bigint, b.due_day, b.recurrence,
	       b.start_month, b.category_id, coalesce(c.name, ''), b.remind_days, b.active,
	       coalesce(b.notes, '')
	FROM bills b
	LEFT JOIN cash_categories c ON c.id = b.category_id`

func scanBill(row pgx.Row) (Bill, error) {
	var b Bill
	err := row.Scan(&b.ID, &b.Name, &b.Vendor, &b.Amount, &b.DueDay, &b.Recurrence, &b.StartMonth,
		&b.CategoryID, &b.CategoryName, &b.RemindDays, &b.Active, &b.Notes)
	if errors.Is(err, pgx.ErrNoRows) {
		return Bill{}, ErrNotFound
	}
	return b, err
}

func (s *Store) ListBills(ctx context.Context, tenantID int64, activeOnly bool) ([]Bill, error) {
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) ([]Bill, error) {
		rows, err := q.Query(ctx, billSelect+`
			WHERE (NOT $1 OR b.active)
			ORDER BY b.due_day, b.name`, activeOnly)
		if err != nil {
			return nil, err
		}
		defer rows.Close()

		var out []Bill
		for rows.Next() {
			b, err := scanBill(rows)
			if err != nil {
				return nil, err
			}
			out = append(out, b)
		}
		return out, rows.Err()
	})
}

func (s *Store) SaveBill(ctx context.Context, tenantID int64, actor ActorInfo, in BillInput) (int64, error) {
	name := strings.TrimSpace(in.Name)
	if name == "" {
		return 0, errors.New("nama tagihan wajib diisi")
	}
	if in.DueDay < 1 || in.DueDay > 31 {
		return 0, errors.New("tanggal jatuh tempo harus antara 1 dan 31")
	}
	if in.Recurrence == "" {
		in.Recurrence = "monthly"
	}
	if in.StartMonth < 1 || in.StartMonth > 12 {
		in.StartMonth = 1
	}
	if in.RemindDays < 0 || in.RemindDays > 30 {
		in.RemindDays = 3
	}

	var id = in.ID
	err := s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		if in.ID == 0 {
			if err := q.QueryRow(ctx, `
				INSERT INTO bills (tenant_id, name, vendor, amount, due_day, recurrence, start_month,
				                   category_id, remind_days, active, notes, created_by)
				VALUES ($1, $2, NULLIF($3, ''), $4::numeric, $5, $6, $7, $8, $9, $10, NULLIF($11, ''), $12)
				RETURNING id`,
				tenantID, name, in.Vendor, in.Amount, in.DueDay, in.Recurrence, in.StartMonth,
				in.CategoryID, in.RemindDays, in.Active, in.Notes, actor.ID).Scan(&id); err != nil {
				return mapConflict(err)
			}
		} else {
			tag, err := q.Exec(ctx, `
				UPDATE bills SET name = $2, vendor = NULLIF($3, ''), amount = $4::numeric, due_day = $5,
				                 recurrence = $6, start_month = $7, category_id = $8, remind_days = $9,
				                 active = $10, notes = NULLIF($11, ''), updated_at = now()
				WHERE id = $1`,
				in.ID, name, in.Vendor, in.Amount, in.DueDay, in.Recurrence, in.StartMonth,
				in.CategoryID, in.RemindDays, in.Active, in.Notes)
			if err != nil {
				return mapConflict(err)
			}
			if tag.RowsAffected() == 0 {
				return ErrNotFound
			}
		}

		action := "fin.bill.update"
		summary := "Memperbarui tagihan " + name
		if in.ID == 0 {
			action, summary = "fin.bill.create", "Menambah tagihan "+name
		}
		return audit.Record(ctx, q, audit.Entry{
			TenantID: tenantID, ActorID: actor.ID, ActorName: actor.Name,
			Action: action, EntityType: "bill", EntityID: fmt.Sprint(id), Summary: summary,
			After: map[string]any{
				"name": name, "amount": in.Amount, "due_day": in.DueDay,
				"recurrence": in.Recurrence, "active": in.Active,
			},
			IP: actor.IP, UserAgent: actor.UserAgent,
		})
	})
	return id, err
}

// DeleteBill refuses once a period was paid, because those payments are part of
// the cash history. Deactivate the bill instead.
func (s *Store) DeleteBill(ctx context.Context, tenantID, id int64, actor ActorInfo) error {
	return s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		var paid int
		if err := q.QueryRow(ctx, `SELECT count(*) FROM bill_payments WHERE bill_id = $1`, id).Scan(&paid); err != nil {
			return err
		}
		if paid > 0 {
			return fmt.Errorf("%w: tagihan sudah punya %d pembayaran", ErrInUse, paid)
		}

		tag, err := q.Exec(ctx, `DELETE FROM bills WHERE id = $1`, id)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		return audit.Record(ctx, q, audit.Entry{
			TenantID: tenantID, ActorID: actor.ID, ActorName: actor.Name,
			Action: "fin.bill.delete", EntityType: "bill", EntityID: fmt.Sprint(id),
			Summary: "Menghapus tagihan", IP: actor.IP, UserAgent: actor.UserAgent,
		})
	})
}

// Overview returns every bill with the cycle it is in, its due date and whether
// that cycle is paid — the working list for the bills page.
func (s *Store) Overview(ctx context.Context, tenantID int64, today time.Time) ([]BillStatus, error) {
	bills, err := s.ListBills(ctx, tenantID, false)
	if err != nil {
		return nil, err
	}
	paid, err := db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) (map[string]Payment, error) {
		rows, err := q.Query(ctx, `
			SELECT p.bill_id, p.period_start, p.amount::bigint, p.paid_at::timestamptz
			FROM bill_payments p`)
		if err != nil {
			return nil, err
		}
		defer rows.Close()

		out := map[string]Payment{}
		for rows.Next() {
			var (
				billID int64
				period time.Time
				p      Payment
			)
			if err := rows.Scan(&billID, &period, &p.Amount, &p.PaidAt); err != nil {
				return nil, err
			}
			p.PeriodFrom = period
			out[key(billID, period)] = p
		}
		return out, rows.Err()
	})
	if err != nil {
		return nil, err
	}

	today = dayKey(today)
	out := make([]BillStatus, 0, len(bills))
	for _, b := range bills {
		period, due := cycleFor(b.DueDay, b.Recurrence, b.StartMonth, today)
		st := BillStatus{
			Bill:        b,
			PeriodStart: period,
			DueDate:     due,
			DaysUntil:   int(due.Sub(today).Hours() / 24),
		}
		if p, ok := paid[key(b.ID, period)]; ok {
			st.Paid = true
			paidAt := p.PaidAt
			st.PaidAt = &paidAt
			st.PaidAmount = p.Amount
		}
		out = append(out, st)
	}
	return out, nil
}

func dayKey(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, t.Location())
}

func key(billID int64, period time.Time) string {
	return fmt.Sprintf("%d|%s", billID, period.Format("2006-01-02"))
}

// ------------------------------------------------------------------ payments

func (s *Store) ListBillPayments(ctx context.Context, tenantID, billID int64, limit, offset int) ([]Payment, error) {
	if limit <= 0 {
		limit = 100
	}
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) ([]Payment, error) {
		rows, err := q.Query(ctx, `
			SELECT p.id, p.bill_id, b.name, p.period_start, p.amount::bigint, p.paid_at::timestamptz,
			       p.method, p.proof_file_id, p.cash_transaction_id, coalesce(p.note, ''),
			       coalesce(u.name, 'Sistem'), p.created_at
			FROM bill_payments p
			JOIN bills b ON b.id = p.bill_id
			LEFT JOIN users u ON u.id = p.created_by
			WHERE ($1 = 0 OR p.bill_id = $1)
			-- Newest recorded payment first (several payments often share a paid_at date).
			ORDER BY p.created_at DESC, p.id DESC
			LIMIT $2 OFFSET $3`, billID, limit, offset)
		if err != nil {
			return nil, err
		}
		defer rows.Close()

		var out []Payment
		for rows.Next() {
			var p Payment
			if err := rows.Scan(&p.ID, &p.BillID, &p.BillName, &p.PeriodFrom, &p.Amount, &p.PaidAt,
				&p.Method, &p.ProofID, &p.CashID, &p.Note, &p.CreatedBy, &p.CreatedAt); err != nil {
				return nil, err
			}
			out = append(out, p)
		}
		return out, rows.Err()
	})
}

// CountBillPayments applies the same filter as ListBillPayments.
func (s *Store) CountBillPayments(ctx context.Context, tenantID, billID int64) (int, error) {
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) (int, error) {
		var total int
		err := q.QueryRow(ctx, `
			SELECT count(*) FROM bill_payments p
			WHERE ($1 = 0 OR p.bill_id = $1)`, billID).Scan(&total)
		return total, err
	})
}

// RecordBillPayment settles one period and books the matching cash-out in the
// same transaction, so the bill and the cash book can never disagree. The unique
// key on (bill, period) makes a double click harmless.
func (s *Store) RecordBillPayment(ctx context.Context, tenantID int64, actor ActorInfo, in BillPaymentInput) (int64, error) {
	if in.Amount <= 0 {
		return 0, ErrBadAmount
	}
	if in.Method == "" {
		in.Method = "transfer"
	}

	var paymentID int64
	err := s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		bill, err := scanBill(q.QueryRow(ctx, billSelect+` WHERE b.id = $1`, in.BillID))
		if err != nil {
			return err
		}
		period := monthKey(in.Period)

		if err := q.QueryRow(ctx, `
			INSERT INTO bill_payments (tenant_id, bill_id, period_start, amount, paid_at, method,
			                           proof_file_id, note, created_by)
			VALUES ($1, $2, $3::date, $4::numeric, $5::date, $6, $7, NULLIF($8, ''), $9)
			RETURNING id`,
			tenantID, bill.ID, period.Format("2006-01-02"), in.Amount, in.PaidAt.Format("2006-01-02"),
			in.Method, in.ProofID, in.Note, actor.ID).Scan(&paymentID); err != nil {
			return mapConflict(err)
		}

		catID := bill.CategoryID
		if catID == nil {
			if catID, err = categoryID(ctx, q, tenantID, "operational", "out", "Tagihan Rutin"); err != nil {
				return err
			}
		}

		description := fmt.Sprintf("%s — %s", bill.Name, period.Format("Jan 2006"))
		if bill.Vendor != "" {
			description = fmt.Sprintf("%s (%s) — %s", bill.Name, bill.Vendor, period.Format("Jan 2006"))
		}

		var cashID int64
		if err := q.QueryRow(ctx, `
			INSERT INTO cash_transactions (tenant_id, trx_date, direction, category_id, amount,
			                               description, ref_type, ref_id, proof_file_id, created_by)
			VALUES ($1, $2::date, 'out', $3, $4::numeric, $5, 'bill', $6, $7, $8)
			RETURNING id`,
			tenantID, in.PaidAt.Format("2006-01-02"), catID, in.Amount, description, paymentID,
			in.ProofID, actor.ID).Scan(&cashID); err != nil {
			return err
		}
		if _, err := q.Exec(ctx, `UPDATE bill_payments SET cash_transaction_id = $2 WHERE id = $1`,
			paymentID, cashID); err != nil {
			return err
		}

		return audit.Record(ctx, q, audit.Entry{
			TenantID: tenantID, ActorID: actor.ID, ActorName: actor.Name,
			Action: "fin.bill.pay", EntityType: "bill", EntityID: fmt.Sprint(bill.ID),
			Summary: fmt.Sprintf("Membayar %s periode %s sebesar %s", bill.Name, period.Format("Jan 2006"), rupiah(in.Amount)),
			After: map[string]any{
				"bill": bill.Name, "period": period.Format("2006-01"), "amount": in.Amount,
				"method": in.Method, "cash_transaction_id": cashID,
			},
			IP: actor.IP, UserAgent: actor.UserAgent,
		})
	})
	return paymentID, err
}

// ------------------------------------------------------------------ reminders

// PendingReminders lists the reminders that still need sending: a heads-up
// `remind_days` before the due date and one on the day itself. bill_reminders
// remembers what was already sent, so running this every hour is safe.
func (s *Store) PendingReminders(ctx context.Context, tenantID int64, today time.Time) ([]Reminder, error) {
	statuses, err := s.Overview(ctx, tenantID, today)
	if err != nil {
		return nil, err
	}

	sent, err := db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) (map[string]bool, error) {
		rows, err := q.Query(ctx, `SELECT bill_id, period_start, kind FROM bill_reminders`)
		if err != nil {
			return nil, err
		}
		defer rows.Close()

		out := map[string]bool{}
		for rows.Next() {
			var (
				billID int64
				period time.Time
				kind   string
			)
			if err := rows.Scan(&billID, &period, &kind); err != nil {
				return nil, err
			}
			out[key(billID, period)+"|"+kind] = true
		}
		return out, rows.Err()
	})
	if err != nil {
		return nil, err
	}

	var out []Reminder
	for _, st := range statuses {
		if !st.Active || st.Paid || st.DaysUntil < 0 || st.DaysUntil > st.RemindDays {
			continue
		}
		kind := "upcoming"
		if st.DaysUntil == 0 {
			kind = "due"
		}
		if sent[key(st.ID, st.PeriodStart)+"|"+kind] {
			continue
		}
		out = append(out, Reminder{
			Bill: st.Bill, PeriodStart: st.PeriodStart, DueDate: st.DueDate,
			DaysUntil: st.DaysUntil, Kind: kind,
		})
	}
	return out, nil
}

// MarkReminder records that a reminder went out, so it is not repeated.
func (s *Store) MarkReminder(ctx context.Context, tenantID, billID int64, period time.Time, kind string) error {
	return s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		_, err := q.Exec(ctx, `
			INSERT INTO bill_reminders (tenant_id, bill_id, period_start, kind)
			VALUES ($1, $2, $3::date, $4)
			ON CONFLICT (tenant_id, bill_id, period_start, kind) DO NOTHING`,
			tenantID, billID, monthKey(period).Format("2006-01-02"), kind)
		return err
	})
}
