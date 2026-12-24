package inventory

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"

	"axerp/internal/platform/audit"
	"axerp/internal/platform/db"
)

type AssetCategory struct {
	ID     int64
	Name   string
	Assets int
}

type Asset struct {
	ID            int64
	Code          string
	Name          string
	CategoryID    *int64
	CategoryName  string
	SerialNo      string
	Brand         string
	PurchaseDate  *string
	Cost          int64
	Condition     string
	Warehouse     string
	CustomerID    *int64
	CustomerName  string
	CustomerCode  string
	WOID          *int64
	PhotoID       *int64
	Notes         string
	AssignedSince *string
	CreatedAt     string
}

type AssetInput struct {
	Code         string
	Name         string
	CategoryID   *int64
	SerialNo     string
	Brand        string
	PurchaseDate string
	Cost         int64
	Condition    string
	Warehouse    string
	PhotoID      *int64
	Notes        string
}

type AssetAssignment struct {
	ID            int64
	CustomerID    *int64
	CustomerName  string
	AssignedAt    string
	ReturnedAt    *string
	ConditionBack string
	Note          string
	Actor         string
}

type AssetFilter struct {
	Search    string
	Category  int64
	Condition string
	Placement string // installed | warehouse

	Limit  int
	Offset int
}

type AssetStats struct {
	Total     int
	Aktif     int
	Rusak     int
	Hilang    int
	Installed int
	Value     int64
}

func ConditionLabel(condition string) string {
	switch condition {
	case "aktif":
		return "Aktif"
	case "rusak":
		return "Rusak"
	case "hilang":
		return "Hilang"
	default:
		return condition
	}
}

func ConditionTone(condition string) string {
	switch condition {
	case "aktif":
		return "success"
	case "rusak":
		return "warning"
	case "hilang":
		return "danger"
	default:
		return "neutral"
	}
}

// ---------------------------------------------------------------- categories

func (s *Store) ListAssetCategories(ctx context.Context, tenantID int64) ([]AssetCategory, error) {
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) ([]AssetCategory, error) {
		rows, err := q.Query(ctx, `
			SELECT c.id, c.name, (SELECT count(*) FROM assets a WHERE a.category_id = c.id AND a.deleted_at IS NULL)
			FROM asset_categories c ORDER BY c.name`)
		if err != nil {
			return nil, err
		}
		defer rows.Close()

		var out []AssetCategory
		for rows.Next() {
			var c AssetCategory
			if err := rows.Scan(&c.ID, &c.Name, &c.Assets); err != nil {
				return nil, err
			}
			out = append(out, c)
		}
		return out, rows.Err()
	})
}

func (s *Store) SaveAssetCategory(ctx context.Context, tenantID int64, actor ActorInfo, id int64, name string) error {
	return s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		if id == 0 {
			return q.QueryRow(ctx, `
				INSERT INTO asset_categories (tenant_id, name) VALUES ($1, $2) RETURNING id`,
				tenantID, name).Scan(&id)
		}
		tag, err := q.Exec(ctx, `UPDATE asset_categories SET name = $2 WHERE id = $1`, id, name)
		if err != nil {
			return mapConflict(err)
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		return nil
	})
}

func (s *Store) DeleteAssetCategory(ctx context.Context, tenantID, id int64, actor ActorInfo) error {
	return s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		var inUse int
		if err := q.QueryRow(ctx, `
			SELECT count(*) FROM assets WHERE category_id = $1 AND deleted_at IS NULL`, id).Scan(&inUse); err != nil {
			return err
		}
		if inUse > 0 {
			return fmt.Errorf("%w: kategori dipakai %d aset", ErrInUse, inUse)
		}
		tag, err := q.Exec(ctx, `DELETE FROM asset_categories WHERE id = $1`, id)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		return nil
	})
}

// ---------------------------------------------------------------- assets

const assetSelect = `
	SELECT a.id, a.code, a.name, a.category_id, coalesce(c.name, ''), coalesce(a.serial_no, ''),
	       coalesce(a.brand, ''), to_char(a.purchase_date, 'YYYY-MM-DD'), a.cost::bigint, a.condition,
	       coalesce(a.warehouse, ''), a.customer_id, coalesce(cu.name, ''), coalesce(cu.code, ''), a.wo_id,
	       a.photo_id, coalesce(a.notes, ''),
	       (SELECT to_char(min(ass.assigned_at), 'YYYY-MM-DD HH24:MI')
	        FROM asset_assignments ass
	        WHERE ass.asset_id = a.id AND ass.returned_at IS NULL),
	       to_char(a.created_at, 'YYYY-MM-DD')
	FROM assets a
	LEFT JOIN asset_categories c ON c.id = a.category_id
	LEFT JOIN customers cu ON cu.id = a.customer_id
	WHERE a.deleted_at IS NULL`

