// Package inventory owns the item master, the stock ledger (movements), stock
// opname sessions and the company asset registry.
//
// Invariant: items.stock_qty is a cached balance that always equals the sum of
// stock_movements for that item. Movements are the only way to change it, every
// movement locks the item row, and an outbound movement larger than the balance
// is refused (the CHECK constraint is the backstop).
package inventory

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

var (
	ErrNotFound          = errors.New("inventory: not found")
	ErrConflict          = errors.New("inventory: conflict")
	ErrInUse             = errors.New("inventory: still in use")
	ErrInsufficientStock = errors.New("inventory: stok tidak mencukupi")
	ErrOpnameNotDraft    = errors.New("inventory: opname sudah diproses")
	ErrOpnameNoCounts    = errors.New("inventory: belum ada jumlah fisik yang diisi")
)

type Store struct{ DB *db.DB }

type ActorInfo struct {
	ID        *int64
	Name      string
	IP        string
	UserAgent string
}

type Category struct {
	ID    int64
	Name  string
	Items int
}

type Unit struct {
	ID   int64
	Name string
}

type Item struct {
	ID           int64
	SKU          string
	Name         string
	CategoryID   *int64
	CategoryName string
	UnitID       *int64
	UnitName     string
	MinQty       float64
	StockQty     float64
	Cost         int64
	Warehouse    string
	Notes        string
	Active       bool
	UpdatedAt    time.Time
}

// LowStock reports whether the item is at or below its minimum level.
func (i Item) LowStock() bool { return i.MinQty > 0 && i.StockQty <= i.MinQty }

// StockValue is the item's balance valued at its cost.
func (i Item) StockValue() int64 { return int64(i.StockQty * float64(i.Cost)) }

type ItemInput struct {
	SKU        string
	Name       string
	CategoryID *int64
	UnitID     *int64
	MinQty     float64
	Cost       int64
	OpeningQty float64
	Warehouse  string
	Notes      string
	Active     bool
}

type Movement struct {
	ID        int64
	ItemID    int64
	ItemName  string
	SKU       string
	UnitName  string
	Direction string
	Qty       float64
	UnitCost  *int64
	RefType   string
	RefID     *int64
	Note      string
	Actor     string
	CreatedAt time.Time
	Balance   float64 // running balance on stock cards
}

type MovementInput struct {
	ItemID    int64
	Direction string
	Qty       float64
	UnitCost  *int64
	RefType   string
	RefID     *int64
	Note      string
}

type Opname struct {
	ID         int64
	Code       string
	Status     string
	Note       string
	TotalItems int
	DiffItems  int
	CreatedBy  string
	CreatedAt  time.Time
	ApprovedBy string
	ApprovedAt *time.Time
	Lines      []OpnameLine
}

type OpnameLine struct {
	ID         int64
	ItemID     int64
	SKU        string
	ItemName   string
	UnitName   string
	SystemQty  float64
	CountedQty *float64
	Note       string
}

// Difference is the counted minus system quantity (nil when not counted yet).
func (l OpnameLine) Difference() *float64 {
	if l.CountedQty == nil {
		return nil
	}
	diff := *l.CountedQty - l.SystemQty
	return &diff
}

type Stats struct {
	Items      int
	LowStock   int
	Active     int
	StockValue int64
	Movements  int
}

// StatusLabel / RefLabel keep the UI wording in one place.
func DirectionLabel(direction string) string {
	if direction == "in" {
		return "Masuk"
	}
	return "Keluar"
}

func RefLabel(refType string) string {
	switch refType {
	case "purchase":
		return "Pembelian"
	case "wo":
		return "Work Order"
	case "ticket":
		return "Tiket"
	case "opname":
		return "Stock opname"
	case "adjustment":
		return "Penyesuaian"
	case "return":
		return "Pengembalian"
	default:
		return "Manual"
	}
}

func OpnameStatusLabel(status string) string {
	switch status {
	case "draft":
		return "Berjalan"
	case "approved":
		return "Selesai"
	default:
		return "Dibatalkan"
	}
}

