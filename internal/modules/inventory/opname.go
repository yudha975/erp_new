package inventory

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"axerp/internal/platform/audit"
	"axerp/internal/platform/db"
)

// CreateOpname opens a stock-take session: it snapshots the system quantity of
// every active item, so later approvals can explain the difference against the
// moment the count started.
func (s *Store) CreateOpname(ctx context.Context, tenantID int64, actor ActorInfo, note string) (int64, error) {
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) (int64, error) {
		code, err := nextOpnameCode(ctx, q, tenantID)
		if err != nil {
			return 0, err
		}

		var opnameID int64
		if err := q.QueryRow(ctx, `
			INSERT INTO stock_opnames (tenant_id, code, note, created_by)
			VALUES ($1, $2, NULLIF($3, ''), $4)
			RETURNING id`, tenantID, code, note, actor.ID).Scan(&opnameID); err != nil {
			return 0, err
		}

		tag, err := q.Exec(ctx, `
			INSERT INTO stock_opname_lines (tenant_id, opname_id, item_id, system_qty)
			SELECT $1, $2, i.id, i.stock_qty
			FROM items i
			WHERE i.deleted_at IS NULL AND i.active`, tenantID, opnameID)
		if err != nil {
			return 0, err
		}

		if _, err := q.Exec(ctx, `
			UPDATE stock_opnames SET total_items = $2 WHERE id = $1`, opnameID, tag.RowsAffected()); err != nil {
			return 0, err
		}

		return opnameID, audit.Record(ctx, q, audit.Entry{
			TenantID: tenantID, ActorID: actor.ID, ActorName: actor.Name,
			Action: "inv.opname.create", EntityType: "stock_opname", EntityID: fmt.Sprint(opnameID),
			Summary: fmt.Sprintf("Membuka stock opname %s untuk %d barang", code, tag.RowsAffected()),
			IP:      actor.IP, UserAgent: actor.UserAgent,
		})
	})
}

func (s *Store) ListOpnames(ctx context.Context, tenantID int64, limit, offset int) ([]Opname, error) {
	if limit <= 0 {
		limit = 20
	}
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) ([]Opname, error) {
		rows, err := q.Query(ctx, `
			SELECT o.id, o.code, o.status, coalesce(o.note, ''), o.total_items, o.diff_items,
			       coalesce(cu.name, 'Sistem'), o.created_at, coalesce(au.name, ''), o.approved_at
			FROM stock_opnames o
			LEFT JOIN users cu ON cu.id = o.created_by
			LEFT JOIN users au ON au.id = o.approved_by
			ORDER BY o.created_at DESC
			LIMIT $1 OFFSET $2`, limit, offset)
		if err != nil {
			return nil, err
		}
		defer rows.Close()

		var out []Opname
		for rows.Next() {
			var o Opname
			if err := rows.Scan(&o.ID, &o.Code, &o.Status, &o.Note, &o.TotalItems, &o.DiffItems,
				&o.CreatedBy, &o.CreatedAt, &o.ApprovedBy, &o.ApprovedAt); err != nil {
				return nil, err
			}
			out = append(out, o)
		}
		return out, rows.Err()
	})
}

// CountOpnames mirrors ListOpnames.
func (s *Store) CountOpnames(ctx context.Context, tenantID int64) (int, error) {
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) (int, error) {
		var total int
		err := q.QueryRow(ctx, `SELECT count(*) FROM stock_opnames`).Scan(&total)
		return total, err
	})
}

func (s *Store) GetOpname(ctx context.Context, tenantID, id int64) (Opname, error) {
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) (Opname, error) {
		var o Opname
		err := q.QueryRow(ctx, `
			SELECT o.id, o.code, o.status, coalesce(o.note, ''), o.total_items, o.diff_items,
			       coalesce(cu.name, 'Sistem'), o.created_at, coalesce(au.name, ''), o.approved_at
			FROM stock_opnames o
			LEFT JOIN users cu ON cu.id = o.created_by
			LEFT JOIN users au ON au.id = o.approved_by
			WHERE o.id = $1`, id).
			Scan(&o.ID, &o.Code, &o.Status, &o.Note, &o.TotalItems, &o.DiffItems,
				&o.CreatedBy, &o.CreatedAt, &o.ApprovedBy, &o.ApprovedAt)
		if errors.Is(err, pgx.ErrNoRows) {
			return Opname{}, ErrNotFound
		}
		if err != nil {
			return Opname{}, err
		}

		rows, err := q.Query(ctx, `
			SELECT l.id, l.item_id, i.sku, i.name, coalesce(u.name, ''), l.system_qty::float8,
			       l.counted_qty::float8, coalesce(l.note, '')
			FROM stock_opname_lines l
			JOIN items i ON i.id = l.item_id
			LEFT JOIN units u ON u.id = i.unit_id
			WHERE l.opname_id = $1
			ORDER BY i.name`, id)
		if err != nil {
			return Opname{}, err
		}
		defer rows.Close()

		for rows.Next() {
			var l OpnameLine
			if err := rows.Scan(&l.ID, &l.ItemID, &l.SKU, &l.ItemName, &l.UnitName, &l.SystemQty,
				&l.CountedQty, &l.Note); err != nil {
				return Opname{}, err
			}
			o.Lines = append(o.Lines, l)
		}
		return o, rows.Err()
	})
}

