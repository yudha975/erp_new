package main

import (
	"context"
	"fmt"

	"axerp/internal/platform/db"
)

// seedFinance installs the recurring bills, a few months of operational cash, and
// the owner's private book — including one injection, so the bridge between the
// two books is visible from day one. It also backfills the cash-in for every sales
// order payment that was recorded before the cash book existed.
func seedFinance(ctx context.Context, d *db.DB, tenantID int64) error {
	if err := seedCashCategories(ctx, d, tenantID); err != nil {
		return err
	}
	if err := seedBills(ctx, d, tenantID); err != nil {
		return err
	}
	if err := backfillSoPayments(ctx, d, tenantID); err != nil {
		return err
	}
	if err := seedCashDemo(ctx, d, tenantID); err != nil {
		return err
	}
	return seedOwnerDemo(ctx, d, tenantID)
}

func seedBills(ctx context.Context, d *db.DB, tenantID int64) error {
	bills := []struct {
		Name       string
		Vendor     string
		Amount     int64
		DueDay     int
		RemindDays int
		Category   string
	}{
		{"Sewa Ruko", "Pemilik Ruko Cibaduyut", 3_000_000, 1, 5, "Tagihan Rutin"},
		{"Internet Backbone", "ISP Upstream Nusantara", 4_500_000, 5, 3, "Tagihan Rutin"},
		{"Listrik Kantor", "PLN", 1_250_000, 20, 3, "Tagihan Rutin"},
		{"Air PDAM", "PDAM Kota Bandung", 350_000, 15, 2, "Tagihan Rutin"},
	}

	for _, b := range bills {
		var exists bool
		if err := d.Pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM bills WHERE tenant_id = $1 AND name = $2)`,
			tenantID, b.Name).Scan(&exists); err != nil {
			return err
		}
		if exists {
			continue
		}

		if _, err := d.Pool.Exec(ctx, `
			INSERT INTO bills (tenant_id, name, vendor, amount, due_day, recurrence, start_month,
			                   category_id, remind_days, active, created_by)
			VALUES ($1, $2, $3, $4::numeric, $5, 'monthly', 1,
			        (SELECT id FROM cash_categories
			         WHERE tenant_id = $1 AND scope = 'operational' AND direction = 'out' AND name = $6),
			        $7, true,
			        (SELECT id FROM users WHERE tenant_id = $1 AND username = 'owner'))`,
			tenantID, b.Name, b.Vendor, b.Amount, b.DueDay, b.Category, b.RemindDays); err != nil {
			return fmt.Errorf("seed bill %s: %w", b.Name, err)
		}
	}
	return nil
}

// backfillSoPayments books the cash-in for sales order payments that predate the
// finance module, so the demo cash book reconciles with the orders.
func backfillSoPayments(ctx context.Context, d *db.DB, tenantID int64) error {
	_, err := d.Pool.Exec(ctx, `
		INSERT INTO cash_transactions (tenant_id, trx_date, direction, category_id, amount,
		                               description, ref_type, ref_id, created_by)
		SELECT p.tenant_id, p.paid_at, 'in',
		       (SELECT id FROM cash_categories
		        WHERE tenant_id = p.tenant_id AND scope = 'operational' AND direction = 'in'
		          AND name = 'Pembayaran Pelanggan'),
		       p.amount, 'Pembayaran sales order — ' || c.name, 'so_payment', p.id, p.recorded_by
		FROM so_payments p
		LEFT JOIN sales_orders o ON o.id = p.so_id
		LEFT JOIN customers c ON c.id = o.customer_id
		WHERE p.tenant_id = $1
		  AND NOT EXISTS (
		      SELECT 1 FROM cash_transactions t
		      WHERE t.tenant_id = p.tenant_id AND t.ref_type = 'so_payment' AND t.ref_id = p.id)`,
		tenantID)
	return err
}

func seedCashDemo(ctx context.Context, d *db.DB, tenantID int64) error {
	var count int
	if err := d.Pool.QueryRow(ctx, `
		SELECT count(*) FROM cash_transactions WHERE tenant_id = $1 AND ref_type = 'manual'`, tenantID).Scan(&count); err != nil {
		return err
	}
	if count > 0 {
		return nil
	}

	type entry struct {
		DaysAgo     int
		Direction   string
		Category    string
		Amount      int64
		Description string
		By          string
	}

	entries := []entry{
		{88, "in", "Pendapatan Lain", 1_750_000, "Pemasangan titik tambahan (jasa)", "owner"},
		{72, "out", "Pembelian Barang", 2_850_000, "Beli 10 modem GPON ZTE dari distributor", "cs"},
		{70, "out", "Biaya Operasional", 425_000, "Cetak kartu tagihan & materai", "cs"},
		{61, "out", "Transport & Perjalanan", 380_000, "BBM teknisi pemasangan luar kota", "teknisi"},
		{45, "in", "Pendapatan Lain", 900_000, "Jasa konfigurasi jaringan kantor pelanggan", "owner"},
		{38, "out", "Pembelian Barang", 4_200_000, "Restok kabel drop 1000 m", "cs"},
		{33, "out", "Fee Teknisi & Sales", 1_500_000, "Fee pemasangan tim lapangan", "owner"},
		{27, "out", "Reimbursement", 185_000, "Reimbursement klaim transport teknisi", "hr"},
		{19, "out", "Biaya Operasional", 640_000, "Perbaikan AC ruang server", "cs"},
		{12, "in", "Penjualan Perangkat", 1_450_000, "Penjualan 5 unit router bekas", "cs"},
		{8, "out", "Pembelian Barang", 1_180_000, "Beli patchcord & konektor SC/APC", "cs"},
		{4, "out", "Biaya Operasional", 275_000, "Konsumsi rapat & air minum kantor", "cs"},
		{2, "out", "Transport & Perjalanan", 320_000, "Kunjungan pelanggan komplain", "cs"},
		{1, "in", "Pendapatan Lain", 600_000, "Sewa tiang bersama penyedia lain", "owner"},
	}

	for _, e := range entries {
		if _, err := d.Pool.Exec(ctx, `
			INSERT INTO cash_transactions (tenant_id, trx_date, direction, category_id, amount,
			                               description, ref_type, created_by)
			VALUES ($1, CURRENT_DATE - make_interval(days => $2), $3,
			        (SELECT id FROM cash_categories
			         WHERE tenant_id = $1 AND scope = 'operational' AND direction = $3 AND name = $4),
			        $5::numeric, $6, 'manual',
			        (SELECT id FROM users WHERE tenant_id = $1 AND username = $7))`,
			tenantID, e.DaysAgo, e.Direction, e.Category, e.Amount, e.Description, e.By); err != nil {
			return fmt.Errorf("seed cash %q: %w", e.Description, err)
		}
	}
	return nil
}

func seedOwnerDemo(ctx context.Context, d *db.DB, tenantID int64) error {
	var count int
	if err := d.Pool.QueryRow(ctx, `SELECT count(*) FROM owner_transactions WHERE tenant_id = $1`, tenantID).
		Scan(&count); err != nil {
		return err
	}
	if count > 0 {
		return nil
	}

	personal := []struct {
		DaysAgo     int
		Type        string
		Category    string
		Amount      int64
		Description string
	}{
		{83, "personal_income", "Pendapatan Owner", 25_000_000, "Bagi hasil usaha bulan lalu"},
		{76, "personal_expense", "Pengeluaran Pribadi", 4_500_000, "Kebutuhan rumah tangga"},
		{58, "personal_income", "Pendapatan Owner", 18_000_000, "Pendapatan lain-lain owner"},
		{41, "personal_expense", "Pengeluaran Pribadi", 6_200_000, "Cicilan kendaraan"},
		{23, "personal_income", "Pendapatan Owner", 21_000_000, "Bagi hasil usaha"},
		{9, "personal_expense", "Pajak & BPJS", 1_850_000, "Pajak pribadi & BPJS keluarga"},
	}
	for _, p := range personal {
		if _, err := d.Pool.Exec(ctx, `
			INSERT INTO owner_transactions (tenant_id, trx_date, type, category_id, amount, description, created_by)
			VALUES ($1, CURRENT_DATE - make_interval(days => $2), $3,
			        (SELECT id FROM cash_categories
			         WHERE tenant_id = $1 AND scope = 'owner'
			           AND direction = CASE WHEN $3 = 'personal_income' THEN 'in' ELSE 'out' END
			           AND name = $4),
			        $5::numeric, $6,
			        (SELECT id FROM users WHERE tenant_id = $1 AND username = 'owner'))`,
			tenantID, p.DaysAgo, p.Type, p.Category, p.Amount, p.Description); err != nil {
			return fmt.Errorf("seed owner %q: %w", p.Description, err)
		}
	}

	// One injection, written exactly the way the app does it: owner side, company
	// side, and the link between them.
	var ownerID int64
	if err := d.Pool.QueryRow(ctx, `
		INSERT INTO owner_transactions (tenant_id, trx_date, type, category_id, amount, description, created_by)
		VALUES ($1, CURRENT_DATE - 14, 'injection',
		        (SELECT id FROM cash_categories
		         WHERE tenant_id = $1 AND scope = 'owner' AND direction = 'out'
		           AND name = 'Injeksi ke Perusahaan'),
		        15_000_000::numeric, 'Tambahan modal untuk penarikan kabel ODP baru',
		        (SELECT id FROM users WHERE tenant_id = $1 AND username = 'owner'))
		RETURNING id`, tenantID).Scan(&ownerID); err != nil {
		return fmt.Errorf("seed injection: %w", err)
	}

	var cashID int64
	if err := d.Pool.QueryRow(ctx, `
		INSERT INTO cash_transactions (tenant_id, trx_date, direction, category_id, amount,
		                               description, ref_type, ref_id, created_by)
		VALUES ($1, CURRENT_DATE - 14, 'in',
		        (SELECT id FROM cash_categories
		         WHERE tenant_id = $1 AND scope = 'operational' AND direction = 'in' AND name = 'Injeksi Owner'),
		        15_000_000::numeric, 'Injeksi dari owner: Tambahan modal untuk penarikan kabel ODP baru',
		        'owner_injection', $2,
		        (SELECT id FROM users WHERE tenant_id = $1 AND username = 'owner'))
		RETURNING id`, tenantID, ownerID).Scan(&cashID); err != nil {
		return fmt.Errorf("seed injection cash: %w", err)
	}

	_, err := d.Pool.Exec(ctx, `UPDATE owner_transactions SET cash_transaction_id = $2 WHERE id = $1`, ownerID, cashID)
	return err
}

// seedCashCategories installs the chart of accounts. Migration 0015 does the same, but
// only for tenants that exist when it runs, and a new database has none yet.
func seedCashCategories(ctx context.Context, d *db.DB, tenantID int64) error {
	categories := []struct {
		Scope, Direction, Name string
		SortOrder              int
	}{
		{"operational", "in", "Pembayaran Pelanggan", 10},
		{"operational", "in", "Injeksi Owner", 20},
		{"operational", "in", "Penjualan Perangkat", 30},
		{"operational", "in", "Pendapatan Lain", 40},
		{"operational", "out", "Tagihan Rutin", 10},
		{"operational", "out", "Pembelian Barang", 20},
		{"operational", "out", "Fee Teknisi & Sales", 30},
		{"operational", "out", "Reimbursement", 40},
		{"operational", "out", "Transport & Perjalanan", 50},
		{"operational", "out", "Biaya Operasional", 60},
		{"operational", "out", "Lain-lain", 70},
		{"owner", "in", "Pendapatan Owner", 10},
		{"owner", "in", "Pencairan Modal", 20},
		{"owner", "out", "Pengeluaran Pribadi", 10},
		{"owner", "out", "Injeksi ke Perusahaan", 20},
		{"owner", "out", "Gaji Karyawan", 30},
		{"owner", "out", "Pajak & BPJS", 40},
	}
	for _, c := range categories {
		if _, err := d.Pool.Exec(ctx, `
			INSERT INTO cash_categories (tenant_id, scope, direction, name, sort_order)
			VALUES ($1, $2, $3, $4, $5)
			ON CONFLICT (tenant_id, scope, direction, name) DO NOTHING`,
			tenantID, c.Scope, c.Direction, c.Name, c.SortOrder); err != nil {
			return fmt.Errorf("seed cash category %s: %w", c.Name, err)
		}
	}
	return nil
}
