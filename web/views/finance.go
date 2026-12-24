package views

import (
	"encoding/json"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/a-h/templ"

	"axerp/internal/modules/finance"
	"axerp/internal/platform/pagination"
	"axerp/internal/platform/period"
)

// ---------------------------------------------------------------- view models

type FinanceCashData struct {
	Entries []finance.Trx
	Filter  finance.TrxFilter
	From    string
	To      string
	Balance finance.Balance
	Window  finance.Totals
	// Period is the range the page is showing (company cycle or calendar month).
	Period     period.Range
	Pager      pagination.Params
	Query      url.Values
	Series     []finance.MonthPoint
	ByCategory []finance.Slice
	Categories []finance.Category
	Bills      []finance.BillStatus
	Charts     ChartData
	CanWrite   bool
	CanVoid    bool
	Today      string
}

type FinanceBillsData struct {
	Bills      []finance.BillStatus
	Payments   []finance.Payment
	Pager      pagination.Params
	Query      url.Values
	Categories []finance.Category
	Stats      BillStat
	CanManage  bool
	Today      string
}

type BillStat struct {
	ThisCycle int64
	Paid      int64
	Unpaid    int64
	Overdue   int64
	Count     int
	OverdueN  int
}

type FinanceOwnerData struct {
	Entries    []finance.OwnerTrx
	Filter     finance.OwnerFilter
	From       string
	To         string
	Totals     finance.OwnerTotals
	Period     period.Range
	Pager      pagination.Params
	Query      url.Values
	Series     []finance.MonthPoint
	ByCategory []finance.Slice
	Categories []finance.Category
	Charts     ChartData
	CanWrite   bool
	Today      string
}

// ---------------------------------------------------------------- charts

// ChartData is the payload the Alpine chart directive reads from the page. One
// struct serves both finance pages: the cash page fills the cash fields, the
// owner page the owner ones.
type ChartData struct {
	Labels    []string `json:"labels"`
	Income    []int64  `json:"income"`
	Expense   []int64  `json:"expense"`
	Run       []int64  `json:"run"`
	CatLabels []string `json:"catLabels"`
	CatValues []int64  `json:"catValues"`
	// Installations is the monthly activation bar chart on the dashboard.
	InstallLabels []string `json:"installLabels"`
	InstallValues []int64  `json:"installValues"`
}

// JSON renders the payload for the <script> tag. encoding/json escapes HTML by
// default, so the bytes are safe to embed without letting page data break out.
func (c ChartData) JSON() string {
	raw, err := json.Marshal(c)
	if err != nil {
		return "{}"
	}
	return string(raw)
}

func CashCharts(series []finance.MonthPoint, cats []finance.Slice) ChartData {
	return buildCharts(series, cats)
}

func OwnerCharts(series []finance.MonthPoint, cats []finance.Slice) ChartData {
	return buildCharts(series, cats)
}

func buildCharts(series []finance.MonthPoint, cats []finance.Slice) ChartData {
	out := ChartData{Labels: []string{}, Income: []int64{}, Expense: []int64{}, Run: []int64{},
		CatLabels: []string{}, CatValues: []int64{}}
	for _, p := range series {
		out.Labels = append(out.Labels, p.Label)
		out.Income = append(out.Income, p.In)
		out.Expense = append(out.Expense, p.Out)
		out.Run = append(out.Run, p.Run)
	}
	for _, c := range cats {
		if c.Total <= 0 {
			continue
		}
		out.CatLabels = append(out.CatLabels, c.Name)
		out.CatValues = append(out.CatValues, c.Total)
	}
	return out
}

// chartScript embeds the payload for the chart directive to pick up.
func chartScript(c ChartData) templ.Component {
	return templ.Raw(`<script type="application/json" id="ax-chart-data">` + c.JSON() + `</script>`)
}

// ---------------------------------------------------------------- helpers

func trxTone(direction string) string {
	if direction == "in" {
		return "success"
	}
	return "danger"
}

func trxSign(direction string) string {
	if direction == "in" {
		return "+"
	}
	return "−"
}

func refTone(refType string) string {
	switch refType {
	case "so_payment":
		return "success"
	case "owner_injection":
		return "primary"
	case "bill", "payroll":
		return "warning"
	default:
		return "neutral"
	}
}

func periodLabel(t time.Time) string {
	return t.Format("Jan 2006")
}

func shortDate(t time.Time) string {
	return t.In(jakarta()).Format("02 Jan 2006")
}

func shortDateTime(t time.Time) string {
	return t.In(jakarta()).Format("02 Jan 2006 15:04")
}