func scanAsset(row pgx.Row) (Asset, error) {
	var a Asset
	err := row.Scan(&a.ID, &a.Code, &a.Name, &a.CategoryID, &a.CategoryName, &a.SerialNo, &a.Brand,
		&a.PurchaseDate, &a.Cost, &a.Condition, &a.Warehouse, &a.CustomerID, &a.CustomerName,
		&a.CustomerCode, &a.WOID, &a.PhotoID, &a.Notes, &a.AssignedSince, &a.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Asset{}, ErrNotFound
	}
	return a, err
}

func (s *Store) ListAssets(ctx context.Context, tenantID int64, f AssetFilter) ([]Asset, error) {
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) ([]Asset, error) {
		rows, err := q.Query(ctx, assetSelect+`
		  AND ($1 = '' OR lower(a.name) LIKE '%' || lower($1) || '%'
		       OR lower(a.code) LIKE '%' || lower($1) || '%'
		       OR coalesce(a.serial_no, '') ILIKE '%' || $1 || '%'
		       OR lower(coalesce(cu.name, '')) LIKE '%' || lower($1) || '%')
		  AND ($2 = 0 OR a.category_id = $2)
		  AND ($3 = '' OR a.condition = $3)
		  AND ($4 = '' OR ($4 = 'installed' AND a.customer_id IS NOT NULL)
		               OR ($4 = 'warehouse' AND a.customer_id IS NULL))
		ORDER BY a.name
		LIMIT CASE WHEN $5 > 0 THEN $5 ELSE NULL END OFFSET $6`, f.Search, f.Category, f.Condition, f.Placement, f.Limit, f.Offset)
		if err != nil {
			return nil, err
		}
		defer rows.Close()

		var out []Asset
		for rows.Next() {
			asset, err := scanAsset(rows)
			if err != nil {
				return nil, err
			}
			out = append(out, asset)
		}
		return out, rows.Err()
	})
}

func (s *Store) GetAsset(ctx context.Context, tenantID, id int64) (Asset, error) {
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) (Asset, error) {
		return scanAsset(q.QueryRow(ctx, assetSelect+` AND a.id = $1`, id))
	})
}

func (s *Store) CreateAsset(ctx context.Context, tenantID int64, actor ActorInfo, in AssetInput) (int64, error) {
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) (int64, error) {
		code := strings.ToUpper(strings.TrimSpace(in.Code))
		if code == "" {
			generated, err := nextAssetCode(ctx, q, tenantID)
			if err != nil {
				return 0, err
			}
			code = generated
		}

		var id int64
		if err := q.QueryRow(ctx, `
			INSERT INTO assets (tenant_id, code, name, category_id, serial_no, brand, purchase_date,
			                    cost, condition, warehouse, photo_id, notes)
			VALUES ($1, $2, $3, $4, NULLIF($5, ''), NULLIF($6, ''), NULLIF($7, '')::date,
			        $8::numeric, $9, NULLIF($10, ''), $11, NULLIF($12, ''))
			RETURNING id`,
			tenantID, code, in.Name, in.CategoryID, in.SerialNo, in.Brand, in.PurchaseDate,
			in.Cost, in.Condition, in.Warehouse, in.PhotoID, in.Notes).Scan(&id); err != nil {
			return 0, mapConflict(err)
		}

		return id, audit.Record(ctx, q, audit.Entry{
			TenantID: tenantID, ActorID: actor.ID, ActorName: actor.Name,
			Action: "ast.asset.create", EntityType: "asset", EntityID: fmt.Sprint(id),
			Summary: fmt.Sprintf("Menambah aset %s (%s)", in.Name, code),
			After:   map[string]any{"code": code, "name": in.Name, "condition": in.Condition, "serial_no": in.SerialNo},
			IP:      actor.IP, UserAgent: actor.UserAgent,
		})
	})
}

func (s *Store) UpdateAsset(ctx context.Context, tenantID, id int64, actor ActorInfo, in AssetInput) error {
	return s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		before, err := scanAsset(q.QueryRow(ctx, assetSelect+` AND a.id = $1`, id))
		if err != nil {
			return err
		}

		photo := in.PhotoID
		if photo == nil {
			photo = before.PhotoID
		}

		tag, err := q.Exec(ctx, `
			UPDATE assets
			SET name = $2, category_id = $3, serial_no = NULLIF($4, ''), brand = NULLIF($5, ''),
			    purchase_date = NULLIF($6, '')::date, cost = $7::numeric, condition = $8,
			    warehouse = NULLIF($9, ''), photo_id = $10, notes = NULLIF($11, ''), updated_at = now()
			WHERE id = $1 AND deleted_at IS NULL`,
			id, in.Name, in.CategoryID, in.SerialNo, in.Brand, in.PurchaseDate, in.Cost,
			in.Condition, in.Warehouse, photo, in.Notes)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}

		return audit.Record(ctx, q, audit.Entry{
			TenantID: tenantID, ActorID: actor.ID, ActorName: actor.Name,
			Action: "ast.asset.update", EntityType: "asset", EntityID: fmt.Sprint(id),
			Summary: "Memperbarui aset " + in.Name,
			Before:  map[string]any{"name": before.Name, "condition": before.Condition, "serial_no": before.SerialNo, "cost": before.Cost},
			After:   map[string]any{"name": in.Name, "condition": in.Condition, "serial_no": in.SerialNo, "cost": in.Cost},
			IP:      actor.IP, UserAgent: actor.UserAgent,
		})
	})
}

