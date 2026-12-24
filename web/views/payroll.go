package views

import (
	"encoding/json"
	"strings"
	"time"

	"axerp/internal/modules/hr"
	"axerp/internal/modules/payroll"
	"axerp/internal/platform/pagination"
	"net/url"
)

// PayrollRunsData is the payroll landing page.
type PayrollRunsData struct {
	Pager         pagination.Params
	Query         url.Values
	Runs          []payroll.Run
	Components    []payroll.Component
	Rules         payroll.Rules
	DefaultPeriod string
	CanRun        bool
	CanSettings   bool
	PDFAvailable  bool
}

// PayrollRunData is one period with its computed items.
type PayrollRunData struct {
	Run          payroll.Run
	Adjustments  []payroll.Adjustment
	Payments     []payroll.Payment
	Employees    []hr.Employee
	Rules        payroll.Rules
	CanRun       bool
	CanPay       bool
	PDFAvailable bool
	Today        string
}

// Outstanding is the amount still unpaid in the run.
func (d PayrollRunData) Outstanding() int64 {
	outstanding := d.Run.TotalNet - d.Run.PaidTotal
	if outstanding < 0 {
		return 0
	}
	return outstanding
}

// FullyPaid reports whether every payslip has a payment recorded.
func (d PayrollRunData) FullyPaid() bool {
	return d.Run.TotalNet > 0 && d.Run.PaidTotal >= d.Run.TotalNet
}

// PayslipData is what a payslip document needs to render.
type PayslipData struct {
	Item         payroll.Item
	Period       string
	Company      string
	CompanyLegal string
	Address      string
	Phone        string
	Email        string
	Website      string
	EmployeeName string
	BankAccount  string
	Payment      *payroll.Payment
	PDFAvailable bool
}

// IsPaid reports whether a payment has been recorded for this payslip.
func (d PayslipData) IsPaid() bool { return d.Payment != nil }

// PaidSummary renders the one-line payment description used on payslips.
func (d PayslipData) PaidSummary() string {
	if d.Payment == nil {
		return "Belum dibayar"
	}
	return "Dibayar " + d.Payment.PaidOn.In(jakarta()).Format("02 Jan 2006") +
		" · " + payroll.MethodLabel(d.Payment.Method) +
		" · sumber dana " + payroll.FundingLabel(d.Payment.FundingSource) +
		" · total " + rupiah(d.Payment.Amount) +
		" · dicatat oleh " + d.Payment.RecordedBy
}

// Terbilang is the amount written out in Indonesian words.
func (d PayslipData) Terbilang() string { return payroll.AmountInWords(d.Item.Net) }

// LogoMark is the fallback brand mark when the tenant has no uploaded logo yet.
func (d PayslipData) LogoMark() string {
	name := strings.TrimSpace(d.Company)
	if name == "" {
		return "Ax"
	}
	fields := strings.Fields(name)
	if len(fields) >= 2 {
		return strings.ToUpper(string([]rune(fields[0])[:1]) + string([]rune(fields[1])[:1]))
	}
	runes := []rune(name)
	if len(runes) >= 2 {
		return strings.ToUpper(string(runes[:2]))
	}
	return strings.ToUpper(name)
}

func payrollPeriodLabel(period string) string {
	months := map[string]string{
		"01": "Januari", "02": "Februari", "03": "Maret", "04": "April",
		"05": "Mei", "06": "Juni", "07": "Juli", "08": "Agustus",
		"09": "September", "10": "Oktober", "11": "November", "12": "Desember",
	}
	if len(period) != 7 {
		return period
	}
	month, ok := months[period[5:]]
	if !ok {
		return period
	}
	return month + " " + period[:4]
}

func payrollStatusTone(status string) string {
	if status == "final" {
		return "success"
	}
	return "warning"
}

func payrollStatusLabel(status string) string {
	if status == "final" {
		return "Ditutup"
	}
	return "Draf"
}

