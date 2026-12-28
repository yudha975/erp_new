// Command seed provisions the tenant, permission catalog, roles, demo users and
// default settings. It runs as the owner role (erp_owner) and is idempotent.
//
//	go run ./cmd/seed         # demo company, for development
//	go run ./cmd/seed -init   # what a real installation needs, without demo data
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log/slog"
	"os"

	"axerp/internal/platform/auth"
	"axerp/internal/platform/authz"
	"axerp/internal/platform/config"
	"axerp/internal/platform/db"
)

type roleSeed struct {
	Code        string
	Name        string
	Description string
	Permissions []string
}

func main() {
	initOnly := flag.Bool("init", false, "prepare a real installation: no demo data, one owner account")
	flag.Parse()

	cfg, err := config.Load()
	if err != nil {
		slog.Error("config", "err", err)
		os.Exit(1)
	}

	ctx := context.Background()
	database, err := db.New(ctx, cfg.MigrateDatabaseURL)
	if err != nil {
		slog.Error("connect (owner role)", "err", err)
		os.Exit(1)
	}
	defer database.Close()

	tenantID, err := ensureTenant(ctx, database)
	if err != nil {
		slog.Error("tenant", "err", err)
		os.Exit(1)
	}
	fmt.Printf("tenant ready: id=%d\n", tenantID)

	if err := upsertPermissions(ctx, database); err != nil {
		slog.Error("permissions", "err", err)
		os.Exit(1)
	}
	fmt.Printf("permissions upserted: %d\n", len(authz.Catalog))

	roleIDs, err := upsertRoles(ctx, database, tenantID)
	if err != nil {
		slog.Error("roles", "err", err)
		os.Exit(1)
	}
	fmt.Printf("roles ready: %d\n", len(roleIDs))

	if err := grantBaselinePermissions(ctx, database, tenantID); err != nil {
		slog.Error("baseline permissions", "err", err)
		os.Exit(1)
	}
	fmt.Println("baseline permissions ready (setiap role bisa mengajukan cuti/klaim/kasbon)")

	if *initOnly {
		if err := initialise(ctx, database, tenantID, roleIDs); err != nil {
			slog.Error("init", "err", err)
			os.Exit(1)
		}
		fmt.Println("init complete")
		return
	}

	if err := upsertUsers(ctx, database, tenantID, roleIDs); err != nil {
		slog.Error("users", "err", err)
		os.Exit(1)
	}
	fmt.Println("demo users ready (owner/hr/cs/teknisi/staff/freelance)")

	if err := seedSettings(ctx, database, tenantID); err != nil {
		slog.Error("settings", "err", err)
		os.Exit(1)
	}
	fmt.Println("settings + numbering defaults ready")

	if err := seedHR(ctx, database, tenantID); err != nil {
		slog.Error("hr", "err", err)
		os.Exit(1)
	}
	fmt.Println("HR master data + employees ready")

	if err := seedApprovalFlows(ctx, database, tenantID); err != nil {
		slog.Error("approval flows", "err", err)
		os.Exit(1)
	}
	fmt.Println("approval chains ready (leave/claim/kasbon: HR → Owner; Owner may approve directly)")

	if err := seedPayrollComponents(ctx, database, tenantID); err != nil {
		slog.Error("payroll components", "err", err)
		os.Exit(1)
	}
	fmt.Println("payroll components ready (PPh, BPJS, Tunj. Jabatan/Luar Kota/Transport/Prestasi/Asuransi/Pendidikan)")

	if err := seedCustomers(ctx, database, tenantID); err != nil {
		slog.Error("customers", "err", err)
		os.Exit(1)
	}
	fmt.Println("packages + demo customers + prospects ready")

	if err := seedInventory(ctx, database, tenantID); err != nil {
		slog.Error("inventory", "err", err)
		os.Exit(1)
	}
	fmt.Println("item master with opening stock + asset registry ready")

	if err := seedTickets(ctx, database, tenantID); err != nil {
		slog.Error("tickets", "err", err)
		os.Exit(1)
	}
	fmt.Println("WhatsApp templates + demo tickets ready")

	if err := seedSales(ctx, database, tenantID); err != nil {
		slog.Error("sales", "err", err)
		os.Exit(1)
	}
	fmt.Println("sales orders + demo work order ready")

	if err := seedFinance(ctx, database, tenantID); err != nil {
		slog.Error("finance", "err", err)
		os.Exit(1)
	}
	fmt.Println("finance: bills, cash book, owner book + injection ready")

	fmt.Println("seed complete")
}

