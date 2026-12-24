// Package authz holds the permission catalog and the effective-permission
// resolver (plan §6.3).
//
// Effective set = (permissions of the user's roles ∪ user grants) − user denies.
// The catalog is code-defined; the seed command upserts it into the permissions
// table so roles and the UI matrix can reference it.
package authz

import (
	"context"

	"axerp/internal/platform/db"
)

type Permission struct {
	Key    string
	Module string
	Label  string
}

// ModuleOrder drives the grouping in the roles matrix UI.
var ModuleOrder = []string{
	"Umum", "Sistem", "HRIS", "Pelanggan & Layanan", "Operasional", "Keuangan",
}

var Catalog = []Permission{
	// Umum
	{"dash.dashboard.view", "Umum", "Lihat dashboard"},
	{"dash.report.view", "Umum", "Lihat & ekspor laporan"},

	// Sistem
	{"sys.user.view", "Sistem", "Lihat pengguna"},
	{"sys.user.manage", "Sistem", "Kelola pengguna & hak aksesnya"},
	{"sys.role.view", "Sistem", "Lihat peran & hak akses"},
	{"sys.role.manage", "Sistem", "Kelola peran & hak akses"},
	{"sys.settings.view", "Sistem", "Lihat pengaturan"},
	{"sys.settings.write", "Sistem", "Ubah pengaturan"},
	{"sys.audit.view", "Sistem", "Lihat jejak audit"},

	// HRIS
	{"hr.employee.view", "HRIS", "Lihat karyawan"},
	{"hr.employee.manage", "HRIS", "Kelola karyawan"},
	{"hr.shift.manage", "HRIS", "Kelola shift kerja"},
	{"hr.attendance.view", "HRIS", "Lihat absensi"},
	{"hr.attendance.manage", "HRIS", "Kelola & koreksi absensi"},
	{"hr.attendance.offline", "HRIS", "Absensi offline (staff lapangan)"},
	{"hr.request.view", "HRIS", "Lihat pengajuan (cuti/klaim/kasbon)"},
	{"hr.request.submit", "HRIS", "Ajukan cuti, klaim, dan kasbon"},
	{"hr.request.manage", "HRIS", "Menyetujui pengajuan"},
	{"hr.payroll.view", "HRIS", "Lihat payroll & slip gaji"},
	{"hr.payroll.run", "HRIS", "Jalankan payroll"},
	{"hr.payroll.settings", "HRIS", "Ubah aturan & komponen payroll"},
	{"hr.bonus.view", "HRIS", "Lihat bonus & THR"},
	{"hr.bonus.manage", "HRIS", "Beri bonus & THR"},
	{"hr.fee.view", "HRIS", "Lihat komisi & fee seluruh staf"},
	{"hr.fee.manage", "HRIS", "Catat komisi & cairkan fee"},
	{"hr.fee.approve", "HRIS", "Setujui pencairan fee (Admin/CS)"},
	{"hr.fee.pay", "HRIS", "Cairkan fee dari kas operasional (Owner)"},

	// Pelanggan & Layanan
	{"crm.customer.view", "Pelanggan & Layanan", "Lihat pelanggan"},
	{"crm.customer.write", "Pelanggan & Layanan", "Tambah/ubah pelanggan"},
	{"crm.customer.technical.view", "Pelanggan & Layanan", "Lihat data teknis (IP/PPPoE)"},
	{"crm.customer.import", "Pelanggan & Layanan", "Impor pelanggan (CSV)"},
	{"tkt.ticket.view", "Pelanggan & Layanan", "Lihat tiket"},
	{"tkt.ticket.manage", "Pelanggan & Layanan", "Buat & atur tiket"},
	{"tkt.ticket.claim", "Pelanggan & Layanan", "Klaim & selesaikan tiket"},
	{"sls.order.view", "Pelanggan & Layanan", "Lihat sales order"},
	{"sls.order.manage", "Pelanggan & Layanan", "Kelola sales order"},
	{"wo.order.view", "Pelanggan & Layanan", "Lihat work order"},
	{"wo.order.manage", "Pelanggan & Layanan", "Kelola work order (semua tindakan)"},
	{"wo.order.schedule", "Pelanggan & Layanan", "Atur jadwal & teknisi work order"},
	{"wo.material.write", "Pelanggan & Layanan", "Catat pemakaian material work order"},
	{"wo.order.notes", "Pelanggan & Layanan", "Isi catatan & foto lapangan"},
	{"wo.order.technical", "Pelanggan & Layanan", "Isi data NOC (IP/PPPoE/router)"},
	{"wo.order.activate", "Pelanggan & Layanan", "Aktivasi pelanggan dari work order"},
	{"wo.order.asset", "Pelanggan & Layanan", "Tautkan aset terpasang ke work order"},
	{"wo.order.cancel", "Pelanggan & Layanan", "Batalkan work order"},

	// Operasional
	{"inv.item.view", "Operasional", "Lihat barang & stok"},
	{"inv.item.write", "Operasional", "Kelola master barang"},
	{"inv.stock.write", "Operasional", "Transaksi stok masuk/keluar"},
	{"inv.opname.manage", "Operasional", "Stock opname"},
	{"ast.asset.view", "Operasional", "Lihat aset perusahaan"},
	{"ast.asset.manage", "Operasional", "Kelola aset perusahaan"},

	// Keuangan
	{"fin.payroll.pay", "Keuangan", "Tandai payroll sudah dibayar"},
	{"fin.cash.view", "Keuangan", "Lihat kas operasional"},
	{"fin.cash.write", "Keuangan", "Catat transaksi kas"},
	{"fin.bill.view", "Keuangan", "Lihat tagihan rutin"},
	{"fin.bill.manage", "Keuangan", "Kelola tagihan rutin"},
	{"fin.owner.view", "Keuangan", "Lihat keuangan owner"},
	{"fin.owner.write", "Keuangan", "Kelola keuangan owner"},
	{"fin.billing.view", "Keuangan", "Lihat tagihan pelanggan"},
	{"fin.billing.manage", "Keuangan", "Kelola tagihan pelanggan"},
}

// Keys returns every catalog key (used to grant the owner role everything).
func Keys() []string {
	keys := make([]string, 0, len(Catalog))
	for _, p := range Catalog {
		keys = append(keys, p.Key)
	}
	return keys
}

func Label(key string) string {
	for _, p := range Catalog {
		if p.Key == key {
			return p.Label
		}
	}
	return key
}

// Set is an effective permission set.
type Set map[string]bool

func (s Set) Has(key string) bool { return s[key] }

func (s Set) AnyOf(keys ...string) bool {
	for _, k := range keys {
		if s[k] {
			return true
		}
	}
	return false
}

// Resolve loads the effective permission set for one user.
func Resolve(ctx context.Context, q db.Querier, userID int64) (Set, error) {
	rows, err := q.Query(ctx, `
		SELECT permission_key, effect
		FROM (
			SELECT rp.permission_key AS permission_key, 'grant' AS effect
			FROM user_roles ur
			JOIN role_permissions rp ON rp.role_id = ur.role_id
			WHERE ur.user_id = $1
			UNION ALL
			SELECT permission_key, effect
			FROM user_permissions
			WHERE user_id = $1
		) x`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	set := Set{}
	var denies []string
	for rows.Next() {
		var key, effect string
		if err := rows.Scan(&key, &effect); err != nil {
			return nil, err
		}
		if effect == "deny" {
			denies = append(denies, key)
			continue
		}
		set[key] = true
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, key := range denies {
		delete(set, key)
	}
	return set, nil
}
