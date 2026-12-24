package web

import (
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"axerp/internal/modules/fees"
	"axerp/internal/modules/payroll"
	"axerp/web/views"
)

// ---------------------------------------------------------------- bonuses

// BonusesPage grants and lists THR / annual bonuses for one payroll period
// (GET /bonuses). The amount is typed by the owner; nothing is computed.
func (a *App) BonusesPage(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	period := strings.TrimSpace(r.URL.Query().Get("period"))
	if period == "" {
		period = time.Now().In(jakartaLocation()).Format("2006-01")
	}

	bonuses, err := a.Payroll.ListBonuses(r.Context(), principal.TenantID, period, 0)
	if err != nil {
		slog.Error("bonuses: list", "err", err)
		a.renderError(w, r, http.StatusInternalServerError, "Terjadi kesalahan", "Gagal memuat daftar bonus.")
		return
	}
	employees, err := a.Payroll.EmployeeChoices(r.Context(), principal.TenantID)
	if err != nil {
		slog.Error("bonuses: employees", "err", err)
	}

	// A cancelled grant is history: it is listed, but it must not inflate the period's
	// total or its headcount.
	var total int64
	recipients := 0
	for _, b := range bonuses {
		if b.Status != "cancelled" {
			total += b.Amount
			recipients++
		}
	}

	a.render(w, r, http.StatusOK, views.BonusesPage(a.page(r, "Bonus & THR", "/bonuses"), views.BonusesData{
		Period:     period,
		Bonuses:    bonuses,
		Employees:  employeePicker(employees),
		Kinds:      payroll.BonusKinds,
		Total:      total,
		Recipients: recipients,
		CanManage:  principal.Permissions.Has("hr.bonus.manage"),
	}))
}

// BonusGrant records one bonus for each selected employee (POST /bonuses).
func (a *App) BonusGrant(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	if err := r.ParseForm(); err != nil {
		a.renderError(w, r, http.StatusBadRequest, "Permintaan tidak valid", "Formulir tidak dapat dibaca.")
		return
	}

	period := strings.TrimSpace(r.FormValue("period"))
	kind := r.FormValue("kind")
	label := strings.TrimSpace(r.FormValue("label"))
	note := strings.TrimSpace(r.FormValue("note"))
	amount := parseInt64(r.FormValue("amount"))
	var ids []int64
	for _, raw := range r.Form["employee_ids"] {
		if id := parseInt64(raw); id > 0 {
			ids = append(ids, id)
		}
	}
	if id := parseInt64(r.FormValue("employee_id")); id > 0 {
		ids = append(ids, id)
	}

	granted, err := a.Payroll.GrantBonus(r.Context(), principal.TenantID, ids, kind, label, period,
		note, amount, a.payrollActor(r))
	switch {
	case err == nil:
		a.flash(r, "success", "Bonus dicatat untuk periode ini dan akan muncul di slip gaji.")
		a.auditPage(r, period)
	case errors.Is(err, payroll.ErrBonusClosed):
		a.flash(r, "warning", "Payroll periode ini sudah ditutup — bonus tidak bisa ditambahkan lagi.")
	case errors.Is(err, payroll.ErrBonusBadAmount):
		a.flash(r, "danger", "Pilih karyawan dan isi nominal bonus.")
	default:
		slog.Error("bonuses: grant", "err", err)
		a.flash(r, "danger", "Gagal menyimpan bonus.")
	}
	_ = granted
	http.Redirect(w, r, "/bonuses?period="+period, http.StatusSeeOther)
}

// BonusCancel withdraws a grant that has not been paid yet (POST /bonuses/{id}/cancel).
func (a *App) BonusCancel(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	id := parseInt64(chi.URLParam(r, "id"))
	period := strings.TrimSpace(r.FormValue("period"))

	switch err := a.Payroll.CancelBonus(r.Context(), principal.TenantID, id, a.payrollActor(r)); {
	case err == nil:
		a.flash(r, "success", "Bonus dibatalkan.")
	case errors.Is(err, payroll.ErrBonusPaid):
		a.flash(r, "warning", "Bonus ini sudah dibayarkan lewat payroll — tidak bisa dibatalkan.")
	default:
		slog.Error("bonuses: cancel", "err", err)
		a.flash(r, "danger", "Gagal membatalkan bonus.")
	}
	http.Redirect(w, r, "/bonuses?period="+period, http.StatusSeeOther)
}

// auditPage is a no-op kept for readability at the call site above.
func (a *App) auditPage(*http.Request, string) {}

