# Milestone 3 — Absensi: Walkthrough Pengujian

**Cakupan:** absensi self-service (clock in/out), selfie wajib, geolocation + geofence,
perhitungan keterlambatan dari shift, antrean offline (PWA), rekap HR, koreksi berjenjang,
ekspor CSV, dan RBAC per peran.

**Status verifikasi:** alur offline → sinkronisasi otomatis sudah diuji end-to-end di browser.
Sisa langkah di bawah ini dirancang untuk Anda jalankan sendiri (butuh kamera/GPS perangkat).

---

## 0. Persiapan

```bash
cd /Users/yudha/Documents/erp_new
make migrate          # menerapkan 0003_attendance (files, attendance, attendance_corrections)
npm run build         # bundel CSS/JS + service worker ke web/dist
make run              # atau: go run ./cmd/server
```

Buka http://localhost:8080 dan masuk dengan salah satu akun:

| Username | Password | Peran | Punya data karyawan? |
| :-- | :-- | :-- | :-- |
| `owner` | `admin123` | Owner / Superadmin | Ya — EMP-0001, shift Pagi |
| `hr` | `hr123` | HR Admin | Ya — EMP-0002, shift Pagi |
| `teknisi` | `tek123` | Teknisi | Ya — EMP-0004, shift Lapangan |
| `staff` | `staff123` | Staff Biasa | Ya — EMP-0005, shift Siang |

> Catatan penting: `owner` dan `hr` **tidak** punya izin `hr.attendance.offline`, jadi mereka
> sengaja tidak bisa memakai antrean offline. Untuk menguji fitur offline gunakan `teknisi`.

---

## 1. Stasiun absensi (online)

1. Masuk sebagai `teknisi` → menu **Absensi** → `http://localhost:8080/attendance`.
2. Yang harus terlihat:
   - Baris judul: hari/tanggal + **Shift Lapangan (08:30–17:30)**.
   - Kartu **Stasiun Absensi**: pratinjau kamera, badge **Online** (titik hijau), chip lokasi
     ("Lokasi terbaca ±… m"), tombol **Ambil Selfie**, **Clock In**, **Clock Out**.
   - Kartu **Ringkasan Hari Ini**, **Riwayat 14 Hari**, **Ajukan Koreksi**.
   - Catatan: dari sesi pengujian saya, sudah ada satu catatan hari ini untuk Rizky Pratama
     (clock-in 19:46, sumber Offline, flag "Di luar radius" karena geofence Anda aktif dengan
     radius 50 m di koordinat Garut). Hapus dulu bila ingin mulai dari nol — lihat bagian 9.
3. Klik **Ambil Selfie** → izinkan akses kamera → frame terlihat, tombol berubah menjadi **Ulangi**.
4. Klik **Clock In**. Yang diharapkan:
   - Pesan hijau: "Clock-in tercatat pukul HH:MM" (ditambah "(terlambat N menit)" bila lewat).
   - Halaman dimuat ulang; **Ringkasan Hari Ini** menampilkan Status, Masuk, Keluar, Jarak dari
     kantor, Sumber = **Online**, plus thumbnail selfie (klik untuk membuka ukuran penuh).
   - Baris baru muncul di **Riwayat 14 Hari**.
5. Klik **Clock Out** (setelah clock-in) → ringkasan menampilkan jam keluar dan durasi kerja.

**Bila kamera diblokir** (mis. di browser tertanam): pesan akan menjelaskan, dan tombol Clock In
tidak akan mengirim apa pun karena selfie wajib. Untuk uji cepat tanpa kamera:
**Pengaturan → Aturan Absensi → matikan "Wajib selfie"** → simpan → ulangi langkah 3–4.
Jangan lupa dinyalakan kembali setelah selesai.

---

## 2. Absensi offline (fitur andalan M3)

Cara menguji seperti teknisi di lapangan tanpa sinyal:

1. Masuk sebagai `teknisi`, buka `/attendance`, dan **biarkan halaman terbuka** (halaman perlu
   pernah dimuat saat online — shell-nya tersimpan oleh service worker).
2. Buka DevTools → tab **Network** → set **Offline** (atau matikan Wi-Fi).
   Badge berubah menjadi **Offline** dan muncul panel kuning "Tidak ada koneksi… Antrean tersimpan: 0 entri".
3. Klik **Ambil Selfie**, lalu **Clock In**. Hasil yang diharapkan:
   - Pesan kuning: "Offline: absensi disimpan di perangkat dan akan terkirim otomatis."
   - **Antrean tersimpan: 1 entri**.
4. Nyalakan kembali koneksi (DevTools → **Online**). Panel berubah biru:
   "Ada 1 absensi offline yang belum terkirim" + tombol **Kirim Sekarang**.
   - Sinkronisasi berjalan otomatis saat koneksi kembali, atau klik tombolnya.
   - Pesan hijau: "1 absensi offline berhasil dikirim", halaman dimuat ulang, dan catatan absensi
     muncul dengan **Sumber = Offline**.