func ensureTenant(ctx context.Context, d *db.DB) (int64, error) {
	var id int64
	err := d.Pool.QueryRow(ctx, `SELECT id FROM tenants WHERE slug = 'ax-net'`).Scan(&id)
	if err == nil {
		return id, nil
	}
	err = d.Pool.QueryRow(ctx, `
		INSERT INTO tenants (name, slug)
		VALUES ('Ax Network', 'ax-net')
		RETURNING id`).Scan(&id)
	return id, err
}

func upsertPermissions(ctx context.Context, d *db.DB) error {
	for i, p := range authz.Catalog {
		if _, err := d.Pool.Exec(ctx, `
			INSERT INTO permissions (key, module, label, sort_order)
			VALUES ($1, $2, $3, $4)
			ON CONFLICT (key) DO UPDATE SET module = EXCLUDED.module, label = EXCLUDED.label, sort_order = EXCLUDED.sort_order`,
			p.Key, p.Module, p.Label, i); err != nil {
			return err
		}
	}
	return nil
}

func upsertRoles(ctx context.Context, d *db.DB, tenantID int64) (map[string]int64, error) {
	seeds := []roleSeed{
		{
			Code: "owner", Name: "Owner / Superadmin",
			Description: "Akses penuh ke seluruh modul termasuk keuangan owner dan pengaturan.",
			Permissions: authz.Keys(),
		},
		{
			Code: "hr_admin", Name: "HR Admin",
			Description: "Absensi, karyawan, pengajuan cuti/klaim/kasbon, dan payroll.",
			Permissions: []string{
				"dash.dashboard.view",
				"hr.employee.view", "hr.employee.manage", "hr.shift.manage",
				"hr.attendance.view", "hr.attendance.manage",
				"hr.request.view", "hr.request.manage",
				"hr.payroll.view", "hr.payroll.run", "hr.payroll.settings",
			},
		},
		{
			Code: "admin_cs", Name: "Admin / CS",
			Description: "Tiket, database pelanggan, sales/work order, dan penjualan.",
			Permissions: []string{
				"dash.dashboard.view",
				"crm.customer.view", "crm.customer.write", "crm.customer.technical.view", "crm.customer.import",
				"tkt.ticket.view", "tkt.ticket.manage",
				"sls.order.view", "sls.order.manage",
				"wo.order.view", "wo.order.manage",
				"inv.item.view", "inv.stock.write",
				"ast.asset.view",
				"hr.payroll.settings",
			},
		},
		{
			Code: "technician", Name: "Teknisi",
			Description: "Klaim tiket lapangan, work order, absensi offline, dan pemakaian material.",
			Permissions: []string{
				"dash.dashboard.view",
				"tkt.ticket.view", "tkt.ticket.claim",
				// Field work only: record what was used and what was found. Scheduling,
				// NOC data and activation belong to the office.
				"wo.order.view", "wo.material.write", "wo.order.notes",
				"hr.attendance.view", "hr.attendance.offline",
				"crm.customer.view", "crm.customer.technical.view",
				// Inventory and assets are read-only for the field crew: materials are
				// recorded on the work order, which posts the stock movement itself.
				"inv.item.view",
				"ast.asset.view",
			},
		},
		{
			Code: "staff", Name: "Staff Biasa",
			Description: "Self-service: absensi, pengajuan, dan slip gaji pribadi.",
			Permissions: []string{
				"dash.dashboard.view",
				"hr.attendance.view", "hr.request.view", "hr.payroll.view",
			},
		},
		{
			Code: "freelance", Name: "Freelance",
			Description: "Pekerja lepas: klaim pekerjaan dan absensi lapangan. Halaman lain diberikan per pengguna.",
			Permissions: []string{
				"hr.attendance.view", "hr.attendance.offline",
				"tkt.ticket.view", "tkt.ticket.claim",
				"wo.order.view",
				"hr.payroll.view",
			},
		},
	}

	ids := map[string]int64{}
	for _, rs := range seeds {
		var id int64
		if err := d.Pool.QueryRow(ctx, `
			INSERT INTO roles (tenant_id, code, name, description, is_system)
			VALUES ($1, $2, $3, $4, true)
			ON CONFLICT (tenant_id, code) DO UPDATE
			SET name = EXCLUDED.name, description = EXCLUDED.description, updated_at = now()
			RETURNING id`, tenantID, rs.Code, rs.Name, rs.Description).Scan(&id); err != nil {
			return nil, err
		}
		ids[rs.Code] = id

		// Defaults are applied only when a role has no permissions yet, so
		// re-running the seed never discards grants made in the UI.
		var existing int
		if err := d.Pool.QueryRow(ctx, `SELECT count(*) FROM role_permissions WHERE role_id = $1`, id).Scan(&existing); err != nil {
			return nil, err
		}
		if existing > 0 && rs.Code != "owner" {
			continue
		}
		for _, key := range rs.Permissions {
			if _, err := d.Pool.Exec(ctx, `
				INSERT INTO role_permissions (tenant_id, role_id, permission_key) VALUES ($1, $2, $3)
				ON CONFLICT DO NOTHING`, tenantID, id, key); err != nil {
				return nil, err
			}
		}
	}
	return ids, nil
}