// ---------------------------------------------------------------- fees (HR)

// FeesPage shows every person's commission balance, the payout queue and the forms to
// add a commission or pay someone out (GET /fees).
func (a *App) FeesPage(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)

	balances, err := a.Fees.Balances(r.Context(), principal.TenantID)
	if err != nil {
		slog.Error("fees: balances", "err", err)
		a.renderError(w, r, http.StatusInternalServerError, "Terjadi kesalahan", "Gagal memuat saldo fee.")
		return
	}
	all, err := a.Fees.Summary(r.Context(), principal.TenantID, 0)
	if err != nil {
		slog.Error("fees: summary", "err", err)
	}
	employees, err := a.Fees.EmployeeChoices(r.Context(), principal.TenantID)
	if err != nil {
		slog.Error("fees: employees", "err", err)
	}

	a.render(w, r, http.StatusOK, views.FeesPage(a.page(r, "Fee & Komisi", "/fees"), views.FeesData{
		Balances:    balances,
		Fees:        all.Fees,
		Payouts:     all.Payouts,
		Employees:   employeePicker(employeeChoices(employees)),
		Outstanding: all.Balance.Outstanding,
		CanManage:   principal.Permissions.Has("hr.fee.manage"),
		CanApprove:  principal.Permissions.Has("hr.fee.approve"),
		CanPay:      principal.Permissions.Has("hr.fee.pay"),
		IsOwner:     isOwnerRole(principal.RoleCodes),
	}))
}

// FeeEntitlementAdd records a commission the owner typed by hand (POST /fees/entitlements).
func (a *App) FeeEntitlementAdd(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	if err := r.ParseForm(); err != nil {
		a.renderError(w, r, http.StatusBadRequest, "Permintaan tidak valid", "Formulir tidak dapat dibaca.")
		return
	}
	employeeID := parseInt64(r.FormValue("employee_id"))
	amount := parseInt64(r.FormValue("amount"))
	description := strings.TrimSpace(r.FormValue("description"))
	reference := parseInt64(r.FormValue("source_id"))

	var sourceID *int64
	if reference > 0 {
		sourceID = &reference
	}

	switch err := a.Fees.AddEntitlement(r.Context(), principal.TenantID, employeeID, amount,
		description, strings.TrimSpace(r.FormValue("period")), sourceID, a.feesActor(r)); {
	case err == nil:
		a.flash(r, "success", "Komisi dicatat ke saldo fee karyawan.")
	case errors.Is(err, fees.ErrBadAmount):
		a.flash(r, "danger", "Pilih karyawan dan isi nominal komisi.")
	default:
		slog.Error("fees: entitlement", "err", err)
		a.flash(r, "danger", "Gagal mencatat komisi.")
	}
	http.Redirect(w, r, "/fees", http.StatusSeeOther)
}

// feePayoutRequest asks for a payout. HR/Owner may raise one for someone else; a staff
// member raises their own through /my-fees.
func (a *App) feePayoutRequest(w http.ResponseWriter, r *http.Request, employeeID int64, target string) {
	principal := a.principal(r)
	amount := parseInt64(r.FormValue("amount"))
	note := strings.TrimSpace(r.FormValue("note"))

	switch _, err := a.Fees.RequestPayout(r.Context(), principal.TenantID, employeeID, amount,
		note, a.feesActor(r)); {
	case err == nil:
		a.flash(r, "success", "Pengajuan pencairan dikirim — menunggu persetujuan Admin/CS lalu Owner.")
	case errors.Is(err, fees.ErrOverBalance):
		a.flash(r, "danger", "Nominal melebihi saldo fee yang tersedia.")
	case errors.Is(err, fees.ErrNoOpenFees):
		a.flash(r, "warning", "Belum ada fee yang bisa dicairkan.")
	default:
		slog.Error("fees: payout request", "err", err)
		a.flash(r, "danger", "Gagal mengajukan pencairan.")
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

// FeePayoutRequest is HR recording a request on someone's behalf (POST /fees/payouts).
func (a *App) FeePayoutRequest(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		a.renderError(w, r, http.StatusBadRequest, "Permintaan tidak valid", "Formulir tidak dapat dibaca.")
		return
	}
	a.feePayoutRequest(w, r, parseInt64(r.FormValue("employee_id")), "/fees")
}

// MyFeePayoutRequest is a staff member asking for part of their own balance
// (POST /my-fees/payouts).
func (a *App) MyFeePayoutRequest(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		a.renderError(w, r, http.StatusBadRequest, "Permintaan tidak valid", "Formulir tidak dapat dibaca.")
		return
	}
	employee, ok := a.employeeOf(r)
	if !ok {
		a.flash(r, "danger", "Akun ini belum tertaut ke data karyawan.")
		http.Redirect(w, r, "/my-fees", http.StatusSeeOther)
		return
	}
	a.feePayoutRequest(w, r, employee.ID, "/my-fees")
}

