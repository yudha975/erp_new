package web

import (
	"context"
	"encoding/csv"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"axerp/internal/platform/db"
	"axerp/web/views"
)

// Reports renders the reporting overview (GET /reports).
func (a *App) Reports(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	data := views.ReportsData{CanExport: principal.Permissions.Has("dash.report.view")}

	err := a.DB.WithTenant(r.Context(), principal.TenantID, func(q db.Querier) error {
		// Sales order → work order funnel.
		funnelRows, err := q.Query(r.Context(), funnelQuery)
		if err != nil {
			return err
		}
		for funnelRows.Next() {
			var row views.ReportRow
			if err := funnelRows.Scan(&row.Label, &row.Value, &row.Note); err != nil {
				funnelRows.Close()
				return err
			}
			data.Funnel = append(data.Funnel, row)
		}
		funnelRows.Close()

		var created, converted int
		if err := q.QueryRow(r.Context(), `
			SELECT count(*), count(*) FILTER (WHERE wo_id IS NOT NULL) FROM sales_orders`).
			Scan(&created, &converted); err != nil {
			return err
		}
		if created > 0 {
			data.Conversion = fmt.Sprintf("%.0f%%", float64(converted)/float64(created)*100)
		} else {
			data.Conversion = "—"
		}

		// Tickets per technician: volume, completion and average handling time.
		techRows, err := q.Query(r.Context(), technicianQuery)
		if err != nil {
			return err
		}
		for techRows.Next() {
			var (
				name     string
				assigned int
				done     int
				avg      *float64
			)
			if err := techRows.Scan(&name, &assigned, &done, &avg); err != nil {
				techRows.Close()
				return err
			}
			stat := views.TechnicianStat{Name: name, Assigned: assigned, Done: done, AvgHours: "—"}
			if avg != nil {
				stat.AvgHours = strconv.FormatFloat(*avg, 'f', 1, 64) + " jam"
			}
			if assigned > 0 {
				stat.Completion = fmt.Sprintf("%.0f%%", float64(done)/float64(assigned)*100)
			} else {
				stat.Completion = "—"
			}
			data.Technicians = append(data.Technicians, stat)
		}
		techRows.Close()

		if err := q.QueryRow(r.Context(), `
			SELECT count(*) FILTER (WHERE status = 'open'),
			       count(*) FILTER (WHERE status = 'in_progress'),
			       count(*) FILTER (WHERE status = 'done'),
			       count(*) FILTER (WHERE status = 'cancelled')
			FROM tickets`).Scan(&data.TicketTotals.Open, &data.TicketTotals.InProgress,
			&data.TicketTotals.Done, &data.TicketTotals.Cancelled); err != nil {
			return err
		}

		// Outstanding cash loans.
		kasbonRows, err := q.Query(r.Context(), `
			SELECT e.name, k.remaining_amount::bigint, k.installment_amount::bigint
			FROM kasbons k JOIN employees e ON e.id = k.employee_id
			WHERE k.status = 'active' AND k.remaining_amount > 0
			ORDER BY k.remaining_amount DESC LIMIT 10`)
		if err != nil {
			return err
		}
		var kasbonTotal int64
		for kasbonRows.Next() {
			var (
				name        string
				remaining   int64
				installment int64
			)
			if err := kasbonRows.Scan(&name, &remaining, &installment); err != nil {
				kasbonRows.Close()
				return err
			}
			kasbonTotal += remaining
			data.Kasbon = append(data.Kasbon, views.KasbonRow{
				Employee: name, Outstanding: rupiahID(remaining),
				Installments: rupiahID(installment) + "/bulan",
			})
		}
		kasbonRows.Close()
		data.KasbonTotal = rupiahID(kasbonTotal)

		// Inventory value and stock health.
		var (
			stockValue int64
			stockItems int
			lowItems   int
		)
		if err := q.QueryRow(r.Context(), `
			SELECT coalesce(sum(stock_qty * cost), 0)::bigint,
			       count(*),
			       count(*) FILTER (WHERE min_qty > 0 AND stock_qty <= min_qty)
			FROM items WHERE deleted_at IS NULL`).Scan(&stockValue, &stockItems, &lowItems); err != nil {
			return err
		}
		data.Inventory = []views.ReportRow{
			{Label: "Nilai persediaan", Value: rupiahID(stockValue), Note: "harga pokok × stok", Tone: "primary"},
			{Label: "Jenis barang", Value: strconv.Itoa(stockItems), Note: "aktif di master", Tone: "neutral"},
			{Label: "Menipis", Value: strconv.Itoa(lowItems), Note: "di bawah stok minimum",
				Tone: toneForCount(lowItems, "warning")},
		}

		// Customers per package.
		pkgRows, err := q.Query(r.Context(), `
			SELECT coalesce(p.name, 'Tanpa paket'), count(*)
			FROM customers c LEFT JOIN packages p ON p.id = c.package_id
			WHERE c.deleted_at IS NULL
			GROUP BY 1 ORDER BY count(*) DESC, 1 LIMIT 8`)
		if err != nil {
			return err
		}
		for pkgRows.Next() {
			var (
				name  string
				count int
			)
			if err := pkgRows.Scan(&name, &count); err != nil {
				pkgRows.Close()
				return err
			}
			data.Packages = append(data.Packages, views.ReportRow{
				Label: name, Value: strconv.Itoa(count), Tone: "primary",
			})
		}
		pkgRows.Close()

		// Payroll per period: what each run computed, and how much of it has
		// actually been paid out. Payments are per employee, so a partially paid
		// month is the normal mid-payroll state and is shown as a count.
		payRows, err := q.Query(r.Context(), payrollPeriodQuery+` LIMIT 12`)
		if err != nil {
			return err
		}
		for payRows.Next() {
			var (
				period     string
				employees  int
				gross      int64
				deductions int64
				net        int64
				status     string
				paid       int64
				paidCount  int
			)
			if err := payRows.Scan(&period, &employees, &gross, &deductions, &net,
				&status, &paid, &paidCount); err != nil {
				payRows.Close()
				return err
			}
			row := views.PayrollPeriodRow{
				Period:     views.PayrollPeriodLabel(period),
				Employees:  strconv.Itoa(employees),
				Gross:      rupiahID(gross),
				Deductions: rupiahID(deductions),
				Net:        rupiahID(net),
				Status:     views.PayrollStatusLabel(status),
			}
			switch {
			case paidCount == 0:
				row.Paid, row.Tone = "belum dibayar", "warning"
			case net > 0 && paid >= net:
				row.Paid, row.Tone = "lunas", "success"
			default:
				row.Paid = fmt.Sprintf("%s · %d/%d karyawan", rupiahID(paid), paidCount, employees)
				row.Tone = "primary"
			}
			data.Payroll = append(data.Payroll, row)
		}
		payRows.Close()
		return nil
	})
	if err != nil {
		slog.Error("reports: load", "err", err)
		a.renderError(w, r, http.StatusInternalServerError, "Terjadi kesalahan", "Gagal memuat laporan.")
		return
	}

	a.render(w, r, http.StatusOK, views.ReportsPage(a.page(r, "Laporan", "/reports"), data))
}

