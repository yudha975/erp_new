// Package views holds templ components and the view models they render.
package views

import (
	"axerp/internal/platform/period"
	"net/url"
	"time"

	"axerp/internal/platform/authz"
)

// User is the signed-in user shown in the shell (sidebar, topbar).
type User struct {
	Username string
	Name     string
	Role     string
	Initials string
}

// Page is the shell view model shared by every authenticated page.
// NotifSummary is what the topbar bell reports: real counts, no invented items.
type NotifSummary struct {
	OpenTickets      int
	PendingApprovals int
	DueBills         int
	CanSee           bool
}

func (n NotifSummary) Total() int { return n.OpenTickets + n.PendingApprovals + n.DueBills }

// Brand holds tenant-configurable identity shown in the browser tab title,
// favicon, sidebar header, and login screen.
type Brand struct {
	Title       string
	Header      string
	Subtitle    string
	FaviconURL  string
	FaviconMime string
	Monogram    string
}

func (b Brand) TitleText() string {
	if b.Title != "" {
		return b.Title
	}
	return "AXERP"
}

func (b Brand) HeaderText() string {
	if b.Header != "" {
		return b.Header
	}
	return "AXERP"
}

func (b Brand) SubtitleText() string {
	if b.Subtitle != "" {
		return b.Subtitle
	}
	return "ISP Management"
}

func (b Brand) MonogramText() string {
	if b.Monogram != "" {
		return b.Monogram
	}
	return "Ax"
}

type Page struct {
	Title     string
	Active    string
	User      User
	Perm      authz.Set
	CSRFToken string
	FlashKind string // success | danger | warning
	FlashMsg  string
	// Period is the financial period the current page is showing.
	Period period.Range
	Notif  NotifSummary
	// Path and Query describe the page being rendered, so a control in the navbar can
	// change the period without navigating somewhere else.
	Path  string
	Query url.Values
	// Company labels the printed sheet, where the sidebar that normally carries the
	// brand is hidden.
	Company string
	Brand   Brand
}

// Can reports whether the signed-in user holds a permission.
func (p Page) Can(key string) bool { return p.Perm.Has(key) }

// NavItem is one sidebar link. Real marks routes that are implemented; the
// others render the placeholder page until their milestone lands.
type NavItem struct {
	Label string
	Icon  string
	Href  string
	Perm  string
	Real  bool
}

// NavSection groups sidebar links under a caption.
type NavSection struct {
	Title string
	Items []NavItem
}

// Nav is the dashboard shell navigation, gated per permission.
var Nav = []NavSection{
	{
		Title: "Utama",
		Items: []NavItem{
			{Label: "Dashboard", Icon: "dashboard", Href: "/dashboard", Perm: "dash.dashboard.view", Real: true},
			{Label: "Absensi", Icon: "calendar-check", Href: "/attendance", Perm: "hr.attendance.view", Real: true},
			{Label: "Karyawan", Icon: "users", Href: "/employees", Perm: "hr.employee.view", Real: true},
			{Label: "Pengajuan", Icon: "clipboard-check", Href: "/requests", Perm: "hr.request.submit", Real: true},
			{Label: "Payroll", Icon: "wallet", Href: "/payroll", Perm: "hr.payroll.view", Real: true},
			{Label: "Slip Gaji", Icon: "receipt", Href: "/payslips", Perm: "hr.payroll.view", Real: true},
		},
	},
	{
		Title: "Pelanggan & Layanan",
		Items: []NavItem{
			{Label: "Pelanggan", Icon: "user-check", Href: "/customers", Perm: "crm.customer.view", Real: true},
			{Label: "Tiket", Icon: "ticket", Href: "/tickets", Perm: "tkt.ticket.view", Real: true},
			{Label: "Sales Order", Icon: "cart", Href: "/sales-orders", Perm: "sls.order.view", Real: true},
			{Label: "Work Order", Icon: "clipboard-list", Href: "/work-orders", Perm: "wo.order.view", Real: true},
		},
	},
	{
		Title: "Operasional",
		Items: []NavItem{
			{Label: "Inventaris", Icon: "box", Href: "/inventory", Perm: "inv.item.view", Real: true},
			{Label: "Aset", Icon: "hard-drive", Href: "/assets", Perm: "ast.asset.view", Real: true},
		},
	},
	{
		Title: "Keuangan",
		Items: []NavItem{
			{Label: "Kas Operasional", Icon: "banknote", Href: "/finance", Perm: "fin.cash.view", Real: true},
			{Label: "Tagihan Rutin", Icon: "receipt", Href: "/finance/bills", Perm: "fin.bill.view", Real: true},
			{Label: "Keuangan Owner", Icon: "wallet", Href: "/finance/owner", Perm: "fin.owner.view", Real: true},
		},
	},
	{
		Title: "Insentif",
		Items: []NavItem{
			{Label: "Bonus & THR", Icon: "receipt", Href: "/bonuses", Perm: "hr.bonus.view", Real: true},
			{Label: "Fee & Komisi", Icon: "banknote", Href: "/fees", Perm: "hr.fee.view", Real: true},
			// Self-service: any signed-in user sees their own balance, so no permission.
			{Label: "Fee Saya", Icon: "wallet", Href: "/my-fees", Perm: "", Real: true},
		},
	},
	{
		Title: "Sistem",
		Items: []NavItem{
			{Label: "Pengguna", Icon: "user", Href: "/users", Perm: "sys.user.view", Real: true},
			{Label: "Peran & Hak Akses", Icon: "shield", Href: "/roles", Perm: "sys.role.view", Real: true},
			{Label: "Jejak Audit", Icon: "clipboard-list", Href: "/audit-log", Perm: "sys.audit.view", Real: true},
			{Label: "WhatsApp", Icon: "message-circle", Href: "/settings/whatsapp", Perm: "sys.settings.view", Real: true},
			{Label: "Laporan", Icon: "chart-bar", Href: "/reports", Perm: "dash.report.view", Real: true},
			{Label: "Pengaturan", Icon: "settings", Href: "/settings", Perm: "sys.settings.view", Real: true},
		},
	},
}