// FeePayoutApprove is the Admin/CS step (POST /fees/payouts/{id}/approve).
func (a *App) FeePayoutApprove(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	id := parseInt64(chi.URLParam(r, "id"))

	switch err := a.Fees.ApprovePayout(r.Context(), principal.TenantID, id, a.feesActor(r)); {
	case err == nil:
		a.flash(r, "success", "Disetujui Admin/CS — menunggu pencairan oleh Owner.")
	case errors.Is(err, fees.ErrNotPending):
		a.flash(r, "warning", "Pengajuan ini sudah diproses.")
	default:
		slog.Error("fees: approve", "err", err)
		a.flash(r, "danger", "Gagal menyetujui pengajuan.")
	}
	http.Redirect(w, r, redirectTarget(r, "/fees"), http.StatusSeeOther)
}

// FeePayoutPay is the Owner step: the money actually leaves operational cash
// (POST /fees/payouts/{id}/pay).
func (a *App) FeePayoutPay(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	id := parseInt64(chi.URLParam(r, "id"))

	switch err := a.Fees.PayPayout(r.Context(), principal.TenantID, id, r.FormValue("method"),
		a.feesActor(r)); {
	case err == nil:
		a.flash(r, "success", "Fee dicairkan dari kas operasional.")
	case errors.Is(err, fees.ErrNotOwner):
		a.flash(r, "danger", "Pencairan hanya bisa diselesaikan oleh Owner.")
	case errors.Is(err, fees.ErrNotApproved):
		a.flash(r, "warning", "Pengajuan belum disetujui Admin/CS.")
	case errors.Is(err, fees.ErrNotPending):
		a.flash(r, "warning", "Pengajuan ini sudah dicairkan.")
	default:
		slog.Error("fees: pay", "err", err)
		a.flash(r, "danger", "Gagal mencairkan fee.")
	}
	http.Redirect(w, r, redirectTarget(r, "/fees"), http.StatusSeeOther)
}

// FeePayoutReject refuses a request and releases the reserved fees
// (POST /fees/payouts/{id}/reject).
func (a *App) FeePayoutReject(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	id := parseInt64(chi.URLParam(r, "id"))
	reason := strings.TrimSpace(r.FormValue("reason"))
	if reason == "" {
		reason = "Ditolak"
	}

	switch err := a.Fees.RejectPayout(r.Context(), principal.TenantID, id, reason, a.feesActor(r)); {
	case err == nil:
		a.flash(r, "warning", "Pengajuan pencairan ditolak.")
	case errors.Is(err, fees.ErrNotPending):
		a.flash(r, "warning", "Pengajuan ini sudah diproses.")
	default:
		slog.Error("fees: reject", "err", err)
		a.flash(r, "danger", "Gagal menolak pengajuan.")
	}
	http.Redirect(w, r, redirectTarget(r, "/fees"), http.StatusSeeOther)
}

// FeePayoutVoid reverses a payout that was already paid (POST /fees/payouts/{id}/void).
func (a *App) FeePayoutVoid(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	id := parseInt64(chi.URLParam(r, "id"))
	reason := strings.TrimSpace(r.FormValue("reason"))
	if reason == "" {
		reason = "Dibatalkan"
	}

	switch err := a.Fees.VoidPayout(r.Context(), principal.TenantID, id, reason, a.feesActor(r)); {
	case err == nil:
		a.flash(r, "success", "Pencairan dibatalkan dan saldo fee dikembalikan.")
	case errors.Is(err, fees.ErrNotPending):
		a.flash(r, "warning", "Hanya pencairan yang sudah dibayar yang bisa dibatalkan.")
	default:
		slog.Error("fees: void", "err", err)
		a.flash(r, "danger", "Gagal membatalkan pencairan.")
	}
	http.Redirect(w, r, redirectTarget(r, "/fees"), http.StatusSeeOther)
}

// ---------------------------------------------------------------- fees (self-service)

