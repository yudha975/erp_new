// Package finance owns the two money books: the operational cash book and the
// owner's private one.
//
// Two rules shape everything here. Money is never deleted, only voided, so the
// ledger always stays explainable. And every entry that came from another module
// (a sales order payment, a bill payment, a payroll payment, an owner injection)
// keeps a link to its source, so voiding the source voids this row too instead of
// leaving a phantom in the cash book.
package finance

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"axerp/internal/modules/notify"

	"axerp/internal/platform/audit"
	"axerp/internal/platform/db"
)

var (
	ErrNotFound  = errors.New("finance: not found")
	ErrConflict  = errors.New("finance: conflict")
	ErrVoided    = errors.New("finance: sudah dibatalkan")
	ErrInUse     = errors.New("finance: masih dipakai")
	ErrBadAmount = errors.New("finance: nominal harus lebih dari nol")
)

type Store struct {
	DB *db.DB
	// Notify sends the bill reminders; optional so finance works without WhatsApp.
	Notify *notify.Service
}

type ActorInfo struct {
	ID        *int64
	Name      string
	IP        string
	UserAgent string
}

// ------------------------------------------------------------------ models

type Category struct {
	ID        int64
	Scope     string
	Direction string
	Name      string
	SortOrder int
	Active    bool
	Entries   int // how many ledger rows reference it
}

type Trx struct {
	ID           int64
	TrxDate      time.Time
	Direction    string
	CategoryID   *int64
	CategoryName string
	Amount       int64
	Description  string
	RefType      string
	RefID        *int64
	ProofID      *int64
	VoidedAt     *time.Time
	VoidedBy     string
	VoidReason   string
	CreatedBy    string
	CreatedAt    time.Time
}

type TrxFilter struct {
	From        *time.Time
	To          *time.Time
	Direction   string
	CategoryID  int64
	RefType     string
	Search      string
	IncludeVoid bool
	Limit       int
	Offset      int
}

type Totals struct {
	In  int64
	Out int64
}

func (t Totals) Net() int64 { return t.In - t.Out }

type Balance struct {
	Today Totals
	Month Totals
	All   Totals
}

type Slice struct {
	Name  string
	Total int64
}

// MonthPoint is one month of the ledger, used by the charts.
type MonthPoint struct {
	Month string // yyyy-mm
	Label string // Sep 2026
	In    int64
	Out   int64
	Net   int64
	Run   int64 // running balance at month end
}

// TrxInput is a manual cash entry typed by a user.
type TrxInput struct {
	TrxDate     time.Time
	Direction   string
	CategoryID  *int64
	Amount      int64
	Description string
	RefType     string
	RefID       *int64
	ProofID     *int64
	Source      string // audit wording, e.g. "kas operasional"
}

// ------------------------------------------------------------------ labels

func DirectionLabel(direction string) string {
	if direction == "in" {
		return "Masuk"
	}
	return "Keluar"
}

func RefLabel(refType string) string {
	switch refType {
	case "so_payment":
		return "Pembayaran Sales Order"
	case "bill":
		return "Tagihan Rutin"
	case "payroll":
		return "Payroll"
	case "owner_injection":
		return "Injeksi Owner"
	case "reimbursement":
		return "Reimbursement"
	case "other":
		return "Lainnya"
	default:
		return "Manual"
	}
}

// RefBadgeLabel is the compact form of RefLabel, for the badge inside a table row
// where the full wording makes the column too wide to read comfortably.
func RefBadgeLabel(refType string) string {
	switch refType {
	case "so_payment":
		return "Sales Order"
	case "owner_injection":
		return "Injeksi Owner"
	default:
		return RefLabel(refType)
	}
}

func OwnerTypeLabel(t string) string {
	switch t {
	case "personal_income":
		return "Pendapatan Owner"
	case "personal_expense":
		return "Pengeluaran Owner"
	default:
		return "Injeksi ke Perusahaan"
	}
}

// ------------------------------------------------------------------ categories

