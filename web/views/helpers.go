package views

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/a-h/templ"

	"axerp/internal/modules/hr"
	"axerp/internal/modules/identity"
	"axerp/internal/platform/authz"
)

func itoa64(n int64) string { return strconv.FormatInt(n, 10) }

func containsID(ids []int64, id int64) bool {
	for _, v := range ids {
		if v == id {
			return true
		}
	}
	return false
}

// PermissionGroups returns the catalog grouped by module for the matrix UIs.
func PermissionGroups() []PermissionGroup {
	var groups []PermissionGroup
	index := map[string]int{}

	for _, module := range []string{"Umum", "Sistem", "HRIS", "Pelanggan & Layanan", "Operasional", "Keuangan"} {
		groups = append(groups, PermissionGroup{Module: module})
		index[module] = len(groups) - 1
	}
	for _, perm := range authz.Catalog {
		i, ok := index[perm.Module]
		if !ok {
			groups = append(groups, PermissionGroup{Module: perm.Module})
			index[perm.Module] = len(groups) - 1
			i = index[perm.Module]
		}
		groups[i].Items = append(groups[i].Items, PermissionItem{Key: perm.Key, Label: perm.Label})
	}
	return groups
}

// permState reports the per-user override state for one permission key.
func permState(u identity.User, key string) string {
	for _, k := range u.DenyKeys {
		if k == key {
			return "deny"
		}
	}
	for _, k := range u.GrantKeys {
		if k == key {
			return "grant"
		}
	}
	return "default"
}

// roleHas reports whether a role's permission set includes a key.
func roleHas(role identity.Role, key string) bool {
	for _, k := range role.PermissionKeys {
		if k == key {
			return true
		}
	}
	return false
}

func formatFloat(f float64) string { return strconv.FormatFloat(f, 'f', -1, 64) }

// attrIf renders a boolean HTML attribute only when the condition holds.
//
// templ evaluates `selected={ cond }` into `selected="false"`, and any presence
// of selected/checked/disabled counts as "on" in HTML — so the attribute has to
// be omitted entirely. Use it as a spread: <option { selectedAttr(cond)... }>.
func attrIf(cond bool, name string) templ.Attributes {
	if !cond {
		return templ.Attributes{}
	}
	return templ.Attributes{name: "true"}
}

func selectedAttr(cond bool) templ.Attributes { return attrIf(cond, "selected") }
func disabledAttr(cond bool) templ.Attributes { return attrIf(cond, "disabled") }
func checkedAttr(cond bool) templ.Attributes  { return attrIf(cond, "checked") }

// rupiah renders an IDR amount with dot separators.
func rupiah(amount int64) string {
	negative := amount < 0
	if negative {
		amount = -amount
	}
	digits := strconv.FormatInt(amount, 10)
	var out []byte
	for i, r := range digits {
		if i > 0 && (len(digits)-i)%3 == 0 {
			out = append(out, '.')
		}
		out = append(out, byte(r))
	}
	if negative {
		return "-Rp " + string(out)
	}
	return "Rp " + string(out)
}