// ReportsTicketsCSV exports the ticket register (GET /reports/tickets.csv).
func (a *App) ReportsTicketsCSV(w http.ResponseWriter, r *http.Request) {
	a.reportCSV(w, r, "tiket.csv",
		[]string{"Nomor", "Pelanggan", "Jenis", "Prioritas", "Status", "Teknisi", "Dibuat", "Selesai"},
		func(ctx context.Context, q db.Querier) ([][]string, error) {
			rows, err := q.Query(ctx, `
				SELECT t.number, t.customer_name, t.type, t.priority, t.status,
				       coalesce(u.name, ''), t.created_at, t.done_at
				FROM tickets t LEFT JOIN users u ON u.id = t.claimed_by
				ORDER BY t.created_at DESC`)
			if err != nil {
				return nil, err
			}
			defer rows.Close()

			var out [][]string
			for rows.Next() {
				var (
					number, customer, kind, priority, status, technician string
					createdAt                                            time.Time
					doneAt                                               *time.Time
				)
				if err := rows.Scan(&number, &customer, &kind, &priority, &status, &technician,
					&createdAt, &doneAt); err != nil {
					return nil, err
				}
				finished := ""
				if doneAt != nil {
					finished = doneAt.In(jakartaLocation()).Format("2006-01-02 15:04")
				}
				out = append(out, []string{number, customer, kind, priority, status, technician,
					createdAt.In(jakartaLocation()).Format("2006-01-02 15:04"), finished})
			}
			return out, rows.Err()
		})
}