func OpnameStatusTone(status string) string {
	if status == "approved" {
		return "success"
	}
	return "warning"
}

func mapConflict(err error) error {
	var pgErr interface{ SQLState() string }
	if errors.As(err, &pgErr) && pgErr.SQLState() == "23505" {
		return ErrConflict
	}
	return err
}

// ---------------------------------------------------------------- categories

func (s *Store) ListCategories(ctx context.Context, tenantID int64) ([]Category, error) {
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) ([]Category, error) {
		rows, err := q.Query(ctx, `
			SELECT c.id, c.name, (SELECT count(*) FROM items i WHERE i.category_id = c.id AND i.deleted_at IS NULL)
			FROM item_categories c ORDER BY c.name`)
		if err != nil {
			return nil, err
		}
		defer rows.Close()

		var out []Category
		for rows.Next() {
			var c Category
			if err := rows.Scan(&c.ID, &c.Name, &c.Items); err != nil {
				return nil, err
			}
			out = append(out, c)
		}
		return out, rows.Err()
	})
}

func (s *Store) SaveCategory(ctx context.Context, tenantID int64, actor ActorInfo, id int64, name string) error {
	return s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		if id == 0 {
			if err := q.QueryRow(ctx, `
				INSERT INTO item_categories (tenant_id, name) VALUES ($1, $2) RETURNING id`,
				tenantID, name).Scan(&id); err != nil {
				return mapConflict(err)
			}
			return audit.Record(ctx, q, audit.Entry{
				TenantID: tenantID, ActorID: actor.ID, ActorName: actor.Name,
				Action: "inv.category.create", EntityType: "item_category", EntityID: fmt.Sprint(id),
				Summary: "Menambah kategori barang " + name, IP: actor.IP, UserAgent: actor.UserAgent,
			})
		}
		tag, err := q.Exec(ctx, `UPDATE item_categories SET name = $2 WHERE id = $1`, id, name)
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
		var inUse int
		if err := q.QueryRow(ctx, `
			SELECT count(*) FROM items WHERE category_id = $1 AND deleted_at IS NULL`, id).Scan(&inUse); err != nil {
			return err
		}
		if inUse > 0 {
			return fmt.Errorf("%w: kategori dipakai %d barang", ErrInUse, inUse)
		}
		tag, err := q.Exec(ctx, `DELETE FROM item_categories WHERE id = $1`, id)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		return nil
	})
}

// ---------------------------------------------------------------- units

func (s *Store) ListUnits(ctx context.Context, tenantID int64) ([]Unit, error) {
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) ([]Unit, error) {
		rows, err := q.Query(ctx, `SELECT id, name FROM units ORDER BY name`)
		if err != nil {
			return nil, err
		}
		defer rows.Close()

		var out []Unit
		for rows.Next() {
			var u Unit
			if err := rows.Scan(&u.ID, &u.Name); err != nil {
				return nil, err
			}
			out = append(out, u)
		}
		return out, rows.Err()
	})
}

func (s *Store) SaveUnit(ctx context.Context, tenantID int64, actor ActorInfo, id int64, name string) error {
	return s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		if id == 0 {
			if err := q.QueryRow(ctx, `
				INSERT INTO units (tenant_id, name) VALUES ($1, $2) RETURNING id`,
				tenantID, name).Scan(&id); err != nil {
				return mapConflict(err)
			}
			return nil
		}
		tag, err := q.Exec(ctx, `UPDATE units SET name = $2 WHERE id = $1`, id, name)
		if err != nil {
			return mapConflict(err)
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		return nil
	})
}

func (s *Store) DeleteUnit(ctx context.Context, tenantID, id int64, actor ActorInfo) error {
	return s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		var inUse int
		if err := q.QueryRow(ctx, `
			SELECT count(*) FROM items WHERE unit_id = $1 AND deleted_at IS NULL`, id).Scan(&inUse); err != nil {
			return err
		}
		if inUse > 0 {
			return fmt.Errorf("%w: satuan dipakai %d barang", ErrInUse, inUse)
		}
		tag, err := q.Exec(ctx, `DELETE FROM units WHERE id = $1`, id)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		return nil
	})
}