func (s *Store) ListCategories(ctx context.Context, tenantID int64, scope, direction string) ([]Category, error) {
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) ([]Category, error) {
		rows, err := q.Query(ctx, `
			SELECT c.id, c.scope, c.direction, c.name, c.sort_order, c.active,
			       (SELECT count(*) FROM cash_transactions t WHERE t.category_id = c.id)
			     + (SELECT count(*) FROM owner_transactions o WHERE o.category_id = c.id)
			FROM cash_categories c
			WHERE ($1 = '' OR c.scope = $1) AND ($2 = '' OR c.direction = $2)
			ORDER BY c.scope, c.direction DESC, c.sort_order, c.name`, scope, direction)
		if err != nil {
			return nil, err
		}
		defer rows.Close()

		var out []Category
		for rows.Next() {
			var c Category
			if err := rows.Scan(&c.ID, &c.Scope, &c.Direction, &c.Name, &c.SortOrder, &c.Active, &c.Entries); err != nil {
				return nil, err
			}
			out = append(out, c)
		}
		return out, rows.Err()
	})
}

func (s *Store) SaveCategory(ctx context.Context, tenantID int64, actor ActorInfo, c Category) error {
	return s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		name := strings.TrimSpace(c.Name)
		if name == "" {
			return errors.New("nama kategori wajib diisi")
		}

		if c.ID == 0 {
			var id int64
			if err := q.QueryRow(ctx, `
				INSERT INTO cash_categories (tenant_id, scope, direction, name, sort_order)
				VALUES ($1, $2, $3, $4, $5) RETURNING id`,
				tenantID, c.Scope, c.Direction, name, c.SortOrder).Scan(&id); err != nil {
				return mapConflict(err)
			}
			return audit.Record(ctx, q, audit.Entry{
				TenantID: tenantID, ActorID: actor.ID, ActorName: actor.Name,
				Action: "fin.category.create", EntityType: "cash_category", EntityID: fmt.Sprint(id),
				Summary: fmt.Sprintf("Menambah kategori %s %s", c.Scope, name),
				IP:      actor.IP, UserAgent: actor.UserAgent,
			})
		}

		tag, err := q.Exec(ctx, `
			UPDATE cash_categories SET name = $2, sort_order = $3, active = $4 WHERE id = $1`,
			c.ID, name, c.SortOrder, c.Active)
		if err != nil {
			return mapConflict(err)
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		return nil
	})
}

func (s *Store) DeleteCategory(ctx context.Context, tenantID, id int64, actor ActorInfo) error {
	return s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		var used int
		if err := q.QueryRow(ctx, `
			SELECT (SELECT count(*) FROM cash_transactions WHERE category_id = $1)
			     + (SELECT count(*) FROM owner_transactions WHERE category_id = $1)
			     + (SELECT count(*) FROM bills WHERE category_id = $1)`, id).Scan(&used); err != nil {
			return err
		}
		if used > 0 {
			return fmt.Errorf("%w: kategori dipakai %d transaksi", ErrInUse, used)
		}

		tag, err := q.Exec(ctx, `DELETE FROM cash_categories WHERE id = $1`, id)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		return audit.Record(ctx, q, audit.Entry{
			TenantID: tenantID, ActorID: actor.ID, ActorName: actor.Name,
			Action: "fin.category.delete", EntityType: "cash_category", EntityID: fmt.Sprint(id),
			Summary: "Menghapus kategori kas", IP: actor.IP, UserAgent: actor.UserAgent,
		})
	})
}

// categoryID resolves a category name inside a transaction, creating nothing: a
// missing category simply means the entry has no category.
func categoryID(ctx context.Context, q db.Querier, tenantID int64, scope, direction, name string) (*int64, error) {
	if strings.TrimSpace(name) == "" {
		return nil, nil
	}
	var id int64
	err := q.QueryRow(ctx, `
		SELECT id FROM cash_categories
		WHERE tenant_id = $1 AND scope = $2 AND direction = $3 AND lower(name) = lower($4)`,
		tenantID, scope, direction, name).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &id, nil
}

// ------------------------------------------------------------------ cash book

const trxSelect = `
	SELECT t.id, t.trx_date, t.direction, t.category_id, coalesce(c.name, ''), t.amount::bigint,
	       coalesce(t.description, ''), t.ref_type, t.ref_id, t.proof_file_id,
	       t.voided_at, coalesce(vb.name, ''), coalesce(t.void_reason, ''),
	       coalesce(cb.name, 'Sistem'), t.created_at
	FROM cash_transactions t
	LEFT JOIN cash_categories c ON c.id = t.category_id
	LEFT JOIN users vb ON vb.id = t.voided_by
	LEFT JOIN users cb ON cb.id = t.created_by`

