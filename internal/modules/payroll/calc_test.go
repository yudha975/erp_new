package payroll

import (
	"testing"
	"time"
)

var loc = time.FixedZone("WIB", 7*3600)

func period(t *testing.T, value string) (time.Time, time.Time) {
	t.Helper()
	start, end, err := PeriodBounds(value, loc)
	if err != nil {
		t.Fatalf("period bounds: %v", err)
	}
	return start, end
}

func employee(base int64, join string) EmployeeInput {
	joined, _ := time.ParseInLocation("2006-01-02", join, loc)
	return EmployeeInput{
		ID: 1, Name: "Uji", BaseSalary: base, JoinDate: joined,
		HasBankAccount: true, HasAttendance: true,
	}
}

func TestBasicSalaryOnly(t *testing.T) {
	start, end := period(t, "2026-09")
	res := Compute(Input{Employee: employee(5_000_000, "2024-01-01"), PeriodStart: start, PeriodEnd: end, Rules: Rules{}})

	if res.Gross != 5_000_000 || res.Deductions != 0 || res.Net != 5_000_000 {
		t.Fatalf("got gross=%d deductions=%d net=%d", res.Gross, res.Deductions, res.Net)
	}
	if res.Ratio != 1 {
		t.Fatalf("ratio = %v, want 1", res.Ratio)
	}
}

func TestPercentComponentsFromBase(t *testing.T) {
	start, end := period(t, "2026-09")
	res := Compute(Input{
		Employee: employee(5_000_000, "2024-01-01"),
		Components: []ComponentInput{
			{Code: "pph", Name: "PPh", Kind: KindEarning, Calc: CalcPercent, PercentOf: PercentOfBase, Rate: 2.5},
			{Code: "bpjs", Name: "BPJS", Kind: KindEarning, Calc: CalcPercent, PercentOf: PercentOfBase, Rate: 1},
		},
		PeriodStart: start, PeriodEnd: end,
	})

	// 5.000.000 + 125.000 (2,5%) + 50.000 (1%) = 5.175.000
	if res.Gross != 5_175_000 {
		t.Fatalf("gross = %d, want 5.175.000", res.Gross)
	}
	if res.Net != 5_175_000 {
		t.Fatalf("net = %d, want 5.175.000", res.Net)
	}
}

func TestFixedAllowancesAndPercentOfGross(t *testing.T) {
	start, end := period(t, "2026-09")
	res := Compute(Input{
		Employee: employee(4_000_000, "2024-01-01"),
		Components: []ComponentInput{
			{Code: "tunj_jabatan", Name: "Tunj. Jabatan", Kind: KindEarning, Calc: CalcFixed, Amount: 1_000_000, SortOrder: 1},
			{Code: "pph", Name: "PPh", Kind: KindEarning, Calc: CalcPercent, PercentOf: PercentOfGross, Rate: 5, SortOrder: 2},
		},
		PeriodStart: start, PeriodEnd: end,
	})

	// gross before pph = 5.000.000 → pph 5% = 250.000 → gross 5.250.000
	if res.Gross != 5_250_000 {
		t.Fatalf("gross = %d, want 5.250.000 (percent of gross)", res.Gross)
	}
}

func TestFlatLateFineAndAbsenceDeduction(t *testing.T) {
	start, end := period(t, "2026-09")
	res := Compute(Input{
		Employee:    employee(4_400_000, "2024-01-01"),
		LateDays:    3,
		AbsentDays:  2,
		Rules:       Rules{LateFineAmount: 25_000, AbsenceDivisor: 22},
		PeriodStart: start, PeriodEnd: end,
	})

	// late: 3 × 25.000 = 75.000 ; absence: (4.400.000 ÷ 22) × 2 = 200.000 × 2 = 400.000
	if res.Deductions != 475_000 {
		t.Fatalf("deductions = %d, want 475.000", res.Deductions)
	}
	if want := int64(4_400_000 - 475_000); res.Net != want {
		t.Fatalf("net = %d, want %d", res.Net, want)
	}
}

func TestAbsenceDivisorChangesResult(t *testing.T) {
	start, end := period(t, "2026-09")
	in := Input{Employee: employee(5_200_000, "2024-01-01"), AbsentDays: 1, PeriodStart: start, PeriodEnd: end}

	in.Rules = Rules{AbsenceDivisor: 26}
	twentySix := Compute(in)
	in.Rules = Rules{AbsenceDivisor: 22}
	twentyTwo := Compute(in)

	if twentySix.Deductions != 200_000 {
		t.Fatalf("divisor 26 → %d, want 200.000", twentySix.Deductions)
	}
	if twentyTwo.Deductions != 236_364 {
		t.Fatalf("divisor 22 → %d, want 236.364", twentyTwo.Deductions)
	}
}

