package notify

import (
	"strings"
	"time"
)

// Placeholder describes one variable a template may use.
type Placeholder struct {
	Key     string
	Label   string
	Example string
	Common  bool // available in every template
}

// placeholdersByTemplate lists exactly what each producer fills in. Keeping it
// next to the engine means the templates page can never advertise a variable
// that no code provides.
var placeholdersByTemplate = map[string][]Placeholder{
	"ticket_created": {
		{"number", "Nomor tiket", "TKT-2026-000123", false},
		{"type", "Jenis tiket", "Perbaikan", false},
		{"customer", "Nama pelanggan", "Siti Nurhaliza", false},
		{"phone", "Telepon pelanggan", "081234567802", false},
		{"address", "Alamat pelanggan", "Jl. Kartini No. 5", false},
		{"shareloc", "Link lokasi (Google Maps)", "https://maps.google.com/?q=…", false},
		{"title", "Judul keluhan", "Internet mati sejak pagi", false},
		{"issue", "Keterangan keluhan", "Lampu LOS merah sejak 07:00", false},
		{"priority", "Prioritas", "Mendesak", false},
	},
	"ticket_claimed": {
		{"number", "Nomor tiket", "TKT-2026-000123", false},
		{"title", "Judul keluhan", "Internet mati sejak pagi", false},
		{"customer", "Nama pelanggan", "Siti Nurhaliza", false},
		{"address", "Alamat pelanggan", "Jl. Kartini No. 5", false},
		{"technician", "Nama teknisi", "Andi Saputra", false},
	},
	"ticket_done": {
		{"number", "Nomor tiket", "TKT-2026-000123", false},
		{"title", "Judul keluhan", "Internet mati sejak pagi", false},
		{"customer", "Nama pelanggan", "Siti Nurhaliza", false},
		{"technician", "Nama teknisi", "Andi Saputra", false},
		{"resolution", "Keterangan penyelesaian", "Konektor diganti, sinyal normal", false},
	},
	"request_submitted": {
		{"type", "Jenis pengajuan", "Cuti", false},
		{"title", "Ringkasan pengajuan", "Cuti tahunan 02 Nov – 04 Nov (3 hari)", false},
		{"employee", "Nama pemohon", "Budi Santoso", false},
		{"detail", "Rincian (tanggal/nominal/tujuan)", "Tanggal: … / Nominal: Rp 200.000", false},
		{"level", "Tahap persetujuan saat ini", "1", false},
	},
	"request_approved": {
		{"title", "Ringkasan pengajuan", "Cuti tahunan 02 Nov – 04 Nov (3 hari)", false},
		{"type", "Jenis pengajuan", "Cuti", false},
		{"employee", "Nama pemohon", "Budi Santoso", false},
		{"approver", "Nama penyetuju terakhir", "Rizky Pratama", false},
		{"note", "Catatan keputusan", "Disetujui owner", false},
	},
	"request_rejected": {
		{"title", "Ringkasan pengajuan", "Klaim Transport Rp 95.000", false},
		{"type", "Jenis pengajuan", "Klaim", false},
		{"employee", "Nama pemohon", "Budi Santoso", false},
		{"approver", "Nama penolak", "Dewi Lestari", false},
		{"note", "Alasan penolakan", "Bukti tidak jelas", false},
	},
	"wo_created": {
		{"number", "Nomor work order", "WO-2026-000123", false},
		{"type", "Jenis pekerjaan", "Instalasi", false},
		{"package", "Paket internet", "Home 20 Mbps", false},
		{"customer", "Nama pelanggan", "Ahmad Fauzi", false},
		{"phone", "Telepon pelanggan", "081234567890", false},
		{"address", "Alamat pemasangan", "Jl. Melati No. 3", false},
		{"shareloc", "Link lokasi (Google Maps)", "https://maps.google.com/?q=…", false},
		{"schedule", "Jadwal pemasangan", "30 Sep 2026 09:00", false},
		{"technicians", "Teknisi yang ditugaskan", "Andi Saputra, Joko Susilo", false},
		{"note", "Catatan teknisi", "Tarik kabel dari ODP-03", false},
	},
	"wo_activated": {
		{"number", "Nomor work order", "WO-2026-000123", false},
		{"customer", "Nama pelanggan", "Ahmad Fauzi", false},
		{"customer_code", "Kode pelanggan", "CUST-000009", false},
		{"package", "Paket internet", "Home 20 Mbps", false},
		{"ip", "IP address", "10.10.10.31", false},
		{"pppoe_user", "Username PPPoE", "ahmad@axnet", false},
		{"actor", "Yang mengaktifkan", "Rizky Pratama", false},
	},
	"bill_upcoming": {
		{"bill", "Nama tagihan", "Listrik Kantor", false},
		{"vendor", "Vendor / penyedia", "PLN", false},
		{"amount", "Nominal tagihan", "Rp 1.250.000", false},
		{"due_date", "Tanggal jatuh tempo", "20 Sep 2026", false},
		{"days_left", "Sisa hari menuju jatuh tempo", "3", false},
	},
	"bill_due": {
		{"bill", "Nama tagihan", "Listrik Kantor", false},
		{"vendor", "Vendor / penyedia", "PLN", false},
		{"amount", "Nominal tagihan", "Rp 1.250.000", false},
		{"due_date", "Tanggal jatuh tempo", "20 Sep 2026", false},
	},
	"backup_result": {
		{"status", "Hasil (BERHASIL/GAGAL)", "BERHASIL", false},
		{"file", "Nama berkas backup", "axerp-20261003-1727.dump", false},
		{"size", "Ukuran berkas", "356 KB", false},
		{"rows", "Baris yang diverifikasi", "7 tabel cocok", false},
		{"message", "Keterangan tambahan", "Tersimpan di Cloudflare R2", false},
	},
	"payroll_paid": {
		{"employee", "Nama karyawan", "Budi Santoso", false},
		{"period", "Periode gaji", "Oktober 2026", false},
		{"amount", "Nominal diterima", "Rp 3.800.000", false},
		{"bank", "Rekening tujuan", "Mandiri 1300099887766", false},
		{"paid_on", "Tanggal transfer", "01 Oct 2026", false},
		{"reference", "Nomor referensi transfer", "TRF-20261001-01", false},
	},
}

