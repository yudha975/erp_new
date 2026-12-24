# Product Requirements Document (PRD)

**Nama Produk:** Ax ERP (Berdasar Studi Kasus)
**Platform:** Web Application (Go Language, Vite)
**Status Dokumen:** Draft / V1.0

## 1. Ringkasan Eksekutif (Executive Summary)

Aplikasi ini adalah sebuah sistem ERP (Enterprise Resource Planning) yang dirancang secara khusus untuk memfasilitasi kebutuhan operasional, sumber daya manusia (HR), keuangan, manajemen inventaris, dan pelayanan pelanggan/ticketing dalam satu platform terpusat. Sistem ini dibangun untuk menghilangkan penggunaan banyak _tools_ terpisah, sehingga perusahaan dapat beroperasi dengan lebih efisien, transparan, dan terukur.

## 2. Tujuan Bisnis (Business Goals)

- **Sentralisasi Data:** Menggabungkan data absensi, penggajian, aset, keuangan, dan data pelanggan di satu tempat.
- **Efisiensi Operasional:** Otomatisasi alur kerja seperti _approval_ (persetujuan) cuti, sinkronisasi data pelanggan dengan tiket Pemasangan Baru (PSB), dan pencatatan kas otomatis.
- **Peningkatan Layanan:** Mempercepat respon terhadap kendala pelanggan melalui sistem Ticketing yang terintegrasi dengan WhatsApp.
- **Kontrol Finansial:** Memberikan visibilitas langsung (secara _real-time_) kepada _Owner_ terkait arus kas operasional dan keuangan owner tanpa harus mencampurnya.

## 3. Fitur & Modul Utama (Core Features)

### 3.1. Manajemen Sumber Daya Manusia (HRIS)

- **Absensi & Kehadiran:** Karyawan dapat melakukan _clock-in_ dan _clock-out_. Sistem mencatat histori, shift, dan mendeteksi keterlambatan. System radius dari titik kordinat lokasi perusahaan (namun ini opsional, bisa aktifkan bisa juga di nonaktifkan)
- **Manajemen Karyawan (Pengguna):** Modul untuk menambah karyawan, mengatur jabatan, dan menetapkan Hak Akses (RBAC) secara dinamis ke tiap halaman.
- **Penggajian (Payroll):** Perhitungan gaji (termasuk _Take Home Pay_, dan _Tunjangan Lainnya_), potongan kasbon, dan pencetakan/slip gaji.
- **Pengajuan Cuti & Klaim:** Karyawan dapat mengajukan absen khusus/cuti dan klaim biaya/kasbon yang membutuhkan persetujuan berjenjang.

### 3.2. Ticketing & Layanan Pelanggan

- **Database Pelanggan:** Pencatatan administrasi (Nama, Alamat, Status, Shareloc, Foto Rumah) dan data teknis (IP Address, PPPoE, Router, SN Modem, Barang terpakai). Tersedia fitur Import CSV.
- **Manajemen Tiket (Helpdesk):** Pembuatan tiket Perbaikan (terintegrasi _autocomplete_ data pelanggan).
- **Integrasi WhatsApp:** Pengiriman notifikasi otomatis kepada teknisi atau grup saat ada tiket baru, serta template pesan WA yang dapat diubah secara dinamis.
- **Sales Order** : Pembuatan sales order untuk pelanggan (terintegrasi dengan database pelanggan). Akan ada status (Pending, Aktif, Cancelled). Akan ada data pembayaran (DP/Tunai/Tempo/Installment). Ada keterangan untuk teknisi untuk melakukan pemasangan dan keterangan Tercover atau Tidak (ini berdasarkan Radius).
- **Work Order** : Pembuatan work order untuk teknisi (terintegrasi dengan database pelanggan).akan ada status (Pending, Aktif, Cancelled).

### 3.3. Keuangan & Akuntansi (Finance)