func scanTrx(row pgx.Row) (Trx, error) {
	var t Trx
	err := row.Scan(&t.ID, &t.TrxDate, &t.Direction, &t.CategoryID, &t.CategoryName, &t.Amount,
		&t.Description, &t.RefType, &t.RefID, &t.ProofID, &t.VoidedAt, &t.VoidedBy, &t.VoidReason,
		&t.CreatedBy, &t.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Trx{}, ErrNotFound
	}
	return t, err
}

func (s *Store) ListCash(ctx context.Context, tenantID int64, f TrxFilter) ([]Trx, error) {
	if f.Limit <= 0 || f.Limit > 500 {
		f.Limit = 200
	}
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) ([]Trx, error) {
		rows, err := q.Query(ctx, trxSelect+`
		  WHERE ($1::date IS NULL OR t.trx_date >= $1)
		    AND ($2::date IS NULL OR t.trx_date <= $2)
		    AND ($3 = '' OR t.direction = $3)
		    AND ($4 = 0 OR t.category_id = $4)
		    AND ($5 = '' OR t.ref_type = $5)
		    AND ($6 = '' OR lower(coalesce(t.description, '')) LIKE '%' || lower($6) || '%'
		                 OR lower(coalesce(c.name, '')) LIKE '%' || lower($6) || '%')
		    AND ($7 OR t.voided_at IS NULL)
		-- Newest entry first: the table is a journal of what was recorded, and the
		-- business date (trx_date) stays visible next to it.
		ORDER BY t.created_at DESC, t.id DESC
		LIMIT $8 OFFSET $9`,
			f.From, f.To, f.Direction, f.CategoryID, f.RefType, f.Search, f.IncludeVoid, f.Limit, f.Offset)
		if err != nil {
			return nil, err
		}
		defer rows.Close()

		var out []Trx
		for rows.Next() {
			t, err := scanTrx(rows)
			if err != nil {
				return nil, err
			}
			out = append(out, t)
		}
		return out, rows.Err()
	})
}

// CountCash applies the same filter as ListCash so the pager's total matches the rows.
func (s *Store) CountCash(ctx context.Context, tenantID int64, f TrxFilter) (int, error) {
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) (int, error) {
		var total int
		err := q.QueryRow(ctx, `
			SELECT count(*) FROM cash_transactions t
			LEFT JOIN cash_categories c ON c.id = t.category_id
			WHERE ($1::date IS NULL OR t.trx_date >= $1)
			  AND ($2::date IS NULL OR t.trx_date <= $2)
			  AND ($3 = '' OR t.direction = $3)
			  AND ($4 = 0 OR t.category_id = $4)
			  AND ($5 = '' OR t.ref_type = $5)
			  AND ($6 = '' OR lower(coalesce(t.description, '')) LIKE '%' || lower($6) || '%'
			               OR lower(coalesce(c.name, '')) LIKE '%' || lower($6) || '%')
			  AND ($7 OR t.voided_at IS NULL)`,
			f.From, f.To, f.Direction, f.CategoryID, f.RefType, f.Search, f.IncludeVoid).Scan(&total)
		return total, err
	})
}

func (s *Store) GetCash(ctx context.Context, tenantID, id int64) (Trx, error) {
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) (Trx, error) {
		return scanTrx(q.QueryRow(ctx, trxSelect+` WHERE t.id = $1`, id))
	})
}