func lineTone(kind string) string {
	if kind == payroll.KindEarning {
		return "text-ink"
	}
	return "text-danger"
}

func componentKindLabel(kind string) string {
	if kind == payroll.KindEarning {
		return "Penerimaan"
	}
	return "Potongan"
}

func componentCalcLabel(c payroll.Component) string {
	switch c.Calc {
	case payroll.CalcPercent:
		of := "gaji pokok"
		if c.PercentOf == payroll.PercentOfGross {
			of = "bruto"
		}
		return trimNumber(c.Rate) + "% dari " + of
	default:
		return rupiah(c.Amount)
	}
}

func trimNumber(f float64) string {
	s := strconvFormat(f)
	return s
}

func strconvFormat(f float64) string {
	if f == float64(int64(f)) {
		return itoa(int(f))
	}
	return formatFloat(f)
}

func payslipPeriodLabel(period string) string { return payrollPeriodLabel(period) }

func payslipPrintedAt() string {
	return time.Now().In(jakarta()).Format("02 January 2006 15:04")
}

// payslipCSS is inline on purpose: the PDF renderer loads the document from a
// temporary file, so it must not depend on the app's stylesheet being reachable.
//
// Styling goal: a document, not a web page. Flat A4 sheet, navy accents, ruled
// tables with zebra rows, a highlighted take-home-pay banner and signature
// lines. Font stack has no web font on purpose — Chrome must not need network
// access while printing.
const payslipCSS = `
	* { box-sizing: border-box; }
	html, body { margin: 0; padding: 0; }
	body {
		background: #e9edf2;
		color: #232b36;
		font-family: Inter, "Helvetica Neue", Helvetica, Arial, "Liberation Sans", sans-serif;
		font-size: 12.5px;
		line-height: 1.5;
		-webkit-print-color-adjust: exact; print-color-adjust: exact;
	}
	.sheet {
		background: #ffffff; width: 210mm; min-height: 297mm;
		margin: 18px auto; padding: 14mm 14mm 12mm;
		box-shadow: 0 6px 24px rgba(22, 35, 58, 0.18);
	}
	/* ---------------------------------------------------------------- header */
	.head { display: flex; align-items: flex-start; justify-content: space-between; gap: 24px;
	        padding-bottom: 14px; border-bottom: 3px solid #16233a; }
	.brand { display: flex; align-items: center; gap: 12px; }
	.logo { width: 46px; height: 46px; flex: none; border-radius: 10px; background: #16233a; color: #ffffff;
	        font-size: 16px; font-weight: 700; letter-spacing: 0.02em; display: flex; align-items: center; justify-content: center; }
	.brand-text .name { font-size: 17px; font-weight: 700; letter-spacing: -0.01em; color: #16233a; }
	.brand-text .legal { font-size: 10.5px; color: #6b7787; margin-top: 2px; }
	.company-meta { text-align: right; font-size: 10.5px; color: #51606f; line-height: 1.65; max-width: 62mm; }
	.company-meta .strong { color: #232b36; font-weight: 600; }
	/* ------------------------------------------------------------- title band */
	.doc-band { display: flex; align-items: center; justify-content: space-between; gap: 16px; margin: 12px 0 14px; }
	.doc-band h1 { margin: 0; font-size: 14px; font-weight: 700; letter-spacing: 0.16em; text-transform: uppercase; color: #16233a; }
	.doc-band .ref { font-size: 10.5px; color: #6b7787; margin-top: 3px; letter-spacing: 0.02em; }
	.chip { font-size: 10.5px; font-weight: 600; color: #16233a; background: #eef2f7; border: 1px solid #dbe3ec;
	        border-radius: 999px; padding: 5px 12px; white-space: nowrap; }
	/* -------------------------------------------------------- employee details */
	.kv { display: grid; grid-template-columns: repeat(4, minmax(0, 1fr)); gap: 10px 18px;
	      background: #f7f9fb; border: 1px solid #e6ebf1; border-radius: 10px; padding: 12px 16px; }
	.kv .k { font-size: 9px; text-transform: uppercase; letter-spacing: 0.09em; color: #7b8794; }
	.kv .v { font-size: 12px; font-weight: 600; color: #232b36; margin-top: 2px; word-break: break-word; }
	/* ------------------------------------------------------------------ tables */
	table.data { width: 100%; border-collapse: collapse; margin-top: 13px; }
	table.data caption { caption-side: top; text-align: left; font-size: 10px; font-weight: 700; letter-spacing: 0.12em;
	                     text-transform: uppercase; color: #16233a; padding-bottom: 6px; }
	table.data thead th { background: #16233a; color: #ffffff; font-size: 10px; font-weight: 600;
	                      letter-spacing: 0.09em; text-transform: uppercase; padding: 7px 12px; text-align: left;
	                      border: 1px solid #16233a; }
	table.data th.num, table.data td.num { text-align: right; font-variant-numeric: tabular-nums; }
	table.data tbody td { padding: 6px 12px; border: 1px solid #e9eef4; vertical-align: top; }
	table.data tbody tr:nth-child(even) td { background: #f8fafc; }
	table.data tbody td .sub { display: block; font-size: 10px; color: #7b8794; margin-top: 1px; }
	table.data tfoot td { padding: 7px 12px; border: 1px solid #dbe3ec; background: #eef2f7;
	                      font-weight: 700; color: #16233a; }
	.empty-row td { color: #94a3b8; font-style: italic; }
	/* ------------------------------------------------------------- net pay box */
	.thp { display: flex; align-items: center; justify-content: space-between; gap: 20px; margin-top: 14px;
	       background: #16233a; border-radius: 12px; padding: 14px 20px; color: #ffffff; }
	.thp .label { font-size: 10px; text-transform: uppercase; letter-spacing: 0.14em; color: #b9c6d6; }
	.thp .amount { font-size: 22px; font-weight: 700; letter-spacing: -0.01em; margin-top: 2px; }
	.thp .right { text-align: right; max-width: 92mm; }
	.thp .words { font-size: 10px; color: #c3d0df; line-height: 1.5; }
	/* ---------------------------------------------------------------- notices */
	.callout { display: flex; gap: 10px; margin-top: 12px; border: 1px solid #fcd34d; border-left: 4px solid #f59e0b;
	           background: #fffbeb; border-radius: 8px; padding: 10px 14px; font-size: 11px; color: #8a5308; }
	.callout strong { display: block; margin-bottom: 3px; font-size: 11px; color: #7c4a06; }
	.callout ul { margin: 0; padding-left: 16px; }
	/* ------------------------------------------------------- payment status */
	.paybox { display: flex; flex-wrap: wrap; align-items: center; gap: 10px; margin-top: 12px;
	          border: 1px solid #dbe3ec; background: #f7f9fb; border-radius: 10px; padding: 10px 14px; }
	.paybox .paybox-label { font-size: 9.5px; text-transform: uppercase; letter-spacing: 0.09em; color: #7b8794; }
	.paybox .paybox-value { font-size: 11.5px; font-weight: 600; color: #232b36; }
	.paybox.is-paid { border-color: #bbf7d0; background: #f0fdf4; }
	.paybox.is-paid .paybox-value { color: #15803d; }
	.paybox.is-unpaid { border-color: #fcd34d; background: #fffbeb; }
	.paybox.is-unpaid .paybox-value { color: #92400e; }
	/* -------------------------------------------------------------- signatures */
	.sign { display: flex; align-items: flex-end; justify-content: space-between; gap: 40px; margin-top: 20px; }
	.sign .note-col { flex: 1.4; }
	.sign .sign-col { flex: 1; text-align: center; }
	.sign .role { font-size: 10px; text-transform: uppercase; letter-spacing: 0.08em; color: #7b8794; }
	.sign .note-body { font-size: 10.5px; color: #6b7787; line-height: 1.6; margin-top: 4px; }
	.sign .line { margin-top: 26px; border-top: 1px solid #9aa7b4; }
	.sign .who { font-size: 11px; font-weight: 600; color: #232b36; margin-top: 5px; }
	.nolines { margin-top: 13px; padding: 9px 12px; border: 1px dashed #dbe3ec; border-radius: 8px;
	           background: #f8fafc; font-size: 11px; color: #7b8794; }
	/* ------------------------------------------------------------------ footer */
	.legal { margin-top: 14px; padding-top: 10px; border-top: 1px solid #e6ebf1; font-size: 9.5px;
	         color: #94a3b8; text-align: center; line-height: 1.6; }
	/* ------------------------------------------------------- browser-only chrome */
	.toolbar { width: 210mm; margin: 18px auto 0; display: flex; gap: 8px; align-items: center; }
	.toolbar a, .toolbar button {
		font: inherit; font-size: 12.5px; padding: 8px 14px; border-radius: 8px; border: 1px solid #cbd5e1;
		background: #ffffff; color: #232b36; text-decoration: none; cursor: pointer; }
	.toolbar .primary { background: #219bf8; border-color: #219bf8; color: #ffffff; }
	.page-break { page-break-after: always; }
	@page { size: A4; margin: 12mm; }
	@media print {
		body { background: #ffffff; }
		.sheet { width: auto; min-height: 0; margin: 0; padding: 0; box-shadow: none; }
		.noprint { display: none !important; }
	}
`

