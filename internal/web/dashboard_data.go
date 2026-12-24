package web

import (
	"axerp/internal/platform/period"
	"context"
	"fmt"
	"log/slog"
	"time"

	"axerp/internal/platform/db"
	"axerp/web/views"
)

// dashboardData assembles the KPI overview from the modules that own the numbers.
//
// Every figure is a real query scoped to the tenant; nothing here is decorative.
// Where a query fails the card is skipped rather than faked, so a broken tile can
// never display an invented number.
func (a *App) dashboardData(ctx context.Context, tenantID int64, rng period.Range) views.DashboardData {
	data := views.DashboardData{}
	now := time.Now().In(jakartaLocation())
	monthStart := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, now.Location())
	lastMonthStart := monthStart.AddDate(0, -1, 0)
	today := now.Format("2006-01-02")

	// ---- KPIs ----------------------------------------------------------
	var (
		cashBalance     int64
		incomeThisMonth int64
		incomeLastMonth int64
		activeCustomers int
		newCustomers    int
		openTickets     int
		stockAlerts     int
		presentToday    int
		lateToday       int
		pendingRequests int
	)
	err := a.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		if err := q.QueryRow(ctx, `
			SELECT coalesce(sum(amount) FILTER (WHERE direction = 'in'), 0)::bigint
			     - coalesce(sum(amount) FILTER (WHERE direction = 'out'), 0)::bigint
			FROM cash_transactions WHERE voided_at IS NULL`).Scan(&cashBalance); err != nil {
			return err
		}
		if err := q.QueryRow(ctx, `
			SELECT coalesce(sum(amount), 0)::bigint FROM cash_transactions
			WHERE voided_at IS NULL AND direction = 'in'
			  AND trx_date >= $1::date AND trx_date < $2::date`,
			monthStart.Format("2006-01-02"), monthStart.AddDate(0, 1, 0).Format("2006-01-02")).
			Scan(&incomeThisMonth); err != nil {
			return err
		}
		if err := q.QueryRow(ctx, `
			SELECT coalesce(sum(amount), 0)::bigint FROM cash_transactions
			WHERE voided_at IS NULL AND direction = 'in'
			  AND trx_date >= $1::date AND trx_date < $2::date`,
			lastMonthStart.Format("2006-01-02"), monthStart.Format("2006-01-02")).
			Scan(&incomeLastMonth); err != nil {
			return err
		}
		if err := q.QueryRow(ctx, `
			SELECT count(*) FILTER (WHERE status = 'aktif'),
			       count(*) FILTER (WHERE created_at >= $1::timestamptz)
			FROM customers WHERE deleted_at IS NULL`, monthStart).Scan(&activeCustomers, &newCustomers); err != nil {
			return err
		}
		if err := q.QueryRow(ctx, `
			SELECT count(*) FROM tickets WHERE status IN ('open', 'in_progress')`).Scan(&openTickets); err != nil {
			return err
		}
		if err := q.QueryRow(ctx, `
			SELECT count(*) FROM items
			WHERE deleted_at IS NULL AND min_qty > 0 AND stock_qty <= min_qty`).Scan(&stockAlerts); err != nil {
			return err
		}
		if err := q.QueryRow(ctx, `
			SELECT count(*) FILTER (WHERE status = 'hadir'),
			       count(*) FILTER (WHERE status = 'terlambat')
			FROM attendance WHERE work_date = $1::date`, today).Scan(&presentToday, &lateToday); err != nil {
			return err
		}
		if err := q.QueryRow(ctx, `
			SELECT count(*) FROM approval_requests WHERE status = 'pending'`).Scan(&pendingRequests); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		slog.Error("dashboard: kpis", "err", err)
		return data
	}

	data.KPIs = []views.KPI{
		{
			Label: "Kas Operasional", Value: rupiahID(cashBalance),
			Note: "saldo saat ini", Icon: "banknote", Tone: "primary",
		},
		{
			Label: "Pemasukan Bulan Ini", Value: rupiahID(incomeThisMonth),
			Delta: deltaLabel(incomeThisMonth, incomeLastMonth), Up: incomeThisMonth >= incomeLastMonth,
			TrendTone: toneForChange(incomeThisMonth, incomeLastMonth), Note: "vs bulan lalu",
			Icon: "trending-up", Tone: "success",
		},
		{
			Label: "Pelanggan Aktif", Value: fmt.Sprint(activeCustomers),
			Delta: fmt.Sprintf("+%d", newCustomers), Up: true, TrendTone: "success",
			Note: "baru bulan ini", Icon: "user-check", Tone: "success",
		},
		{
			Label: "Tiket Terbuka", Value: fmt.Sprint(openTickets),
			Note: "menunggu tindakan", Icon: "ticket", Tone: toneForCount(openTickets, "warning"),
		},
		{
			Label: "Stok Menipis", Value: fmt.Sprint(stockAlerts),
			Note: "di bawah stok minimum", Icon: "box", Tone: toneForCount(stockAlerts, "warning"),
		},
		{
			Label: "Pengajuan Menunggu", Value: fmt.Sprint(pendingRequests),
			Note: "perlu persetujuan", Icon: "clipboard-check", Tone: toneForCount(pendingRequests, "primary"),
		},
	}

	data.Attendance = []views.AttendanceStat{
		{Label: "Hadir hari ini", Value: fmt.Sprint(presentToday), Tone: "success"},
		{Label: "Terlambat", Value: fmt.Sprint(lateToday), Tone: "warning"},
	}

	// ---- 30-day cash flow chart ----------------------------------------
	chart := views.ChartData{Labels: []string{}, Income: []int64{}, Expense: []int64{}, Run: []int64{},
		CatLabels: []string{}, CatValues: []int64{}, InstallLabels: []string{}, InstallValues: []int64{}}
	err = a.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		rows, err := q.Query(ctx, `
			WITH span AS (
				SELECT generate_series($1::date, $2::date, interval '1 day')::date AS day
			)
			SELECT to_char(span.day, 'DD Mon'),
			       coalesce(sum(t.amount) FILTER (WHERE t.direction = 'in'), 0)::bigint,
			       coalesce(sum(t.amount) FILTER (WHERE t.direction = 'out'), 0)::bigint
			FROM span
			LEFT JOIN cash_transactions t
			       ON t.voided_at IS NULL AND t.trx_date = span.day
			GROUP BY span.day ORDER BY span.day`,
			rng.From().Format("2006-01-02"), rng.To().Format("2006-01-02"))
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var (
				label   string
				in, out int64
			)
			if err := rows.Scan(&label, &in, &out); err != nil {
				return err
			}
			chart.Labels = append(chart.Labels, label)
			chart.Income = append(chart.Income, in)
			chart.Expense = append(chart.Expense, out)
			chart.Run = append(chart.Run, in-out)
		}
		return rows.Err()
	})
	if err != nil {
		slog.Error("dashboard: cash flow", "err", err)
	}
	// Monthly activations: customers whose line went live, by installation month.
	err = a.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		rows, err := q.Query(ctx, `
			WITH span AS (
				SELECT generate_series(date_trunc('month', CURRENT_DATE) - interval '8 months',
				                       date_trunc('month', CURRENT_DATE), interval '1 month')::date AS month
			)
			SELECT to_char(span.month, 'YYYY-MM'),
			       count(c.id)
			FROM span
			LEFT JOIN customers c
			       ON date_trunc('month', coalesce(c.installed_at::timestamptz, c.created_at)) = span.month
			      AND c.deleted_at IS NULL
			GROUP BY span.month ORDER BY span.month`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var (
				label string
				count int64
			)
			if err := rows.Scan(&label, &count); err != nil {
				return err
			}
			chart.InstallLabels = append(chart.InstallLabels, shortMonthID(label))
			chart.InstallValues = append(chart.InstallValues, count)
		}
		return rows.Err()
	})
	if err != nil {
		slog.Error("dashboard: installations", "err", err)
	}

	var cashIn, cashOut int64
	for i := range chart.Income {
		cashIn += chart.Income[i]
	}
	for i := range chart.Expense {
		cashOut += chart.Expense[i]
	}
	data.Period = rng
	data.CashFlowIn = compactRupiah(cashIn)
	data.CashFlowOut = compactRupiah(cashOut)

	data.Charts = chart

	// ---- recent activity (audit trail) ---------------------------------
	err = a.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		rows, err := q.Query(ctx, `
			SELECT coalesce(actor_name, 'Sistem'), action, summary, created_at
			FROM audit_logs ORDER BY id DESC LIMIT 8`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var (
				actor, action, summary string
				at                     time.Time
			)
			if err := rows.Scan(&actor, &action, &summary, &at); err != nil {
				return err
			}
			data.Activities = append(data.Activities, views.Activity{
				Icon: activityIcon(action), Tone: activityTone(action),
				Text: summary, Meta: actor + " · " + at.In(jakartaLocation()).Format("02 Jan 15:04"),
			})
		}
		return rows.Err()
	})
	if err != nil {
		slog.Error("dashboard: activity", "err", err)
	}

	// ---- open tickets --------------------------------------------------
	err = a.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		rows, err := q.Query(ctx, `
			SELECT t.number, t.customer_name, t.type, coalesce(u.name, 'Belum diklaim'),
			       t.status, t.created_at
			FROM tickets t
			LEFT JOIN users u ON u.id = t.claimed_by
			WHERE t.status IN ('open', 'in_progress')
			ORDER BY CASE t.priority WHEN 'urgent' THEN 0 WHEN 'high' THEN 1 ELSE 2 END,
			         t.created_at DESC
			LIMIT 5`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var (
				number, customer, kind, technician, status string
				at                                         time.Time
			)
			if err := rows.Scan(&number, &customer, &kind, &technician, &status, &at); err != nil {
				return err
			}
			data.Tickets = append(data.Tickets, views.TicketRow{
				No: number, Customer: customer, Type: ticketTypeLabel(kind), Technician: technician,
				Status: ticketStatusLabel(status), StatusTone: ticketStatusTone(status),
				Time: at.In(jakartaLocation()).Format("02 Jan 15:04"),
			})
		}
		return rows.Err()
	})
	if err != nil {
		slog.Error("dashboard: tickets", "err", err)
	}

	// ---- low stock -----------------------------------------------------
	err = a.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		rows, err := q.Query(ctx, `
			SELECT i.name, i.stock_qty::float8, i.min_qty::float8, u.name
			FROM items i
			LEFT JOIN units u ON u.id = i.unit_id
			WHERE i.deleted_at IS NULL AND i.min_qty > 0 AND i.stock_qty <= i.min_qty
			ORDER BY (i.stock_qty / nullif(i.min_qty, 0)) ASC LIMIT 5`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var (
				name, unit string
				qty, min   float64
			)
			if err := rows.Scan(&name, &qty, &min, &unit); err != nil {
				return err
			}
			pct := 0
			if min > 0 {
				pct = int(qty / min * 100)
			}
			tone := "warning"
			if pct < 50 {
				tone = "danger"
			}
			data.LowStock = append(data.LowStock, views.StockItem{
				Name: name, Qty: qtyLabel(qty, unit), Min: qtyLabel(min, unit),
				Pct: pct, Tone: tone,
			})
		}
		return rows.Err()
	})
	if err != nil {
		slog.Error("dashboard: low stock", "err", err)
	}

	// ---- unpaid bills --------------------------------------------------
	if bills, err := a.Finance.Overview(ctx, tenantID, now); err == nil {
		for _, b := range bills {
			if !b.Active || b.Paid {
				continue
			}
			data.Bills = append(data.Bills, views.Bill{
				Name: b.Name, Amount: rupiahID(b.Amount),
				Due:     b.DueDate.In(jakartaLocation()).Format("02 Jan") + " · " + financeDueLabel(b.DaysUntil),
				DueTone: financeDueTone(b.DaysUntil),
			})
			if len(data.Bills) == 5 {
				break
			}
		}
	} else {
		slog.Error("dashboard: bills", "err", err)
	}

	return data
}