// ReportsSalesCSV exports the sales-order funnel with its work order (GET /reports/sales-orders.csv).
func (a *App) ReportsSalesCSV(w http.ResponseWriter, r *http.Request) {
	a.reportCSV(w, r, "sales-order.csv",
		[]string{"Nomor", "Pelanggan", "Paket", "Pembayaran", "Registrasi", "Coverage", "Status", "Work order", "Dibuat"},
		func(ctx context.Context, q db.Querier) ([][]string, error) {
			rows, err := q.Query(ctx, `
				SELECT so.number, so.customer_name, coalesce(p.name, ''), so.payment_type,
				       so.with_registration, so.coverage_status, so.status, coalesce(w.number, ''), so.created_at
				FROM sales_orders so
				LEFT JOIN packages p ON p.id = so.package_id
				LEFT JOIN work_orders w ON w.id = so.wo_id
				ORDER BY so.created_at DESC`)
			if err != nil {
				return nil, err
			}
			defer rows.Close()

			var out [][]string
			for rows.Next() {
				var (
					number, customer, pkg, payment, coverage, status, wo string
					withRegistration                                     bool
					created                                              time.Time
				)
				if err := rows.Scan(&number, &customer, &pkg, &payment, &withRegistration,
					&coverage, &status, &wo, &created); err != nil {
					return nil, err
				}
				registration := "tidak"
				if withRegistration {
					registration = "ya"
				}
				out = append(out, []string{number, customer, pkg, payment, registration,
					coverage, status, wo, created.In(jakartaLocation()).Format("2006-01-02")})
			}
			return out, rows.Err()
		})
}

// ReportsFunnelCSV exports the sales order → work order funnel (GET /reports/funnel.csv).
func (a *App) ReportsFunnelCSV(w http.ResponseWriter, r *http.Request) {
	a.reportCSV(w, r, "corong-so-wo.csv", []string{"Tahap", "Jumlah", "Catatan"},
		func(ctx context.Context, q db.Querier) ([][]string, error) {
			rows, err := q.Query(ctx, funnelQuery)
			if err != nil {
				return nil, err
			}
			defer rows.Close()

			var out [][]string
			for rows.Next() {
				var label, value, note string
				if err := rows.Scan(&label, &value, &note); err != nil {
					return nil, err
				}
				out = append(out, []string{label, value, note})
			}
			return out, rows.Err()
		})
}

// ReportsTechniciansCSV exports ticket performance per technician (GET /reports/technicians.csv).
func (a *App) ReportsTechniciansCSV(w http.ResponseWriter, r *http.Request) {
	a.reportCSV(w, r, "kinerja-teknisi.csv",
		[]string{"Teknisi", "Ditugaskan", "Selesai", "Rata-rata (jam)", "Penyelesaian"},
		func(ctx context.Context, q db.Querier) ([][]string, error) {
			rows, err := q.Query(ctx, technicianQuery)
			if err != nil {
				return nil, err
			}
			defer rows.Close()

			var out [][]string
			for rows.Next() {
				var (
					name           string
					assigned, done int
					avg            *float64
				)
				if err := rows.Scan(&name, &assigned, &done, &avg); err != nil {
					return nil, err
				}
				avgText, completion := "", ""
				if avg != nil {
					avgText = strconv.FormatFloat(*avg, 'f', 1, 64)
				}
				if assigned > 0 {
					completion = fmt.Sprintf("%.0f%%", float64(done)/float64(assigned)*100)
				}
				out = append(out, []string{name, strconv.Itoa(assigned), strconv.Itoa(done),
					avgText, completion})
			}
			return out, rows.Err()
		})
}

// ReportsKasbonCSV exports every outstanding cash loan (GET /reports/kasbon.csv),
// without the 10-row cut the on-screen panel uses.
func (a *App) ReportsKasbonCSV(w http.ResponseWriter, r *http.Request) {
	a.reportCSV(w, r, "kasbon-berjalan.csv",
		[]string{"Karyawan", "No. Karyawan", "Sisa", "Angsuran per Bulan", "Dicatat"},
		func(ctx context.Context, q db.Querier) ([][]string, error) {
			rows, err := q.Query(ctx, `
				SELECT e.name, e.employee_no, k.remaining_amount::bigint,
				       k.installment_amount::bigint, k.created_at
				FROM kasbons k JOIN employees e ON e.id = k.employee_id
				WHERE k.status = 'active' AND k.remaining_amount > 0
				ORDER BY k.remaining_amount DESC`)
			if err != nil {
				return nil, err
			}
			defer rows.Close()

			var out [][]string
			for rows.Next() {
				var (
					name, employeeNo string
					remaining        int64
					installment      int64
					createdAt        time.Time
				)
				if err := rows.Scan(&name, &employeeNo, &remaining, &installment, &createdAt); err != nil {
					return nil, err
				}
				out = append(out, []string{name, employeeNo, strconv.FormatInt(remaining, 10),
					strconv.FormatInt(installment, 10),
					createdAt.In(jakartaLocation()).Format("2006-01-02")})
			}
			return out, rows.Err()
		})
}

