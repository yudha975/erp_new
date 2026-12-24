package main

import (
	"context"
	"fmt"

	"axerp/internal/platform/db"
)

// seedCustomers installs a package list plus a handful of customers, prospects
// and technical records so ticketing (M8) and sales (M9) have data to reference.
func seedCustomers(ctx context.Context, d *db.DB, tenantID int64) error {
	packages := []struct {
		Name  string
		Speed int
		Price int64
	}{
		{"Home 10 Mbps", 10, 175_000},
		{"Home 20 Mbps", 20, 250_000},
		{"Home 30 Mbps", 30, 325_000},
		{"Home 50 Mbps", 50, 450_000},
		{"Biz 100 Mbps", 100, 1_250_000},
	}
	for _, pkg := range packages {
		if _, err := d.Pool.Exec(ctx, `
			INSERT INTO packages (tenant_id, name, speed_mbps, monthly_price)
			VALUES ($1, $2, $3, $4::numeric)
			ON CONFLICT (tenant_id, name) DO NOTHING`,
			tenantID, pkg.Name, pkg.Speed, pkg.Price); err != nil {
			return fmt.Errorf("seed package %s: %w", pkg.Name, err)
		}
	}

	type customerSeed struct {
		Code      string
		Name      string
		Phone     string
		Address   string
		Village   string
		City      string
		Package   string
		Status    string
		Lat       float64
		Lng       float64
		Installed string
		IP        string
		PPPoEUser string
		Router    string
		ModemSN   string
		ODPPort   string
		Coverage  string
	}

	customers := []customerSeed{
		{"CUST-000001", "Dedi Kurniawan", "081234567801", "Jl. Merdeka No. 12", "Cibaduyut", "Bandung", "Home 20 Mbps", "aktif", -6.9450, 107.5900, "2024-03-12", "10.10.10.11", "dedi@axnet", "RB750", "SN-GPON-0011", "ODP-01/2", "covered"},
		{"CUST-000002", "Siti Nurhaliza", "081234567802", "Jl. Kartini No. 5", "Cibaduyut", "Bandung", "Home 10 Mbps", "aktif", -6.9478, 107.5931, "2024-05-20", "10.10.10.12", "siti@axnet", "RB750", "SN-GPON-0012", "ODP-01/4", "covered"},
		{"CUST-000003", "CV Berkah Jaya", "081234567803", "Jl. Sudirman No. 88", "Kopo", "Bandung", "Biz 100 Mbps", "aktif", -6.9600, 107.5800, "2023-11-02", "10.10.10.13", "berkah@axnet", "RB2011", "SN-GPON-0013", "ODP-02/1", "covered"},
		{"CUST-000004", "Rina Marlina", "081234567804", "Jl. Melati No. 3", "Soreang", "Bandung", "Home 30 Mbps", "suspend", -7.0100, 107.5200, "2024-01-18", "10.10.10.14", "rina@axnet", "RB750", "SN-GPON-0014", "ODP-05/3", "covered"},
		{"CUST-000005", "Hendra Wijaya", "081234567805", "Jl. Kenanga No. 21", "Katapang", "Bandung", "Home 20 Mbps", "aktif", -7.0200, 107.5400, "2024-08-09", "10.10.10.15", "hendra@axnet", "RB750", "SN-GPON-0015", "ODP-05/6", "covered"},
		{"CUST-000006", "Toko Sinar Abadi", "081234567806", "Jl. Pasar Baru No. 2", "Cimahi", "Cimahi", "Home 50 Mbps", "aktif", -6.8720, 107.5420, "2023-06-30", "10.10.10.16", "sinarabadi@axnet", "RB2011", "SN-GPON-0016", "ODP-07/2", "covered"},
	}

	for _, c := range customers {
		var customerID int64
		err := d.Pool.QueryRow(ctx, `SELECT id FROM customers WHERE tenant_id = $1 AND code = $2`, tenantID, c.Code).
			Scan(&customerID)
		switch {
		case err == nil:
			continue // already seeded
		default:
			if err := d.Pool.QueryRow(ctx, `
				INSERT INTO customers (tenant_id, code, name, phone, address, village, city, package_id,
				                       status, shareloc_lat, shareloc_lng, installed_at)
				VALUES ($1, $2, $3, $4, $5, $6, $7,
				        (SELECT id FROM packages WHERE tenant_id = $1 AND name = $8),
				        $9, $10, $11, $12::date)
				RETURNING id`,
				tenantID, c.Code, c.Name, c.Phone, c.Address, c.Village, c.City, c.Package,
				c.Status, c.Lat, c.Lng, c.Installed).Scan(&customerID); err != nil {
				return fmt.Errorf("seed customer %s: %w", c.Code, err)
			}
		}

		if _, err := d.Pool.Exec(ctx, `
			INSERT INTO customer_technical (customer_id, tenant_id, ip_address, pppoe_user, pppoe_pass,
			                                router, modem_sn, odp_port, coverage_status, coverage_checked_at)
			VALUES ($1, $2, $3, $4, 'rahasia123', $5, $6, $7, $8, now())
			ON CONFLICT (customer_id) DO NOTHING`,
			customerID, tenantID, c.IP, c.PPPoEUser, c.Router, c.ModemSN, c.ODPPort, c.Coverage); err != nil {
			return fmt.Errorf("seed technical %s: %w", c.Code, err)
		}
	}

	prospects := []struct {
		Name    string
		Phone   string
		Address string
		Reason  string
		Follow  string
	}{
		{"Ahmad Fauzi", "081234567811", "Kp. Cikarang, Soreang", "ODP terdekat 420 m, menunggu penarikan kabel", "baru"},
		{"Warung Bu Yati", "081234567812", "Jl. Raya Banjaran", "Belum ada ODP di area pasar", "dihubungi"},
	}
	for _, p := range prospects {
		var exists bool
		if err := d.Pool.QueryRow(ctx, `
			SELECT EXISTS (SELECT 1 FROM prospects WHERE tenant_id = $1 AND name = $2)`, tenantID, p.Name).
			Scan(&exists); err != nil {
			return err
		}
		if exists {
			continue
		}
		if _, err := d.Pool.Exec(ctx, `
			INSERT INTO prospects (tenant_id, name, phone, address, reason, follow_up)
			VALUES ($1, $2, $3, $4, $5, $6)`,
			tenantID, p.Name, p.Phone, p.Address, p.Reason, p.Follow); err != nil {
			return fmt.Errorf("seed prospect %s: %w", p.Name, err)
		}
	}

	// Keep the customer sequence ahead of the seeded codes.
	if _, err := d.Pool.Exec(ctx, `
		UPDATE number_sequences SET next_number = GREATEST(next_number, 7)
		WHERE tenant_id = $1 AND code = 'customer'`, tenantID); err != nil {
		return err
	}
	return nil
}