// ---------------------------------------------------------------- helpers

func deltaLabel(current, previous int64) string {
	if previous == 0 {
		if current == 0 {
			return "0%"
		}
		return "baru"
	}
	pct := float64(current-previous) / float64(previous) * 100
	sign := "+"
	if pct < 0 {
		sign = ""
	}
	return fmt.Sprintf("%s%.1f%%", sign, pct)
}

func toneForChange(current, previous int64) string {
	if current >= previous {
		return "success"
	}
	return "danger"
}

func toneForCount(count int, toneWhenPositive string) string {
	if count > 0 {
		return toneWhenPositive
	}
	return "success"
}

func rupiahID(amount int64) string {
	digits := fmt.Sprintf("%d", amount)
	negative := false
	if amount < 0 {
		negative = true
		digits = digits[1:]
	}
	var out []byte
	for i, r := range digits {
		if i > 0 && (len(digits)-i)%3 == 0 {
			out = append(out, '.')
		}
		out = append(out, byte(r))
	}
	if negative {
		return "-Rp " + string(out)
	}
	return "Rp " + string(out)
}

func qtyLabel(qty float64, unit string) string {
	value := fmt.Sprintf("%g", qty)
	if unit == "" {
		return value
	}
	return value + " " + unit
}

func activityIcon(action string) string {
	switch {
	case len(action) > 4 && action[:4] == "fin.":
		return "banknote"
	case len(action) > 3 && action[:3] == "wo.":
		return "clipboard-list"
	case len(action) > 3 && action[:3] == "sls":
		return "cart"
	case len(action) > 3 && action[:3] == "tkt":
		return "ticket"
	case len(action) > 2 && action[:2] == "hr":
		return "users"
	case len(action) > 3 && action[:3] == "inv":
		return "box"
	default:
		return "activity"
	}
}