// paidPct is the payment progress bar width.
func paidPct(d PayrollRunData) string {
	if d.Run.EmployeeCount == 0 {
		return "width: 0%"
	}
	pct := d.Run.PaidCount * 100 / d.Run.EmployeeCount
	if pct > 100 {
		pct = 100
	}
	return "width: " + itoa(pct) + "%"
}

// payboxClass tints the payslip payment banner.
func payboxClass(paid bool) string {
	if paid {
		return "paybox is-paid"
	}
	return "paybox is-unpaid"
}

func toneForComponent(kind string) string {
	if kind == payroll.KindEarning {
		return "success"
	}
	return "danger"
}

func componentName(components []payroll.Component, id int64) string {
	for _, c := range components {
		if c.ID == id {
			return c.Name
		}
	}
	return "—"
}

// payslipLines filters a payslip's lines by kind, preserving their order.
func payslipLines(lines []payroll.Line, kind string) []payroll.Line {
	var out []payroll.Line
	for _, line := range lines {
		if line.Kind == kind {
			out = append(out, line)
		}
	}
	return out
}

// componentMetaJSON feeds the Alpine value editor so it can switch between a
// rupiah amount and a percentage when the component changes.
func componentMetaJSON(components []payroll.Component) string {
	type meta struct {
		ID        int64   `json:"id"`
		Name      string  `json:"name"`
		Kind      string  `json:"kind"`
		Calc      string  `json:"calc"`
		PercentOf string  `json:"percent_of"`
		Amount    int64   `json:"amount"`
		Rate      float64 `json:"rate"`
	}
	list := make([]meta, 0, len(components))
	for _, c := range components {
		list = append(list, meta{
			ID: c.ID, Name: c.Name, Kind: c.Kind, Calc: c.Calc,
			PercentOf: c.PercentOf, Amount: c.Amount, Rate: c.Rate,
		})
	}
	raw, err := json.Marshal(list)
	if err != nil {
		return "[]"
	}
	return string(raw)
}

func orDefault(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}

// PayrollPeriodLabel / RupiahLabel are exported for notification rendering.
func PayrollPeriodLabel(period string) string { return payrollPeriodLabel(period) }

// PayrollStatusLabel is the exported form used by the reports handler.
func PayrollStatusLabel(status string) string { return payrollStatusLabel(status) }
func RupiahLabel(amount int64) string         { return rupiah(amount) }
