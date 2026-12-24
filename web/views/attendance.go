package views

import (
	"net/url"
	"time"

	"axerp/internal/modules/attendance"
	"axerp/internal/modules/hr"
	"axerp/internal/modules/settings"
	"axerp/internal/platform/pagination"
)

// AttendancePage is the self-service clock station view model.
type AttendancePage struct {
	Employee       hr.Employee
	HasEmployee    bool
	Shift          hr.Shift
	HasShift       bool
	Today          attendance.Record
	HasToday       bool
	History        []attendance.Record
	Corrections    []attendance.Correction
	SelfieRequired bool
	Geofence       settings.Geofence
	CanOffline     bool
	CanManage      bool
}

// AttendanceSummary is the recap header tally.
type AttendanceSummary struct {
	Present int
	Late    int
	Absent  int
	Leave   int
	Other   int
	Flagged int
	Total   int
}

func SummarizeAttendance(records []attendance.Record) AttendanceSummary {
	var s AttendanceSummary
	s.Total = len(records)
	for _, rec := range records {
		switch rec.Status {
		case "present":
			s.Present++
		case "late":
			s.Late++
		case "absent":
			s.Absent++
		case "leave", "sick":
			s.Leave++
		default:
			s.Other++
		}
		if len(rec.AnomalyFlags) > 0 || rec.ReviewState == "pending" {
			s.Flagged++
		}
	}
	return s
}

// AttendanceRecapPageData powers the HR recap.
type AttendanceRecapPageData struct {
	Pager       pagination.Params
	Query       url.Values
	Records     []attendance.Record
	Employees   []hr.Employee
	Departments []hr.Department
	Corrections []attendance.Correction
	Filter      attendance.RecapFilter
	Summary     AttendanceSummary
}

// AttendanceRecordPage powers the HR correction screen.
type AttendanceRecordData struct {
	Record attendance.Record
}

func clockLabel(t *time.Time) string {
	if t == nil {
		return "—"
	}
	return t.In(jakarta()).Format("15:04")
}

func dateLabel(t time.Time) string { return t.In(jakarta()).Format("02 Jan 2006") }

func dayName(t time.Time) string {
	days := map[time.Weekday]string{
		time.Sunday: "Min", time.Monday: "Sen", time.Tuesday: "Sel", time.Wednesday: "Rab",
		time.Thursday: "Kam", time.Friday: "Jum", time.Saturday: "Sab",
	}
	return days[t.In(jakarta()).Weekday()]
}

func distanceLabel(d *float64) string {
	if d == nil {
		return "—"
	}
	return itoa(int(*d)) + " m"
}

func geofenceLabel(state string) string {
	switch state {
	case "inside":
		return "Di dalam radius"
	case "outside":
		return "Di luar radius"
	case "disabled":
		return "Geofence nonaktif"
	default:
		return "—"
	}
}

func geofenceTone(state string) string {
	switch state {
	case "inside":
		return "success"
	case "outside":
		return "warning"
	default:
		return "neutral"
	}
}

// datetimeLocal renders a timestamp for a datetime-local input (Jakarta wall time).
func datetimeLocal(t *time.Time) string {
	if t == nil {
		return ""
	}
	return t.In(jakarta()).Format("2006-01-02T15:04")
}

func isoDate(t time.Time) string { return t.In(jakarta()).Format("2006-01-02") }

func correctionStatusLabel(status string) string {
	switch status {
	case "pending":
		return "Menunggu"
	case "approved":
		return "Disetujui"
	case "rejected":
		return "Ditolak"
	case "applied":
		return "Diterapkan"
	default:
		return status
	}
}

func correctionStatusTone(status string) string {
	switch status {
	case "pending":
		return "warning"
	case "approved", "applied":
		return "success"
	case "rejected":
		return "danger"
	default:
		return "neutral"
	}
}

func boolStr(v bool) string {
	if v {
		return "true"
	}
	return "false"
}

func minutesLabel(minutes int) string {
	if minutes <= 0 {
		return "—"
	}
	return itoa(minutes) + " mnt"
}

func timeNow() time.Time { return time.Now() }

func ptrIntValue(v *int) int {
	if v == nil {
		return 0
	}
	return *v
}

// recapExportURL keeps the active recap filters on the CSV link.
func recapExportURL(f attendance.RecapFilter) string {
	q := url.Values{}
	q.Set("from", isoDate(f.From))
	q.Set("to", isoDate(f.To))
	if f.EmployeeID > 0 {
		q.Set("employee", itoa64(f.EmployeeID))
	}
	if f.DepartmentID > 0 {
		q.Set("dept", itoa64(f.DepartmentID))
	}
	if f.Status != "" {
		q.Set("status", f.Status)
	}
	return "/attendance/export.csv?" + q.Encode()
}