func (s *Store) ArchiveAsset(ctx context.Context, tenantID, id int64, actor ActorInfo) error {
	return s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		tag, err := q.Exec(ctx, `
			UPDATE assets SET deleted_at = now(), updated_at = now() WHERE id = $1 AND deleted_at IS NULL`, id)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		return nil
	})
}

// CountAssets mirrors ListAssets so the pager's total matches the filter.
func (s *Store) CountAssets(ctx context.Context, tenantID int64, f AssetFilter) (int, error) {
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) (int, error) {
		var total int
		err := q.QueryRow(ctx, `
			SELECT count(*) FROM assets a
			LEFT JOIN customers cu ON cu.id = a.customer_id
			WHERE a.deleted_at IS NULL
			  AND ($1 = '' OR lower(a.name) LIKE '%' || lower($1) || '%'
			       OR lower(a.code) LIKE '%' || lower($1) || '%'
			       OR coalesce(a.serial_no, '') ILIKE '%' || $1 || '%'
			       OR lower(coalesce(cu.name, '')) LIKE '%' || lower($1) || '%')
			  AND ($2 = 0 OR a.category_id = $2)
			  AND ($3 = '' OR a.condition = $3)
			  AND ($4 = '' OR ($4 = 'installed' AND a.customer_id IS NOT NULL)
			               OR ($4 = 'warehouse' AND a.customer_id IS NULL))`,
			f.Search, f.Category, f.Condition, f.Placement).Scan(&total)
		return total, err
	})
}