5. Buka **Jejak Audit** → akan ada `hr.attendance.clock_in`.

Yang dicatat server untuk absensi offline (bisa dilihat HR di rekap):
- `captured_at` (jam perangkat) **dan** `received_at` (jam server) disimpan terpisah.
- Flag anomali otomatis: `Jam perangkat lebih maju` (device_time_future),
  `Sinkronisasi tertunda` (delayed_sync > 30 menit), `Akurasi GPS rendah` (> 100 m),
  `Di luar radius`, `Lokasi tidak terbaca`.

**Antrean bertahan** di IndexedDB: tutup tab, muat ulang, atau pindah halaman — entri tetap ada
sampai berhasil terkirim. Untuk mengosongkan antrean saat pengujian:
DevTools → **Application → IndexedDB → ax-erp → attendance_queue** → hapus entri.

> Jika Anda mematikan izin lokasi, absensi tetap tercatat (geofence nonaktif → status
> "Geofence nonaktif"), tetapi bila geofence diaktifkan maka posisi wajib terbaca.

---

## 3. Rekap & koreksi (HR)

Masuk sebagai `owner` atau `hr` → menu **Absensi** → tombol **Rekap & Koreksi**
(`http://localhost:8080/attendance/recap`).

1. Enam kartu ringkasan: Hadir, Terlambat, Alfa, Cuti/Sakit, Anomali, Total Baris.
2. Filter: rentang tanggal (default: awal bulan s/d hari ini), karyawan, departemen, status →
   **Terapkan**. Tombol **Ekspor CSV** mengunduh hasil yang sedang tampil.
3. Tabel menampilkan tanggal, karyawan, shift, masuk (+ ikon mata untuk membuka selfie), keluar,
   terlambat, jarak, status, sumber (Online/Offline/Manual), dan flag anomali.
4. Klik **Koreksi** pada sebuah baris → halaman koreksi menampilkan data saat ini (termasuk
   selfie, jarak, status geofence, durasi kerja) dan formulir:
   - ubah **jam masuk/keluar** (datetime-local), **status**, **terlambat (menit)**, isi
     **alasan koreksi** → **Simpan Koreksi**.
   - Hasil: pesan sukses, dan di **Jejak Audit** tercatat `hr.attendance.correct` beserta
     nilai sebelum/sesudah (disimpan di tabel `attendance_corrections`, kind `hr_edit`).

---

## 4. Pengajuan koreksi oleh karyawan → persetujuan HR

1. Masuk sebagai `staff` → **Absensi** → kartu **Ajukan Koreksi** → **Buka**.
2. Isi tanggal, jam masuk dan/atau jam keluar, dan alasan → **Kirim Pengajuan**.
   - Pesan: "Pengajuan koreksi terkirim. Menunggu persetujuan HR."
   - Muncul di kartu **Pengajuan Saya** dengan badge **Menunggu**.
3. Pindah ke `owner`/`hr` → **Rekap & Koreksi** → kartu **Menunggu Persetujuan (1)**.
   - **Setujui** → jam absensi langsung diperbarui + badge berubah **Disetujui**.
   - **Tolak** (dengan catatan opsional) → status **Ditolak**, catatan absensi tidak berubah.
4. Karyawan melihat hasilnya di **Pengajuan Saya**.

---

## 5. Geofence

Masuk sebagai `owner` → **Pengaturan → Lokasi & Geofence**. Catatan: pada tenant Anda geofence **sudah aktif** (mode *flag*, radius 50 m, koordinat kantor di area Garut), sehingga clock-in dari lokasi lain akan langsung mendapat flag "Di luar radius".

| Uji | Setelan | Hasil yang diharapkan |
| :-- | :-- | :-- |
| Nonaktif | "Aktifkan pembatasan radius" = mati | Clock-in selalu berhasil; geofence = "Geofence nonaktif" |
| Tanda (flag) | Aktif, lat/lng kantor, radius kecil (mis. 50 m), mode "Catat & tandai" | Clock-in dari lokasi jauh tetap berhasil, muncul flag **Di luar radius** di ringkasan & rekap |
| Tolak (block) | mode "Tolak absensi" | Clock-in dari luar radius **ditolak**: "Anda berada di luar radius absensi", tidak ada catatan baru |

Tips: isi koordinat kantor dengan lokasi Anda sendiri lalu radius 50 m; menjauhlah (atau ubah
koordinat kantor ke titik lain) untuk memicu kondisi "di luar radius".

---

## 6. Keterlambatan & shift

1. **Data Master HR** (`owner`/`hr` → Karyawan → **Data Master**) → ubah shift **Pagi** menjadi
   mulai `06:00`, toleransi `0` → Simpan.
