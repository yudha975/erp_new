package web

import (
	"encoding/csv"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"axerp/internal/modules/hr"
	"axerp/internal/platform/pagination"
	"axerp/web/views"
)

// EmployeesList renders the employee directory (GET /employees).
func (a *App) EmployeesList(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	filter := hr.EmployeeFilter{
		Search:       strings.TrimSpace(r.URL.Query().Get("q")),
		DepartmentID: parseInt64(r.URL.Query().Get("dept")),
		Status:       r.URL.Query().Get("status"),
		Type:         r.URL.Query().Get("type"),
	}

	page, perPage := pagination.Request(r.URL.Query())
	total, err := a.HR.CountEmployees(r.Context(), principal.TenantID, filter)
	if err != nil {
		slog.Error("hr: count employees", "err", err)
	}
	pager := pagination.New(page, perPage, total)
	filter.Limit, filter.Offset = pager.Limit(), pager.Offset()

	employees, err := a.HR.ListEmployees(r.Context(), principal.TenantID, filter)
	if err != nil {
		slog.Error("employees: list", "err", err)
		a.renderError(w, r, http.StatusInternalServerError, "Terjadi kesalahan", "Gagal memuat daftar karyawan.")
		return
	}
	departments, err := a.HR.ListDepartments(r.Context(), principal.TenantID)
	if err != nil {
		slog.Error("employees: departments", "err", err)
		a.renderError(w, r, http.StatusInternalServerError, "Terjadi kesalahan", "Gagal memuat departemen.")
		return
	}

	a.render(w, r, http.StatusOK, views.EmployeesPage(
		a.page(r, "Karyawan", "/employees"), employees, departments, filter,
		principal.Permissions.Has("hr.employee.manage"), pager, r.URL.Query()))
}