// baselinePermissions are granted to every role on every seed run. They exist so a
// permission introduced after a tenant was configured still reaches the roles that
// must have it — the role list above is only applied to roles that have no
// permissions yet (so UI edits are never overwritten).
// roleBaselinePermissions are granted per role on every seed run, for the same reason
// as the baseline list below: a permission introduced later has to reach roles that were
// configured before it existed. Reports are read-only but company-wide, so they go to
// HR and Admin/CS rather than to every role.
var roleBaselinePermissions = map[string][]string{
	"hr_admin": {
		"dash.report.view",
		"hr.bonus.view", "hr.bonus.manage",
		// HR records commissions and raises payouts, but approving one is Admin/CS's step
		// and paying it out is the Owner's (client rule, 3 Oct 2026).
		"hr.fee.view", "hr.fee.manage",
	},
	"admin_cs": {
		"dash.report.view",
		"hr.bonus.view",
		"hr.fee.view", "hr.fee.manage", "hr.fee.approve",
	},
}

var baselinePermissions = []string{
	// Any staff member may submit leave, claims and kasbon; approvals stay with
	// HR, Superadmin and Owner (see requests.ApproverRoles).
	"hr.request.submit",
}

func grantBaselinePermissions(ctx context.Context, d *db.DB, tenantID int64) error {
	for roleCode, keys := range roleBaselinePermissions {
		for _, key := range keys {
			if _, err := d.Pool.Exec(ctx, `
				INSERT INTO role_permissions (tenant_id, role_id, permission_key)
				SELECT $1, r.id, $2 FROM roles r WHERE r.tenant_id = $1 AND r.code = $3
				ON CONFLICT DO NOTHING`, tenantID, key, roleCode); err != nil {
				return fmt.Errorf("grant %s to %s: %w", key, roleCode, err)
			}
		}
	}
	for _, key := range baselinePermissions {
		if _, err := d.Pool.Exec(ctx, `
			INSERT INTO role_permissions (tenant_id, role_id, permission_key)
			SELECT $1, r.id, $2 FROM roles r WHERE r.tenant_id = $1
			ON CONFLICT DO NOTHING`, tenantID, key); err != nil {
			return fmt.Errorf("grant %s: %w", key, err)
		}
	}
	return nil
}

type userSeed struct {
	Username string
	Name     string
	Email    string
	Phone    string
	Password string
	Role     string
}