- **Arus Kas Operasional:** Pencatatan pemasukan harian dan pengeluaran harian perusahaan.
- **Tagihan Rutin:** Pengingat dan pencatatan pembayaran tagihan periodik perusahaan (misal: listrik, internet, air, ruko, dsb).
- **Keuangan Owner (Privat):** Modul khusus yang terpisah dari operasional untuk _Owner_, mencatat keuangan pribadi. Mendukung sinkronisasi _Petty cash_ langsung ke kas operasional saat dana disuntikkan. Dilengkapi dengan grafik (Chart) interaktif bulanan.

### 3.4. Manajemen Inventaris (Gudang)

- **Master Barang:** Pencatatan stok barang, kategori, satuan, dan _stock opname_.
- **Transaksi Barang:** Pencatatan barang masuk (In) dan barang keluar (Out) untuk kebutuhan teknisi/operasional.
- **Asset Peruhsaan** : Pencatatan asset perusahaan (misal : Router, Modem, Kabel, dll).Asset ini akan dihubungkan dengan database pelanggan. Jadi setiap asset bisa memiliki data pelanggan (misal : Router, Modem, Kabel, dll). Akan ada status (Aktif, Rusak, Hilang).

## 4. Kebutuhan Non-Fungsional (Non-Functional Requirements)

- **Keamanan (Security):** Autentikasi berlapis dan Role-Based Access Control (RBAC). Hanya _Owner/Superadmin_ yang dapat melakukan perubahan kritis (write-access), sementara role lain dibatasi (view-only).
- **Performa (Performance)**: Manajemen asset frontend _(JS, CSS, serta pustaka pendukung)_ dioptimalkan menggunakan _Vite_ untuk bundling yang cepat, _hot module replacement (HMR)_ saat pengembangan, serta pemuatan aset yang efisien (code splitting dan minification) pada lingkungan produksi. Interaksi ringan seperti modals dan full-screen preview gambar ditangani secara client-side menggunakan _Alpine.js_ tanpa beban server round-trip.
- **Desain & UI/UX:** Antarmuka modern dengan _Theme Toggle (Dark/Light)_ dengan aksen warna yang jelas untuk status (Aktif: Hijau, Suspend: Merah), memanfaatkan ekosistem Tailwind CSS. Responsif untuk penggunaan di _Desktop_ maupun _Smartphone_.

## 5. User Roles (Peran Pengguna)

1. **Superadmin / Owner:** Akses penuh ke seluruh modul, termasuk laporan keuangan, manajemen _roles_, dan metrik performa (_dashboard_). Hak tulis penuh pada Master Data.
2. **HR Admin:** Fokus pada pengelolaan absensi, klaim, kasbon, dan pembuatan data slip gaji.
3. **Admin / CS:** Fokus pada pembuatan tiket (_Ticketing_), database pelanggan, dan respon notifikasi WhatsApp.
4. **Teknisi:** Fokus menerima notifikasi tiket dan melakukan klaim penugasan tiket di lapangan.
5. **Staff Biasa:** Akses mandiri untuk melihat slip gaji pribadi, melakukan absensi, mengajukan kasbon/cuti, dan melihat riwayat absensi mandiri.
6. **Freelance** :Freelance adalah orang yang bekerja tidak tetap di perusahaan. Dia akan membantu melakukan pekerjaan tertentu (misal : perbaikan, pemasangan, dll). Dia hanya akan mendapatkan bayaran sesuai dengan pekerjaan yang dia lakukan.

## 6. Integrasi Eksternal

- **WhatsApp API:** Menghubungkan _gateway_ WA (dengan metode QR Code) untuk pengiriman notifikasi terotomatisasi.
- **Storage / Cloud (Future Scope):** Rencana migrasi penyimpanan bukti gambar (foto rumah, bukti bayar) dari _local storage_ ke _Object Storage_ (seperti Amazon S3 atau Cloudflare R2) untuk menjaga efisiensi ruang server.

## 7. Business Flow (Alur Bisnis)

### 7.1. Alur Ticketing (Perbaikan & Pemasangan Baru)

Alur ini menjelaskan bagaimana tiket dikelola dari mulai dibuat oleh Admin/CS hingga diselesaikan oleh Teknisi di lapangan.

