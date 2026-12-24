package main

import (
	"context"
	"fmt"

	"axerp/internal/platform/db"
)

// seedSales installs three demo orders covering the PRD flow: one ready to
// convert, one waiting on the manual coverage check, and one already converted
// into a work order mid-installation (material used, NOC data in, not activated).
func seedSales(ctx context.Context, d *db.DB, tenantID int64) error {
	if err := seedSalesOrders(ctx, d, tenantID); err != nil {
		return err
	}
	if err := seedDemoWorkOrder(ctx, d, tenantID); err != nil {
		return err
	}

	// Demonstrate the registration marker: a business signup that paid a signup fee,
	// and orders that did not.
	if err := seedRegistration(ctx, d, tenantID); err != nil {
		return err
	}

	// Keep the sequences ahead of the seeded numbers.
	if _, err := d.Pool.Exec(ctx, `
		UPDATE number_sequences SET next_number = GREATEST(next_number, 4)
		WHERE tenant_id = $1 AND code = 'sales_order'`, tenantID); err != nil {
		return err
	}
	_, err := d.Pool.Exec(ctx, `
		UPDATE number_sequences SET next_number = GREATEST(next_number, 2)
		WHERE tenant_id = $1 AND code = 'work_order'`, tenantID)
	return err
}

func seedSalesOrders(ctx context.Context, d *db.DB, tenantID int64) error {
	type orderSeed struct {
		Number       string
		CustomerCode string // "" means the customer does not exist yet (draft data only)
		Name         string
		Phone        string
		Address      string
		Package      string
		PaymentType  string
		DPAmount     int64
		TotalAmount  int64
		Coverage     string
		CoverageNote string
		TechNote     string
		CreatedBy    string
	}

	orders := []orderSeed{
		{
			Number: "SO-000001", CustomerCode: "CUST-000002",
			Name: "Siti Nurhaliza", Phone: "081234567802", Address: "Jl. Kartini No. 5, Cibaduyut",
			Package: "Home 30 Mbps", PaymentType: "dp", DPAmount: 150_000, TotalAmount: 325_000,
			Coverage: "covered", CoverageNote: "ODP-01 (42 m) masih ada 3 port kosong, jalur lurus.",
			TechNote: "Upgrade paket dari 10 ke 30 Mbps. Ganti modem lama.", CreatedBy: "cs",
		},
		{
			Number: "SO-000002",
			Name:   "Ahmad Fauzi", Phone: "081234567811", Address: "Kp. Cikarang RT 02/05, Soreang",
			Package: "Home 20 Mbps", PaymentType: "tunai", TotalAmount: 250_000,
			Coverage: "prospect", CoverageNote: "ODP terdekat 420 m, perlu penarikan kabel tambahan.",
			TechNote: "Calon pelanggan baru, rumah di belakang balai desa.", CreatedBy: "cs",
		},
	}

	for _, o := range orders {
		var exists bool
		if err := d.Pool.QueryRow(ctx, `
			SELECT EXISTS (SELECT 1 FROM sales_orders WHERE tenant_id = $1 AND number = $2)`, tenantID, o.Number).
			Scan(&exists); err != nil {
			return err
		}
		if exists {
			continue
		}

		if _, err := d.Pool.Exec(ctx, `
			INSERT INTO sales_orders (tenant_id, number, customer_id, customer_name, customer_phone,
			                          customer_address, package_id, payment_type, dp_amount, total_amount,
			                          status, coverage_status, coverage_note, coverage_checked_by,
			                          coverage_checked_at, technician_note, created_by)
			VALUES ($1, $2,
			        (SELECT id FROM customers WHERE tenant_id = $1 AND code = NULLIF($3, '')),
			        $4, $5, $6,
			        (SELECT id FROM packages WHERE tenant_id = $1 AND name = $7),
			        $8, $9::numeric, $10::numeric,
			        'pending', $11, $12,
			        (SELECT id FROM users WHERE tenant_id = $1 AND username = $13),
			        now(), $14,
			        (SELECT id FROM users WHERE tenant_id = $1 AND username = $13))`,
			tenantID, o.Number, o.CustomerCode, o.Name, o.Phone, o.Address, o.Package,
			o.PaymentType, o.DPAmount, o.TotalAmount, o.Coverage, o.CoverageNote, o.CreatedBy, o.TechNote); err != nil {
			return fmt.Errorf("seed sales order %s: %w", o.Number, err)
		}

		// The DP on the first order is already in the till.
		if o.DPAmount > 0 {
			if _, err := d.Pool.Exec(ctx, `
				INSERT INTO so_payments (tenant_id, so_id, kind, amount, paid_at, method, note, recorded_by)
				SELECT $1, so.id, 'dp', $2::numeric, CURRENT_DATE - 1, 'transfer', 'DP saat pemesanan',
				       (SELECT id FROM users WHERE tenant_id = $1 AND username = 'cs')
				FROM sales_orders so
				WHERE so.tenant_id = $1 AND so.number = $3`,
				tenantID, o.DPAmount, o.Number); err != nil {
				return fmt.Errorf("seed DP %s: %w", o.Number, err)
			}
		}
	}
	return nil
}

