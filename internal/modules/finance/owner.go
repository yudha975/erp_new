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

// OwnerTrx is one row of the owner's private book. An injection also carries the
// link to the company cash-in it created.
type OwnerTrx struct {
	ID           int64
	TrxDate      time.Time
	Type         string
	CategoryID   *int64
	CategoryName string
	Amount       int64
	Description  string
	ProofID      *int64
	CashID       *int64
	RefType      string
	RefID        *int64
	VoidedAt     *time.Time
	VoidedBy     string
	VoidReason   string
	CreatedBy    string
	CreatedAt    time.Time
}

type OwnerFilter struct {
	From        *time.Time
	To          *time.Time
	Type        string
	Search      string
	IncludeVoid bool
	Limit       int
	Offset      int
}

// OwnerTotals is the owner's position: what came in, what went out, how much was
// injected into the company, and the balance that remains.
type OwnerTotals struct {
	Income   int64
	Expense  int64
	Injected int64
}

func (t OwnerTotals) Balance() int64 { return t.Income - t.Expense - t.Injected }

type OwnerInput struct {
	TrxDate     time.Time
	Type        string
	CategoryID  *int64
	Amount      int64
	Description string
	ProofID     *int64
}

const ownerSelect = `
	SELECT o.id, o.trx_date, o.type, o.category_id, coalesce(c.name, ''), o.amount::bigint,
	       coalesce(o.description, ''), o.proof_file_id, o.cash_transaction_id, o.ref_type, o.ref_id,
	       o.voided_at, coalesce(vb.name, ''), coalesce(o.void_reason, ''),
	       coalesce(cb.name, 'Sistem'), o.created_at
	FROM owner_transactions o
	LEFT JOIN cash_categories c ON c.id = o.category_id
	LEFT JOIN users vb ON vb.id = o.voided_by
	LEFT JOIN users cb ON cb.id = o.created_by`

func scanOwner(row pgx.Row) (OwnerTrx, error) {
	var o OwnerTrx
	err := row.Scan(&o.ID, &o.TrxDate, &o.Type, &o.CategoryID, &o.CategoryName, &o.Amount,
		&o.Description, &o.ProofID, &o.CashID, &o.RefType, &o.RefID, &o.VoidedAt, &o.VoidedBy,
		&o.VoidReason, &o.CreatedBy, &o.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return OwnerTrx{}, ErrNotFound
	}
	return o, err
}

func (s *Store) ListOwner(ctx context.Context, tenantID int64, f OwnerFilter) ([]OwnerTrx, error) {
	if f.Limit <= 0 || f.Limit > 500 {
		f.Limit = 200
	}
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) ([]OwnerTrx, error) {
		rows, err := q.Query(ctx, ownerSelect+`
		  WHERE ($1::date IS NULL OR o.trx_date >= $1)
		    AND ($2::date IS NULL OR o.trx_date <= $2)
		    AND ($3 = '' OR o.type = $3)
		    AND ($4 = '' OR lower(coalesce(o.description, '')) LIKE '%' || lower($4) || '%'
		                 OR lower(coalesce(c.name, '')) LIKE '%' || lower($4) || '%')
		    AND ($5 OR o.voided_at IS NULL)
		-- Newest entry first, same rule as the operational book.
		ORDER BY o.created_at DESC, o.id DESC
		LIMIT $6 OFFSET $7`, f.From, f.To, f.Type, f.Search, f.IncludeVoid, f.Limit, f.Offset)
		if err != nil {
			return nil, err
		}
		defer rows.Close()

		var out []OwnerTrx
		for rows.Next() {
			o, err := scanOwner(rows)
			if err != nil {
				return nil, err
			}
			out = append(out, o)
		}
		return out, rows.Err()
	})
}

// CountOwner applies the same filter as ListOwner so the pager's total matches.
func (s *Store) CountOwner(ctx context.Context, tenantID int64, f OwnerFilter) (int, error) {
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) (int, error) {
		var total int
		err := q.QueryRow(ctx, `
			SELECT count(*) FROM owner_transactions o
			LEFT JOIN cash_categories c ON c.id = o.category_id
			WHERE ($1::date IS NULL OR o.trx_date >= $1)
			  AND ($2::date IS NULL OR o.trx_date <= $2)
			  AND ($3 = '' OR o.type = $3)
			  AND ($4 = '' OR lower(coalesce(o.description, '')) LIKE '%' || lower($4) || '%'
			               OR lower(coalesce(c.name, '')) LIKE '%' || lower($4) || '%')
			  AND ($5 OR o.voided_at IS NULL)`,
			f.From, f.To, f.Type, f.Search, f.IncludeVoid).Scan(&total)
		return total, err
	})
}