// EmployeesExport streams the filtered list as CSV (GET /employees/export.csv).
func (a *App) EmployeesExport(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	filter := hr.EmployeeFilter{
		Search:       strings.TrimSpace(r.URL.Query().Get("q")),
		DepartmentID: parseInt64(r.URL.Query().Get("dept")),
		Status:       r.URL.Query().Get("status"),
		Type:         r.URL.Query().Get("type"),
	}

	employees, err := a.HR.ListEmployees(r.Context(), principal.TenantID, filter)
	if err != nil {
		slog.Error("employees: export", "err", err)
		a.renderError(w, r, http.StatusInternalServerError, "Terjadi kesalahan", "Gagal mengekspor data.")
		return
	}

	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="karyawan-%s.csv"`, time.Now().Format("20060102")))

	cw := csv.NewWriter(w)
	_ = cw.Write([]string{"No. Karyawan", "Nama", "Panggilan", "Email", "Telepon", "Jabatan", "Departemen", "Tipe", "Shift", "Bergabung", "Gaji Pokok", "Status"})
	for _, e := range employees {
		_ = cw.Write([]string{
			e.EmployeeNo, e.Name, e.Nickname, e.Email, e.Phone, e.PositionName, e.DepartmentName,
			hr.EmployeeTypeLabel(e.Type), e.ShiftName, e.JoinDate.Format("2006-01-02"),
			strconv.FormatInt(e.BaseSalary, 10), hr.StatusLabel(e.Status),
		})
	}
	cw.Flush()
}

// EmployeeNew renders the create form (GET /employees/new).
func (a *App) EmployeeNew(w http.ResponseWriter, r *http.Request) {
	a.renderEmployeeForm(w, r, nil)
}

// EmployeeCreate stores a new employee (POST /employees).
func (a *App) EmployeeCreate(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	if err := r.ParseForm(); err != nil {
		a.renderError(w, r, http.StatusBadRequest, "Permintaan tidak valid", "Formulir tidak dapat dibaca.")
		return
	}

	input, msg := employeeInputFromForm(r)
	if msg != "" {
		a.flash(r, "danger", msg)
		http.Redirect(w, r, "/employees/new", http.StatusSeeOther)
		return
	}

	id, err := a.HR.CreateEmployee(r.Context(), principal.TenantID, a.hrActor(r), input)
	if err != nil {
		a.flash(r, "danger", employeeSaveMessage(err))
		http.Redirect(w, r, "/employees/new", http.StatusSeeOther)
		return
	}
	a.flash(r, "success", "Karyawan "+input.Name+" disimpan.")
	http.Redirect(w, r, "/employees/"+strconv.FormatInt(id, 10), http.StatusSeeOther)
}

// EmployeeDetail renders one employee with edit form, shift assignment and history
// (GET /employees/{id}).
func (a *App) EmployeeDetail(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	id := parseInt64(chi.URLParam(r, "id"))
	if id == 0 {
		a.renderError(w, r, http.StatusNotFound, "Tidak ditemukan", "Karyawan tidak ditemukan.")
		return
	}

	employee, err := a.HR.GetEmployee(r.Context(), principal.TenantID, id)
	if err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, hr.ErrNotFound) {
			status = http.StatusNotFound
		}
		a.renderError(w, r, status, "Tidak ditemukan", "Karyawan tidak ditemukan.")
		return
	}

	history, err := a.HR.ShiftHistory(r.Context(), principal.TenantID, id)
	if err != nil {
		slog.Error("employee: shift history", "err", err)
	}
	a.renderEmployeeFormWith(w, r, &employee, history)
}

// EmployeeUpdate saves changes to an employee (POST /employees/{id}).
func (a *App) EmployeeUpdate(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	id := parseInt64(chi.URLParam(r, "id"))
	if err := r.ParseForm(); err != nil || id == 0 {
		a.renderError(w, r, http.StatusBadRequest, "Permintaan tidak valid", "Formulir tidak dapat dibaca.")
		return
	}

	target := "/employees/" + strconv.FormatInt(id, 10)
	input, msg := employeeInputFromForm(r)
	if msg != "" {
		a.flash(r, "danger", msg)
		http.Redirect(w, r, target, http.StatusSeeOther)
		return
	}

	if err := a.HR.UpdateEmployee(r.Context(), principal.TenantID, id, a.hrActor(r), input); err != nil {
		a.flash(r, "danger", employeeSaveMessage(err))
	} else {
		a.flash(r, "success", "Perubahan data karyawan disimpan.")
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

// EmployeeShiftSave assigns (or ends) a shift (POST /employees/{id}/shift).
func (a *App) EmployeeShiftSave(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	id := parseInt64(chi.URLParam(r, "id"))
	if err := r.ParseForm(); err != nil || id == 0 {
		a.renderError(w, r, http.StatusBadRequest, "Permintaan tidak valid", "Formulir tidak dapat dibaca.")
		return
	}

	target := "/employees/" + strconv.FormatInt(id, 10)
	shiftID := parseInt64(r.FormValue("shift_id"))
	effectiveFrom := strings.TrimSpace(r.FormValue("effective_from"))
	if effectiveFrom == "" {
		effectiveFrom = time.Now().Format("2006-01-02")
	}
	if _, err := time.Parse("2006-01-02", effectiveFrom); err != nil {
		a.flash(r, "danger", "Tanggal berlaku tidak valid.")
		http.Redirect(w, r, target, http.StatusSeeOther)
		return
	}

	if err := a.HR.SetEmployeeShift(r.Context(), principal.TenantID, id, shiftID, effectiveFrom, a.hrActor(r)); err != nil {
		slog.Error("employee: set shift", "err", err)
		a.flash(r, "danger", "Gagal menyimpan penugasan shift.")
	} else if shiftID == 0 {
		a.flash(r, "success", "Penugasan shift dihentikan.")
	} else {
		a.flash(r, "success", "Shift karyawan diperbarui.")
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

// EmployeeArchive soft-deletes an employee (POST /employees/{id}/archive).
func (a *App) EmployeeArchive(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	id := parseInt64(chi.URLParam(r, "id"))
	if id == 0 {
		a.renderError(w, r, http.StatusBadRequest, "Permintaan tidak valid", "Karyawan tidak ditemukan.")
		return
	}

	if err := a.HR.ArchiveEmployee(r.Context(), principal.TenantID, id, a.hrActor(r)); err != nil {
		slog.Error("employee: archive", "err", err)
		a.flash(r, "danger", "Gagal mengarsipkan karyawan.")
		http.Redirect(w, r, "/employees/"+strconv.FormatInt(id, 10), http.StatusSeeOther)
		return
	}
	a.flash(r, "success", "Karyawan diarsipkan. Riwayat tetap tersimpan untuk payroll.")
	http.Redirect(w, r, "/employees", http.StatusSeeOther)
}

// HRMaster renders departments, positions and shifts (GET /hr/master).
func (a *App) HRMaster(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	departments, err := a.HR.ListDepartments(r.Context(), principal.TenantID)
	if err != nil {
		slog.Error("hr master: departments", "err", err)
		a.renderError(w, r, http.StatusInternalServerError, "Terjadi kesalahan", "Gagal memuat departemen.")
		return
	}
	positions, err := a.HR.ListPositions(r.Context(), principal.TenantID)
	if err != nil {
		slog.Error("hr master: positions", "err", err)
		a.renderError(w, r, http.StatusInternalServerError, "Terjadi kesalahan", "Gagal memuat jabatan.")
		return
	}
	shifts, err := a.HR.ListShifts(r.Context(), principal.TenantID)
	if err != nil {
		slog.Error("hr master: shifts", "err", err)
		a.renderError(w, r, http.StatusInternalServerError, "Terjadi kesalahan", "Gagal memuat shift.")
		return
	}
	a.render(w, r, http.StatusOK, views.HRMasterPage(
		a.page(r, "Data Master HR", "/employees"), departments, positions, shifts))
}

// DepartmentSave creates or updates a department (POST /hr/departments).
func (a *App) DepartmentSave(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	if err := r.ParseForm(); err != nil {
		a.renderError(w, r, http.StatusBadRequest, "Permintaan tidak valid", "Formulir tidak dapat dibaca.")
		return
	}
	id := parseInt64(r.FormValue("id"))
	name := strings.TrimSpace(r.FormValue("name"))
	if name == "" {
		a.flash(r, "danger", "Nama departemen wajib diisi.")
		http.Redirect(w, r, "/hr/master", http.StatusSeeOther)
		return
	}
	if err := a.HR.SaveDepartment(r.Context(), principal.TenantID, a.hrActor(r), id, name, r.FormValue("code")); err != nil {
		a.flash(r, "danger", masterSaveMessage(err, "departemen"))
	} else {
		a.flash(r, "success", "Departemen disimpan.")
	}
	http.Redirect(w, r, "/hr/master", http.StatusSeeOther)
}

// DepartmentDelete removes a department (POST /hr/departments/{id}/delete).
func (a *App) DepartmentDelete(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	id := parseInt64(chi.URLParam(r, "id"))
	if err := a.HR.DeleteDepartment(r.Context(), principal.TenantID, id, a.hrActor(r)); err != nil {
		a.flash(r, "danger", masterDeleteMessage(err, "departemen"))
	} else {
		a.flash(r, "success", "Departemen dihapus.")
	}
	http.Redirect(w, r, "/hr/master", http.StatusSeeOther)
}

// PositionSave creates or updates a position (POST /hr/positions).
func (a *App) PositionSave(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	if err := r.ParseForm(); err != nil {
		a.renderError(w, r, http.StatusBadRequest, "Permintaan tidak valid", "Formulir tidak dapat dibaca.")
		return
	}
	id := parseInt64(r.FormValue("id"))
	name := strings.TrimSpace(r.FormValue("name"))
	if name == "" {
		a.flash(r, "danger", "Nama jabatan wajib diisi.")
		http.Redirect(w, r, "/hr/master", http.StatusSeeOther)
		return
	}
	var departmentID *int64
	if deptID := parseInt64(r.FormValue("department_id")); deptID > 0 {
		departmentID = &deptID
	}
	if err := a.HR.SavePosition(r.Context(), principal.TenantID, a.hrActor(r), id, name, departmentID); err != nil {
		a.flash(r, "danger", masterSaveMessage(err, "jabatan"))
	} else {
		a.flash(r, "success", "Jabatan disimpan.")
	}
	http.Redirect(w, r, "/hr/master", http.StatusSeeOther)
}

// PositionDelete removes a position (POST /hr/positions/{id}/delete).
func (a *App) PositionDelete(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	id := parseInt64(chi.URLParam(r, "id"))
	if err := a.HR.DeletePosition(r.Context(), principal.TenantID, id, a.hrActor(r)); err != nil {
		a.flash(r, "danger", masterDeleteMessage(err, "jabatan"))
	} else {
		a.flash(r, "success", "Jabatan dihapus.")
	}
	http.Redirect(w, r, "/hr/master", http.StatusSeeOther)
}

// ShiftSave creates or updates a shift (POST /hr/shifts).
func (a *App) ShiftSave(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	if err := r.ParseForm(); err != nil {
		a.renderError(w, r, http.StatusBadRequest, "Permintaan tidak valid", "Formulir tidak dapat dibaca.")
		return
	}

	name := strings.TrimSpace(r.FormValue("name"))
	start := strings.TrimSpace(r.FormValue("start_time"))
	end := strings.TrimSpace(r.FormValue("end_time"))
	if name == "" || !validClock(start) || !validClock(end) {
		a.flash(r, "danger", "Nama, jam mulai, dan jam selesai wajib diisi (format HH:MM).")
		http.Redirect(w, r, "/hr/master", http.StatusSeeOther)
		return
	}

	workDays := r.Form["work_days"]
	if len(workDays) == 0 {
		workDays = []string{"1", "2", "3", "4", "5"}
	}

	shift := hr.Shift{
		ID:           parseInt64(r.FormValue("id")),
		Name:         name,
		StartTime:    start,
		EndTime:      end,
		GraceMinutes: int(parseInt64(r.FormValue("grace_minutes"))),
		WorkDays:     strings.Join(workDays, ","),
		Active:       r.FormValue("active") != "",
	}
	if err := a.HR.SaveShift(r.Context(), principal.TenantID, a.hrActor(r), shift); err != nil {
		a.flash(r, "danger", masterSaveMessage(err, "shift"))
	} else {
		a.flash(r, "success", "Shift disimpan.")
	}
	http.Redirect(w, r, "/hr/master", http.StatusSeeOther)
}

// ShiftDelete removes a shift (POST /hr/shifts/{id}/delete).
func (a *App) ShiftDelete(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	id := parseInt64(chi.URLParam(r, "id"))
	if err := a.HR.DeleteShift(r.Context(), principal.TenantID, id, a.hrActor(r)); err != nil {
		a.flash(r, "danger", masterDeleteMessage(err, "shift"))
	} else {
		a.flash(r, "success", "Shift dihapus.")
	}
	http.Redirect(w, r, "/hr/master", http.StatusSeeOther)
}

// ---------------------------------------------------------------- helpers

func (a *App) renderEmployeeForm(w http.ResponseWriter, r *http.Request, employee *hr.Employee) {
	a.renderEmployeeFormWith(w, r, employee, nil)
}

func (a *App) renderEmployeeFormWith(w http.ResponseWriter, r *http.Request, employee *hr.Employee, history []hr.ShiftAssignment) {
	principal := a.principal(r)

	departments, err := a.HR.ListDepartments(r.Context(), principal.TenantID)
	if err != nil {
		slog.Error("employee form: departments", "err", err)
		a.renderError(w, r, http.StatusInternalServerError, "Terjadi kesalahan", "Gagal memuat departemen.")
		return
	}
	positions, err := a.HR.ListPositions(r.Context(), principal.TenantID)
	if err != nil {
		slog.Error("employee form: positions", "err", err)
		a.renderError(w, r, http.StatusInternalServerError, "Terjadi kesalahan", "Gagal memuat jabatan.")
		return
	}
	shifts, err := a.HR.ListShifts(r.Context(), principal.TenantID)
	if err != nil {
		slog.Error("employee form: shifts", "err", err)
		a.renderError(w, r, http.StatusInternalServerError, "Terjadi kesalahan", "Gagal memuat shift.")
		return
	}
	users, err := a.Identity.ListUsers(r.Context(), principal.TenantID, "", 0, 0)
	if err != nil {
		slog.Error("employee form: users", "err", err)
		a.renderError(w, r, http.StatusInternalServerError, "Terjadi kesalahan", "Gagal memuat pengguna.")
		return
	}

	title := "Karyawan Baru"
	active := "/employees/new"
	if employee != nil {
		title = employee.Name
		active = "/employees"
	}

	a.render(w, r, http.StatusOK, views.EmployeeFormPage(
		a.page(r, title, active), employee, departments, positions, shifts, users, history))
}

func employeeInputFromForm(r *http.Request) (hr.EmployeeInput, string) {
	name := strings.TrimSpace(r.FormValue("name"))
	joinDate := strings.TrimSpace(r.FormValue("join_date"))
	employeeType := normalizeChoice(r.FormValue("type"), []string{"permanent", "contract", "freelance", "intern"}, "permanent")
	status := normalizeChoice(r.FormValue("status"), []string{"active", "inactive", "resigned"}, "active")

	switch {
	case name == "":
		return hr.EmployeeInput{}, "Nama karyawan wajib diisi."
	case !validDate(joinDate):
		return hr.EmployeeInput{}, "Tanggal bergabung tidak valid."
	}
	if end := strings.TrimSpace(r.FormValue("end_date")); end != "" && !validDate(end) {
		return hr.EmployeeInput{}, "Tanggal berakhir tidak valid."
	}

	input := hr.EmployeeInput{
		Name:        name,
		Nickname:    strings.TrimSpace(r.FormValue("nickname")),
		Email:       strings.TrimSpace(r.FormValue("email")),
		Phone:       strings.TrimSpace(r.FormValue("phone")),
		Type:        employeeType,
		JoinDate:    joinDate,
		EndDate:     strings.TrimSpace(r.FormValue("end_date")),
		BaseSalary:  parseInt64(r.FormValue("base_salary")),
		BankAccount: strings.TrimSpace(r.FormValue("bank_account")),
		NPWP:        strings.TrimSpace(r.FormValue("npwp")),
		Status:      status,
		Notes:       strings.TrimSpace(r.FormValue("notes")),
	}
	if v := parseInt64(r.FormValue("user_id")); v > 0 {
		input.UserID = &v
	}
	if v := parseInt64(r.FormValue("position_id")); v > 0 {
		input.PositionID = &v
	}
	if v := parseInt64(r.FormValue("department_id")); v > 0 {
		input.DepartmentID = &v
	}
	return input, ""
}

func (a *App) hrActor(r *http.Request) hr.ActorInfo {
	info := a.actor(r)
	return hr.ActorInfo{ID: info.ID, Name: info.Name, IP: info.IP, UserAgent: info.UserAgent}
}

func employeeSaveMessage(err error) string {
	switch {
	case errors.Is(err, hr.ErrConflict):
		return "Data bentrok: nomor karyawan atau akun pengguna sudah terpakai karyawan lain."
	case errors.Is(err, hr.ErrNotFound):
		return "Karyawan tidak ditemukan."
	default:
		slog.Error("employee save", "err", err)
		return "Gagal menyimpan data karyawan."
	}
}

func masterSaveMessage(err error, what string) string {
	if errors.Is(err, hr.ErrConflict) {
		return "Nama " + what + " sudah dipakai."
	}
	slog.Error("hr master save", "what", what, "err", err)
	return "Gagal menyimpan " + what + "."
}

func masterDeleteMessage(err error, what string) string {
	switch {
	case errors.Is(err, hr.ErrInUse):
		return "Tidak bisa dihapus: " + what + " masih dipakai. " + err.Error()
	case errors.Is(err, hr.ErrNotFound):
		return what + " tidak ditemukan."
	default:
		slog.Error("hr master delete", "what", what, "err", err)
		return "Gagal menghapus " + what + "."
	}
}

func validDate(s string) bool {
	_, err := time.Parse("2006-01-02", s)
	return err == nil
}

// validClock accepts HH:MM (24h).
func validClock(s string) bool {
	if len(s) != 5 || s[2] != ':' {
		return false
	}
	hour := parseInt64(s[:2])
	minute := parseInt64(s[3:])
	return hour >= 0 && hour <= 23 && minute >= 0 && minute <= 59
}