// AssignAsset installs an asset at a customer (or against a work order). Any
// open assignment is closed first, so the history never has two open rows.
func (s *Store) AssignAsset(ctx context.Context, tenantID, assetID int64, customerID, woID *int64, note string, actor ActorInfo) error {
	return s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		asset, err := scanAsset(q.QueryRow(ctx, assetSelect+` AND a.id = $1 FOR UPDATE OF a`, assetID))
		if err != nil {
			return err
		}
		if customerID != nil {
			var exists bool
			if err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM customers WHERE id = $1 AND deleted_at IS NULL)`,
				*customerID).Scan(&exists); err != nil {
				return err
			}
			if !exists {
				return fmt.Errorf("%w: pelanggan tidak ditemukan", ErrNotFound)
			}
		}

		if _, err := q.Exec(ctx, `
			UPDATE asset_assignments
			SET returned_at = now(), condition_on_return = $2,
			    note = coalesce(note, '') || CASE WHEN coalesce(note, '') = '' THEN '' ELSE ' | ' END || 'Dipindahkan'
			WHERE asset_id = $1 AND returned_at IS NULL`, assetID, asset.Condition); err != nil {
			return err
		}

		if _, err := q.Exec(ctx, `
			INSERT INTO asset_assignments (tenant_id, asset_id, customer_id, wo_id, note, actor_id)
			VALUES ($1, $2, $3, $4, NULLIF($5, ''), $6)`,
			tenantID, assetID, customerID, woID, note, actor.ID); err != nil {
			return err
		}

		if _, err := q.Exec(ctx, `
			UPDATE assets SET customer_id = $2, wo_id = $3, updated_at = now() WHERE id = $1`,
			assetID, customerID, woID); err != nil {
			return err
		}

		where := "gudang"
		if customerID != nil {
			var name string
			if err := q.QueryRow(ctx, `SELECT name FROM customers WHERE id = $1`, *customerID).Scan(&name); err == nil {
				where = "pelanggan " + name
			}
		}

		return audit.Record(ctx, q, audit.Entry{
			TenantID: tenantID, ActorID: actor.ID, ActorName: actor.Name,
			Action: "ast.asset.assign", EntityType: "asset", EntityID: fmt.Sprint(assetID),
			Summary: fmt.Sprintf("Menempatkan aset %s ke %s", asset.Name, where),
			After:   map[string]any{"customer_id": customerID, "wo_id": woID, "note": note},
			IP:      actor.IP, UserAgent: actor.UserAgent,
		})
	})
}

// ReturnAsset brings an asset back to the warehouse and records its condition.
func (s *Store) ReturnAsset(ctx context.Context, tenantID, assetID int64, conditionBack, note string, actor ActorInfo) error {
	return s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		asset, err := scanAsset(q.QueryRow(ctx, assetSelect+` AND a.id = $1 FOR UPDATE OF a`, assetID))
		if err != nil {
			return err
		}
		if asset.CustomerID == nil {
			return fmt.Errorf("%w: aset ini tidak sedang terpasang di pelanggan", ErrConflict)
		}

		if _, err := q.Exec(ctx, `
			UPDATE asset_assignments
			SET returned_at = now(), condition_on_return = $2, note = NULLIF($3, '')
			WHERE asset_id = $1 AND returned_at IS NULL`,
			assetID, conditionBack, note); err != nil {
			return err
		}

		newCondition := asset.Condition
		if conditionBack == "rusak" || conditionBack == "hilang" {
			newCondition = conditionBack
		}

		if _, err := q.Exec(ctx, `
			UPDATE assets SET customer_id = NULL, wo_id = NULL, condition = $2, updated_at = now()
			WHERE id = $1`, assetID, newCondition); err != nil {
			return err
		}

		return audit.Record(ctx, q, audit.Entry{
			TenantID: tenantID, ActorID: actor.ID, ActorName: actor.Name,
			Action: "ast.asset.return", EntityType: "asset", EntityID: fmt.Sprint(assetID),
			Summary: fmt.Sprintf("Menarik aset %s kembali ke gudang (kondisi %s)", asset.Name, ConditionLabel(conditionBack)),
			After:   map[string]any{"condition": newCondition, "condition_on_return": conditionBack, "note": note},
			IP:      actor.IP, UserAgent: actor.UserAgent,
		})
	})
}

func (s *Store) AssetHistory(ctx context.Context, tenantID, assetID int64) ([]AssetAssignment, error) {
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) ([]AssetAssignment, error) {
		rows, err := q.Query(ctx, `
			SELECT a.id, a.customer_id, coalesce(c.name, ''), to_char(a.assigned_at, 'YYYY-MM-DD HH24:MI'),
			       to_char(a.returned_at, 'YYYY-MM-DD HH24:MI'), coalesce(a.condition_on_return, ''),
			       coalesce(a.note, ''), coalesce(u.name, 'Sistem')
			FROM asset_assignments a
			LEFT JOIN customers c ON c.id = a.customer_id
			LEFT JOIN users u ON u.id = a.actor_id
			WHERE a.asset_id = $1
			ORDER BY a.assigned_at DESC`, assetID)
		if err != nil {
			return nil, err
		}
		defer rows.Close()

		var out []AssetAssignment
		for rows.Next() {
			var a AssetAssignment
			if err := rows.Scan(&a.ID, &a.CustomerID, &a.CustomerName, &a.AssignedAt, &a.ReturnedAt,
				&a.ConditionBack, &a.Note, &a.Actor); err != nil {
				return nil, err
			}
			out = append(out, a)
		}
		return out, rows.Err()
	})
}

func (s *Store) AssetStats(ctx context.Context, tenantID int64) (AssetStats, error) {
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) (AssetStats, error) {
		var st AssetStats
		err := q.QueryRow(ctx, `
			SELECT count(*),
			       count(*) FILTER (WHERE condition = 'aktif'),
			       count(*) FILTER (WHERE condition = 'rusak'),
			       count(*) FILTER (WHERE condition = 'hilang'),
			       count(*) FILTER (WHERE customer_id IS NOT NULL),
			       coalesce(sum(cost), 0)::bigint
			FROM assets WHERE deleted_at IS NULL`).
			Scan(&st.Total, &st.Aktif, &st.Rusak, &st.Hilang, &st.Installed, &st.Value)
		return st, err
	})
}

func nextAssetCode(ctx context.Context, q db.Querier, tenantID int64) (string, error) {
	var (
		prefix  string
		padding int
		number  int64
	)
	err := q.QueryRow(ctx, `
		UPDATE number_sequences SET next_number = next_number + 1
		WHERE tenant_id = $1 AND code = 'asset'
		RETURNING prefix, padding, next_number - 1`, tenantID).Scan(&prefix, &padding, &number)
	if errors.Is(err, pgx.ErrNoRows) {
		if err := q.QueryRow(ctx, `SELECT count(*) + 1 FROM assets`).Scan(&number); err != nil {
			return "", err
		}
		prefix, padding = "AST", 6
	} else if err != nil {
		return "", err
	}
	return fmt.Sprintf("%s-%0*d", prefix, padding, number), nil
}