// commonPlaceholders exist in every message; the service fills them centrally.
var commonPlaceholders = []Placeholder{
	{"company", "Nama perusahaan", "Ax Network", true},
	{"date", "Tanggal pesan dikirim", "29 Sep 2026", true},
	{"time", "Jam pesan dikirim (WIB)", "14:52", true},
}

// PlaceholdersFor returns the variables available to a template, with the ones
// every template receives included.
func PlaceholdersFor(key string) []Placeholder {
	out := append([]Placeholder{}, placeholdersByTemplate[key]...)
	return append(out, commonPlaceholders...)
}

// AllPlaceholders is used by tooling and tests.
func AllPlaceholders() map[string][]Placeholder {
	out := map[string][]Placeholder{}
	for key := range placeholdersByTemplate {
		out[key] = PlaceholdersFor(key)
	}
	return out
}

// withCommonVars fills the variables available to every template, so a template
// can safely use {{company}} without each producer remembering to pass it.
func withCommonVars(company string, vars map[string]string) map[string]string {
	now := nowJakarta()
	if vars == nil {
		vars = map[string]string{}
	}
	setIfEmpty(vars, "company", strings.TrimSpace(company))
	setIfEmpty(vars, "date", now.Format("02 Jan 2006"))
	setIfEmpty(vars, "time", now.Format("15:04"))
	return vars
}

func setIfEmpty(vars map[string]string, key, value string) {
	if vars[key] == "" {
		vars[key] = value
	}
}

// nowJakarta is a small indirection so tests can stay deterministic if needed.
func nowJakarta() time.Time {
	loc, err := time.LoadLocation("Asia/Jakarta")
	if err != nil {
		loc = time.FixedZone("WIB", 7*3600)
	}
	return time.Now().In(loc)
}