// ---------------------------------------------------------------- items

const itemSelect = `
	SELECT i.id, i.sku, i.name, i.category_id, coalesce(c.name, ''), i.unit_id, coalesce(u.name, ''),
	       i.min_qty::float8, i.stock_qty::float8, i.cost::bigint, coalesce(i.warehouse, ''),
	       coalesce(i.notes, ''), i.active, i.updated_at
	FROM items i
	LEFT JOIN item_categories c ON c.id = i.category_id
	LEFT JOIN units u ON u.id = i.unit_id
	WHERE i.deleted_at IS NULL`

func scanItem(row pgx.Row) (Item, error) {
	var item Item
	err := row.Scan(&item.ID, &item.SKU, &item.Name, &item.CategoryID, &item.CategoryName,
		&item.UnitID, &item.UnitName, &item.MinQty, &item.StockQty, &item.Cost,
		&item.Warehouse, &item.Notes, &item.Active, &item.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Item{}, ErrNotFound
	}
	return item, err
}

type ItemFilter struct {
	Search     string
	Category   int64
	LowOnly    bool
	ActiveOnly bool

	Limit  int
	Offset int
}

func (s *Store) ListItems(ctx context.Context, tenantID int64, f ItemFilter) ([]Item, error) {
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) ([]Item, error) {
		rows, err := q.Query(ctx, itemSelect+`
		  AND ($1 = '' OR lower(i.name) LIKE '%' || lower($1) || '%'
		       OR lower(i.sku) LIKE '%' || lower($1) || '%')
		  AND ($2 = 0 OR i.category_id = $2)
		  AND (NOT $3 OR (i.min_qty > 0 AND i.stock_qty <= i.min_qty))
		  AND (NOT $4 OR i.active)
		ORDER BY i.name
		LIMIT CASE WHEN $5 > 0 THEN $5 ELSE NULL END OFFSET $6`, f.Search, f.Category, f.LowOnly, f.ActiveOnly, f.Limit, f.Offset)
		if err != nil {
			return nil, err
		}
		defer rows.Close()

		var out []Item
		for rows.Next() {
			item, err := scanItem(rows)
			if err != nil {
				return nil, err
			}
			out = append(out, item)
		}
		return out, rows.Err()
	})
}

// CountItems mirrors ListItems so the pager's total matches the filter.
func (s *Store) CountItems(ctx context.Context, tenantID int64, f ItemFilter) (int, error) {
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) (int, error) {
		var total int
		err := q.QueryRow(ctx, `
			SELECT count(*) FROM items i
			WHERE i.deleted_at IS NULL
			  AND ($1 = '' OR lower(i.name) LIKE '%' || lower($1) || '%'
			       OR lower(i.sku) LIKE '%' || lower($1) || '%')
			  AND ($2 = 0 OR i.category_id = $2)
			  AND (NOT $3 OR (i.min_qty > 0 AND i.stock_qty <= i.min_qty))
			  AND (NOT $4 OR i.active)`,
			f.Search, f.Category, f.LowOnly, f.ActiveOnly).Scan(&total)
		return total, err
	})
}

func (s *Store) GetItem(ctx context.Context, tenantID, id int64) (Item, error) {
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) (Item, error) {
		return scanItem(q.QueryRow(ctx, itemSelect+` AND i.id = $1`, id))
	})
}