// SaveCounts stores the physical counts entered during the stock take.
func (s *Store) SaveCounts(ctx context.Context, tenantID, opnameID int64, actor ActorInfo, counts map[int64]float64, notes map[int64]string) error {
	return s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		var status string
		if err := q.QueryRow(ctx, `
			SELECT status FROM stock_opnames WHERE id = $1 FOR UPDATE`, opnameID).Scan(&status); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		if status != "draft" {
			return ErrOpnameNotDraft
		}

		saved := 0
		for itemID, qty := range counts {
			if _, err := q.Exec(ctx, `
				UPDATE stock_opname_lines
				SET counted_qty = $3::numeric, note = NULLIF($4, '')
				WHERE opname_id = $1 AND item_id = $2`,
				opnameID, itemID, qty, notes[itemID]); err != nil {
				return err
			}
			saved++
		}

		return audit.Record(ctx, q, audit.Entry{
			TenantID: tenantID, ActorID: actor.ID, ActorName: actor.Name,
			Action: "inv.opname.count", EntityType: "stock_opname", EntityID: fmt.Sprint(opnameID),
			Summary: fmt.Sprintf("Menyimpan %d hasil hitung fisik", saved),
			IP:      actor.IP, UserAgent: actor.UserAgent,
		})
	})
}

// ApproveOpname posts an adjustment movement per line that differs, which is how
// the balance is corrected — the ledger keeps explaining the final number.
func (s *Store) ApproveOpname(ctx context.Context, tenantID, opnameID int64, actor ActorInfo) (int, error) {
	adjusted := 0
	err := s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		var (
			status string
			code   string
		)
		if err := q.QueryRow(ctx, `
			SELECT status, code FROM stock_opnames WHERE id = $1 FOR UPDATE`, opnameID).
			Scan(&status, &code); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		if status != "draft" {
			return ErrOpnameNotDraft
		}

		rows, err := q.Query(ctx, `
			SELECT item_id, system_qty::float8, counted_qty::float8
			FROM stock_opname_lines
			WHERE opname_id = $1 AND counted_qty IS NOT NULL`, opnameID)
		if err != nil {
			return err
		}
		type diff struct {
			itemID    int64
			systemQty float64
			counted   float64
		}
		var diffs []diff
		for rows.Next() {
			var d diff
			if err := rows.Scan(&d.itemID, &d.systemQty, &d.counted); err != nil {
				rows.Close()
				return err
			}
			diffs = append(diffs, d)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		if len(diffs) == 0 {
			return ErrOpnameNoCounts
		}

		for _, d := range diffs {
			delta := d.counted - d.systemQty
			if delta == 0 {
				continue
			}
			direction := "in"
			qty := delta
			if delta < 0 {
				direction = "out"
				qty = -delta
			}
			if err := postMovement(ctx, q, tenantID, actor, MovementInput{
				ItemID: d.itemID, Direction: direction, Qty: qty,
				RefType: "opname", RefID: &opnameID,
				Note: fmt.Sprintf("Selisih stock opname %s (sistem %s → fisik %s)", code, formatQty(d.systemQty), formatQty(d.counted)),
			}); err != nil {
				return err
			}
			adjusted++
		}

		if _, err := q.Exec(ctx, `
			UPDATE stock_opnames
			SET status = 'approved', diff_items = $2, approved_by = $3, approved_at = now()
			WHERE id = $1`, opnameID, adjusted, actor.ID); err != nil {
			return err
		}

		return audit.Record(ctx, q, audit.Entry{
			TenantID: tenantID, ActorID: actor.ID, ActorName: actor.Name,
			Action: "inv.opname.approve", EntityType: "stock_opname", EntityID: fmt.Sprint(opnameID),
			Summary: fmt.Sprintf("Menyetujui stock opname %s: %d barang disesuaikan", code, adjusted),
			IP:      actor.IP, UserAgent: actor.UserAgent,
		})
	})
	return adjusted, err
}

func (s *Store) CancelOpname(ctx context.Context, tenantID, opnameID int64, actor ActorInfo) error {
	return s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		tag, err := q.Exec(ctx, `
			UPDATE stock_opnames SET status = 'cancelled' WHERE id = $1 AND status = 'draft'`, opnameID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrOpnameNotDraft
		}
		return nil
	})
}

func nextOpnameCode(ctx context.Context, q db.Querier, tenantID int64) (string, error) {
	var (
		prefix  string
		padding int
		number  int64
	)
	err := q.QueryRow(ctx, `
		UPDATE number_sequences SET next_number = next_number + 1
		WHERE tenant_id = $1 AND code = 'stock_opname'
		RETURNING prefix, padding, next_number - 1`, tenantID).Scan(&prefix, &padding, &number)
	if errors.Is(err, pgx.ErrNoRows) {
		if err := q.QueryRow(ctx, `SELECT count(*) + 1 FROM stock_opnames`).Scan(&number); err != nil {
			return "", err
		}
		prefix, padding = "OPN", 4
	} else if err != nil {
		return "", err
	}
	return fmt.Sprintf("%s-%0*d", prefix, padding, number), nil
}

// formatQty renders a quantity without trailing zeros (120 instead of 120.00).
func formatQty(qty float64) string {
	value := fmt.Sprintf("%.2f", qty)
	for len(value) > 1 && value[len(value)-1] == '0' {
		value = value[:len(value)-1]
	}
	if len(value) > 0 && value[len(value)-1] == '.' {
		value = value[:len(value)-1]
	}
	return value
}

var _ = time.Now
