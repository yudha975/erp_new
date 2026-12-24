package views

import (
	"strings"

	"axerp/internal/modules/fees"
	"axerp/internal/modules/payroll"
)

// EmployeeOption is one row of an employee picker on the incentive pages.
type EmployeeOption struct {
	ID         int64
	EmployeeNo string
	Name       string
	Group      string
}

// BonusesData is the Bonus & THR page: the grants of one payroll period.
type BonusesData struct {
	Period    string
	Bonuses   []payroll.Bonus
	Employees []EmployeeOption
	Kinds     map[string]string
	Total     int64
	// Recipients counts grants that are still live, so a cancelled one does not inflate
	// the headcount for the period.
	Recipients int
	CanManage  bool
}

// FeesData is the HR/Owner commission page: everyone's balance, the payout queue and
// the forms to add a commission or pay someone out.
type FeesData struct {
	Balances    []fees.Balance
	Fees        []fees.Fee
	Payouts     []fees.Payout
	Employees   []EmployeeOption
	Outstanding int64
	CanManage   bool
	CanApprove  bool
	CanPay      bool
	IsOwner     bool
}

// MyFeesData is the self-service page: a person's own balance, fees, payouts and
// bonuses. NeedsEmployee marks an account with no employee record behind it.
type MyFeesData struct {
	NeedsEmployee bool
	Employee      string
	Summary       fees.Summary
	Bonuses       []payroll.Bonus
}

// FeePeriodLabel renders "2026-07" as "Juli 2026".
func FeePeriodLabel(period string) string {
	if len(period) != 7 {
		return period
	}
	return payrollPeriodLabel(period)
}

// PayoutStatusLabel and PayoutStatusTone describe a disbursement's state.
func PayoutStatusLabel(status string) string {
	switch status {
	case "pending":
		return "Menunggu Admin/CS"
	case "approved":
		return "Menunggu Owner"
	case "paid":
		return "Sudah dibayar"
	case "rejected":
		return "Ditolak"
	case "cancelled":
		return "Dibatalkan"
	default:
		return status
	}
}

func PayoutStatusTone(status string) string {
	switch status {
	case "pending":
		return "warning"
	case "approved":
		return "primary"
	case "paid":
		return "success"
	case "rejected", "cancelled":
		return "neutral"
	default:
		return "neutral"
	}
}

// BonusStatusLabel and BonusStatusTone describe a grant's state on the payslip side.
func BonusStatusLabel(status string) string {
	switch status {
	case "scheduled":
		return "Masuk slip berikutnya"
	case "paid":
		return "Sudah masuk slip"
	case "cancelled":
		return "Dibatalkan"
	default:
		return status
	}
}

func BonusStatusTone(status string) string {
	switch status {
	case "scheduled":
		return "primary"
	case "paid":
		return "success"
	default:
		return "neutral"
	}
}

// FeeStatusLabel describes an entitlement.
func FeeStatusLabel(status string) string {
	switch status {
	case "open":
		return "Terbuka"
	case "settled":
		return "Sudah dibayar (payroll lama)"
	case "void":
		return "Dibatalkan"
	default:
		return status
	}
}

// employeeSearch is the lowercase haystack the picker searches: name, employee number
// and department together, so "noc" or "emp-0005" both find the right person.
func employeeSearch(employee EmployeeOption) string {
	return strings.ToLower(employee.Name + " " + employee.EmployeeNo + " " + employee.Group)
}

// employeePickerMeta is the second line of a picker row.
func employeePickerMeta(employee EmployeeOption) string {
	if employee.Group == "" {
		return employee.EmployeeNo
	}
	return employee.EmployeeNo + " · " + employee.Group
}