func (s *Store) CreateItem(ctx context.Context, tenantID int64, actor ActorInfo, in ItemInput) (int64, error) {
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) (int64, error) {
		var id int64
		if err := q.QueryRow(ctx, `
			INSERT INTO items (tenant_id, sku, name, category_id, unit_id, min_qty, cost, warehouse, notes, active)
			VALUES ($1, $2, $3, $4, $5, $6::numeric, $7::numeric, NULLIF($8, ''), NULLIF($9, ''), $10)
			RETURNING id`,
			tenantID, strings.ToUpper(strings.TrimSpace(in.SKU)), in.Name, in.CategoryID, in.UnitID,
			in.MinQty, in.Cost, in.Warehouse, in.Notes, in.Active).Scan(&id); err != nil {
			return 0, mapConflict(err)
		}

		// Opening balance is recorded as a movement so the ledger always explains
		// the balance (no stock that appeared out of nowhere).
		if in.OpeningQty > 0 {
			if err := postMovement(ctx, q, tenantID, actor, MovementInput{
				ItemID: id, Direction: "in", Qty: in.OpeningQty, UnitCost: &in.Cost,
				RefType: "adjustment", Note: "Saldo awal",
			}); err != nil {
				return 0, err
			}
		}

		return id, audit.Record(ctx, q, audit.Entry{
			TenantID: tenantID, ActorID: actor.ID, ActorName: actor.Name,
			Action: "inv.item.create", EntityType: "item", EntityID: fmt.Sprint(id),
			Summary: fmt.Sprintf("Menambah barang %s (%s), saldo awal %s", in.Name, in.SKU, formatQty(in.OpeningQty)),
			After:   map[string]any{"sku": in.SKU, "name": in.Name, "min_qty": in.MinQty, "cost": in.Cost, "opening_qty": in.OpeningQty},
			IP:      actor.IP, UserAgent: actor.UserAgent,
		})
	})
}

func (s *Store) UpdateItem(ctx context.Context, tenantID, id int64, actor ActorInfo, in ItemInput) error {
	return s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		before, err := scanItem(q.QueryRow(ctx, itemSelect+` AND i.id = $1`, id))
		if err != nil {
			return err
		}

		tag, err := q.Exec(ctx, `
			UPDATE items
			SET sku = $2, name = $3, category_id = $4, unit_id = $5, min_qty = $6::numeric,
			    cost = $7::numeric, warehouse = NULLIF($8, ''), notes = NULLIF($9, ''), active = $10,
			    updated_at = now()
			WHERE id = $1 AND deleted_at IS NULL`,
			id, strings.ToUpper(strings.TrimSpace(in.SKU)), in.Name, in.CategoryID, in.UnitID,
			in.MinQty, in.Cost, in.Warehouse, in.Notes, in.Active)
		if err != nil {
			return mapConflict(err)
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}

		return audit.Record(ctx, q, audit.Entry{
			TenantID: tenantID, ActorID: actor.ID, ActorName: actor.Name,
			Action: "inv.item.update", EntityType: "item", EntityID: fmt.Sprint(id),
			Summary: "Memperbarui barang " + in.Name,
			Before:  map[string]any{"name": before.Name, "min_qty": before.MinQty, "cost": before.Cost, "active": before.Active},
			After:   map[string]any{"name": in.Name, "min_qty": in.MinQty, "cost": in.Cost, "active": in.Active},
			IP:      actor.IP, UserAgent: actor.UserAgent,
		})
	})
}

func (s *Store) ArchiveItem(ctx context.Context, tenantID, id int64, actor ActorInfo) error {
	return s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		tag, err := q.Exec(ctx, `
			UPDATE items SET deleted_at = now(), updated_at = now() WHERE id = $1 AND deleted_at IS NULL`, id)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		return nil
	})
}

func (s *Store) Stats(ctx context.Context, tenantID int64) (Stats, error) {
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) (Stats, error) {
		var st Stats
		err := q.QueryRow(ctx, `
			SELECT count(*),
			       count(*) FILTER (WHERE min_qty > 0 AND stock_qty <= min_qty),
			       count(*) FILTER (WHERE active),
			       coalesce(sum(stock_qty * cost), 0)::bigint,
			       (SELECT count(*) FROM stock_movements)
			FROM items WHERE deleted_at IS NULL`).
			Scan(&st.Items, &st.LowStock, &st.Active, &st.StockValue, &st.Movements)
		return st, err
	})
}

// ---------------------------------------------------------------- movements

// CountMovements mirrors ListMovements.
func (s *Store) CountMovements(ctx context.Context, tenantID, itemID int64) (int, error) {
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) (int, error) {
		var total int
		err := q.QueryRow(ctx, `
			SELECT count(*) FROM stock_movements
			WHERE ($1 = 0 OR item_id = $1)`, itemID).Scan(&total)
		return total, err
	})
}