// RecordCash stores a manual entry typed on the cash page.
func (s *Store) RecordCash(ctx context.Context, tenantID int64, actor ActorInfo, in TrxInput) (int64, error) {
	if in.Amount <= 0 {
		return 0, ErrBadAmount
	}
	if in.Direction != "in" && in.Direction != "out" {
		return 0, errors.New("arah transaksi tidak dikenal")
	}
	if in.RefType == "" {
		in.RefType = "manual"
	}

	var id int64
	err := s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		if err := q.QueryRow(ctx, `
			INSERT INTO cash_transactions (tenant_id, trx_date, direction, category_id, amount,
			                               description, ref_type, ref_id, proof_file_id, created_by)
			VALUES ($1, $2::date, $3, $4, $5::numeric, NULLIF($6, ''), $7, $8, $9, $10)
			RETURNING id`,
			tenantID, in.TrxDate.Format("2006-01-02"), in.Direction, in.CategoryID, in.Amount,
			strings.TrimSpace(in.Description), in.RefType, in.RefID, in.ProofID, actor.ID).Scan(&id); err != nil {
			return err
		}

		source := in.Source
		if source == "" {
			source = "kas operasional"
		}
		return audit.Record(ctx, q, audit.Entry{
			TenantID: tenantID, ActorID: actor.ID, ActorName: actor.Name,
			Action: "fin.cash.create", EntityType: "cash_transaction", EntityID: fmt.Sprint(id),
			Summary: fmt.Sprintf("Mencatat kas %s %s pada %s", DirectionLabel(in.Direction),
				rupiah(in.Amount), in.TrxDate.Format("02 Jan 2006")),
			After: map[string]any{
				"direction": in.Direction, "amount": in.Amount,
				"description": in.Description, "ref_type": in.RefType, "source": source,
			},
			IP: actor.IP, UserAgent: actor.UserAgent,
		})
	})
	return id, err
}

// VoidCash cancels an entry instead of deleting it. When the entry came from an
// injection the owner's side is voided in the same transaction, so the two books
// can never disagree.
func (s *Store) VoidCash(ctx context.Context, tenantID, id int64, actor ActorInfo, reason string) error {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return errors.New("alasan pembatalan wajib diisi")
	}

	return s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		entry, err := scanTrx(q.QueryRow(ctx, trxSelect+` WHERE t.id = $1 FOR UPDATE OF t`, id))
		if err != nil {
			return err
		}
		if entry.VoidedAt != nil {
			return ErrVoided
		}

		if _, err := q.Exec(ctx, `
			UPDATE cash_transactions SET voided_at = now(), voided_by = $2, void_reason = $3
			WHERE id = $1`, id, actor.ID, reason); err != nil {
			return err
		}

		if entry.RefType == "owner_injection" && entry.RefID != nil {
			if _, err := q.Exec(ctx, `
				UPDATE owner_transactions
				SET voided_at = now(), voided_by = $2, void_reason = $3
				WHERE id = $1 AND voided_at IS NULL`, *entry.RefID, actor.ID, "Injeksi dibatalkan: "+reason); err != nil {
				return err
			}
		}
		if entry.RefType == "bill" && entry.RefID != nil {
			// The bill payment itself goes away; the period can be paid again.
			if _, err := q.Exec(ctx, `DELETE FROM bill_payments WHERE id = $1`, *entry.RefID); err != nil {
				return err
			}
		}

		return audit.Record(ctx, q, audit.Entry{
			TenantID: tenantID, ActorID: actor.ID, ActorName: actor.Name,
			Action: "fin.cash.void", EntityType: "cash_transaction", EntityID: fmt.Sprint(id),
			Summary: fmt.Sprintf("Membatalkan kas %s %s: %s", DirectionLabel(entry.Direction),
				rupiah(entry.Amount), reason),
			Before: map[string]any{"direction": entry.Direction, "amount": entry.Amount, "ref_type": entry.RefType},
			IP:     actor.IP, UserAgent: actor.UserAgent,
		})
	})
}

// ------------------------------------------------------------------ reporting

func (s *Store) Balance(ctx context.Context, tenantID int64) (Balance, error) {
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) (Balance, error) {
		var b Balance
		err := q.QueryRow(ctx, `
			SELECT
			  coalesce(sum(amount) FILTER (WHERE direction = 'in'  AND trx_date = CURRENT_DATE), 0)::bigint,
			  coalesce(sum(amount) FILTER (WHERE direction = 'out' AND trx_date = CURRENT_DATE), 0)::bigint,
			  coalesce(sum(amount) FILTER (WHERE direction = 'in'  AND trx_date >= date_trunc('month', CURRENT_DATE)), 0)::bigint,
			  coalesce(sum(amount) FILTER (WHERE direction = 'out' AND trx_date >= date_trunc('month', CURRENT_DATE)), 0)::bigint,
			  coalesce(sum(amount) FILTER (WHERE direction = 'in'), 0)::bigint,
			  coalesce(sum(amount) FILTER (WHERE direction = 'out'), 0)::bigint
			FROM cash_transactions WHERE voided_at IS NULL`).
			Scan(&b.Today.In, &b.Today.Out, &b.Month.In, &b.Month.Out, &b.All.In, &b.All.Out)
		return b, err
	})
}

