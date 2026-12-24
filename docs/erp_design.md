# ERP Dashboard Design System Specification

Panduan sistem desain dan dokumentasi UI/UX ini dibuat berdasarkan referensi rancangan **Ax ERP**. Dokumen ini berfungsi sebagai acuan standar untuk pengembangan antarmuka pengguna (UI) dan pengalaman pengguna (UX) pada aplikasi ERP berbasis web/SaaS.

---

## 1. Ringkasan Proyek & Tujuan UX (Project & UX Goals)

- **Produk:** Ax ERP System
- **Target Pengguna:** Eksekutif C-Level, Manajer Operasional, Analis Keuangan, dan Tim Admin Enterprise.
- **Tujuan Utama UX:**
  - **Mengurangi Beban Kognitif (_Cognitive Load_):** Mengubah tampilan data ERP tradisional yang padat dan rumit menjadi layout berbasis kartu (_modular card-based layout_) yang bersih dan terstruktur.
  - **Informasi Berbasis Keterbacaan Cepat (_Scannability_):** Memisahkan data kualitatif dan kuantitatif secara tegas menggunakan hierarki visual, kontras warna, serta visualisasi data interaktif.
  - **Pengambilan Keputusan Cepat (_Insight-Driven_):** Menyoroti KPI kunci (_Above the Fold_) agar _decision maker_ dapat melihat tren performa bisnis secara instan.

---

## 2. Sistem Warna (Color System)

Sistem warna Ax ERP menggunakan kombinasi warna netral sejuk dengan aksen biru/cyan cerah untuk menciptakan suasana profesional, tenang, dan dapat dipercaya (_trustworthy_).

### 2.1. Warna Netral & Latar Belakang (Base & Neutral Colors)

| Token Warna            | Nilai Hex | Penggunaan Utama                                     |
| :--------------------- | :-------- | :--------------------------------------------------- |
| `color-bg-app`         | `#F1F2F4` | Latar belakang aplikasi / canvas utama               |
| `color-bg-surface`     | `#FFFFFF` | Latar belakang kartu (_cards_), kontainer, dan modal |
| `color-bg-dark`        | `#1A222C` | Latar belakang sidebar / komponen kontras tinggi     |
| `color-border`         | `#E2E8F0` | Garis pemisah halus (_divider_) dan border kartu     |
| `color-text-primary`   | `#0F172A` | Judul, angka statistik utama, dan teks tebal         |
| `color-text-secondary` | `#64748B` | Label, sub-teks, dan instruksi penjelas              |
| `color-text-muted`     | `#ABA9A8` | Placeholder, teks non-aktif, dan footer card         |

### 2.2. Warna Brand & Akses (Primary & Accent Colors)

| Token Warna           | Nilai Hex | Penggunaan Utama                                       |
| :-------------------- | :-------- | :----------------------------------------------------- |
| `color-primary`       | `#219BF8` | Tombol aksi utama (CTA), indikator navigasi aktif      |
| `color-primary-hover` | `#117EAD` | Status _hover_ pada tombol utama                       |
| `color-accent-light`  | `#A3E5F0` | Latar belakang _highlight_, badge status pasif, grafik |
| `color-accent-mid`    | `#49BBE9` | Warna grafik aksen, elemen visual pendukung            |

### 2.3. Warna Status & Indikator (Status & Feedback Colors)

| Status              | Nilai Hex | Penggunaan                                        |
| :------------------ | :-------- | :------------------------------------------------ |
| **Success / Up**    | `#10B981` | Tren positif, persentase naik, transaksi berhasil |
| **Warning / Alert** | `#F59E0B` | Perhatian stok rendah, transaksi tertunda         |
| **Danger / Down**   | `#EF4444` | Tren menurun, indikator galat/error               |

---

## 3. Tipografi (Typography System)

Menggunakan keluarga huruf sans-serif modern (Rekomendasi: **Inter**, **Plus Jakarta Sans**, atau **SF Pro Display**) untuk menjaga tingkat keterbacaan (_readability_) angka dan teks pada berbagai ukuran layar.

| Peran               | Ukuran (px / rem) | Weight          | Line Height | Usage                          |
| :------------------ | :---------------- | :-------------- | :---------- | :----------------------------- |
| **Display KPI**     | 32px / 2.0rem     | Bold (700)      | 1.2         | Angka utama statistik/KPI      |
| **Heading 1**       | 24px / 1.5rem     | Semi-Bold (600) | 1.3         | Judul halaman utama            |
| **Heading 2**       | 18px / 1.125rem   | Semi-Bold (600) | 1.4         | Judul modul / nama kartu       |
| **Body Large**      | 16px / 1.0rem     | Medium (500)    | 1.5         | Teks isi penting, label input  |
| **Body Small**      | 14px / 0.875rem   | Regular (400)   | 1.5         | Teks sekunder, deskripsi tabel |
| **Caption / Badge** | 12px / 0.75rem    | Medium (500)    | 1.4         | Metadata, tag, tooltip, badge  |