// PostMovement records a stock in/out. It locks the item row, refuses an
// overdraft, keeps a weighted-average cost on inbound receipts and writes the
// ledger row — all in one transaction.
func (s *Store) PostMovement(ctx context.Context, tenantID int64, actor ActorInfo, in MovementInput) (Item, error) {
	var item Item
	err := s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		if err := postMovement(ctx, q, tenantID, actor, in); err != nil {
			return err
		}
		var err error
		item, err = scanItem(q.QueryRow(ctx, itemSelect+` AND i.id = $1`, in.ItemID))
		return err
	})
	return item, err
}

// PostMovementInTx records a movement inside a caller's transaction, so a module
// like work orders can consume materials atomically with its own writes.
func (s *Store) PostMovementInTx(ctx context.Context, q db.Querier, tenantID int64, actor ActorInfo, in MovementInput) error {
	return postMovement(ctx, q, tenantID, actor, in)
}

func postMovement(ctx context.Context, q db.Querier, tenantID int64, actor ActorInfo, in MovementInput) error {
	if in.Qty <= 0 {
		return errors.New("jumlah harus lebih dari nol")
	}
	if in.Direction != "in" && in.Direction != "out" {
		return errors.New("arah transaksi tidak dikenal")
	}

	var (
		currentQty  float64
		currentCost int64
		name        string
		unitName    string
	)
	// Row lock: concurrent movements on the same item are serialised here.
	if err := q.QueryRow(ctx, `
		SELECT i.stock_qty::float8, i.cost::bigint, i.name, coalesce(u.name, '')
		FROM items i LEFT JOIN units u ON u.id = i.unit_id
		WHERE i.id = $1 AND i.deleted_at IS NULL FOR UPDATE OF i`, in.ItemID).
		Scan(&currentQty, &currentCost, &name, &unitName); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}

	if in.Direction == "out" && in.Qty > currentQty {
		return fmt.Errorf("%w: %s tersedia %s %s",
			ErrInsufficientStock, name, formatQty(currentQty), unitName)
	}

	newCost := currentCost
	if in.Direction == "in" && in.UnitCost != nil && *in.UnitCost > 0 {
		// Weighted average, so valuation follows what was actually paid.
		totalQty := currentQty + in.Qty
		if totalQty > 0 {
			newCost = int64((currentQty*float64(currentCost) + in.Qty*float64(*in.UnitCost)) / totalQty)
		} else {
			newCost = *in.UnitCost
		}
	}

	delta := in.Qty
	if in.Direction == "out" {
		delta = -in.Qty
	}

	if _, err := q.Exec(ctx, `
		UPDATE items SET stock_qty = stock_qty + $2::numeric, cost = $3::numeric, updated_at = now()
		WHERE id = $1`, in.ItemID, delta, newCost); err != nil {
		return err
	}

	if _, err := q.Exec(ctx, `
		INSERT INTO stock_movements (tenant_id, item_id, direction, qty, unit_cost, ref_type, ref_id, note, actor_id)
		VALUES ($1, $2, $3, $4::numeric, $5::numeric, $6, $7, NULLIF($8, ''), $9)`,
		tenantID, in.ItemID, in.Direction, in.Qty, in.UnitCost, in.RefType, in.RefID, in.Note, actor.ID); err != nil {
		return err
	}

	return audit.Record(ctx, q, audit.Entry{
		TenantID: tenantID, ActorID: actor.ID, ActorName: actor.Name,
		Action: "inv.stock." + in.Direction, EntityType: "item", EntityID: fmt.Sprint(in.ItemID),
		Summary: fmt.Sprintf("Stok %s %s %s %s (%s)",
			DirectionLabel(in.Direction), formatQty(in.Qty), unitName, name, RefLabel(in.RefType)),
		After: map[string]any{
			"item_id": in.ItemID, "direction": in.Direction, "qty": in.Qty,
			"ref_type": in.RefType, "note": in.Note,
		},
		IP: actor.IP, UserAgent: actor.UserAgent,
	})
}