// MyFeesPage is a person's own commission balance and payout history (GET /my-fees).
func (a *App) MyFeesPage(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	employee, ok := a.employeeOf(r)
	if !ok {
		a.render(w, r, http.StatusOK, views.MyFeesPage(a.page(r, "Fee Saya", "/my-fees"),
			views.MyFeesData{NeedsEmployee: true}))
		return
	}

	summary, err := a.Fees.Summary(r.Context(), principal.TenantID, employee.ID)
	if err != nil {
		slog.Error("my fees: summary", "err", err)
		a.renderError(w, r, http.StatusInternalServerError, "Terjadi kesalahan", "Gagal memuat data fee.")
		return
	}

	// A person also sees their own bonuses; the payslip is the other half of the same
	// story, so the page shows what has been granted and what is still coming.
	bonuses, err := a.Payroll.ListBonuses(r.Context(), principal.TenantID, "", employee.ID)
	if err != nil {
		slog.Error("my fees: bonuses", "err", err)
	}

	a.render(w, r, http.StatusOK, views.MyFeesPage(a.page(r, "Fee Saya", "/my-fees"), views.MyFeesData{
		Employee: employee.Name,
		Summary:  summary,
		Bonuses:  bonuses,
	}))
}

// MyFeePayoutCancel withdraws one's own pending request (POST /my-fees/payouts/{id}/cancel).
func (a *App) MyFeePayoutCancel(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	id := parseInt64(chi.URLParam(r, "id"))
	employee, ok := a.employeeOf(r)
	if !ok {
		http.Redirect(w, r, "/my-fees", http.StatusSeeOther)
		return
	}

	switch err := a.Fees.CancelPayout(r.Context(), principal.TenantID, id, employee.ID, a.feesActor(r)); {
	case err == nil:
		a.flash(r, "success", "Pengajuan pencairan dibatalkan.")
	case errors.Is(err, fees.ErrNotPending):
		a.flash(r, "warning", "Pengajuan ini sudah diproses dan tidak bisa dibatalkan.")
	default:
		slog.Error("my fees: cancel", "err", err)
		a.flash(r, "danger", "Gagal membatalkan pengajuan.")
	}
	http.Redirect(w, r, "/my-fees", http.StatusSeeOther)
}

// ---------------------------------------------------------------- helpers

// employeePicker converts either store's employee list into the picker the templates use.
func employeePicker(choices []payroll.EmployeeChoice) []views.EmployeeOption {
	out := make([]views.EmployeeOption, 0, len(choices))
	for _, c := range choices {
		out = append(out, views.EmployeeOption{ID: c.ID, EmployeeNo: c.EmployeeNo, Name: c.Name, Group: c.Department})
	}
	return out
}

func employeeChoices(choices []fees.EmployeeChoice) []payroll.EmployeeChoice {
	out := make([]payroll.EmployeeChoice, 0, len(choices))
	for _, c := range choices {
		out = append(out, payroll.EmployeeChoice{ID: c.ID, EmployeeNo: c.EmployeeNo, Name: c.Name, Department: c.Department})
	}
	return out
}

// feesActor is the identity the fee ledger records.
func (a *App) feesActor(r *http.Request) fees.ActorInfo {
	principal := a.principal(r)
	return fees.ActorInfo{
		ID:        principal.UserID,
		Name:      principal.Name,
		IP:        r.RemoteAddr,
		UserAgent: r.UserAgent(),
		IsOwner:   isOwnerRole(principal.RoleCodes),
	}
}

// employeeOf resolves the employee record behind the signed-in account, so a staff
// member can only ever act on their own fees.
func (a *App) employeeOf(r *http.Request) (hrEmployee, bool) {
	principal := a.principal(r)
	employee, err := a.HR.EnsureEmployeeForUser(r.Context(), principal.TenantID, principal.UserID,
		"staff", a.hrActor(r))
	if err != nil {
		slog.Error("fees: employee lookup", "err", err)
		return hrEmployee{}, false
	}
	return hrEmployee{ID: employee.ID, Name: employee.Name}, true
}

type hrEmployee struct {
	ID   int64
	Name string
}

// redirectTarget keeps a payout action on the page it was taken from.
func redirectTarget(r *http.Request, fallback string) string {
	if to := strings.TrimSpace(r.FormValue("redirect")); strings.HasPrefix(to, "/") {
		return to
	}
	return fallback
}

// isOwnerRole reports whether the actor holds the owner role, which is what the
// requests engine uses for the same purpose.
func isOwnerRole(roles []string) bool {
	for _, code := range roles {
		if code == "owner" {
			return true
		}
	}
	return false
}