// RecordOwner stores a personal income or expense.
func (s *Store) RecordOwner(ctx context.Context, tenantID int64, actor ActorInfo, in OwnerInput) (int64, error) {
	if in.Amount <= 0 {
		return 0, ErrBadAmount
	}
	if in.Type != "personal_income" && in.Type != "personal_expense" {
		return 0, errors.New("jenis transaksi owner tidak dikenal")
	}

	var id int64
	err := s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		if err := q.QueryRow(ctx, `
			INSERT INTO owner_transactions (tenant_id, trx_date, type, category_id, amount, description,
			                                proof_file_id, created_by)
			VALUES ($1, $2::date, $3, $4, $5::numeric, NULLIF($6, ''), $7, $8)
			RETURNING id`,
			tenantID, in.TrxDate.Format("2006-01-02"), in.Type, in.CategoryID, in.Amount,
			strings.TrimSpace(in.Description), in.ProofID, actor.ID).Scan(&id); err != nil {
			return err
		}

		return audit.Record(ctx, q, audit.Entry{
			TenantID: tenantID, ActorID: actor.ID, ActorName: actor.Name,
			Action: "fin.owner.create", EntityType: "owner_transaction", EntityID: fmt.Sprint(id),
			Summary: fmt.Sprintf("Mencatat %s %s", OwnerTypeLabel(in.Type), rupiah(in.Amount)),
			After: map[string]any{
				"type": in.Type, "amount": in.Amount, "date": in.TrxDate.Format("2006-01-02"),
			},
			IP: actor.IP, UserAgent: actor.UserAgent,
		})
	})
	return id, err
}

// Inject moves money from the owner into the company. Both sides are written in
// one transaction and linked, which is the whole point: the owner's balance drops
// and the operational cash rises, or neither happens.
func (s *Store) Inject(ctx context.Context, tenantID int64, actor ActorInfo, in OwnerInput) (int64, error) {
	if in.Amount <= 0 {
		return 0, ErrBadAmount
	}

	var ownerID int64
	err := s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		catID := in.CategoryID
		if catID == nil {
			var err error
			if catID, err = categoryID(ctx, q, tenantID, "owner", "out", "Injeksi ke Perusahaan"); err != nil {
				return err
			}
		}

		if err := q.QueryRow(ctx, `
			INSERT INTO owner_transactions (tenant_id, trx_date, type, category_id, amount, description,
			                                proof_file_id, created_by)
			VALUES ($1, $2::date, 'injection', $3, $4::numeric, NULLIF($5, ''), $6, $7)
			RETURNING id`,
			tenantID, in.TrxDate.Format("2006-01-02"), catID, in.Amount,
			strings.TrimSpace(in.Description), in.ProofID, actor.ID).Scan(&ownerID); err != nil {
			return err
		}

		cashCat, err := categoryID(ctx, q, tenantID, "operational", "in", "Injeksi Owner")
		if err != nil {
			return err
		}
		description := "Injeksi dari owner"
		if d := strings.TrimSpace(in.Description); d != "" {
			description += ": " + d
		}

		var cashID int64
		if err := q.QueryRow(ctx, `
			INSERT INTO cash_transactions (tenant_id, trx_date, direction, category_id, amount,
			                               description, ref_type, ref_id, proof_file_id, created_by)
			VALUES ($1, $2::date, 'in', $3, $4::numeric, $5, 'owner_injection', $6, $7, $8)
			RETURNING id`,
			tenantID, in.TrxDate.Format("2006-01-02"), cashCat, in.Amount, description, ownerID,
			in.ProofID, actor.ID).Scan(&cashID); err != nil {
			return err
		}
		if _, err := q.Exec(ctx, `UPDATE owner_transactions SET cash_transaction_id = $2 WHERE id = $1`,
			ownerID, cashID); err != nil {
			return err
		}

		return audit.Record(ctx, q, audit.Entry{
			TenantID: tenantID, ActorID: actor.ID, ActorName: actor.Name,
			Action: "fin.owner.inject", EntityType: "owner_transaction", EntityID: fmt.Sprint(ownerID),
			Summary: fmt.Sprintf("Injeksi modal %s ke kas operasional", rupiah(in.Amount)),
			After: map[string]any{
				"amount": in.Amount, "date": in.TrxDate.Format("2006-01-02"),
				"cash_transaction_id": cashID,
			},
			IP: actor.IP, UserAgent: actor.UserAgent,
		})
	})
	return ownerID, err
}