func (s *Store) ListMovements(ctx context.Context, tenantID int64, itemID int64, limit, offset int) ([]Movement, error) {
	if limit <= 0 {
		limit = 100
	}
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) ([]Movement, error) {
		rows, err := q.Query(ctx, `
			SELECT m.id, m.item_id, i.name, i.sku, coalesce(u.name, ''), m.direction, m.qty::float8,
			       m.unit_cost::bigint, m.ref_type, m.ref_id, coalesce(m.note, ''), coalesce(us.name, 'Sistem'),
			       m.created_at
			FROM stock_movements m
			JOIN items i ON i.id = m.item_id
			LEFT JOIN units u ON u.id = i.unit_id
			LEFT JOIN users us ON us.id = m.actor_id
			WHERE ($1 = 0 OR m.item_id = $1)
			ORDER BY m.id DESC
			LIMIT $2 OFFSET $3`, itemID, limit, offset)
		if err != nil {
			return nil, err
		}
		defer rows.Close()

		var out []Movement
		for rows.Next() {
			var m Movement
			if err := rows.Scan(&m.ID, &m.ItemID, &m.ItemName, &m.SKU, &m.UnitName, &m.Direction, &m.Qty,
				&m.UnitCost, &m.RefType, &m.RefID, &m.Note, &m.Actor, &m.CreatedAt); err != nil {
				return nil, err
			}
			out = append(out, m)
		}
		return out, rows.Err()
	})
}

// StockCard is the movement history with a running balance (kartu stok).
func (s *Store) StockCard(ctx context.Context, tenantID, itemID int64) (Item, []Movement, error) {
	var (
		item      Item
		movements []Movement
	)
	err := s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		var err error
		item, err = scanItem(q.QueryRow(ctx, itemSelect+` AND i.id = $1`, itemID))
		if err != nil {
			return err
		}

		rows, err := q.Query(ctx, `
			SELECT id, item_id, '' , '', '', direction, qty::float8, unit_cost::bigint, ref_type, ref_id,
			       coalesce(note, ''), '', created_at,
			       sum(CASE WHEN direction = 'in' THEN qty ELSE -qty END) OVER (ORDER BY id)::float8 AS balance
			FROM stock_movements
			WHERE item_id = $1
			ORDER BY id`, itemID)
		if err != nil {
			return err
		}
		defer rows.Close()

		for rows.Next() {
			var m Movement
			if err := rows.Scan(&m.ID, &m.ItemID, &m.ItemName, &m.SKU, &m.UnitName, &m.Direction, &m.Qty,
				&m.UnitCost, &m.RefType, &m.RefID, &m.Note, &m.Actor, &m.CreatedAt, &m.Balance); err != nil {
				return err
			}
			movements = append(movements, m)
		}
		return rows.Err()
	})
	return item, movements, err
}

// ConsistencyMismatches lists items whose cached balance differs from the ledger
// — the invariant the test suite asserts.
func (s *Store) ConsistencyMismatches(ctx context.Context, tenantID int64) ([]string, error) {
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) ([]string, error) {
		rows, err := q.Query(ctx, `
			SELECT i.sku || ' ' || i.name || ': saldo ' || i.stock_qty::text || ' vs mutasi ' || coalesce(sum(
				CASE WHEN m.direction = 'in' THEN m.qty ELSE -m.qty END), 0)::text
			FROM items i
			LEFT JOIN stock_movements m ON m.item_id = i.id
			WHERE i.deleted_at IS NULL
			GROUP BY i.id
			HAVING i.stock_qty <> coalesce(sum(CASE WHEN m.direction = 'in' THEN m.qty ELSE -m.qty END), 0)`)
		if err != nil {
			return nil, err
		}
		defer rows.Close()

		var out []string
		for rows.Next() {
			var line string
			if err := rows.Scan(&line); err != nil {
				return nil, err
			}
			out = append(out, line)
		}
		return out, rows.Err()
	})
}