// BillStats summarises the current cycle for the cards on the bills page. All
// figures use the bill's own amount, so paid + unpaid always equals the cycle
// total; the amounts actually transferred are in the payments table.
func BillStats(bills []finance.BillStatus) BillStat {
	var st BillStat
	for _, b := range bills {
		if !b.Active {
			continue
		}
		st.Count++
		st.ThisCycle += b.Amount
		switch {
		case b.Paid:
			st.Paid += b.Amount
		case b.Overdue():
			st.Unpaid += b.Amount
			st.Overdue += b.Amount
			st.OverdueN++
		default:
			st.Unpaid += b.Amount
		}
	}
	return st
}

func billTone(b finance.BillStatus) string {
	switch {
	case !b.Active:
		return "neutral"
	case b.Paid:
		return "success"
	case b.Overdue():
		return "danger"
	case b.DueSoon():
		return "warning"
	default:
		return "primary"
	}
}

func billStatusLabel(b finance.BillStatus) string {
	switch {
	case !b.Active:
		return "Nonaktif"
	case b.Paid:
		return "Lunas"
	default:
		return finance.DueLabel(b.DaysUntil)
	}
}

func dueDateLabel(b finance.BillStatus) string {
	return b.DueDate.In(jakarta()).Format("02 Jan 2006")
}

func billCycleLabel(b finance.BillStatus) string {
	return b.PeriodStart.In(jakarta()).Format("Jan 2006")
}

func ownerTypeTone(t string) string {
	switch t {
	case "personal_income":
		return "success"
	case "injection":
		return "primary"
	default:
		return "warning"
	}
}

// CategoryOptions lists the categories usable in a form for that scope and
// direction, as [value, label] pairs the template can loop over.
func CategoryOptions(categories []finance.Category, direction string) []finance.Category {
	var out []finance.Category
	for _, c := range categories {
		if c.Direction == direction && c.Active {
			out = append(out, c)
		}
	}
	return out
}

// monthChoices returns the last six months as (value, label) for the period
// picker, newest first.
func monthChoices(now time.Time) [][2]string {
	var out [][2]string
	for i := 0; i < 6; i++ {
		m := now.AddDate(0, -i, 0)
		out = append(out, [2]string{m.Format("2006-01"), m.In(jakarta()).Format("Jan 2006")})
	}
	return out
}

func initialsOf(name string) string { return initials(name) }

func signedMoney(direction string, amount int64) string {
	return trxSign(direction) + " " + rupiah(amount)
}

func ratioPercent(part, total int64) int {
	if total <= 0 {
		return 0
	}
	pct := int(part * 100 / total)
	if pct > 100 {
		pct = 100
	}
	if pct < 0 {
		pct = 0
	}
	return pct
}

func strOrDash(s string) string { return emptyDash(s) }

func joinNames(names []string) string { return strings.Join(names, ", ") }

func amountValue(amount int64) string {
	if amount == 0 {
		return ""
	}
	return strconv.FormatInt(amount, 10)
}

// ---------------------------------------------------------------- presentation

func toneIf(cond bool, yes, no string) string {
	if cond {
		return yes
	}
	return no
}

func toneTextIf(cond bool, yes, no string) string {
	if cond {
		return yes
	}
	return no
}

// rowIfVoided dims a cancelled row so the live ledger still stands out.
func rowIfVoided(voided bool) string {
	if voided {
		return "table-row opacity-60"
	}
	return "table-row"
}

func textIfVoided(voided bool) string {
	if voided {
		return "text-ink-2 line-through"
	}
	return "text-ink"
}

// cashExportURL carries the active filter into the CSV export.
func cashExportURL(data FinanceCashData) string {
	q := url.Values{}
	setIfNotEmpty(q, "from", data.From)
	setIfNotEmpty(q, "to", data.To)
	setIfNotEmpty(q, "direction", data.Filter.Direction)
	setIfNotEmpty(q, "ref_type", data.Filter.RefType)
	setIfNotEmpty(q, "q", data.Filter.Search)
	if data.Filter.CategoryID > 0 {
		q.Set("category_id", itoa64(data.Filter.CategoryID))
	}
	if data.Filter.IncludeVoid {
		q.Set("voided", "1")
	}
	if encoded := q.Encode(); encoded != "" {
		return "/finance/export.csv?" + encoded
	}
	return "/finance/export.csv"
}

func setIfNotEmpty(q url.Values, key, value string) {
	if strings.TrimSpace(value) != "" {
		q.Set(key, value)
	}
}

// dateNote surfaces the business date only when it differs from the day the entry was
// recorded — the recorded timestamp already shows a date, so a column for it would be
// redundant. Example: a cash entry typed today for a payment that happened last week.
func dateNote(business, recorded time.Time) string {
	loc := jakarta()
	if business.In(loc).Format("2006-01-02") == recorded.In(loc).Format("2006-01-02") {
		return ""
	}
	return "tanggal transaksi " + business.In(loc).Format("02 Jan 2006")
}