func upsertUsers(ctx context.Context, d *db.DB, tenantID int64, roleIDs map[string]int64) error {
	seeds := []userSeed{
		{"owner", "Rizky Pratama", "owner@axnet.id", "081100000001", "admin123", "owner"},
		{"hr", "Dewi Lestari", "hr@axnet.id", "081100000002", "hr123", "hr_admin"},
		{"cs", "Maya Anggraini", "cs@axnet.id", "081100000003", "cs123", "admin_cs"},
		{"teknisi", "Andi Saputra", "teknisi@axnet.id", "081100000004", "tek123", "technician"},
		{"staff", "Budi Santoso", "staff@axnet.id", "081100000005", "staff123", "staff"},
		{"freelance", "Joko Susilo", "freelance@axnet.id", "081100000006", "free123", "freelance"},
	}

	for _, us := range seeds {
		hash, err := auth.HashPassword(us.Password)
		if err != nil {
			return err
		}

		var id int64
		err = d.Pool.QueryRow(ctx, `SELECT id FROM users WHERE tenant_id = $1 AND lower(username) = $2`,
			tenantID, us.Username).Scan(&id)
		switch {
		case err != nil:
			if err = d.Pool.QueryRow(ctx, `
				INSERT INTO users (tenant_id, username, email, phone, name, initials, password_hash, must_change_password)
				VALUES ($1, $2, $3, $4, $5, $6, $7, false)
				RETURNING id`,
				tenantID, us.Username, us.Email, us.Phone, us.Name, initials(us.Name), hash).Scan(&id); err != nil {
				return err
			}
		default:
			if _, err := d.Pool.Exec(ctx, `
				UPDATE users SET name = $2, email = $3, phone = $4, password_hash = $5, updated_at = now()
				WHERE id = $1`, id, us.Name, us.Email, us.Phone, hash); err != nil {
				return err
			}
		}

		roleID := roleIDs[us.Role]
		if _, err := d.Pool.Exec(ctx, `
			INSERT INTO user_roles (tenant_id, user_id, role_id) VALUES ($1, $2, $3)
			ON CONFLICT DO NOTHING`, tenantID, id, roleID); err != nil {
			return err
		}
	}
	return nil
}

func seedSettings(ctx context.Context, d *db.DB, tenantID int64) error {
	defaults := map[string]any{
		"company": map[string]any{
			"name": "Ax Network", "legal_name": "PT Ax Network Nusantara",
			"address": "Jl. Contoh No. 1, Jakarta", "phone": "021-0000000",
			"email": "admin@axnet.id", "website": "", "timezone": "Asia/Jakarta",
		},
		"geofence": map[string]any{
			"enabled": false, "lat": -6.2, "lng": 106.816666, "radius_m": 150, "mode": "flag",
		},
		"payroll": map[string]any{
			"late_fine_amount": 25000, "absence_divisor": 22, "payroll_day": 25,
		},
		"attendance": map[string]any{
			"selfie_required": true, "grace_minutes": 10,
			"offline_roles": []string{"technician", "freelance"},
		},
		"whatsapp": map[string]any{
			"enabled": false, "base_url": "http://localhost:8080", "instance": "ax-erp",
			"api_key": "", "group_ids": "", "admin_number": "",
		},
	}

	for key, value := range defaults {
		raw, err := json.Marshal(value)
		if err != nil {
			return err
		}
		if _, err := d.Pool.Exec(ctx, `
			INSERT INTO settings (tenant_id, key, value) VALUES ($1, $2, $3)
			ON CONFLICT (tenant_id, key) DO NOTHING`, tenantID, key, raw); err != nil {
			return err
		}
	}

	sequences := []struct {
		Code    string
		Prefix  string
		Padding int
		Yearly  bool
	}{
		{"customer", "CUST", 6, false},
		{"ticket", "TKT", 6, true},
		{"sales_order", "SO", 6, true},
		{"work_order", "WO", 6, true},
		{"invoice", "INV", 6, true},
		{"employee", "EMP", 4, false},
		{"asset", "AST", 6, false},
	}
	for _, s := range sequences {
		if _, err := d.Pool.Exec(ctx, `
			INSERT INTO number_sequences (tenant_id, code, prefix, padding, reset_yearly)
			VALUES ($1, $2, $3, $4, $5)
			ON CONFLICT (tenant_id, code) DO NOTHING`,
			tenantID, s.Code, s.Prefix, s.Padding, s.Yearly); err != nil {
			return err
		}
	}
	return nil
}

func initials(name string) string {
	fields := []rune(name)
	if len(fields) >= 2 {
		return string(fields[:2])
	}
	return name
}
