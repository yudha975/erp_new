package period

import (
	"testing"
	"time"
)

func day(s string) time.Time {
	d, err := time.ParseInLocation("2006-01-02", s, time.UTC)
	if err != nil {
		panic(err)
	}
	return d
}

// TestCycleBoundaries pins the company's own period: the 25th opens a new period, so
// the 24th still belongs to the previous one. Getting this off by one day would move
// money between periods.
func TestCycleBoundaries(t *testing.T) {
	cases := []struct {
		ref      string
		wantFrom string
		wantTo   string
	}{
		{"2026-10-25", "2026-10-25", "2026-11-24"}, // the day the period opens
		{"2026-10-24", "2026-09-25", "2026-10-24"}, // the day before: still September's
		{"2026-10-01", "2026-09-25", "2026-10-24"}, // early October: September's period
		{"2026-11-24", "2026-10-25", "2026-11-24"},
		{"2026-11-25", "2026-11-25", "2026-12-24"},
		{"2026-12-31", "2026-12-25", "2027-01-24"}, // spans the year boundary
		{"2027-01-01", "2026-12-25", "2027-01-24"},
		{"2028-02-24", "2028-01-25", "2028-02-24"}, // leap year, February
		{"2026-03-24", "2026-02-25", "2026-03-24"}, // short February
	}
	for _, tc := range cases {
		r := For(ModeCycle, day(tc.ref))
		if got := r.From().Format("2006-01-02"); got != tc.wantFrom {
			t.Fatalf("%s: from = %s, want %s", tc.ref, got, tc.wantFrom)
		}
		if got := r.To().Format("2006-01-02"); got != tc.wantTo {
			t.Fatalf("%s: to = %s, want %s", tc.ref, got, tc.wantTo)
		}
	}
}

// TestCalendarBoundaries pins the accountant's fallback: plain months.
func TestCalendarBoundaries(t *testing.T) {
	cases := []struct{ ref, wantFrom, wantTo string }{
		{"2026-10-01", "2026-10-01", "2026-10-31"},
		{"2026-10-24", "2026-10-01", "2026-10-31"},
		{"2026-02-15", "2026-02-01", "2026-02-28"},
		{"2028-02-15", "2028-02-01", "2028-02-29"},
	}
	for _, tc := range cases {
		r := For(ModeCalendar, day(tc.ref))
		if got := r.From().Format("2006-01-02"); got != tc.wantFrom {
			t.Fatalf("%s: from = %s, want %s", tc.ref, got, tc.wantFrom)
		}
		if got := r.To().Format("2006-01-02"); got != tc.wantTo {
			t.Fatalf("%s: to = %s, want %s", tc.ref, got, tc.wantTo)
		}
	}
}

func TestShiftAndKey(t *testing.T) {
	r := For(ModeCycle, day("2026-10-25"))
	if got := r.Key(); got != "2026-10" {
		t.Fatalf("key = %s, want 2026-10", got)
	}
	prev := r.Shift(-1)
	if got := prev.From().Format("2006-01-02"); got != "2026-09-25" {
		t.Fatalf("previous from = %s", got)
	}
	next := r.Shift(1)
	if got := next.To().Format("2006-01-02"); got != "2026-12-24" {
		t.Fatalf("next to = %s", got)
	}
	// The anchor defaults to the reference when the query value is unusable.
	if got := ParseKey("nonsense", time.UTC, day("2026-10-05")); got.Format("2006-01") != "2026-10" {
		t.Fatalf("ParseKey fallback = %s", got)
	}
}

func TestParseAndLabel(t *testing.T) {
	if Parse("") != ModeCycle {
		t.Fatal("an unset mode must default to the company cycle")
	}
	if Parse("calendar") != ModeCalendar || Parse("cycle") != ModeCycle {
		t.Fatal("mode parsing is wrong")
	}
	if got := For(ModeCycle, day("2026-10-25")).Label(); got != "25 Okt – 24 Nov 2026" {
		t.Fatalf("cycle label = %q", got)
	}
	if got := For(ModeCalendar, day("2026-10-10")).Label(); got != "1 – 31 Oktober 2026" {
		t.Fatalf("calendar label = %q", got)
	}
}

// TestRefDateRoundTrip pins the rule the links depend on: the date carried in the URL
// must resolve back to the very same range, or every navigation shifts silently.
func TestRefDateRoundTrip(t *testing.T) {
	for _, mode := range []Mode{ModeCycle, ModeCalendar} {
		for _, ref := range []string{"2026-10-01", "2026-10-25", "2026-10-24", "2026-12-31", "2026-02-28"} {
			r := For(mode, day(ref))
			again := For(mode, r.RefDate())
			if !again.From().Equal(r.From()) || !again.To().Equal(r.To()) {
				t.Fatalf("%s %s: ref date %s resolved back to %s → %s, not %s → %s", mode, ref,
					r.RefDate().Format("2006-01-02"), again.From().Format("2006-01-02"),
					again.To().Format("2006-01-02"), r.From().Format("2006-01-02"), r.To().Format("2006-01-02"))
			}
		}
	}
}

// TestModeSwitchKeepsTheWindow pins the client's report: switching between "Siklus 25–24"
// and "Bulan kalender" must express the same stretch of time, not jump backwards.
func TestModeSwitchKeepsTheWindow(t *testing.T) {
	cycle := For(ModeCycle, day("2026-10-01")) // 25 Sep – 24 Okt
	calendar := For(ModeCalendar, cycle.MidDate())
	if got := calendar.From().Format("2006-01-02"); got != "2026-10-01" {
		t.Fatalf("cycle → calendar landed on %s, want 2026-10-01", got)
	}
	if got := calendar.To().Format("2006-01-02"); got != "2026-10-31" {
		t.Fatalf("cycle → calendar ended on %s, want 2026-10-31", got)
	}

	back := For(ModeCycle, calendar.MidDate())
	if !back.From().Equal(cycle.From()) || !back.To().Equal(cycle.To()) {
		t.Fatalf("calendar → cycle returned %s → %s, want %s → %s",
			back.From().Format("2006-01-02"), back.To().Format("2006-01-02"),
			cycle.From().Format("2006-01-02"), cycle.To().Format("2006-01-02"))
	}
}

// TestParseKeyAcceptsBothForms keeps old bookmarks working: yyyy-mm and yyyy-mm-dd.
func TestParseKeyAcceptsBothForms(t *testing.T) {
	loc := time.UTC
	if got := ParseKey("2026-10-09", loc, day("2026-01-01")); got.Format("2006-01-02") != "2026-10-09" {
		t.Fatalf("full date not parsed: %s", got)
	}
	if got := ParseKey("2026-10", loc, day("2026-01-01")); got.Format("2006-01-02") != "2026-10-01" {
		t.Fatalf("month form not parsed: %s", got)
	}
	if got := ParseKey("", loc, day("2026-03-15")); got.Format("2006-01-02") != "2026-03-15" {
		t.Fatalf("fallback wrong: %s", got)
	}
}