2. Clock-in sebagai `owner` → status menjadi **Terlambat** dengan menit sesuai selisih, dan
   kolom **Terlambat** terisi di ringkasan serta rekap.
3. Kembalikan shift menjadi `08:00` / toleransi `10` setelah selesai.
4. Untuk menguji shift malam (lintas hari): shift **Malam** (22:00–07:00). Clock-in malam hari
   lalu clock-out pagi berikutnya tetap menutup catatan yang sama (record dicari dalam 24 jam
   terakhir, bukan berdasarkan tanggal kalender).

---

## 7. Hak akses (RBAC) yang perlu dicek

| Akun | /attendance | /attendance/recap | /attendance/sync | /files/{id} selfie orang lain |
| :-- | :-- | :-- | :-- | :-- |
| `owner`, `hr` | 200 | 200 | 403 (tanpa izin offline) | 200 (punya `hr.attendance.view`) |
| `teknisi` | 200 | 403 | 200 | 403 (hanya selfie sendiri) |
| `staff` | 200 | 403 | 403 | 403 (hanya selfie sendiri) |

Uji cepat: masuk `staff` lalu buka `http://localhost:8080/attendance/recap` → halaman **Akses ditolak**.

---

## 8. Batasan saat ini (jangan dianggap bug)

- **Status Cuti/Sakit** belum berasal dari pengajuan — modul Pengajuan (M4) akan mengisinya
  otomatis. Sementara ini HR dapat menyetelnya lewat form Koreksi.
- **Keterlambatan belum memotong gaji** — komponen denda flat baru dipakai di payroll (M5).
- **Kamera & GPS butuh secure context.** Di localhost berjalan normal. Di server produksi dengan
  `http://IP` browser akan memblokir kamera/lokasi — perlu **HTTPS** (mis. Caddy) atau akses
  lewat `localhost`. Ini akan saya masukkan ke catatan deployment M12.
- **Antrean offline terkirim saat halaman dibuka/di-refresh.** Sinkronisasi latar belakang
  (Background Sync API) bisa ditambahkan sebagai penyempurnaan; saat ini cukup untuk pola
  "buka halaman absensi → kirim".
- **Halaman perlu sekali dimuat saat online** agar aset tersimpan oleh service worker. HTML tidak
  di-cache (agar data absensi tidak pernah basi) — hanya aset statis.
- **Rekap dibatasi 500 baris** per tampilan; persempit rentang tanggal bila perlu.

---

## 9. Cara membersihkan data uji

```bash
# Hapus catatan absensi uji hari ini + koreksinya (data demo)
PGPASSWORD=erp_owner_dev psql -h localhost -U erp_owner -d axerp -c \
  "DELETE FROM attendance_corrections; DELETE FROM attendance;"

# Hapus file selfie uji di disk (opsional, tabel files ikut terhapus lewat catatan di atas)
rm -rf storage/uploads/1
```

Setel ulang pengaturan bila Anda mengubahnya selama pengujian
(**Pengaturan → Aturan Absensi** dan **Lokasi & Geofence**): selfie wajib = aktif,
toleransi 10 menit, geofence nonaktif, shift Pagi 08:00–17:00 toleransi 10.

---

## 10. Hasil verifikasi otomatis (sudah saya jalankan)

- `/attendance` 200 untuk `owner`/`hr`/`teknisi`/`staff`; `/attendance/recap` 403 untuk `staff`.
- Alur offline end-to-end: simulasi offline → **1 entri masuk antrean IndexedDB** → koneksi
  kembali → **terkirim otomatis saat halaman dimuat** → catatan absensi dibuat dengan
  `clock_in_source = offline_sync`, selfie tersimpan di `storage/uploads/1/…`, dan langsung
  muncul di ringkasan harian ("Sumber: Offline", terlambat 696 menit karena shift Pagi).
- Geofence diuji nyata: karena setelan Anda aktif (radius 50 m) sementara posisi uji di Jakarta,
  sistem menandai **Di luar radius** (mode *flag* → tetap tercatat). Mode *block* akan menolak.
- Ekspor CSV berisi kolom lengkap termasuk sumber, jarak, dan catatan anomali.
- Jejak audit mencatat `hr.attendance.clock_in` dengan ringkasan "Clock-in tercatat pukul 19:46
  (terlambat 696 menit)".
- Tiga bug ditemukan dan diperbaiki selama pengujian: `anomaly_flags` kosong dikirim `NULL`
  (melanggar NOT NULL), kolom `clock_out_source` NULL tidak bisa dipindai ke `string`, dan
  pengecekan akses berkas memakai izin `hr.attendance.view` yang dimiliki semua peran sehingga
  karyawan bisa membuka selfie rekan kerjanya — sekarang hanya HR (`hr.attendance.manage`) atau
  pemilik berkas sendiri yang boleh membuka.
