package views

// ReportsData is the reporting overview: the figures the operator asks for at the end
// of a month, each derived from the module that owns it.
type ReportsData struct {
	Funnel       []ReportRow
	Conversion   string
	Technicians  []TechnicianStat
	TicketTotals ReportTotals
	Kasbon       []KasbonRow
	KasbonTotal  string
	Inventory    []ReportRow
	Packages     []ReportRow
	Payroll      []PayrollPeriodRow
	CanExport    bool
}

// PayrollPeriodRow is one payroll run as the month-end report shows it: what was
// computed, and how much of it has actually left the bank.
type PayrollPeriodRow struct {
	Period     string
	Employees  string
	Gross      string
	Deductions string
	Net        string
	Status     string
	Paid       string
	Tone       string
}

type ReportRow struct {
	Label string
	Value string
	Note  string
	Tone  string
}

type ReportTotals struct {
	Open       int
	InProgress int
	Done       int
	Cancelled  int
}

type TechnicianStat struct {
	Name       string
	Assigned   int
	Done       int
	AvgHours   string
	Completion string
}

type KasbonRow struct {
	Employee     string
	Outstanding  string
	Installments string
}

// ReportTone picks a badge colour from a share of the whole.
func ReportTone(share float64) string {
	switch {
	case share >= 60:
		return "success"
	case share >= 30:
		return "primary"
	case share > 0:
		return "warning"
	default:
		return "neutral"
	}
}