// ReportsInventoryCSV exports the stock valuation (GET /reports/inventory.csv).
func (a *App) ReportsInventoryCSV(w http.ResponseWriter, r *http.Request) {
	a.reportCSV(w, r, "nilai-persediaan.csv",
		[]string{"SKU", "Nama", "Kategori", "Satuan", "Stok", "HPP", "Nilai", "Stok Minimum", "Status"},
		func(ctx context.Context, q db.Querier) ([][]string, error) {
			rows, err := q.Query(ctx, `
				SELECT i.sku, i.name, coalesce(c.name, ''), coalesce(u.name, ''),
				       i.stock_qty::text, i.cost::bigint,
				       (i.stock_qty * i.cost)::bigint, i.min_qty::text,
				       CASE WHEN i.min_qty > 0 AND i.stock_qty <= i.min_qty THEN 'menipis' ELSE 'aman' END
				FROM items i
				LEFT JOIN item_categories c ON c.id = i.category_id
				LEFT JOIN units u ON u.id = i.unit_id
				WHERE i.deleted_at IS NULL
				ORDER BY (i.stock_qty * i.cost) DESC, i.name`)
			if err != nil {
				return nil, err
			}
			defer rows.Close()

			var out [][]string
			for rows.Next() {
				var (
					sku, name, category, unit, stock, minQty, status string
					cost, value                                      int64
				)
				if err := rows.Scan(&sku, &name, &category, &unit, &stock, &cost,
					&value, &minQty, &status); err != nil {
					return nil, err
				}
				out = append(out, []string{sku, name, category, unit, stock,
					strconv.FormatInt(cost, 10), strconv.FormatInt(value, 10), minQty, status})
			}
			return out, rows.Err()
		})
}

// ReportsPackagesCSV exports the customer count per package (GET /reports/packages.csv).
func (a *App) ReportsPackagesCSV(w http.ResponseWriter, r *http.Request) {
	a.reportCSV(w, r, "pelanggan-per-paket.csv",
		[]string{"Paket", "Kecepatan", "Harga Bulanan", "Pelanggan", "Estimasi Pendapatan"},
		func(ctx context.Context, q db.Querier) ([][]string, error) {
			rows, err := q.Query(ctx, `
				SELECT coalesce(p.name, 'Tanpa paket'), coalesce(p.speed_mbps::text, ''),
				       coalesce(p.monthly_price, 0)::bigint, count(*),
				       (count(*) * coalesce(p.monthly_price, 0))::bigint
				FROM customers c LEFT JOIN packages p ON p.id = c.package_id
				WHERE c.deleted_at IS NULL AND c.status = 'aktif'
				GROUP BY p.id, p.name, p.speed_mbps, p.monthly_price
				ORDER BY count(*) DESC, 1`)
			if err != nil {
				return nil, err
			}
			defer rows.Close()

			var out [][]string
			for rows.Next() {
				var (
					name, speed string
					price       int64
					count       int
					revenue     int64
				)
				if err := rows.Scan(&name, &speed, &price, &count, &revenue); err != nil {
					return nil, err
				}
				out = append(out, []string{name, speed, strconv.FormatInt(price, 10),
					strconv.Itoa(count), strconv.FormatInt(revenue, 10)})
			}
			return out, rows.Err()
		})
}

// ReportsPayrollCSV exports the payroll register per period (GET /reports/payroll.csv).
func (a *App) ReportsPayrollCSV(w http.ResponseWriter, r *http.Request) {
	a.reportCSV(w, r, "payroll-per-periode.csv",
		[]string{"Periode", "Karyawan", "Bruto", "Potongan", "Take Home Pay", "Status",
			"Sudah Dibayar", "Karyawan Dibayar"},
		func(ctx context.Context, q db.Querier) ([][]string, error) {
			rows, err := q.Query(ctx, payrollPeriodQuery)
			if err != nil {
				return nil, err
			}
			defer rows.Close()

			var out [][]string
			for rows.Next() {
				var (
					period     string
					employees  int
					gross      int64
					deductions int64
					net        int64
					status     string
					paid       int64
					paidCount  int
				)
				if err := rows.Scan(&period, &employees, &gross, &deductions, &net,
					&status, &paid, &paidCount); err != nil {
					return nil, err
				}
				out = append(out, []string{
					views.PayrollPeriodLabel(period), strconv.Itoa(employees),
					strconv.FormatInt(gross, 10), strconv.FormatInt(deductions, 10),
					strconv.FormatInt(net, 10), views.PayrollStatusLabel(status),
					strconv.FormatInt(paid, 10), strconv.Itoa(paidCount),
				})
			}
			return out, rows.Err()
		})
}

