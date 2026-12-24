// Package period resolves the financial period a view is looking at.
//
// The company closes its books on the 25th: a period runs from the 25th of one month
// to the 24th of the next. Accountants occasionally need the plain calendar month
// instead (1st to the last day), usually while correcting a mistake, so both modes
// exist and every financial page resolves its range through here — one rule, so two
// pages can never disagree about what "this period" means.
package period

import (
	"fmt"
	"net/url"
	"time"
)

// CycleDay is the day of the month a period starts on.
const CycleDay = 25

type Mode string

const (
	// ModeCycle is the company's own period: the 25th to the 24th of the next month.
	ModeCycle Mode = "cycle"
	// ModeCalendar is the plain calendar month: the 1st to the last day.
	ModeCalendar Mode = "calendar"
)

// Parse reads the mode from a query string, defaulting to the company's cycle.
func Parse(raw string) Mode {
	if Mode(raw) == ModeCalendar {
		return ModeCalendar
	}
	return ModeCycle
}

func (m Mode) Label() string {
	if m == ModeCalendar {
		return "Bulan kalender (1–akhir bulan)"
	}
	return "Siklus 25–24"
}

// Range is a resolved, inclusive date range plus the anchor it belongs to.
type Range struct {
	Mode   Mode
	Anchor time.Time // first day of the month the range is named after
}

// For resolves the range that contains ref.
//
// In cycle mode, a date on or after the 25th belongs to the period starting that day;
// earlier dates belong to the period that started on the 25th of the previous month.
// So 24 Oct is still "the September period" and 25 Oct opens "the October period".
func For(mode Mode, ref time.Time) Range {
	loc := ref.Location()
	month := time.Date(ref.Year(), ref.Month(), 1, 0, 0, 0, 0, loc)
	if mode == ModeCalendar {
		return Range{Mode: mode, Anchor: month}
	}
	if ref.Day() < CycleDay {
		month = month.AddDate(0, -1, 0)
	}
	return Range{Mode: mode, Anchor: month}
}

// From is the first day of the range (inclusive).
func (r Range) From() time.Time {
	if r.Mode == ModeCalendar {
		return r.Anchor
	}
	return time.Date(r.Anchor.Year(), r.Anchor.Month(), CycleDay, 0, 0, 0, 0, r.Anchor.Location())
}

// To is the last day of the range (inclusive).
func (r Range) To() time.Time {
	if r.Mode == ModeCalendar {
		return r.Anchor.AddDate(0, 1, -1)
	}
	return r.From().AddDate(0, 1, -1)
}

// Shift moves the range by n months, keeping the mode.
func (r Range) Shift(n int) Range {
	return Range{Mode: r.Mode, Anchor: r.Anchor.AddDate(0, n, 0)}
}

// Key is the anchor as yyyy-mm, the form carried in the URL.
func (r Range) Key() string { return r.Anchor.Format("2006-01") }

// ParseKey reads the reference from a query value, falling back to ref's period.
//
// Both forms are accepted: yyyy-mm-dd (a specific day, which is what the switcher
// emits so a mode change lands on the same dates) and yyyy-mm (a month anchor).
func ParseKey(raw string, loc *time.Location, ref time.Time) time.Time {
	if parsed, err := time.ParseInLocation("2006-01-02", raw, loc); err == nil {
		return parsed
	}
	if parsed, err := time.ParseInLocation("2006-01", raw, loc); err == nil {
		return parsed
	}
	return ref
}

// RefDate is the canonical date that resolves back to this exact range: the 25th for
// the company cycle, the 1st for a calendar month. Links carry this instead of a bare
// month so a period never shifts by one when it is re-read.
func (r Range) RefDate() time.Time {
	if r.Mode == ModeCalendar {
		return r.Anchor
	}
	return r.From()
}

// MidDate is a date in the middle of the range. Switching modes uses it, so
// "25 Sep – 24 Okt" becomes "1 – 31 Oktober" — the same stretch of time expressed as a
// calendar month — instead of appearing to jump backwards.
func (r Range) MidDate() time.Time {
	from, to := r.From(), r.To()
	return from.AddDate(0, 0, int(to.Sub(from).Hours()/24)/2)
}

// Label is the human wording: "25 Sep – 24 Okt 2026" or "1 – 31 Oktober 2026".
func (r Range) Label() string {
	from, to := r.From(), r.To()
	if r.Mode == ModeCalendar {
		return fmt.Sprintf("1 – %d %s %d", to.Day(), monthName(to.Month()), to.Year())
	}
	if from.Year() == to.Year() {
		return fmt.Sprintf("%d %s – %d %s %d", from.Day(), monthShort(from.Month()), to.Day(), monthShort(to.Month()), to.Year())
	}
	return fmt.Sprintf("%d %s %d – %d %s %d", from.Day(), monthShort(from.Month()), from.Year(),
		to.Day(), monthShort(to.Month()), to.Year())
}

// Query renders the period selection as URL parameters.
func (r Range) Query() url.Values {
	values := url.Values{}
	values.Set("period", string(r.Mode))
	values.Set("ref", r.RefDate().Format("2006-01-02"))
	return values
}

// Describe is the wording for an empty state or a subtitle, e.g. "25 Sep – 24 Okt 2026
// (Siklus 25–24)".
func (r Range) Describe() string { return r.Label() + " · " + string(r.Mode) }

var shortNames = map[time.Month]string{
	time.January: "Jan", time.February: "Feb", time.March: "Mar", time.April: "Apr",
	time.May: "Mei", time.June: "Jun", time.July: "Jul", time.August: "Agu",
	time.September: "Sep", time.October: "Okt", time.November: "Nov", time.December: "Des",
}

var longNames = map[time.Month]string{
	time.January: "Januari", time.February: "Februari", time.March: "Maret", time.April: "April",
	time.May: "Mei", time.June: "Juni", time.July: "Juli", time.August: "Agustus",
	time.September: "September", time.October: "Oktober", time.November: "November", time.December: "Desember",
}

func monthShort(m time.Month) string { return shortNames[m] }
func monthName(m time.Month) string  { return longNames[m] }