// The payslip is the salary document: salary, allowances and bonuses. A reimbursement
// is paid the day it is approved and a commission is paid on the Fee page, so neither
// may appear here (client decision, 3 Oct 2026).
func TestPayslipCarriesKasbonAndBonusButNotClaimsOrFees(t *testing.T) {
	start, end := period(t, "2026-09")
	res := Compute(Input{
		Employee:     employee(5_000_000, "2024-01-01"),
		Installments: []InstallmentInput{{KasbonID: 7, Period: "2026-09", Amount: 1_000_000}},
		Bonuses:      []BonusInput{{Kind: "thr", Label: "THR 2026", Amount: 150_000}},
		PeriodStart:  start, PeriodEnd: end,
	})

	// earnings: 5.000.000 + 150.000 = 5.150.000 ; deduction 1.000.000 (kasbon)
	if res.Gross != 5_150_000 {
		t.Fatalf("gross = %d, want 5.150.000", res.Gross)
	}
	if res.Net != 4_150_000 {
		t.Fatalf("net = %d, want 4.150.000", res.Net)
	}
	for _, line := range res.Lines {
		if line.Code == "claim" || line.Code == "freelance_fee" {
			t.Fatalf("payslip line %q must no longer exist — that money is paid outside payroll", line.Code)
		}
	}
}

func TestManualAdjustmentsBothWays(t *testing.T) {
	start, end := period(t, "2026-09")
	res := Compute(Input{
		Employee: employee(4_000_000, "2024-01-01"),
		Adjustments: []AdjustmentInput{
			{Label: "Bonus Proyek", Kind: KindEarning, Amount: 500_000, Note: "lembur migrasi"},
			{Label: "Koreksi Kelebihan Bayar", Kind: KindDeduction, Amount: 100_000},
		},
		PeriodStart: start, PeriodEnd: end,
	})

	if res.Gross != 4_500_000 || res.Deductions != 100_000 || res.Net != 4_400_000 {
		t.Fatalf("got gross=%d ded=%d net=%d", res.Gross, res.Deductions, res.Net)
	}
}

func TestMidPeriodJoinIsProrated(t *testing.T) {
	start, end := period(t, "2026-09") // 30 days
	res := Compute(Input{Employee: employee(6_000_000, "2026-09-16"), PeriodStart: start, PeriodEnd: end})

	// 16..30 September = 15 of 30 days → 50%
	if res.Gross != 3_000_000 {
		t.Fatalf("gross = %d, want 3.000.000 (prorated)", res.Gross)
	}
	if res.Ratio != 0.5 {
		t.Fatalf("ratio = %v, want 0.5", res.Ratio)
	}
	found := false
	for _, w := range res.Warnings {
		if len(w) > 0 && w[:5] == "Gaji " {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected a proration warning, got %v", res.Warnings)
	}
}

func TestResignationMidPeriodIsProrated(t *testing.T) {
	start, end := period(t, "2026-09")
	left, _ := time.ParseInLocation("2006-01-02", "2026-09-10", loc)
	emp := employee(3_000_000, "2024-01-01")
	emp.EndDate = &left

	res := Compute(Input{Employee: emp, PeriodStart: start, PeriodEnd: end})
	// 1..10 September = 10 of 30 days
	if res.Gross != 1_000_000 {
		t.Fatalf("gross = %d, want 1.000.000", res.Gross)
	}
}

func TestZeroAttendanceAndNegativeNetWarnings(t *testing.T) {
	start, end := period(t, "2026-09")
	emp := employee(1_000_000, "2024-01-01")
	emp.HasAttendance = false
	emp.HasBankAccount = false

	res := Compute(Input{
		Employee:     emp,
		Installments: []InstallmentInput{{KasbonID: 1, Period: "2026-09", Amount: 2_000_000}},
		PeriodStart:  start, PeriodEnd: end,
	})

	if res.Net >= 0 {
		t.Fatalf("net = %d, want negative", res.Net)
	}
	warnings := map[string]bool{}
	for _, w := range res.Warnings {
		warnings[w] = true
	}
	if !warnings["Tidak ada catatan absensi pada periode ini."] {
		t.Fatalf("missing attendance warning: %v", res.Warnings)
	}
	if !warnings["Take home pay negatif: potongan melebihi penerimaan. Periksa kasbon/klaim."] {
		t.Fatalf("missing negative net warning: %v", res.Warnings)
	}
	// No bank warning here on purpose: with a negative net there is nothing to pay.
	if warnings["Rekening bank belum diisi — pembayaran tidak bisa ditransfer otomatis."] {
		t.Fatalf("unexpected bank warning when net is not payable: %v", res.Warnings)
	}
}

func TestZeroLateDaysMeansNoFine(t *testing.T) {
	start, end := period(t, "2026-09")
	res := Compute(Input{
		Employee:    employee(5_000_000, "2024-01-01"),
		Rules:       Rules{LateFineAmount: 25_000, AbsenceDivisor: 22},
		PeriodStart: start, PeriodEnd: end,
	})
	if res.Deductions != 0 {
		t.Fatalf("deductions = %d, want 0", res.Deductions)
	}
}