func containsString(list []string, want string) bool {
	for _, v := range list {
		if v == want {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------- employees

func initials(name string) string {
	fields := strings.Fields(name)
	switch len(fields) {
	case 0:
		return "?"
	case 1:
		r := []rune(fields[0])
		if len(r) >= 2 {
			return strings.ToUpper(string(r[:2]))
		}
		return strings.ToUpper(fields[0])
	default:
		first := []rune(fields[0])
		last := []rune(fields[len(fields)-1])
		return strings.ToUpper(string(first[:1]) + string(last[:1]))
	}
}

func emptyDash(s string) string {
	if strings.TrimSpace(s) == "" {
		return "—"
	}
	return s
}

func typeTone(t string) string {
	switch t {
	case "permanent":
		return "success"
	case "contract":
		return "primary"
	case "freelance":
		return "warning"
	default:
		return "neutral"
	}
}

func employeesExportURL(f hr.EmployeeFilter) string {
	q := url.Values{}
	if f.Search != "" {
		q.Set("q", f.Search)
	}
	if f.DepartmentID > 0 {
		q.Set("dept", strconv.FormatInt(f.DepartmentID, 10))
	}
	if f.Status != "" {
		q.Set("status", f.Status)
	}
	if f.Type != "" {
		q.Set("type", f.Type)
	}
	if encoded := q.Encode(); encoded != "" {
		return "/employees/export.csv?" + encoded
	}
	return "/employees/export.csv"
}

func employeeTitle(e *hr.Employee) string {
	if e == nil {
		return "Karyawan Baru"
	}
	return e.Name
}

func employeeAction(e *hr.Employee) string {
	if e == nil {
		return "/employees"
	}
	return "/employees/" + itoa64(e.ID)
}

func todayISO() string { return time.Now().Format("2006-01-02") }

func dateValue(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.Format("2006-01-02")
}

func ptrDateValue(t *time.Time) string {
	if t == nil || t.IsZero() {
		return ""
	}
	return t.Format("2006-01-02")
}

func ptrIDValue(id *int64) int64 {
	if id == nil {
		return 0
	}
	return *id
}

func employeeName(e *hr.Employee) string {
	return field(e, func(v *hr.Employee) string { return v.Name })
}
func employeeNickname(e *hr.Employee) string {
	return field(e, func(v *hr.Employee) string { return v.Nickname })
}
func employeePhone(e *hr.Employee) string {
	return field(e, func(v *hr.Employee) string { return v.Phone })
}
func employeeEmail(e *hr.Employee) string {
	return field(e, func(v *hr.Employee) string { return v.Email })
}
func employeeBankAccount(e *hr.Employee) string {
	return field(e, func(v *hr.Employee) string { return v.BankAccount })
}
func employeeNPWP(e *hr.Employee) string {
	return field(e, func(v *hr.Employee) string { return v.NPWP })
}
func employeeNotes(e *hr.Employee) string {
	return field(e, func(v *hr.Employee) string { return v.Notes })
}
func employeeType(e *hr.Employee) string {
	return field(e, func(v *hr.Employee) string { return v.Type })
}
func employeeStatus(e *hr.Employee) string {
	return field(e, func(v *hr.Employee) string { return v.Status })
}
func employeeUserID(e *hr.Employee) int64 {
	return ptrIDValue(fieldPtr(e, func(v *hr.Employee) *int64 { return v.UserID }))
}
func employeePositionID(e *hr.Employee) int64 {
	return ptrIDValue(fieldPtr(e, func(v *hr.Employee) *int64 { return v.PositionID }))
}
func employeeDepartmentID(e *hr.Employee) int64 {
	return ptrIDValue(fieldPtr(e, func(v *hr.Employee) *int64 { return v.DepartmentID }))
}
func employeeShiftID(e *hr.Employee) int64 {
	return ptrIDValue(fieldPtr(e, func(v *hr.Employee) *int64 { return v.ShiftID }))
}
func employeeJoinDate(e *hr.Employee) string {
	return fieldDate(e, func(v *hr.Employee) time.Time { return v.JoinDate })
}
func employeeEndDate(e *hr.Employee) string {
	return fieldPtrDate(e, func(v *hr.Employee) *time.Time { return v.EndDate })
}
func employeeSalary(e *hr.Employee) string {
	if e == nil || e.BaseSalary == 0 {
		return ""
	}
	return strconv.FormatInt(e.BaseSalary, 10)
}

func field(e *hr.Employee, get func(*hr.Employee) string) string {
	if e == nil {
		return ""
	}
	return get(e)
}

func fieldPtr(e *hr.Employee, get func(*hr.Employee) *int64) *int64 {
	if e == nil {
		return nil
	}
	return get(e)
}

func fieldDate(e *hr.Employee, get func(*hr.Employee) time.Time) string {
	if e == nil {
		return ""
	}
	return dateValue(get(e))
}

func fieldPtrDate(e *hr.Employee, get func(*hr.Employee) *time.Time) string {
	if e == nil {
		return ""
	}
	return ptrDateValue(get(e))
}

// ---------------------------------------------------------------- dashboard wording

var indonesianDays = map[time.Weekday]string{
	time.Sunday: "Minggu", time.Monday: "Senin", time.Tuesday: "Selasa", time.Wednesday: "Rabu",
	time.Thursday: "Kamis", time.Friday: "Jumat", time.Saturday: "Sabtu",
}

var indonesianMonths = map[time.Month]string{
	time.January: "Januari", time.February: "Februari", time.March: "Maret", time.April: "April",
	time.May: "Mei", time.June: "Juni", time.July: "Juli", time.August: "Agustus",
	time.September: "September", time.October: "Oktober", time.November: "November", time.December: "Desember",
}

// todayLong is the dashboard's date line, spelled out in Indonesian.
func todayLong() string {
	now := time.Now().In(jakarta())
	return fmt.Sprintf("%s, %d %s %d", indonesianDays[now.Weekday()], now.Day(),
		indonesianMonths[now.Month()], now.Year())
}

// greeting follows the clock rather than being fixed to the morning.
func greeting() string {
	switch hour := time.Now().In(jakarta()).Hour(); {
	case hour < 11:
		return "Selamat pagi"
	case hour < 15:
		return "Selamat siang"
	case hour < 18:
		return "Selamat sore"
	default:
		return "Selamat malam"
	}
}

// currentMonthID names the month the dashboard's 30-day window ends in.
func currentMonthID() string {
	now := time.Now().In(jakarta())
	return indonesianMonths[now.Month()] + " " + fmt.Sprint(now.Year())
}

// currentMonthRangeID is the topbar's date chip: the calendar month the app is
// showing, so it stops advertising a fixed date.
func currentMonthRangeID() string {
	now := time.Now().In(jakarta())
	last := time.Date(now.Year(), now.Month()+1, 0, 0, 0, 0, 0, now.Location())
	return fmt.Sprintf("1 – %d %s %d", last.Day(), indonesianMonths[now.Month()], now.Year())
}

// navSectionKey slugifies a navigation group title into a stable key, so which groups a
// person collapsed survives a redeploy and does not depend on the title's punctuation.
func navSectionKey(title string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(title) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
	}
	return strings.Trim(b.String(), "-")
}

// navSectionData is the x-data expression for one navigation group.
func navSectionData(title string) string {
	return "navSection('" + navSectionKey(title) + "')"
}