// VoidOwner cancels an owner entry. For an injection the company cash-in is
// voided in the same transaction.
func (s *Store) VoidOwner(ctx context.Context, tenantID, id int64, actor ActorInfo, reason string) error {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return errors.New("alasan pembatalan wajib diisi")
	}

	return s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		entry, err := scanOwner(q.QueryRow(ctx, ownerSelect+` WHERE o.id = $1 FOR UPDATE OF o`, id))
		if err != nil {
			return err
		}
		if entry.VoidedAt != nil {
			return ErrVoided
		}

		if _, err := q.Exec(ctx, `
			UPDATE owner_transactions SET voided_at = now(), voided_by = $2, void_reason = $3
			WHERE id = $1`, id, actor.ID, reason); err != nil {
			return err
		}

		if entry.CashID != nil {
			if _, err := q.Exec(ctx, `
				UPDATE cash_transactions
				SET voided_at = now(), voided_by = $2, void_reason = $3
				WHERE id = $1 AND voided_at IS NULL`,
				*entry.CashID, actor.ID, "Injeksi dibatalkan: "+reason); err != nil {
				return err
			}
		}

		return audit.Record(ctx, q, audit.Entry{
			TenantID: tenantID, ActorID: actor.ID, ActorName: actor.Name,
			Action: "fin.owner.void", EntityType: "owner_transaction", EntityID: fmt.Sprint(id),
			Summary: fmt.Sprintf("Membatalkan %s %s: %s", OwnerTypeLabel(entry.Type), rupiah(entry.Amount), reason),
			Before:  map[string]any{"type": entry.Type, "amount": entry.Amount, "cash_transaction_id": entry.CashID},
			IP:      actor.IP, UserAgent: actor.UserAgent,
		})
	})
}

// OwnerTotalsAll sums the owner's book (all time).
func (s *Store) OwnerTotalsAll(ctx context.Context, tenantID int64) (OwnerTotals, error) {
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) (OwnerTotals, error) {
		var t OwnerTotals
		err := q.QueryRow(ctx, `
			SELECT coalesce(sum(amount) FILTER (WHERE type = 'personal_income'), 0)::bigint,
			       coalesce(sum(amount) FILTER (WHERE type = 'personal_expense'), 0)::bigint,
			       coalesce(sum(amount) FILTER (WHERE type = 'injection'), 0)::bigint
			FROM owner_transactions WHERE voided_at IS NULL`).Scan(&t.Income, &t.Expense, &t.Injected)
		return t, err
	})
}

// OwnerSeries returns the owner's monthly income, expense and running balance.
func (s *Store) OwnerSeries(ctx context.Context, tenantID int64, months int) ([]MonthPoint, error) {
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
			SELECT to_char(span.month, 'YYYY-MM'), to_char(span.month, 'Mon YYYY'),
			       coalesce(sum(o.amount) FILTER (WHERE o.type = 'personal_income'), 0)::bigint,
			       coalesce(sum(o.amount) FILTER (WHERE o.type <> 'personal_income'), 0)::bigint
			FROM span
			LEFT JOIN owner_transactions o
			       ON o.voided_at IS NULL
			      AND o.trx_date >= span.month
			      AND o.trx_date < span.month + interval '1 month'
			GROUP BY span.month ORDER BY span.month`, months)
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

// OwnerCategories breaks the owner's spending down by category.
func (s *Store) OwnerCategories(ctx context.Context, tenantID int64, from, to *time.Time) ([]Slice, error) {
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) ([]Slice, error) {
		rows, err := q.Query(ctx, `
			SELECT coalesce(c.name, 'Tanpa kategori'), sum(o.amount)::bigint
			FROM owner_transactions o
			LEFT JOIN cash_categories c ON c.id = o.category_id
			WHERE o.voided_at IS NULL AND o.type <> 'personal_income'
			  AND ($1::date IS NULL OR o.trx_date >= $1)
			  AND ($2::date IS NULL OR o.trx_date <= $2)
			GROUP BY 1 ORDER BY 2 DESC`, from, to)
		if err != nil {
			return nil, err
		}
		defer rows.Close()

		var out []Slice
		for rows.Next() {
			var sl Slice
			if err := rows.Scan(&sl.Name, &sl.Total); err != nil {
				return nil, err
			}
			out = append(out, sl)
		}
		return out, rows.Err()
	})
}
