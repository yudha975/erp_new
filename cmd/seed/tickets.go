package main

import (
	"context"
	"fmt"

	"axerp/internal/platform/db"
)

type waTemplateSeed struct {
	Key        string
	Name       string
	Body       string
	TargetMode string
}

// waTemplateSeeds is the single source of truth for WhatsApp message bodies.
// templates_test.go checks that every {{placeholder}} used here is documented in
// the notify package and is actually filled by the code that sends it.
var waTemplateSeeds = []waTemplateSeed{
	{
		Key: "ticket_created", Name: "Tiket baru dibuat", TargetMode: "group",
		Body: "🔧 *TIKET BARU* {{number}}\n" +
			"{{type}} · Prioritas {{priority}}\n" +
			"Pelanggan: {{customer}}\n" +
			"Telepon: {{phone}}\n" +
			"Alamat: {{address}}\n" +
			"Lokasi: {{shareloc}}\n" +
			"Keluhan: {{title}}\n" +
			"{{issue}}\n\n" +
			"Teknisi yang tersedia mohon klaim tiket ini di aplikasi.",
	},
	{
		Key: "ticket_claimed", Name: "Tiket diklaim teknisi", TargetMode: "group",
		Body: "👷 *TIKET DIKLAIM* {{number}}\n" +
			"Teknisi: {{technician}}\n" +
			"Pelanggan: {{customer}}\n" +
			"Alamat: {{address}}\n" +
			"Status: In Progress",
	},
	{
		Key: "request_submitted", Name: "Pengajuan baru (cuti/klaim/kasbon)", TargetMode: "personal",
		Body: "📝 *PENGAJUAN BARU*\n{{type}}: {{title}}\nPemohon: {{employee}}\n{{detail}}\n\n" +
			"Menunggu persetujuan tahap {{level}}.\nBuka aplikasi AXERP untuk menyetujui.",
	},
	{
		Key: "request_approved", Name: "Pengajuan disetujui", TargetMode: "personal",
		Body: "✅ *PENGAJUAN DISETUJUI*\n{{title}}\nPemohon: {{employee}}\n" +
			"Disetujui oleh: {{approver}}\n{{note}}",
	},
	{
		Key: "request_rejected", Name: "Pengajuan ditolak", TargetMode: "personal",
		Body: "❌ *PENGAJUAN DITOLAK*\n{{title}}\nPemohon: {{employee}}\n" +
			"Ditolak oleh: {{approver}}\nAlasan: {{note}}",
	},
	{
		Key: "payroll_paid", Name: "Gaji sudah ditransfer (ke karyawan)", TargetMode: "employee",
		Body: "💰 *GAJI SUDAH DITRANSFER*\n\nHalo {{employee}},\nGaji periode {{period}} sebesar *{{amount}}* " +
			"sudah ditransfer ke rekening {{bank}} pada {{paid_on}}.\nReferensi: {{reference}}\n\n" +
			"Slip gaji lengkap dapat dilihat di aplikasi AXERP.",
	},
	{
		Key: "wo_created", Name: "Work order baru (instalasi)", TargetMode: "group",
		Body: "🛠️ *WORK ORDER BARU* {{number}}\n{{type}} · {{package}}\nPelanggan: {{customer}}\n" +
			"Telepon: {{phone}}\nAlamat: {{address}}\nLokasi: {{shareloc}}\nJadwal: {{schedule}}\n" +
			"Teknisi: {{technicians}}\n\n{{note}}",
	},
	{
		Key: "wo_activated", Name: "Pelanggan aktif (instalasi selesai)", TargetMode: "group",
		Body: "🎉 *PELANGGAN AKTIF*\n\n{{customer}} ({{customer_code}}) sudah aktif.\nPaket: {{package}}\n" +
			"IP: {{ip}}\nPPPoE: {{pppoe_user}}\nWork order: {{number}}\nDiaktifkan oleh: {{actor}}",
	},
	{
		Key: "bill_upcoming", Name: "Pengingat tagihan (H- beberapa hari)", TargetMode: "group",
		Body: "⏰ *PENGINGAT TAGIHAN*\n\n{{bill}} ({{vendor}})\nJumlah: *{{amount}}*\n" +
			"Jatuh tempo: {{due_date}} — {{days_left}} hari lagi.\n\nMohon siapkan dana pembayarannya.",
	},
	{
		Key: "bill_due", Name: "Tagihan jatuh tempo hari ini", TargetMode: "group",
		Body: "🔔 *TAGIHAN JATUH TEMPO HARI INI*\n\n{{bill}} ({{vendor}})\nJumlah: *{{amount}}*\n" +
			"Jatuh tempo: {{due_date}}\n\nSegera lakukan pembayaran agar layanan tidak terganggu.",
	},
	{
		Key: "ticket_done", Name: "Tiket selesai", TargetMode: "both",
		Body: "✅ *TIKET SELESAI* {{number}}\n" +
			"Pelanggan: {{customer}}\n" +
			"Teknisi: {{technician}}\n" +
			"Penyelesaian: {{resolution}}",
	},
	{
		// Same text as migration 0026, which only reaches tenants that already exist.
		Key: "backup_result", Name: "Hasil backup harian", TargetMode: "personal",
		Body: "*AXERP — hasil backup*\n\nStatus: {{status}}\nBerkas: {{file}}\nUkuran: {{size}}\nJumlah baris: {{rows}}\nWaktu: {{date}} {{time}}\n\n{{message}}",
	},
}

