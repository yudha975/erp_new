package main

import (
	"context"
	"fmt"

	"axerp/internal/platform/db"
)

// seedInventory installs item master data with opening balances (recorded as
// movements, never as a bare stock number), plus a small asset registry with
// devices already installed at seeded customers.
func seedInventory(ctx context.Context, d *db.DB, tenantID int64) error {
	categories := []struct {
		Name string
	}{
		{"Kabel"}, {"Modem & ONT"}, {"Router"}, {"Aksesoris"}, {"Perangkat Aktif"},
	}
	for _, c := range categories {
		if _, err := d.Pool.Exec(ctx, `
			INSERT INTO item_categories (tenant_id, name) VALUES ($1, $2)
			ON CONFLICT (tenant_id, name) DO NOTHING`, tenantID, c.Name); err != nil {
			return err
		}
	}

	units := []string{"pcs", "meter", "roll", "unit", "box", "set"}
	for _, u := range units {
		if _, err := d.Pool.Exec(ctx, `
			INSERT INTO units (tenant_id, name) VALUES ($1, $2)
			ON CONFLICT (tenant_id, name) DO NOTHING`, tenantID, u); err != nil {
			return err
		}
	}

	items := []struct {
		SKU      string
		Name     string
		Category string
		Unit     string
		MinQty   float64
		Cost     int64
		Opening  float64
	}{
		{"KBL-DROP-2C", "Kabel Drop 2 Core", "Kabel", "meter", 500, 3_500, 1200},
		{"KBL-FO-1C", "Kabel Fiber Optic 1 Core", "Kabel", "meter", 800, 2_800, 2400},
		{"MOD-GPON-ZTE", "Modem GPON ZTE F670L", "Modem & ONT", "pcs", 15, 285_000, 8},
		{"MOD-ONT-HG8145", "ONT Huawei HG8145V5", "Modem & ONT", "pcs", 10, 310_000, 12},
		{"RTR-RB750", "Router Mikrotik RB750Gr3", "Router", "pcs", 5, 720_000, 6},
		{"RTR-RB2011", "Router Mikrotik RB2011", "Router", "pcs", 3, 1_450_000, 4},
		{"AKS-SC-APC", "Konektor SC/APC", "Aksesoris", "pcs", 100, 4_200, 45},
		{"AKS-ROSET", "Roset Fiber", "Aksesoris", "pcs", 80, 12_500, 62},
		{"AKS-ODP-8", "ODP 8 Core", "Perangkat Aktif", "unit", 4, 385_000, 5},
		{"AKS-PATCHCORD", "Patchcord SC/APC 3m", "Aksesoris", "pcs", 50, 18_000, 90},
	}

	for _, it := range items {
		var itemID int64
		err := d.Pool.QueryRow(ctx, `SELECT id FROM items WHERE tenant_id = $1 AND sku = $2`, tenantID, it.SKU).
			Scan(&itemID)
		if err == nil {
			continue
		}

		if err := d.Pool.QueryRow(ctx, `
			INSERT INTO items (tenant_id, sku, name, category_id, unit_id, min_qty, cost, warehouse)
			VALUES ($1, $2, $3,
			        (SELECT id FROM item_categories WHERE tenant_id = $1 AND name = $4),
			        (SELECT id FROM units WHERE tenant_id = $1 AND name = $5),
			        $6::numeric, $7::numeric, 'Gudang Utama')
			RETURNING id`,
			tenantID, it.SKU, it.Name, it.Category, it.Unit, it.MinQty, it.Cost).Scan(&itemID); err != nil {
			return fmt.Errorf("seed item %s: %w", it.SKU, err)
		}

		// Opening balance goes through the ledger so the invariant holds.
		if it.Opening > 0 {
			if _, err := d.Pool.Exec(ctx, `
				INSERT INTO stock_movements (tenant_id, item_id, direction, qty, unit_cost, ref_type, note)
				VALUES ($1, $2, 'in', $3::numeric, $4::numeric, 'adjustment', 'Saldo awal')`,
				tenantID, itemID, it.Opening, it.Cost); err != nil {
				return err
			}
			if _, err := d.Pool.Exec(ctx, `
				UPDATE items SET stock_qty = stock_qty + $2::numeric WHERE id = $1`,
				itemID, it.Opening); err != nil {
				return err
			}
		}
	}

	assetCategories := []string{"Modem & ONT", "Router", "Perangkat Aktif", "Aksesoris"}
	for _, name := range assetCategories {
		if _, err := d.Pool.Exec(ctx, `
			INSERT INTO asset_categories (tenant_id, name) VALUES ($1, $2)
			ON CONFLICT (tenant_id, name) DO NOTHING`, tenantID, name); err != nil {
			return err
		}
	}

	assets := []struct {
		Code      string
		Name      string
		Category  string
		Serial    string
		Brand     string
		Purchased string
		Cost      int64
		Condition string
		Customer  string // customer code when installed
	}{
		{"AST-000001", "Modem GPON ZTE F670L", "Modem & ONT", "SN-GPON-0011", "ZTE", "2024-03-10", 285_000, "aktif", "CUST-000001"},
		{"AST-000002", "Modem GPON ZTE F670L", "Modem & ONT", "SN-GPON-0012", "ZTE", "2024-05-18", 285_000, "aktif", "CUST-000002"},
		{"AST-000003", "Router Mikrotik RB2011", "Router", "RB2011-0091", "Mikrotik", "2023-11-01", 1_450_000, "aktif", "CUST-000003"},
		{"AST-000004", "ONT Huawei HG8145V5", "Modem & ONT", "SN-HG-0034", "Huawei", "2024-08-05", 310_000, "aktif", "CUST-000005"},
		{"AST-000005", "Switch TP-Link 8 Port", "Perangkat Aktif", "SW-8P-0017", "TP-Link", "2024-02-20", 420_000, "aktif", ""},
		{"AST-000006", "Modem GPON ZTE F670L", "Modem & ONT", "SN-GPON-0090", "ZTE", "2023-09-14", 285_000, "rusak", ""},
	}

	for _, a := range assets {
		var exists bool
		if err := d.Pool.QueryRow(ctx, `
			SELECT EXISTS (SELECT 1 FROM assets WHERE tenant_id = $1 AND code = $2)`, tenantID, a.Code).
			Scan(&exists); err != nil {
			return err
		}
		if exists {
			continue
		}

		var assetID int64
		if err := d.Pool.QueryRow(ctx, `
			INSERT INTO assets (tenant_id, code, name, category_id, serial_no, brand, purchase_date, cost,
			                    condition, warehouse, customer_id)
			VALUES ($1, $2, $3,
			        (SELECT id FROM asset_categories WHERE tenant_id = $1 AND name = $4),
			        $5, $6, $7::date, $8::numeric, $9, 'Gudang Utama',
			        (SELECT id FROM customers WHERE tenant_id = $1 AND code = NULLIF($10, '') AND deleted_at IS NULL))
			RETURNING id`,
			tenantID, a.Code, a.Name, a.Category, a.Serial, a.Brand, a.Purchased, a.Cost, a.Condition, a.Customer).
			Scan(&assetID); err != nil {
			return fmt.Errorf("seed asset %s: %w", a.Code, err)
		}

		if a.Customer != "" {
			if _, err := d.Pool.Exec(ctx, `
				INSERT INTO asset_assignments (tenant_id, asset_id, customer_id, note)
				SELECT $1, $2, c.id, 'Pemasangan awal'
				FROM customers c WHERE c.tenant_id = $1 AND c.code = $3`,
				tenantID, assetID, a.Customer); err != nil {
				return err
			}
		}
	}

	// Keep the asset sequence ahead of the seeded codes.
	if _, err := d.Pool.Exec(ctx, `
		UPDATE number_sequences SET next_number = GREATEST(next_number, 7)
		WHERE tenant_id = $1 AND code = 'asset'`, tenantID); err != nil {
		return err
	}
	return nil
}
