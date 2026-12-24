package web

import "axerp/web/views"

// demoDashboard returns static demo figures so the dashboard shell can be
// reviewed before the data modules land. Every number here is replaced by a
// real query in its module milestone (attendance M3, tickets M8, finance M10).
func demoDashboard() views.DashboardData {
	return views.DashboardData{
		KPIs: []views.KPI{
			{
				Label:     "Pendapatan Bulan Ini",
				Value:     "Rp 128.450.000",
				Delta:     "+12,5%",
				Up:        true,
				TrendTone: "success",
				Tone:      "primary",
				Icon:      "banknote",
				Note:      "vs Agustus",
			},
			{
				Label:     "Pelanggan Aktif",
				Value:     "1.284",
				Delta:     "+18",
				Up:        true,
				TrendTone: "success",
				Tone:      "success",
				Icon:      "user-check",
				Note:      "bulan ini",
			},
			{
				Label:     "Tiket Terbuka",
				Value:     "17",
				Delta:     "-4",
				Up:        false,
				TrendTone: "success",
				Tone:      "warning",
				Icon:      "ticket",
				Note:      "dari kemarin",
			},
			{
				Label:     "Saldo Kas Operasional",
				Value:     "Rp 46.780.000",
				Delta:     "-2,1%",
				Up:        false,
				TrendTone: "danger",
				Tone:      "danger",
				Icon:      "wallet",
				Note:      "vs minggu lalu",
			},
		},
		Activities: []views.Activity{
			{Icon: "check-circle", Tone: "success", Text: "Tiket TKT-2026-000456 selesai — Siti Nurhaliza", Meta: "12 menit lalu · Perbaikan"},
			{Icon: "banknote", Tone: "primary", Text: "Kas masuk Rp 450.000 — pembayaran SO-2026-000123", Meta: "34 menit lalu · Sales Order"},
			{Icon: "clock", Tone: "success", Text: "Budi Santoso clock-in 07:58 — tepat waktu", Meta: "1 jam lalu · Absensi"},
			{Icon: "box", Tone: "warning", Text: "Stok keluar 120 m Kabel Drop 2C — WO-2026-000089", Meta: "2 jam lalu · Inventaris"},
			{Icon: "user-check", Tone: "primary", Text: "Pelanggan baru terdaftar: Ahmad Fauzi — Home 30 Mbps", Meta: "3 jam lalu · Pelanggan"},
			{Icon: "receipt", Tone: "danger", Text: "Tagihan Internet Biznet jatuh tempo H-2", Meta: "3 jam lalu · Tagihan Rutin"},
		},
		Tickets: []views.TicketRow{
			{No: "TKT-2026-000457", Customer: "Dedi Kurniawan", Type: "Perbaikan", Technician: "Belum diklaim", Status: "Open", StatusTone: "warning", Time: "10:24"},
			{No: "TKT-2026-000456", Customer: "Siti Nurhaliza", Type: "Perbaikan", Technician: "Andi Saputra", Status: "Done", StatusTone: "success", Time: "09:58"},
			{No: "TKT-2026-000455", Customer: "Rina Marlina", Type: "PSB", Technician: "Joko Susilo", Status: "In Progress", StatusTone: "primary", Time: "09:12"},
			{No: "TKT-2026-000454", Customer: "CV Berkah Jaya", Type: "Perbaikan", Technician: "Andi Saputra", Status: "In Progress", StatusTone: "primary", Time: "08:47"},
			{No: "TKT-2026-000453", Customer: "Hendra Wijaya", Type: "Perbaikan", Technician: "—", Status: "Cancelled", StatusTone: "neutral", Time: "08:15"},
			{No: "TKT-2026-000452", Customer: "Toko Sinar Abadi", Type: "PSB", Technician: "Joko Susilo", Status: "Done", StatusTone: "success", Time: "07:52"},
		},
		Bills: []views.Bill{
			{Name: "Internet — Biznet", Amount: "Rp 2.150.000", Due: "H-2", DueTone: "danger"},
			{Name: "Listrik — PLN", Amount: "Rp 1.780.000", Due: "H-3", DueTone: "warning"},
			{Name: "Air — PDAM", Amount: "Rp 320.000", Due: "5 Okt", DueTone: "primary"},
			{Name: "Sewa Ruko", Amount: "Rp 8.000.000", Due: "7 Okt", DueTone: "neutral"},
		},
		LowStock: []views.StockItem{
			{Name: "Kabel Drop 2 Core", Qty: "120 m", Min: "500 m", Pct: 24, Tone: "danger"},
			{Name: "Modem GPON (SN)", Qty: "8 unit", Min: "15 unit", Pct: 53, Tone: "warning"},
			{Name: "Konektor SC/APC", Qty: "45 pcs", Min: "100 pcs", Pct: 45, Tone: "warning"},
			{Name: "Roset Fiber", Qty: "62 pcs", Min: "80 pcs", Pct: 78, Tone: "success"},
		},
		Attendance: []views.AttendanceStat{
			{Label: "Hadir", Value: "24", Tone: "success"},
			{Label: "Terlambat", Value: "3", Tone: "warning"},
			{Label: "Izin / Cuti", Value: "2", Tone: "primary"},
			{Label: "Belum Absen", Value: "1", Tone: "danger"},
		},
	}
}