// The three aggregate queries below are shown on the reports page and exported as
// CSV, so they live here once: a figure on screen and its export cannot disagree.

const funnelQuery = `
			SELECT 'Sales order: pending' AS label, count(*)::text, '' AS note
			FROM sales_orders WHERE status = 'pending'
			UNION ALL SELECT 'Sales order: prospek', count(*)::text, 'menunggu jaringan'
			FROM sales_orders WHERE status = 'prospek'
			UNION ALL SELECT 'Sales order: aktif', count(*)::text, 'sudah dikonversi'
			FROM sales_orders WHERE status = 'aktif'
			UNION ALL SELECT 'Sales order: dibatalkan', count(*)::text, ''
			FROM sales_orders WHERE status = 'cancelled'
			UNION ALL SELECT 'Work order: pending', count(*)::text, ''
			FROM work_orders WHERE status = 'pending'
			UNION ALL SELECT 'Work order: dikerjakan', count(*)::text, ''
			FROM work_orders WHERE status = 'aktif'
			UNION ALL SELECT 'Work order: selesai', count(*)::text, 'pelanggan aktif'
			FROM work_orders WHERE status = 'done'`

const technicianQuery = `
			SELECT coalesce(u.name, 'Belum diklaim') AS name,
			       count(*) AS assigned,
			       count(*) FILTER (WHERE t.status = 'done') AS done,
			       round(avg(extract(epoch FROM (t.done_at - t.claimed_at)) / 3600.0)
			             FILTER (WHERE t.done_at IS NOT NULL AND t.claimed_at IS NOT NULL)::numeric, 1)
			FROM tickets t
			LEFT JOIN users u ON u.id = t.claimed_by
			GROUP BY 1
			ORDER BY assigned DESC, name`

const payrollPeriodQuery = `
			SELECT r.period, r.employee_count, r.total_gross::bigint, r.total_deductions::bigint,
			       r.total_net::bigint, r.status,
			       coalesce(sum(p.amount), 0)::bigint, count(p.id)
			FROM payroll_runs r
			LEFT JOIN payroll_payments p ON p.run_id = r.id
			GROUP BY r.id, r.period, r.employee_count, r.total_gross, r.total_deductions,
			         r.total_net, r.status
			ORDER BY r.period DESC`

// reportCSV materialises a report and only then starts the response. A streaming
// writer has to emit its header before the query runs, so a failing query there
// produces a header-only file with HTTP 200 — a report that looks empty rather than
// broken. The report queries are small aggregates, so buffering costs nothing and
// turns a wrong column name into a visible 500.
func (a *App) reportCSV(w http.ResponseWriter, r *http.Request, filename string,
	header []string, load func(context.Context, db.Querier) ([][]string, error)) {
	principal := a.principal(r)

	var rows [][]string
	err := a.DB.WithTenant(r.Context(), principal.TenantID, func(q db.Querier) error {
		var err error
		rows, err = load(r.Context(), q)
		return err
	})
	if err != nil {
		slog.Error("reports: csv", "file", filename, "err", err)
		a.renderError(w, r, http.StatusInternalServerError, "Terjadi kesalahan",
			"Gagal membuat berkas laporan. Silakan coba lagi.")
		return
	}

	writeCSV(w, filename, header, rows)
}

// writeCSV writes an already-materialised table. Callers load their rows first, so a
// failure upstream can still become an error page instead of a truncated file.
func writeCSV(w http.ResponseWriter, filename string, header []string, rows [][]string) {
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", filename))
	writer := csv.NewWriter(w)
	if err := writer.Write(header); err != nil {
		slog.Error("reports: csv header", "file", filename, "err", err)
		return
	}
	for _, row := range rows {
		if err := writer.Write(row); err != nil {
			slog.Error("reports: csv body", "file", filename, "err", err)
			return
		}
	}
	writer.Flush()
}

// streamCSV writes a CSV response row by row. Callers pass a load function that runs
// the query inside the CSV writer's callback, so a query failure is logged after the
// header is already on the wire; use reportCSV when that distinction matters.
func (a *App) streamCSV(w http.ResponseWriter, filename string, header []string, load func(*csv.Writer) error) {
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", filename))
	writer := csv.NewWriter(w)
	if err := writer.Write(header); err != nil {
		slog.Error("reports: csv header", "file", filename, "err", err)
		return
	}
	if err := load(writer); err != nil {
		slog.Error("reports: csv body", "file", filename, "err", err)
	}
	writer.Flush()
}