// seedTemplates installs the WhatsApp templates.
func seedTemplates(ctx context.Context, d *db.DB, tenantID int64) error {
	for _, tpl := range waTemplateSeeds {
		if _, err := d.Pool.Exec(ctx, `
			INSERT INTO wa_templates (tenant_id, key, name, body, target_mode)
			VALUES ($1, $2, $3, $4, $5)
			ON CONFLICT (tenant_id, key) DO NOTHING`,
			tenantID, tpl.Key, tpl.Name, tpl.Body, tpl.TargetMode); err != nil {
			return fmt.Errorf("seed template %s: %w", tpl.Key, err)
		}
	}

	return nil
}

// seedTickets installs the WhatsApp templates and a few demo tickets covering
// the three states (open, in progress, done).
func seedTickets(ctx context.Context, d *db.DB, tenantID int64) error {
	if err := seedTemplates(ctx, d, tenantID); err != nil {
		return err
	}

	type ticketSeed struct {
		Number   string
		Type     string
		Title    string
		Desc     string
		Priority string
		Status   string
		Customer string
		Claim    string // username of the technician who claimed it
		Resolve  string
		Fee      int64
	}

	tickets := []ticketSeed{
		{
			Number: "TKT-000001", Type: "perbaikan", Priority: "high", Status: "open",
			Title: "Internet mati sejak pagi", Customer: "CUST-000001",
			Desc: "Pelanggan melaporkan lampu LOS merah pada modem sejak pukul 07:00.",
		},
		{
			Number: "TKT-000002", Type: "perbaikan", Priority: "normal", Status: "in_progress",
			Title: "Koneksi lambat di jam sibuk", Customer: "CUST-000005",
			Desc: "Kecepatan turun menjadi 5 Mbps pada pukul 19:00-21:00.", Claim: "teknisi",
		},
		{
			Number: "TKT-000003", Type: "psb", Priority: "normal", Status: "done",
			Title: "Pemasangan baru Home 20 Mbps", Customer: "CUST-000006",
			Desc: "Pemasangan titik baru di toko.", Claim: "teknisi",
			Resolve: "Pemasangan selesai, redaman -21 dBm, pelanggan sudah mencoba dan normal.", Fee: 75_000,
		},
	}

	for _, t := range tickets {
		var exists bool
		if err := d.Pool.QueryRow(ctx, `
			SELECT EXISTS (SELECT 1 FROM tickets WHERE tenant_id = $1 AND number = $2)`, tenantID, t.Number).
			Scan(&exists); err != nil {
			return err
		}
		if exists {
			continue
		}

		var ticketID int64
		if err := d.Pool.QueryRow(ctx, `
			INSERT INTO tickets (tenant_id, number, type, customer_id, title, description, priority, status,
			                     customer_name, customer_phone, customer_address, customer_shareloc,
			                     created_by, claimed_by, claimed_at, done_at, resolution_note, fee_amount)
			SELECT $1, $2, $3, c.id, $4, $5, $6, $7,
			       c.name, coalesce(c.phone, ''), coalesce(c.address, ''),
			       CASE WHEN c.shareloc_lat IS NOT NULL
			            THEN 'https://www.google.com/maps?q=' || c.shareloc_lat::text || ',' || c.shareloc_lng::text
			            ELSE '' END,
			       (SELECT id FROM users WHERE tenant_id = $1 AND username = 'cs'),
			       (SELECT id FROM users WHERE tenant_id = $1 AND username = NULLIF($8, '')),
			       CASE WHEN $8 <> '' THEN now() - INTERVAL '2 hours' END,
			       CASE WHEN $7 = 'done' THEN now() - INTERVAL '30 minutes' END,
			       NULLIF($9, ''), $10::numeric
			FROM customers c
			WHERE c.tenant_id = $1 AND c.code = $11
			RETURNING id`,
			tenantID, t.Number, t.Type, t.Title, t.Desc, t.Priority, t.Status, t.Claim, t.Resolve, t.Fee, t.Customer).
			Scan(&ticketID); err != nil {
			return fmt.Errorf("seed ticket %s: %w", t.Number, err)
		}

		logs := []struct {
			Action string
			Note   string
		}{
			{"created", "Tiket dibuat"},
		}
		if t.Claim != "" {
			logs = append(logs, struct {
				Action string
				Note   string
			}{"claimed", "Teknisi mengambil tiket ini"})
		}
		if t.Resolve != "" {
			logs = append(logs, struct {
				Action string
				Note   string
			}{"done", t.Resolve})
		}

		for _, l := range logs {
			if _, err := d.Pool.Exec(ctx, `
				INSERT INTO ticket_logs (tenant_id, ticket_id, actor_name, action, note)
				SELECT $1, $2, coalesce(u.name, 'Sistem'), $3, $4
				FROM (SELECT 1) x
				LEFT JOIN users u ON u.tenant_id = $1 AND u.username = CASE WHEN $3 = 'created' THEN 'cs' ELSE $5 END`,
				tenantID, ticketID, l.Action, l.Note, t.Claim); err != nil {
				return err
			}
		}
	}

	// Keep the ticket sequence ahead of the seeded numbers.
	if _, err := d.Pool.Exec(ctx, `
		UPDATE number_sequences SET next_number = GREATEST(next_number, 4)
		WHERE tenant_id = $1 AND code = 'ticket'`, tenantID); err != nil {
		return err
	}
	return nil
}