// TotalsBetween sums the ledger over a date range (used by the filtered view).
func (s *Store) TotalsBetween(ctx context.Context, tenantID int64, from, to *time.Time) (Totals, error) {
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) (Totals, error) {
		var t Totals
		err := q.QueryRow(ctx, `
			SELECT coalesce(sum(amount) FILTER (WHERE direction = 'in'), 0)::bigint,
			       coalesce(sum(amount) FILTER (WHERE direction = 'out'), 0)::bigint
			FROM cash_transactions
			WHERE voided_at IS NULL
			  AND ($1::date IS NULL OR trx_date >= $1)
			  AND ($2::date IS NULL OR trx_date <= $2)`, from, to).Scan(&t.In, &t.Out)
		return t, err
	})
}

// Categories sums the ledger per category for the breakdown chart.
func (s *Store) Categories(ctx context.Context, tenantID int64, direction string, from, to *time.Time) ([]Slice, error) {
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) ([]Slice, error) {
		rows, err := q.Query(ctx, `
			SELECT coalesce(c.name, 'Tanpa kategori'), sum(t.amount)::bigint
			FROM cash_transactions t
			LEFT JOIN cash_categories c ON c.id = t.category_id
			WHERE t.voided_at IS NULL AND t.direction = $1
			  AND ($2::date IS NULL OR t.trx_date >= $2)
			  AND ($3::date IS NULL OR t.trx_date <= $3)
			GROUP BY 1 ORDER BY 2 DESC`, direction, from, to)
		if err != nil {
			return nil, err
		}
		defer rows.Close()

		var out []Slice
		for rows.Next() {
			var s Slice
			if err := rows.Scan(&s.Name, &s.Total); err != nil {
				return nil, err
			}
			out = append(out, s)
		}
		return out, rows.Err()
	})
}

// Series returns the last `months` months of the ledger, oldest first, including
// months with no activity so the chart has a continuous axis.
func (s *Store) Series(ctx context.Context, tenantID int64, months int) ([]MonthPoint, error) {
	if months <= 0 || months > 36 {
		months = 6
	}
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) ([]MonthPoint, error) {
		rows, err := q.Query(ctx, `
			WITH span AS (
				SELECT generate_series(
					date_trunc('month', CURRENT_DATE) - make_interval(months => $1 - 1),
					date_trunc('month', CURRENT_DATE),
					interval '1 month')::date AS month
			)
			SELECT to_char(span.month, 'YYYY-MM'),
			       to_char(span.month, 'Mon YYYY'),
			       coalesce(sum(t.amount) FILTER (WHERE t.direction = 'in'), 0)::bigint,
			       coalesce(sum(t.amount) FILTER (WHERE t.direction = 'out'), 0)::bigint
			FROM span
			LEFT JOIN cash_transactions t
			       ON t.voided_at IS NULL
			      AND t.trx_date >= span.month
			      AND t.trx_date < span.month + interval '1 month'
			GROUP BY span.month
			ORDER BY span.month`, months)
		if err != nil {
			return nil, err
		}
		defer rows.Close()

		var out []MonthPoint
		var run int64
		for rows.Next() {
			var p MonthPoint
			if err := rows.Scan(&p.Month, &p.Label, &p.In, &p.Out); err != nil {
				return nil, err
			}
			p.Net = p.In - p.Out
			run += p.Net
			p.Run = run
			out = append(out, p)
		}
		return out, rows.Err()
	})
}

// ------------------------------------------------------------------ helpers

func mapConflict(err error) error {
	var pgErr interface{ SQLState() string }
	if errors.As(err, &pgErr) && pgErr.SQLState() == "23505" {
		return ErrConflict
	}
	return err
}

// rupiah renders an amount the Indonesian way (Rp 1.250.000).
func rupiah(amount int64) string {
	digits := fmt.Sprintf("%d", amount)
	var out []byte
	for i, r := range digits {
		if i > 0 && (len(digits)-i)%3 == 0 {
			out = append(out, '.')
		}
		out = append(out, byte(r))
	}
	return "Rp " + string(out)
}
