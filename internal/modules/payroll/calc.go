// Package payroll computes monthly payroll and keeps the run lifecycle.
//
// Compute is a pure function over already-gathered inputs so the money math can
// be unit-tested without a database (plan M5 acceptance criteria). Everything is
// IDR whole rupiah.
package payroll

import (
	"fmt"
	"math"
	"time"
)

const (
	KindEarning   = "earning"
	KindDeduction = "deduction"

	CalcFixed   = "fixed"
	CalcPercent = "percent"
	CalcManual  = "manual"

	PercentOfBase  = "base"
	PercentOfGross = "gross"
)

// Line is one printed row on a payslip.
type Line struct {
	Code   string `json:"code"`
	Label  string `json:"label"`
	Kind   string `json:"kind"`
	Amount int64  `json:"amount"`
	Note   string `json:"note,omitempty"`
}

// Rules are the tenant's payroll settings.
type Rules struct {
	LateFineAmount int64 // flat, per late occurrence (Decision #5)
	AbsenceDivisor int   // 22 or 26
}

// EmployeeInput is what the calculation needs about the person.
type EmployeeInput struct {
	ID             int64
	Name           string
	BaseSalary     int64
	JoinDate       time.Time
	EndDate        *time.Time
	HasBankAccount bool
	HasAttendance  bool
}

// ComponentInput is a component with its effective value for this employee.
type ComponentInput struct {
	ComponentID int64 // used only to merge company-wide and assigned components
	Code        string
	Name        string
	Kind        string
	Calc        string
	PercentOf   string
	SortOrder   int
	Amount      int64   // for fixed
	Rate        float64 // for percent (e.g. 2.5 means 2.5%)
}

type InstallmentInput struct {
	KasbonID int64
	Period   string
	Amount   int64
}

// BonusInput is one bonus grant for the period. Client decision: the amount is typed
// by the owner, so there is no rate or formula to apply here.
type BonusInput struct {
	Kind   string
	Label  string
	Amount int64
}

type AdjustmentInput struct {
	Label  string
	Kind   string
	Amount int64
	Note   string
}

type Input struct {
	Employee     EmployeeInput
	Components   []ComponentInput
	LateDays     int
	AbsentDays   int
	Installments []InstallmentInput
	Bonuses      []BonusInput
	Adjustments  []AdjustmentInput
	Rules        Rules
	PeriodStart  time.Time
	PeriodEnd    time.Time
}

type Result struct {
	Lines      []Line
	Gross      int64
	Deductions int64
	Net        int64
	Warnings   []string
	Ratio      float64 // proration applied to the basic salary (1 = full month)
}

// Compute produces the payslip lines. Order: basic → component earnings →
// reimbursements/fees/adjustments → component deductions → lateness → absence →
// kasbon installments.
func Compute(in Input) Result {
	res := Result{Ratio: 1}

	basic, ratio, prorated := basicSalary(in.Employee, in.PeriodStart, in.PeriodEnd)
	res.Ratio = ratio
	res.add(KindEarning, "basic", "Gaji Pokok", basic, "")
	if prorated {
		res.Warnings = append(res.Warnings,
			fmt.Sprintf("Gaji pokok diprorata (%.0f%% dari bulan penuh) karena tanggal masuk/keluar di tengah periode.", ratio*100))
	}

	// Component earnings first; percent-of-gross components see the earnings
	// accumulated so far (that is why sort_order matters).
	for _, c := range sortedComponents(in.Components, KindEarning) {
		if amount := componentAmount(c, basic, res.Gross); amount != 0 {
			res.add(KindEarning, c.Code, c.Name, amount, percentNote(c))
		}
	}

	// Bonuses (THR, annual, ad-hoc). The label is what the payslip prints, so it reads
	// as the grant the owner actually made rather than a generic "bonus" line.
	for _, b := range in.Bonuses {
		res.add(KindEarning, "bonus", b.Label, b.Amount, "Bonus")
	}

	for _, adj := range in.Adjustments {
		res.add(adj.Kind, "adjustment", adj.Label, adj.Amount, adj.Note)
	}

	for _, c := range sortedComponents(in.Components, KindDeduction) {
		if amount := componentAmount(c, basic, res.Gross); amount != 0 {
			res.add(KindDeduction, c.Code, c.Name, amount, percentNote(c))
		}
	}

	if in.Rules.LateFineAmount > 0 && in.LateDays > 0 {
		res.add(KindDeduction, "late_fine", "Denda Terlambat",
			int64(in.LateDays)*in.Rules.LateFineAmount,
			fmt.Sprintf("%d kali terlambat × %s", in.LateDays, rupiah(in.Rules.LateFineAmount)))
	}

	if in.AbsentDays > 0 {
		divisor := in.Rules.AbsenceDivisor
		if divisor <= 0 {
			divisor = 22
		}
		if in.Employee.BaseSalary > 0 {
			// Round to the nearest rupiah instead of truncating.
			perDay := int64(math.Round(float64(in.Employee.BaseSalary) / float64(divisor)))
			res.add(KindDeduction, "absence", "Potongan Absen",
				perDay*int64(in.AbsentDays),
				fmt.Sprintf("%d hari × %s (gaji pokok ÷ %d)", in.AbsentDays, rupiah(perDay), divisor))
		}
	} else if in.Rules.AbsenceDivisor == 0 {
		res.Warnings = append(res.Warnings, "Pembagi absen belum diatur; potongan absen dihitung dengan 22 hari.")
	}

	for _, inst := range in.Installments {
		res.add(KindDeduction, "kasbon", "Angsuran Kasbon", inst.Amount, "Periode "+inst.Period)
	}

	if !in.Employee.HasBankAccount && res.Net > 0 {
		res.Warnings = append(res.Warnings, "Rekening bank belum diisi — pembayaran tidak bisa ditransfer otomatis.")
	}
	if !in.Employee.HasAttendance {
		res.Warnings = append(res.Warnings, "Tidak ada catatan absensi pada periode ini.")
	}
	if res.Net < 0 {
		res.Warnings = append(res.Warnings, "Take home pay negatif: potongan melebihi penerimaan. Periksa kasbon/klaim.")
	}

	return res
}