func activityTone(action string) string {
	switch {
	case len(action) > 4 && action[:4] == "fin.":
		return "success"
	case len(action) > 3 && action[:3] == "sls":
		return "primary"
	default:
		return "primary"
	}
}

func ticketTypeLabel(kind string) string {
	if kind == "psb" {
		return "Pemasangan"
	}
	return "Perbaikan"
}

func ticketStatusLabel(status string) string {
	if status == "in_progress" {
		return "Dikerjakan"
	}
	return "Terbuka"
}

func ticketStatusTone(status string) string {
	if status == "in_progress" {
		return "primary"
	}
	return "warning"
}

func financeDueLabel(days int) string {
	switch {
	case days < 0:
		return fmt.Sprintf("terlambat %d hari", -days)
	case days == 0:
		return "hari ini"
	case days == 1:
		return "besok"
	default:
		return fmt.Sprintf("%d hari lagi", days)
	}
}

func financeDueTone(days int) string {
	switch {
	case days < 0:
		return "danger"
	case days <= 3:
		return "warning"
	default:
		return "neutral"
	}
}

// shortMonthID turns the SQL month key into the Indonesian abbreviation the rest of
// the UI uses (Postgres renders 'Mon' in the server locale, which is English).
func shortMonthID(key string) string {
	parsed, err := time.ParseInLocation("2006-01", key, jakartaLocation())
	if err != nil {
		return key
	}
	short := []string{"Jan", "Feb", "Mar", "Apr", "Mei", "Jun", "Jul", "Agu", "Sep", "Okt", "Nov", "Des"}
	return short[int(parsed.Month())-1]
}

// compactRupiah shortens a total for a chart summary ("Rp 18,6 jt"), which keeps the
// card header readable next to the axis labels that use the same scale.
func compactRupiah(amount int64) string {
	abs := amount
	if abs < 0 {
		abs = -abs
	}
	sign := ""
	if amount < 0 {
		sign = "-"
	}
	switch {
	case abs >= 1_000_000_000:
		return fmt.Sprintf("%sRp %.1f M", sign, float64(abs)/1_000_000_000)
	case abs >= 1_000_000:
		return fmt.Sprintf("%sRp %.1f jt", sign, float64(abs)/1_000_000)
	case abs >= 1_000:
		return fmt.Sprintf("%sRp %.0f rb", sign, float64(abs)/1_000)
	default:
		return fmt.Sprintf("%sRp %d", sign, abs)
	}
}
