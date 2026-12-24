# AXERP — Panduan Pengguna (operator handbook)

**Untuk pengguna aplikasi (Owner, Admin/CS, HR, Teknisi) — bukan untuk DevOps.**
Untuk instalasi, backup dan upgrade lihat `RUNBOOK.md`; untuk gambaran sistem lihat `ARCHITECTURE.md`.

Written for the people who use the system daily. Every menu name is quoted exactly as it
appears in the sidebar, so you can follow it on screen. For installation, backups and
upgrades see `RUNBOOK.md`.

---

## 1. What lives where

| Menu | Isi | Siapa yang pakai |
| :-- | :-- | :-- |
| **Dashboard** | Ringkasan hari ini: kas, pelanggan aktif, tiket terbuka, stok menipis, pengajuan menunggu, aktivitas terbaru | Semua |
| **Absensi** | Clock-in/out dengan selfie, rekap, koreksi | Semua (lapangan: teknisi) |
| **Karyawan** | Data karyawan, jabatan, departemen, shift | HR |
| **Pengajuan** | Cuti, klaim, kasbon — pengajuan dan kotak persetujuan | Semua mengajukan; HR/Owner menyetujui |
| **Payroll** | Hitung gaji per periode, komponen, pembayaran | HR + Owner (pembayaran) |
| **Slip Gaji** | Slip per karyawan (HTML + PDF) | Semua (milik sendiri) |
| **Pelanggan** | Database pelanggan, paket & harga, prospek, impor CSV | Admin/CS |
| **Tiket** | Keluhan pelanggan sampai selesai, klaim teknisi | Admin/CS + Teknisi |
| **Sales Order** | Order baru/pasang, pembayaran, cek coverage | Admin/CS |
| **Work Order** | Pemasangan: material, data NOC, aktivasi | Teknisi (lapangan), Admin/CS (jadwal & aktivasi) |
| **Inventaris** | Barang, stok masuk/keluar, kartu stok, opname | Admin/CS (stok); Teknisi hanya melihat |
| **Aset** | Aset perusahaan (modem/ONT), pemasangan ke pelanggan | Admin/CS |
| **Kas Operasional** | Uang perusahaan: pemasukan, pengeluaran, saldo | Owner, Admin/CS |
| **Tagihan Rutin** | Tagihan berulang + pengingat WhatsApp | Owner, Admin/CS |
| **Keuangan Owner** | Uang pribadi owner + injeksi ke perusahaan | Owner saja |
| **Insentif → Bonus & THR** | Bonus/THR yang muncul di slip gaji | Owner, HR |
| **Insentif → Fee & Komisi** | Komisi yang dibayar terpisah dari gaji | Owner, Admin/CS, HR |
| **Insentif → Fee Saya** | Saldo komisi milik sendiri | Semua |
| **Laporan** | Corong penjualan, kinerja tiket, kasbon, persediaan, payroll per periode + ekspor CSV | Owner, HR, Admin/CS |
| **Pengguna / Peran & Hak Akses** | Akun dan izin | Owner |
| **Jejak Audit** | Siapa mengubah apa, kapan | Owner |
| **WhatsApp** | Template pesan, target, log pengiriman | Owner / Admin |

---

## 2. Siapa boleh apa

- **Owner / Superadmin** — semua, termasuk Keuangan Owner dan Pengaturan.
- **HR Admin** — karyawan, absensi, pengajuan, payroll, bonus & THR. **Tidak** bisa melihat pelanggan, inventaris, atau aset; **tidak** menyetujui pencairan fee.
- **Admin / CS** — pelanggan, tiket, sales order, work order (jadwal/aktivasi), inventaris (stok), aset, kas operasional, tagihan, fee. **Tidak** mengelola master barang/aset.
- **Teknisi** — pekerjaan lapangan saja: work order miliknya, catat material, catatan & foto lapangan, tiket, absensi. Inventaris dan aset hanya dilihat.
- **Staff** — absensi, pengajuan, slip gaji, fee & bonus milik sendiri.
- **Freelance** — seperti staff, plus tiket dan work order (lihat saja).

Aturan yang perlu diingat: **tidak ada satu orang pun yang bisa menyetujui pengajuannya sendiri**, dan
**pencairan fee selalu berakhir di Owner**.

---

## 3. Tugas harian

**Admin/CS**
1. **Pelanggan baru** → "Pelanggan" → "Tambah Pelanggan" (isi alamat + shareloc).
2. **Order baru** → "Sales Order" → isi pelanggan, paket, pembayaran. Cek coverage dulu
   (tombol Peta). Jika belum tercover → "Tandai Prospek"; jika sudah → "Konversi ke Work Order".
3. **Tiket masuk** → "Tiket" → "Buat Tiket" → teknisi mengklaim sendiri dari daftar.
4. **Pembayaran** → buka order → "Catat Pembayaran". Registrasi/instalasi sering dibayar setelah
   pemasangan: bukanya di halaman Work Order, kartu "Pembayaran Instalasi".
5. **Stok keluar/masuk manual** → "Inventaris" → tombol stok. Untuk material pemasangan **jangan** di
   sini: teknisi mencatatnya di work order dan stok berkurang otomatis.