// seedDemoWorkOrder builds the third order and the work order it converted into,
// including a material draw that goes through the stock ledger. Every step is
// guarded on its own, so a partially written demo (e.g. after a failure halfway)
// is completed rather than skipped on the next run.
func seedDemoWorkOrder(ctx context.Context, d *db.DB, tenantID int64) error {
	var soID int64
	if err := d.Pool.QueryRow(ctx, `
		SELECT id FROM sales_orders WHERE tenant_id = $1 AND number = 'SO-000003'`, tenantID).Scan(&soID); err != nil {
		if err := d.Pool.QueryRow(ctx, `
			INSERT INTO sales_orders (tenant_id, number, customer_name, customer_phone, customer_address,
			                          shareloc_url, shareloc_lat, shareloc_lng, package_id, payment_type,
			                          dp_amount, total_amount, status, coverage_status, coverage_note,
			                          coverage_checked_by, coverage_checked_at, technician_note, created_by,
			                          converted_at)
			SELECT $1, 'SO-000003', 'Hendra Wijaya', '081234567805', 'Jl. Kenanga No. 21, Katapang',
			       'https://www.google.com/maps?q=-7.0200,107.5400', -7.0200, 107.5400,
			       (SELECT id FROM packages WHERE tenant_id = $1 AND name = 'Home 20 Mbps'),
			       'dp', 100_000::numeric, 250_000::numeric, 'aktif', 'covered',
			       'ODP-05 (35 m) tersedia 2 port, jalur sudah ada.',
			       (SELECT id FROM users WHERE tenant_id = $1 AND username = 'cs'), now() - INTERVAL '2 days',
			       'Pelanggan minta pemasangan pagi sebelum jam 09:00.',
			       (SELECT id FROM users WHERE tenant_id = $1 AND username = 'cs'),
			       now() - INTERVAL '1 day'
			FROM (SELECT 1) x
			RETURNING id`, tenantID).Scan(&soID); err != nil {
			return fmt.Errorf("seed converted order: %w", err)
		}
	}

	var paymentExists bool
	if err := d.Pool.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM so_payments WHERE so_id = $1)`, soID).Scan(&paymentExists); err != nil {
		return err
	}
	if !paymentExists {
		if _, err := d.Pool.Exec(ctx, `
			INSERT INTO so_payments (tenant_id, so_id, kind, amount, paid_at, method, note, recorded_by)
			VALUES ($1, $2, 'dp', 100000::numeric, CURRENT_DATE - 2, 'cash', 'DP tunai di kantor',
			        (SELECT id FROM users WHERE tenant_id = $1 AND username = 'cs'))`,
			tenantID, soID); err != nil {
			return err
		}
	}

	var woID int64
	if err := d.Pool.QueryRow(ctx, `
		SELECT id FROM work_orders WHERE tenant_id = $1 AND number = 'WO-000001'`, tenantID).Scan(&woID); err != nil {
		if err := d.Pool.QueryRow(ctx, `
			INSERT INTO work_orders (tenant_id, number, so_id, customer_id, type, status, scheduled_at,
			                         install_notes, created_by)
			SELECT $1, 'WO-000001', $2, c.id, 'instalasi', 'aktif', now() + INTERVAL '4 hours',
			       'Tarik drop core dari ODP-05 port 6, jarak ±35 m.',
			       (SELECT id FROM users WHERE tenant_id = $1 AND username = 'cs')
			FROM customers c
			WHERE c.tenant_id = $1 AND c.code = 'CUST-000005'
			RETURNING id`, tenantID, soID).Scan(&woID); err != nil {
			return fmt.Errorf("seed work order: %w", err)
		}
	}

	// Link the order back, as ConvertToWorkOrder does.
	if _, err := d.Pool.Exec(ctx, `
		UPDATE sales_orders SET wo_id = $2, customer_id = (SELECT customer_id FROM work_orders WHERE id = $2)
		WHERE id = $1`, soID, woID); err != nil {
		return err
	}

	// The NOC step is done; activation is left for the demo user to press.
	if _, err := d.Pool.Exec(ctx, `
		UPDATE customer_technical
		SET ip_address = '10.10.10.25', pppoe_user = 'hendra@axnet', router = 'RB750',
		    modem_sn = 'SN-GPON-0025', updated_at = now()
		WHERE customer_id = (SELECT customer_id FROM work_orders WHERE id = $1)`, woID); err != nil {
		return err
	}

	technicians := []string{"teknisi", "freelance"}
	for _, username := range technicians {
		if _, err := d.Pool.Exec(ctx, `
			INSERT INTO wo_technicians (tenant_id, wo_id, user_id)
			SELECT $1, $2, id FROM users WHERE tenant_id = $1 AND username = $3
			ON CONFLICT DO NOTHING`, tenantID, woID, username); err != nil {
			return err
		}
	}

	// Material draw: ledger movement + balance together, same as the app does.
	const materialQty = 35.0
	var (
		materialID   int64
		lineExists   bool
		movementDone bool
	)
	if err := d.Pool.QueryRow(ctx, `
		SELECT id FROM items WHERE tenant_id = $1 AND sku = 'KBL-DROP-2C'`, tenantID).Scan(&materialID); err != nil {
		return fmt.Errorf("seed material lookup: %w", err)
	}
	if err := d.Pool.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM wo_items WHERE wo_id = $1)`, woID).Scan(&lineExists); err != nil {
		return err
	}
	if err := d.Pool.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM stock_movements WHERE ref_type = 'wo' AND ref_id = $1)`, woID).
		Scan(&movementDone); err != nil {
		return err
	}
	if !lineExists || !movementDone {
		if !movementDone {
			if _, err := d.Pool.Exec(ctx, `
				INSERT INTO stock_movements (tenant_id, item_id, direction, qty, ref_type, ref_id, note, actor_id)
				VALUES ($1, $2, 'out', $3::numeric, 'wo', $4, 'Pemakaian material work order',
				        (SELECT id FROM users WHERE tenant_id = $1 AND username = 'teknisi'))`,
				tenantID, materialID, materialQty, woID); err != nil {
				return err
			}
			if _, err := d.Pool.Exec(ctx, `
				UPDATE items SET stock_qty = stock_qty - $2::numeric WHERE id = $1`, materialID, materialQty); err != nil {
				return err
			}
		}
		if !lineExists {
			if _, err := d.Pool.Exec(ctx, `
				INSERT INTO wo_items (tenant_id, wo_id, item_id, qty, note, created_by)
				VALUES ($1, $2, $3, $4::numeric, 'Drop core ke rumah pelanggan',
				        (SELECT id FROM users WHERE tenant_id = $1 AND username = 'teknisi'))`,
				tenantID, woID, materialID, materialQty); err != nil {
				return err
			}
		}
	}

	var logCount int
	if err := d.Pool.QueryRow(ctx, `SELECT count(*) FROM wo_logs WHERE wo_id = $1`, woID).Scan(&logCount); err != nil {
		return err
	}
	if logCount == 0 {
		logs := []struct {
			Action string
			Note   string
			By     string
			Mins   int
		}{
			{"created", "Dibuat dari sales order SO-000003", "cs", 1440},
			{"technician", "Teknisi Andi Saputra ditugaskan pekerjaan ini", "cs", 1430},
			{"scheduled", "Jadwal pemasangan hari ini", "cs", 1420},
			{"material", "35 meter Kabel Drop 2 Core", "teknisi", 60},
			{"notes", "Drop core terpasang, redaman -21 dBm. Menunggu konfigurasi NOC.", "teknisi", 45},
			{"technical", "IP 10.10.10.25 · PPPoE hendra@axnet", "owner", 20},
		}
		for _, l := range logs {
			if _, err := d.Pool.Exec(ctx, `
				INSERT INTO wo_logs (tenant_id, wo_id, actor_id, actor_name, action, note, created_at)
				SELECT $1, $2, u.id, u.name, $3, $4, now() - make_interval(mins => $5)
				FROM users u
				WHERE u.tenant_id = $1 AND u.username = $6`,
				tenantID, woID, l.Action, l.Note, l.Mins, l.By); err != nil {
				return err
			}
		}
	}
	return nil
}

// seedRegistration marks the demo clients that came in through a paid registration
// and the order that carried the signup fee, so both kinds are visible in the list.
func seedRegistration(ctx context.Context, d *db.DB, tenantID int64) error {
	if _, err := d.Pool.Exec(ctx, `
		UPDATE customers SET with_registration = true
		WHERE tenant_id = $1 AND code = 'CUST-000003'`, tenantID); err != nil {
		return err
	}
	if _, err := d.Pool.Exec(ctx, `
		UPDATE sales_orders SET with_registration = true, registration_fee = 150000::numeric
		WHERE tenant_id = $1 AND number IN ('SO-000003', 'SO-000002')`, tenantID); err != nil {
		return err
	}

	// Keep the client record in step with its orders: the marker normally travels
	// with the order at conversion, but these demo orders are marked directly.
	_, err := d.Pool.Exec(ctx, `
		UPDATE customers c SET with_registration = true
		WHERE c.tenant_id = $1 AND c.with_registration = false
		  AND EXISTS (
		      SELECT 1 FROM sales_orders so
		      WHERE so.customer_id = c.id AND so.with_registration AND so.status <> 'cancelled')`,
		tenantID)
	return err
}