// KPI is one dashboard metric card.
type KPI struct {
	Label     string
	Value     string
	Delta     string
	Up        bool   // arrow direction
	TrendTone string // success | danger — color of the trend chip
	Tone      string // primary | success | warning | danger — icon chip color
	Icon      string
	Note      string
}

type Activity struct {
	Icon string
	Tone string
	Text string
	Meta string
}

type TicketRow struct {
	No         string
	Customer   string
	Type       string
	Technician string
	Status     string
	StatusTone string
	Time       string
}

type Bill struct {
	Name    string
	Amount  string
	Due     string
	DueTone string
}

type StockItem struct {
	Name string
	Qty  string
	Min  string
	Pct  int
	Tone string
}

type AttendanceStat struct {
	Label string
	Value string
	Tone  string
}

// DashboardData is demo data until each module milestone supplies real queries.
type DashboardData struct {
	// Charts is the 30-day cash-flow payload the dashboard chart reads; the two
	// totals below are its summary and are formatted for display.
	Charts      ChartData
	CashFlowIn  string
	CashFlowOut string
	// Period is the window the cash card covers, matching the finance pages.
	Period     period.Range
	KPIs       []KPI
	Activities []Activity
	Tickets    []TicketRow
	Bills      []Bill
	LowStock   []StockItem
	Attendance []AttendanceStat
}

// ---------------------------------------------------------------- RBAC view models

// PermissionGroup is the catalog grouped for the matrix UIs.
type PermissionGroup struct {
	Module string
	Items  []PermissionItem
}

type PermissionItem struct {
	Key   string
	Label string
}

func FormatTime(t time.Time) string {
	return t.In(jakarta()).Format("02 Jan 2006 15:04")
}

func FormatDate(t time.Time) string {
	return t.In(jakarta()).Format("02 Jan 2006")
}

func jakarta() *time.Location {
	loc, err := time.LoadLocation("Asia/Jakarta")
	if err != nil {
		return time.FixedZone("WIB", 7*3600)
	}
	return loc
}

func FormatOptionalTime(t *time.Time) string {
	if t == nil {
		return "Belum pernah"
	}
	return FormatTime(*t)
}

// PeriodHref links the topbar chip to the cash book for the period it is showing, and
// returns "" for roles that cannot open it (the chip then renders as plain text rather
// than a link that would 403).
func (p Page) PeriodHref() string {
	if !p.Can("fin.cash.view") {
		return ""
	}
	return "/finance?period=" + string(p.Period.Mode) + "&ref=" + p.Period.RefDate().Format("2006-01-02")
}

// PeriodModeHref switches the period mode on the current page, keeping the same dates:
// the reference becomes the middle of the range being viewed, so "25 Sep – 24 Okt"
// becomes "1 – 31 Oktober" rather than jumping backwards.
func (p Page) PeriodModeHref(mode string) string {
	return p.periodLink(p.Period.MidDate(), mode)
}

// PeriodShiftHref steps a period forward or back from the topbar menu.
func (p Page) PeriodShiftHref(months int) string {
	target := p.Period.Shift(months)
	return p.periodLink(target.RefDate(), string(target.Mode))
}

// periodLink rebuilds the current page with another period, keeping its filters. The
// page number is dropped because it belongs to the period being replaced.
func (p Page) periodLink(ref time.Time, mode string) string {
	values := url.Values{}
	for key, list := range p.Query {
		if key == "page" || key == "ref" || key == "period" {
			continue
		}
		for _, value := range list {
			if value != "" {
				values.Add(key, value)
			}
		}
	}
	values.Set("period", mode)
	values.Set("ref", ref.Format("2006-01-02"))

	path := p.Path
	if path == "" {
		path = "/dashboard"
	}
	return path + "?" + values.Encode()
}