```mermaid
flowchart TD
    A[Admin/CS Menerima Laporan/Permintaan Perbaikan] --> B[Input Nama Pelanggan]
    B --> C[Sistem Autocomplete Data Alamat & Shareloc]
    C --> D[Simpan Tiket]
    D --> E[Tiket Berstatus 'Open']

    E --> F[Sistem Mengirim Notifikasi WA ke Grup Teknisi]
    F --> G[Teknisi Melihat Tiket & Klik 'Klaim']
    G --> H[Status Berubah Menjadi 'In Progress']
    H --> I[Teknisi Menuju Lokasi & Bekerja]
    I --> J[Teknisi Klik 'Selesai']
    J --> K[Status Berubah Menjadi 'Done']
    K --> L[Sistem Mengirim Pesan Selesai ke WA]
```

### 7.2. Alur Keuangan & Injeksi Petty Cash

Alur pencatatan keuangan dari sisi kas operasional perusahaan dan dompet pribadi (Owner).

```mermaid
flowchart TD
    A[Owner / Keuangan] --> B{Sumber Dana / Transaksi?}

    B -->|Pengeluaran Rutin Perusahaan| C[Modul Tagihan Rutin]
    C --> D[(Kas Operasional Berkurang)]

    B -->|Transaksi Pribadi Owner| E[Modul Keuangan Owner]
    E --> F[(Kas Owner)]

    B -->|Injeksi Modal ke Perusahaan| G[Modul Keuangan Owner]
    G -->|Pilih Kategori: Petty Cash / Injeksi| H[Simpan Pengeluaran Owner]
    H --> I[(Saldo Pribadi Owner Berkurang)]
    I --> J[Otomatis Mencatat Pemasukan di Kas Operasional]
    J --> K[(Saldo Perusahaan Bertambah)]
```

### 7.3. Alur Absensi & Penggajian Karyawan

Alur bagaimana kehadiran memengaruhi gaji dan proses pengajuan klaim/kasbon.

```mermaid
flowchart TD
    A[Karyawan] --> B[Absensi Harian]
    B --> C{Tepat Waktu?}
    C -->|Ya| D[Status: Hadir]
    C -->|Tidak| E[Status: Terlambat]

    A --> F[Pengajuan Cuti / Kasbon / Klaim]
    F --> G[Masuk Antrean Approval HR]
    G --> H{Disetujui HR?}
    H -->|Ditolak| I[Selesai]
    H -->|Disetujui| J[Tercatat di Sistem]

    D --> K[Proses Payroll Bulanan]
    E --> K
    J --> K

    K --> L[Hitung Potongan Kasbon, Denda, & Bonus Fee]
    L --> M[Generate Take Home Pay]
    M --> N[Cetak Slip Gaji]
```

### 7.4. Alur input SO (Sales Order) hingga ke WO (Work Order)

Alur bagaimana kehadiran memengaruhi gaji dan proses pengajuan klaim/kasbon.

```mermaid
flowchart TD
    A([Start: Calon Pelanggan]) --> B[Sales: Input Data Pelanggan di SO]
    B --> C[Admin: Cek Ketersediaan Jalur Kabel / Coverage]

    C -->|Tidak Tercover| D[Ubah Status SO ke Prospek]
    D --> E[(Simpan di Tabel Prospek / DB Ekspansi)]
    E --> F([Selesai - Pending Jaringan])

    C -->|Tercover| G[(Simpan Data ke DB Pelanggan)]
    G --> H[Konversi SO menjadi Work Order - WO]
    H --> I[Serahkan WO ke Teknisi Lapangan]
    I --> J[Teknisi: Instalasi & Input Detail Pemasangan]
    J --> K[NOC: Input IP Address, PPPoE Username & Config]
    K --> L[NOC: Pengujian & Aktivasi Internet]
    L --> M([Selesai - Internet Aktif])
```

---

_Dokumen ini disusun untuk memberikan pedoman menyeluruh terkait fitur dan alur logika aplikasi pada tahap pengembangan saat ini._