---

## 4. Tata Letak & Arsitektur Informasi (Layout & Structure)

Sistem tata letak menggunakan metode **3-Column Grid Layout** yang fleksibel untuk aplikasi web/desktop.

```
+-------------------------------------------------------------------------+
| [Sidebar] | [Top Navigation Bar / Global Search & Profile]              |
|           +-------------------------------------------------------------+
|  Logo     | [KPI Metric Card 1]  [KPI Metric Card 2]  [KPI Metric Card 3]|
|           +-------------------------------------------------------------+
|  Nav      | [Main Chart / Financial Trend]       | [Secondary Panel]    |
|  Links    |                                      | - Recent Activity    |
|           |                                      | - Quick Actions      |
|           +--------------------------------------+----------------------+
|           | [Data Table / Modular Grid Content]                         |
+-------------------------------------------------------------------------+
```

### 4.1. Komponen Tata Letak Utama

1. **Sidebar Navigation (Dark Mode Optional / High Contrast):**
   - **Posisi:** Kiri (Fixed, Width: 260px / Collapsed: 80px).
   - **Konten:** Logo perusahaan, menu navigasi utama (Dashboard, Finance, Inventory, HR, Analytics), serta tombol Pengaturan & Profil.
2. **Top Navigation Bar:**
   - **Posisi:** Atas (Sticky, Height: 72px).
   - **Konten:** Pencarian global (_Global Search Bar_), Notifikasi (_Bell Icon_), Pemilih Tanggal/Filter Rentang Waktu, dan Profil Pengguna.
3. **Main Content Canvas:**
   - **Posisi:** Area Tengah & Kanan (Fluid, Padding: 24px - 32px).
   - **Grid System:** 12-Column Responsive CSS Grid dengan _gap_ sebesar 20px - 24px.

---

## 5. Komponen UI Utama (Core UI Components)

### 5.1. Kartu KPI / Metric Card

- **Struktur Visual:**
  - Container: `background: #FFFFFF`, `border-radius: 12px`, `padding: 20px`, `border: 1px solid #E2E8F0`.
  - Top Row: Label Metrik + Ikon Kategori.
  - Middle Row: Nilai Utama (Tipografi Display KPI).
  - Bottom Row: Badges Tren (+12.5% vs last month) menggunakan warna hijau/merah.

### 5.2. Visualisasi Data (Charts & Graphs)

- **Main Trend Chart:** Area Chart / Smooth Line Chart dengan gradasi transparan di bawah garis data.
- **Secondary Chart:** Bar Chart vertikal dengan sudut membulat (_border-radius top: 4px_) untuk perbandingan bulanan.
- **Interaktivitas:**
  - _Hover State:_ Menampilkan _Tooltip Custom_ dengan detail nilai numerik, tanggal, dan perbandingan.

### 5.3. Tabel Data (Data Tables)

- **Prinsip Design:**
  - Mengurangi garis pembatas vertikal (_vertical borders_) untuk kesan lebih bersih.
  - Menambahkan _hover background color_ (`#F8FAFC`) pada baris tabel saat ditunjuk kursor.
  - Penggunaan status tag/badge di dalam kolom tabel untuk menunjukkan status (_Pending, Completed, Cancelled_).

---

## 6. Panduan Pengalaman Pengguna (UX Best Practices)

1. **Responsif & Penyesuaian Grid (_Adaptive Layout_):**
   - Pada resolusi layar laptop/desktop standar (1440px - 1920px), seluruh widget utama harus terlihat tanpa butuh _horizontal scrolling_.
   - Pada layar lebih kecil (Tablet/Laptop 13"), panel samping kanan secara otomatis berpindah ke bawah (_stacking grid_).
2. **Manajemen Densitas Data (_Data Density Control_):**
   - Menyediakan sakelar pilihan tampilan (_Density Switcher: Compact vs Comfortable_) untuk memenuhi kebutuhan pengguna operasional yang butuh tabel padat maupun pengguna eksekutif yang butuh visual teratur.
3. **Umpan Balik Visual Interaktif (_Micro-interactions_):**
   - Memberikan efek transisi halus (150ms - 200ms `ease-in-out`) pada status _hover_ tombol, perubahan tab, dan filter grafik.
   - _Skeleton Loading State_ digunakan saat memuat data besar pada dashboard untuk mengurangi persepsi waktu tunggu pengguna.

---

## 7. Kesimpulan & Langkah Pengembangan

Spesifikasi sistem desain Ax ERP ini berfokus pada **keseimbangan antara estetika modern dan fungsionalitas data enterprise**. Dengan mengikuti panduan warna, tipografi, dan komponen di atas, tim pengembang dapat membangun antarmuka ERP yang ramah pengguna, konsisten, dan mudah dikembangkan (_scalable_) di masa mendatang.