**Teknisi**
1. "Work Order" — daftar sudah otomatis menampilkan **tugas Anda saja** (hilangkan centang "Hanya
   tugas saya" untuk melihat semua).
2. Buka tugas → kartu **"Material Terpakai"** → pilih barang + jumlah → "Tambah Material". Stok
   langsung berkurang dan tercatat di kartu stok.
3. Tulis **"Catatan Lapangan"** dan unggah foto (JPG/PNG) → "Simpan Catatan".
4. Selesai? Jadwal, data NOC dan aktivasi pelanggan dikerjakan Admin/CS — Anda tidak perlu mengisinya.

**Owner**
1. Cek **Dashboard** (saldo, tiket, pengajuan) dan **Arus Kas Operasional**.
2. Periode keuangan ada di kanan atas (Siklus 25–24 atau Bulan kalender) — berlaku untuk seluruh
   halaman, dan bisa diganti tanpa berpindah halaman.
3. "Tagihan Rutin" → "Bayar" untuk tagihan jatuh tempo.
4. "Insentif → Fee & Komisi" → tombol **"Cairkan"** pada pengajuan yang sudah disetujui Admin/CS.

---

## 4. Tugas berkala

**Bulanan — payroll**
1. "Payroll" → isi periode → **"Hitung"**. Sistem mengambil absensi, kasbon, komponen, dan bonus
   periode itu.
2. Periksa daftar; tambah penyesuaian bila perlu (bonus/THR ada di menu Insentif).
3. **"Tutup"** — setelah ditutup, slip terbit dan angka tidak bisa diubah lagi.
4. Catat pembayaran per karyawan (atau "Bayar Semua"), lalu ekspor CSV bank untuk transfer.

**Bulanan — tagihan langganan pelanggan** (belum otomatis)
Tagihan bulanan pelanggan belum dibuat sistem. Pemasukan pelanggan dicatat sebagai pembayaran pada
order. Ini bagian dari rencana "Master Finance" yang ditunda — lihat §14 rencana proyek.

**Stok opname** — "Inventaris" → "Stock Opname" → "Buka Stock Opname", isi hitungan fisik, lalu
setujui. Selisih menyesuaikan stok dan tercatat sebagai mutasi.

---

## 5. Cara melakukan hal-hal tertentu

| Ingin… | Caranya |
| :-- | :-- |
| Memberi THR / bonus | "Insentif → Bonus & THR" → pilih periode → pilih karyawan (**Pilih semua** untuk seluruh karyawan) → isi nominal → Simpan. Muncul sebagai satu baris di slip gaji periode itu. Bonus pada periode yang sudah ditutup ditolak. |
| Membatalkan bonus | Baris bonus → "Batalkan" (hanya selama periodenya belum ditutup/dibayar). |
| Mencatat komisi | "Insentif → Fee & Komisi" → "Catat Komisi" → pilih karyawan penerima pelanggan → isi nominal. |
| Karyawan mengambil sebagian fee | Karyawan: "Insentif → Fee Saya" → "Ajukan Pencairan Sebagian". Lalu Admin/CS menyetujui, dan Owner mencairkan. Saldo otomatis berkurang saat diajukan. |
| Klaim reimbursement | "Pengajuan" → "Kirim Klaim" + foto bukti (wajib). Setelah disetujui, **uangnya langsung dibayar** dari kas operasional dan tidak lagi muncul di slip gaji. |
| Cuti | "Pengajuan" → "Kirim Pengajuan Cuti". Cuti yang disetujui otomatis menandai absensi. |
| Kasbon | "Pengajuan" → "Kirim Pengajuan Kasbon". Angsuran otomatis dipotong dari payroll tiap bulan; persetujuan terakhir Owner. |
| Mencetak laporan | Halaman laporan mana pun → "Cetak" (kertas putih, tanpa menu samping) atau tombol CSV untuk Excel. |
| Mencetak slip gaji | "Slip Gaji" → pilih periode → "PDF" atau "Cetak". |
| Mencari cepat | Kotak pencarian di atas: ketik nama pelanggan → klik hasilnya, atau Enter untuk daftar pelanggan, atau pilih "Cari di tiket/sales order/work order". |
| Mengganti periode keuangan | Chip tanggal di kanan atas. |

---

## 6. Hal yang sering ditanyakan

**Kenapa teknisi tidak bisa mengubah data NOC atau mengaktifkan pelanggan?**
Itu keputusan pemilik: teknisi hanya mencatat pekerjaan lapangan (material, catatan, foto). Aktivasi
ada di Admin/CS/NOC.

**Kenapa HR tidak bisa menyetujui pencairan fee?**
Alurnya Admin/CS dulu, lalu Owner yang membayar. HR mencatat komisi dan melihat semua saldo.

**Kenapa slip gaji tidak memuat klaim dan fee?**
Keduanya dibayar terpisah — klaim saat disetujui, fee lewat halaman Fee. Slip gaji berisi gaji pokok,
tunjangan dan bonus saja.

**Stok tidak cocok dengan hitungan fisik?**
Barang tidak pernah dilaporkan sebagai material di work order. Cek "Inventaris → Mutasi Stok": setiap
perubahan stok punya sumber (work order, opname, pembelian, penyesuaian).

**Pelanggan prospek yang sudah tercover, bagaimana?**
Buka prospeknya → "Perbarui Coverage" → status berubah menjadi menunggu, lalu bisa dikonversi ke order.

---

## 7. Kalau ada masalah

| Gejala | Yang dicek |
| :-- | :-- |
| Halaman tidak bisa dibuka (403) | Peran Anda tidak punya hak untuk halaman itu. Minta Owner menambahkannya di "Peran & Hak Akses". |
| Notifikasi WhatsApp tidak terkirim | "WhatsApp" → cek status koneksi dan log pengiriman. |
| Laporan kosong | Cek periode di kanan atas — mungkin sedang menampilkan periode lain. |
| Angka kas tidak sesuai | "Kas Operasional": baris yang salah dibatalkan (void), bukan dihapus, agar jejaknya tetap ada. Batalkan transaksi yang salah. |
| Perlu menambah hak akses ke satu orang | "Peran & Hak Akses" → tab per pengguna, atau "Pengguna" → detail → izin khusus. |