func (r *Result) add(kind, code, label string, amount int64, note string) {
	if amount <= 0 {
		return
	}
	r.Lines = append(r.Lines, Line{Code: code, Label: label, Kind: kind, Amount: amount, Note: note})
	if kind == KindEarning {
		r.Gross += amount
	} else {
		r.Deductions += amount
	}
	r.Net = r.Gross - r.Deductions
}

func componentAmount(c ComponentInput, basic, grossSoFar int64) int64 {
	switch c.Calc {
	case CalcPercent:
		base := float64(basic)
		if c.PercentOf == PercentOfGross {
			base = float64(grossSoFar)
		}
		return int64(math.Round(base * c.Rate / 100))
	default:
		return c.Amount
	}
}

func percentNote(c ComponentInput) string {
	if c.Calc != CalcPercent {
		return ""
	}
	of := "gaji pokok"
	if c.PercentOf == PercentOfGross {
		of = "bruto"
	}
	return fmt.Sprintf("%.2f%% dari %s", c.Rate, of)
}

func sortedComponents(components []ComponentInput, kind string) []ComponentInput {
	var out []ComponentInput
	for _, c := range components {
		if c.Kind == kind {
			out = append(out, c)
		}
	}
	for i := 1; i < len(out); i++ { // small slice: insertion sort by SortOrder
		for j := i; j > 0 && out[j-1].SortOrder > out[j].SortOrder; j-- {
			out[j-1], out[j] = out[j], out[j-1]
		}
	}
	return out
}

// basicSalary prorates the basic salary when the employee joined or left inside
// the period, by calendar-day ratio.
func basicSalary(e EmployeeInput, periodStart, periodEnd time.Time) (amount int64, ratio float64, prorated bool) {
	total := daysInclusive(periodStart, periodEnd)
	if total <= 0 {
		return 0, 1, false
	}

	from := periodStart
	if e.JoinDate.After(from) {
		from = e.JoinDate
	}
	to := periodEnd
	if e.EndDate != nil && e.EndDate.Before(to) {
		to = *e.EndDate
	}
	if to.Before(from) {
		return 0, 0, true
	}

	employed := daysInclusive(from, to)
	if employed >= total {
		return e.BaseSalary, 1, false
	}
	ratio = float64(employed) / float64(total)
	return int64(math.Round(float64(e.BaseSalary) * ratio)), ratio, true
}

func daysInclusive(from, to time.Time) int {
	from = time.Date(from.Year(), from.Month(), from.Day(), 0, 0, 0, 0, time.UTC)
	to = time.Date(to.Year(), to.Month(), to.Day(), 0, 0, 0, 0, time.UTC)
	if to.Before(from) {
		return 0
	}
	return int(to.Sub(from).Hours()/24) + 1
}

func rupiah(amount int64) string {
	digits := fmt.Sprintf("%d", amount)
	var out []byte
	for i, r := range digits {
		if i > 0 && (len(digits)-i)%3 == 0 {
			out = append(out, '.')
		}
		out = append(out, byte(r))
	}
	return "Rp " + string(out)
}

// PeriodBounds returns the first and last day of a YYYY-MM period in loc.
func PeriodBounds(period string, loc *time.Location) (time.Time, time.Time, error) {
	start, err := time.ParseInLocation("2006-01", period, loc)
	if err != nil {
		return time.Time{}, time.Time{}, fmt.Errorf("periode tidak valid: %w", err)
	}
	return start, start.AddDate(0, 1, -1), nil
}

// NextPeriod returns the period after the given one.
func NextPeriod(period string) string {
	t, err := time.Parse("2006-01", period)
	if err != nil {
		return period
	}
	return t.AddDate(0, 1, 0).Format("2006-01")
}
