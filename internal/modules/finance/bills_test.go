package finance

import (
	"testing"
	"time"
)

// TestCycleFor pins the billing-cycle maths that decides what "this month's bill"
// means: the cycle a date falls in, and the due date of that cycle (clamped to the
// length of the month, so a bill due on the 31st still works in February).
func TestCycleFor(t *testing.T) {
	day := func(s string) time.Time {
		d, err := time.ParseInLocation("2006-01-02", s, time.UTC)
		if err != nil {
			t.Fatalf("bad test date %q: %v", s, err)
		}
		return d
	}

	cases := []struct {
		name       string
		dueDay     int
		recurrence string
		startMonth int
		from       string
		wantPeriod string
		wantDue    string
	}{
		{"monthly, due day already passed", 20, "monthly", 1, "2026-09-29", "2026-09-01", "2026-09-20"},
		{"monthly, due day still ahead", 20, "monthly", 1, "2026-09-05", "2026-09-01", "2026-09-20"},
		{"monthly, due day on the date", 20, "monthly", 1, "2026-09-20", "2026-09-01", "2026-09-20"},
		{"due day 31 clamps to February", 31, "monthly", 1, "2026-02-10", "2026-02-01", "2026-02-28"},
		{"due day 31 in a 31-day month", 31, "monthly", 1, "2026-01-05", "2026-01-01", "2026-01-31"},
		{"quarterly anchored on January", 5, "quarterly", 1, "2026-05-10", "2026-04-01", "2026-04-05"},
		{"quarterly on its own month", 5, "quarterly", 1, "2026-07-02", "2026-07-01", "2026-07-05"},
		{"yearly, before this year's month", 10, "yearly", 3, "2026-01-15", "2025-03-01", "2025-03-10"},
		{"yearly, on the month", 10, "yearly", 3, "2026-03-02", "2026-03-01", "2026-03-10"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			period, due := cycleFor(tc.dueDay, tc.recurrence, tc.startMonth, day(tc.from))
			if got := period.Format("2006-01-02"); got != tc.wantPeriod {
				t.Fatalf("period = %s, want %s", got, tc.wantPeriod)
			}
			if got := due.Format("2006-01-02"); got != tc.wantDue {
				t.Fatalf("due = %s, want %s", got, tc.wantDue)
			}
		})
	}
}

// TestBillTiming keeps "overdue", "due soon" and "paid" from overlapping: the
// bills page and the reminder worker both branch on these.
func TestBillTiming(t *testing.T) {
	base := Bill{ID: 1, Name: "Listrik", Amount: 1_000_000, DueDay: 20, Recurrence: "monthly", StartMonth: 1, RemindDays: 3, Active: true}
	period, due := cycleFor(base.DueDay, base.Recurrence, base.StartMonth, time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC))

	overdue := BillStatus{Bill: base, PeriodStart: period, DueDate: due, DaysUntil: -2}
	if !overdue.Overdue() || overdue.DueSoon() {
		t.Fatalf("past due must be overdue only: %+v", overdue)
	}

	soon := BillStatus{Bill: base, PeriodStart: period, DueDate: due, DaysUntil: 2}
	if soon.Overdue() || !soon.DueSoon() {
		t.Fatalf("two days out must be due soon: %+v", soon)
	}

	later := BillStatus{Bill: base, PeriodStart: period, DueDate: due, DaysUntil: 9}
	if later.Overdue() || later.DueSoon() {
		t.Fatalf("nine days out must be neither: %+v", later)
	}

	paid := BillStatus{Bill: base, PeriodStart: period, DueDate: due, DaysUntil: -5, Paid: true}
	if paid.Overdue() || paid.DueSoon() {
		t.Fatalf("a paid cycle is never overdue: %+v", paid)
	}
}

// TestDueLabel checks the wording a non-technical user reads.
func TestDueLabel(t *testing.T) {
	cases := map[int]string{
		-3: "Terlambat 3 hari",
		0:  "Jatuh tempo hari ini",
		1:  "Jatuh tempo besok",
		5:  "5 hari lagi",
	}
	for days, want := range cases {
		if got := DueLabel(days); got != want {
			t.Fatalf("DueLabel(%d) = %q, want %q", days, got, want)
		}
	}
}

// TestOwnerBalance checks the owner's position: injections leave the wallet, so
// they reduce the balance alongside personal spending.
func TestOwnerBalance(t *testing.T) {
	totals := OwnerTotals{Income: 50_000_000, Expense: 8_000_000, Injected: 15_000_000}
	if got, want := totals.Balance(), int64(27_000_000); got != want {
		t.Fatalf("balance = %d, want %d", got, want)
	}
}
