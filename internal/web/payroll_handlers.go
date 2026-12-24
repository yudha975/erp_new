package web

import (
	"bytes"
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
	"axerp/internal/modules/payroll"
	"axerp/internal/platform/pagination"
	"axerp/internal/platform/pdf"
	"axerp/web/views"
)

// PayrollRuns lists runs and offers the generate form (GET /payroll).
func (a *App) PayrollRuns(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	loc := jakartaLocation()

	page, perPage := pagination.Request(r.URL.Query())
	total, err := a.Payroll.CountRuns(r.Context(), principal.TenantID)
	if err != nil {
		slog.Error("payroll: count runs", "err", err)
	}
	runsPager := pagination.New(page, perPage, total)

	// No pager on this page (batch 3 dropped), so the list must not be sliced:
	// an unset limit means "no limit" in the store.
	runs, err := a.Payroll.ListRuns(r.Context(), principal.TenantID, 0, 0)
	if err != nil {
		slog.Error("payroll: list runs", "err", err)
		a.renderError(w, r, http.StatusInternalServerError, "Terjadi kesalahan", "Gagal memuat daftar payroll.")
		return
	}
	components, err := a.Payroll.ListComponents(r.Context(), principal.TenantID)
	if err != nil {
		slog.Error("payroll: components", "err", err)
	}
	cfg, err := a.Settings.Load(r.Context(), principal.TenantID)
	if err != nil {
		slog.Error("payroll: settings", "err", err)
	}

	a.render(w, r, http.StatusOK, views.PayrollRunsPage(
		a.page(r, "Payroll", "/payroll"), views.PayrollRunsData{
			Pager:         runsPager,
			Query:         r.URL.Query(),
			Runs:          runs,
			Components:    components,
			Rules:         payroll.Rules{LateFineAmount: cfg.Payroll.LateFineAmount, AbsenceDivisor: cfg.Payroll.AbsenceDivisor},
			DefaultPeriod: time.Now().In(loc).Format("2006-01"),
			CanRun:        principal.Permissions.Has("hr.payroll.run"),
			CanSettings:   principal.Permissions.Has("hr.payroll.settings"),
			PDFAvailable:  pdf.Available(),
		}))
}

// PayrollGenerate computes (or recomputes) a period (POST /payroll/runs).
func (a *App) PayrollGenerate(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	if err := r.ParseForm(); err != nil {
		a.renderError(w, r, http.StatusBadRequest, "Permintaan tidak valid", "Formulir tidak dapat dibaca.")
		return
	}

	period := strings.TrimSpace(r.FormValue("period"))
	if _, _, err := payroll.PeriodBounds(period, jakartaLocation()); err != nil {
		a.flash(r, "danger", "Periode tidak valid (format YYYY-MM).")
		http.Redirect(w, r, "/payroll", http.StatusSeeOther)
		return
	}

	cfg, err := a.Settings.Load(r.Context(), principal.TenantID)
	if err != nil {
		slog.Error("payroll: settings", "err", err)
	}

	rules := payroll.Rules{LateFineAmount: cfg.Payroll.LateFineAmount, AbsenceDivisor: cfg.Payroll.AbsenceDivisor}
	run, err := a.Payroll.GenerateRun(r.Context(), principal.TenantID, a.payrollActor(r), period, rules)
	switch {
	case err == nil:
		a.flash(r, "success", fmt.Sprintf("Payroll %s dihitung untuk %d karyawan.", period, run.EmployeeCount))
	case errors.Is(err, payroll.ErrAlreadyRun):
		a.flash(r, "warning", "Payroll periode ini sudah ditutup dan tidak dapat dihitung ulang.")
		http.Redirect(w, r, "/payroll/runs/"+period, http.StatusSeeOther)
		return
	case errors.Is(err, payroll.ErrNoEmployees):
		a.flash(r, "danger", "Tidak ada karyawan aktif pada periode tersebut.")
	default:
		slog.Error("payroll: generate", "err", err)
		a.flash(r, "danger", "Gagal menghitung payroll.")
	}
	http.Redirect(w, r, "/payroll/runs/"+period, http.StatusSeeOther)
}

// PayrollRunDetail shows one period with its items (GET /payroll/runs/{period}).
func (a *App) PayrollRunDetail(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	period := chi.URLParam(r, "period")

	run, err := a.Payroll.GetRun(r.Context(), principal.TenantID, period)
	if err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, payroll.ErrNotFound) {
			status = http.StatusNotFound
		}
		a.renderError(w, r, status, "Tidak ditemukan", "Payroll periode ini belum dihitung.")
		return
	}
	adjustments, _ := a.Payroll.ListAdjustments(r.Context(), principal.TenantID, period)
	employees, _ := a.HR.ListEmployees(r.Context(), principal.TenantID, hr.EmployeeFilter{})
	payments, err := a.Payroll.ListPayments(r.Context(), principal.TenantID, period)
	if err != nil {
		slog.Error("payroll: payments", "err", err)
	}
	cfg, _ := a.Settings.Load(r.Context(), principal.TenantID)

	a.render(w, r, http.StatusOK, views.PayrollRunPage(
		a.page(r, "Payroll "+period, "/payroll"), views.PayrollRunData{
			Run:          run,
			Adjustments:  adjustments,
			Payments:     payments,
			Employees:    employees,
			Rules:        payroll.Rules{LateFineAmount: cfg.Payroll.LateFineAmount, AbsenceDivisor: cfg.Payroll.AbsenceDivisor},
			CanRun:       principal.Permissions.Has("hr.payroll.run"),
			CanPay:       principal.Permissions.Has("fin.payroll.pay"),
			PDFAvailable: pdf.Available(),
			Today:        time.Now().In(jakartaLocation()).Format("2006-01-02"),
		}))
}

// PayrollFinalize locks a period (POST /payroll/runs/{period}/finalize).
func (a *App) PayrollFinalize(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	period := chi.URLParam(r, "period")

	switch _, err := a.Payroll.FinalizeRun(r.Context(), principal.TenantID, a.payrollActor(r), period); {
	case err == nil:
		a.flash(r, "success", "Payroll "+period+" ditutup. Angsuran kasbon dan klaim sudah ditandai lunas.")
	case errors.Is(err, payroll.ErrAlreadyRun):
		a.flash(r, "warning", "Payroll periode ini sudah ditutup sebelumnya.")
	case errors.Is(err, payroll.ErrNotFound):
		a.flash(r, "danger", "Payroll periode ini belum dihitung.")
	default:
		slog.Error("payroll: finalize", "err", err)
		a.flash(r, "danger", "Gagal menutup payroll.")
	}
	http.Redirect(w, r, "/payroll/runs/"+period, http.StatusSeeOther)
}

// PayrollAdjustmentAdd adds a manual line to a draft run (POST /payroll/runs/{period}/adjustments).
func (a *App) PayrollAdjustmentAdd(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	period := chi.URLParam(r, "period")
	if err := r.ParseForm(); err != nil {
		a.renderError(w, r, http.StatusBadRequest, "Permintaan tidak valid", "Formulir tidak dapat dibaca.")
		return
	}

	target := "/payroll/runs/" + period
	employeeID := parseInt64(r.FormValue("employee_id"))
	label := strings.TrimSpace(r.FormValue("label"))
	amount := parseInt64(r.FormValue("amount"))
	kind := normalizeChoice(r.FormValue("kind"), []string{payroll.KindEarning, payroll.KindDeduction}, payroll.KindEarning)

	switch {
	case employeeID == 0:
		a.flash(r, "danger", "Pilih karyawan terlebih dahulu.")
	case label == "":
		a.flash(r, "danger", "Keterangan penyesuaian wajib diisi.")
	case amount <= 0:
		a.flash(r, "danger", "Nominal harus lebih dari nol.")
	default:
		if err := a.Payroll.AddAdjustment(r.Context(), principal.TenantID, a.payrollActor(r), period, payroll.Adjustment{
			EmployeeID: employeeID, Label: label, Kind: kind, Amount: amount, Note: strings.TrimSpace(r.FormValue("note")),
		}); err != nil {
			if errors.Is(err, payroll.ErrAlreadyRun) {
				a.flash(r, "warning", "Payroll sudah ditutup; penyesuaian tidak dapat ditambahkan.")
			} else {
				slog.Error("payroll: adjustment", "err", err)
				a.flash(r, "danger", "Gagal menambah penyesuaian.")
			}
			http.Redirect(w, r, target, http.StatusSeeOther)
			return
		}

		// Recompute so the manual line shows up in the totals immediately.
		cfg, _ := a.Settings.Load(r.Context(), principal.TenantID)
		if _, err := a.Payroll.GenerateRun(r.Context(), principal.TenantID, a.payrollActor(r), period,
			payroll.Rules{LateFineAmount: cfg.Payroll.LateFineAmount, AbsenceDivisor: cfg.Payroll.AbsenceDivisor}); err != nil {
			slog.Error("payroll: recompute after adjustment", "err", err)
		}
		a.flash(r, "success", "Penyesuaian ditambahkan dan payroll dihitung ulang.")
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

// PayrollAdjustmentDelete removes a manual line (POST /payroll/adjustments/{id}/delete).
func (a *App) PayrollAdjustmentDelete(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	id := parseInt64(chi.URLParam(r, "id"))
	period := chi.URLParam(r, "period")

	if err := a.Payroll.DeleteAdjustment(r.Context(), principal.TenantID, id, a.payrollActor(r)); err != nil {
		slog.Error("payroll: delete adjustment", "err", err)
		a.flash(r, "danger", "Gagal menghapus penyesuaian.")
	} else {
		cfg, _ := a.Settings.Load(r.Context(), principal.TenantID)
		if _, err := a.Payroll.GenerateRun(r.Context(), principal.TenantID, a.payrollActor(r), period,
			payroll.Rules{LateFineAmount: cfg.Payroll.LateFineAmount, AbsenceDivisor: cfg.Payroll.AbsenceDivisor}); err != nil {
			slog.Error("payroll: recompute after delete", "err", err)
		}
		a.flash(r, "success", "Penyesuaian dihapus.")
	}
	http.Redirect(w, r, "/payroll/runs/"+period, http.StatusSeeOther)
}

// PayrollExport streams the run summary as CSV (GET /payroll/runs/{period}/export.csv).
func (a *App) PayrollExport(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	period := chi.URLParam(r, "period")

	run, err := a.Payroll.GetRun(r.Context(), principal.TenantID, period)
	if err != nil {
		a.renderError(w, r, http.StatusNotFound, "Tidak ditemukan", "Payroll periode ini belum dihitung.")
		return
	}

	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="payroll-%s.csv"`, period))

	cw := csv.NewWriter(w)
	_ = cw.Write([]string{"Periode", "No. Karyawan", "Nama", "Departemen", "Gaji Pokok", "Bruto", "Potongan", "Take Home Pay", "Catatan"})
	for _, item := range run.Items {
		_ = cw.Write([]string{
			period, item.EmployeeNo, item.EmployeeName, item.Department,
			strconv.FormatInt(item.BaseSalary, 10), strconv.FormatInt(item.Gross, 10),
			strconv.FormatInt(item.Deductions, 10), strconv.FormatInt(item.Net, 10),
			strings.Join(item.Warnings, "; "),
		})
	}
	cw.Flush()
}

// PayrollPaymentRecord marks one or all payslips as paid
// (POST /payroll/runs/{period}/payments). Owner-only: this is the step where
// money is declared to have left a wallet.
func (a *App) PayrollPaymentRecord(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	period := chi.URLParam(r, "period")
	target := "/payroll/runs/" + period

	if err := parseFormOrMultipart(r, maxAttachmentBytes); err != nil {
		a.renderError(w, r, http.StatusBadRequest, "Permintaan tidak valid", "Formulir tidak dapat dibaca.")
		return
	}

	loc := jakartaLocation()
	paidOn, err := time.ParseInLocation("2006-01-02", strings.TrimSpace(r.FormValue("paid_on")), loc)
	if err != nil {
		paidOn = time.Now().In(loc)
	}

	proofID, err := a.saveAttachment(r, principal, "payment_proof")
	if err != nil {
		a.flash(r, "danger", err.Error())
		http.Redirect(w, r, target, http.StatusSeeOther)
		return
	}

	input := payroll.PaymentInput{
		EmployeeID:    parseInt64(r.FormValue("employee_id")),
		Amount:        parseInt64(r.FormValue("amount")),
		PaidOn:        paidOn,
		Method:        normalizeChoice(r.FormValue("method"), []string{"transfer", "cash", "other"}, "transfer"),
		FundingSource: normalizeChoice(r.FormValue("funding_source"), []string{"owner", "operational"}, "owner"),
		Reference:     strings.TrimSpace(r.FormValue("reference")),
		Note:          strings.TrimSpace(r.FormValue("note")),
		ProofID:       proofID,
	}

	actor := a.payrollActor(r)
	if r.FormValue("all") != "" {
		count, err := a.Payroll.RecordAllPayments(r.Context(), principal.TenantID, actor, period, input)
		switch {
		case err == nil:
			notified := a.enqueuePayrollNotifications(r, principal.TenantID, period, &principal.UserID)
			a.flash(r, "success", fmt.Sprintf("%d pembayaran dicatat sebagai sudah ditransfer. %d notifikasi WhatsApp masuk antrean.",
				count, notified))
		case errors.Is(err, payroll.ErrNotFinal):
			a.flash(r, "danger", "Tutup payroll dulu sebelum mencatat pembayaran.")
		default:
			slog.Error("payroll: bulk payment", "err", err)
			a.flash(r, "danger", "Gagal mencatat pembayaran.")
		}
		http.Redirect(w, r, target, http.StatusSeeOther)
		return
	}

	switch err := a.Payroll.RecordPayment(r.Context(), principal.TenantID, actor, period, input); {
	case err == nil:
		notified := a.enqueuePayrollNotifications(r, principal.TenantID, period, &principal.UserID)
		a.flash(r, "success", fmt.Sprintf("Pembayaran dicatat. %d notifikasi WhatsApp masuk antrean.", notified))
	case errors.Is(err, payroll.ErrNotFinal):
		a.flash(r, "danger", "Tutup payroll dulu sebelum mencatat pembayaran.")
	case errors.Is(err, payroll.ErrNotFound):
		a.flash(r, "danger", "Karyawan tidak ditemukan pada periode ini.")
	default:
		slog.Error("payroll: payment", "err", err)
		a.flash(r, "danger", "Gagal mencatat pembayaran.")
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

// PayrollPaymentDelete reverses a payment record (POST /payroll/payments/{id}/delete).
func (a *App) PayrollPaymentDelete(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	id := parseInt64(chi.URLParam(r, "id"))
	period := chi.URLParam(r, "period")

	switch err := a.Payroll.DeletePayment(r.Context(), principal.TenantID, id, a.payrollActor(r)); {
	case err == nil:
		a.flash(r, "success", "Catatan pembayaran dibatalkan.")
	case errors.Is(err, payroll.ErrNotFound):
		a.flash(r, "warning", "Catatan pembayaran tidak ditemukan.")
	default:
		slog.Error("payroll: delete payment", "err", err)
		a.flash(r, "danger", "Gagal membatalkan pembayaran.")
	}
	http.Redirect(w, r, "/payroll/runs/"+period, http.StatusSeeOther)
}

// PayrollBankExport produces the mass-transfer file for the bank portal
// (GET /payroll/runs/{period}/bank.csv).
func (a *App) PayrollBankExport(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	period := chi.URLParam(r, "period")

	rows, err := a.Payroll.BankExportRows(r.Context(), principal.TenantID, period)
	if err != nil {
		slog.Error("payroll: bank export", "err", err)
		a.renderError(w, r, http.StatusInternalServerError, "Terjadi kesalahan", "Gagal membuat berkas transfer.")
		return
	}

	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="transfer-%s.csv"`, period))

	cw := csv.NewWriter(w)
	_ = cw.Write([]string{"No. Karyawan", "Nama Penerima", "Rekening Tujuan", "Nominal", "Berita"})
	for _, row := range rows {
		_ = cw.Write([]string{
			row.EmployeeNo, row.Name, row.BankAccount,
			strconv.FormatInt(row.Amount, 10), row.Remark,
		})
	}
	cw.Flush()
}

// PayrollComponents manages the component master and assignments (GET /payroll/components).
func (a *App) PayrollComponents(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)

	components, err := a.Payroll.ListComponents(r.Context(), principal.TenantID)
	if err != nil {
		slog.Error("payroll: components", "err", err)
		a.renderError(w, r, http.StatusInternalServerError, "Terjadi kesalahan", "Gagal memuat komponen payroll.")
		return
	}
	assignments, err := a.Payroll.ListAssignments(r.Context(), principal.TenantID, 0)
	if err != nil {
		slog.Error("payroll: assignments", "err", err)
	}
	employees, _ := a.HR.ListEmployees(r.Context(), principal.TenantID, hr.EmployeeFilter{})

	a.render(w, r, http.StatusOK, views.PayrollComponentsPage(
		a.page(r, "Komponen Payroll", "/payroll/components"), components, assignments, employees))
}

// PayrollComponentSave creates or updates a component (POST /payroll/components).
func (a *App) PayrollComponentSave(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	if err := r.ParseForm(); err != nil {
		a.renderError(w, r, http.StatusBadRequest, "Permintaan tidak valid", "Formulir tidak dapat dibaca.")
		return
	}

	code := strings.ToLower(strings.TrimSpace(r.FormValue("code")))
	name := strings.TrimSpace(r.FormValue("name"))
	kind := normalizeChoice(r.FormValue("kind"), []string{payroll.KindEarning, payroll.KindDeduction}, payroll.KindEarning)
	calc := normalizeChoice(r.FormValue("calc"), []string{payroll.CalcFixed, payroll.CalcPercent}, payroll.CalcFixed)
	percentOf := normalizeChoice(r.FormValue("percent_of"), []string{payroll.PercentOfBase, payroll.PercentOfGross}, payroll.PercentOfBase)

	id := parseInt64(r.FormValue("id"))
	if id == 0 && code == "" {
		a.flash(r, "danger", "Kode komponen wajib diisi.")
		http.Redirect(w, r, "/payroll/components", http.StatusSeeOther)
		return
	}
	if name == "" {
		a.flash(r, "danger", "Nama komponen wajib diisi.")
		http.Redirect(w, r, "/payroll/components", http.StatusSeeOther)
		return
	}
	if calc == payroll.CalcFixed && percentOf != "" {
		percentOf = "" // percentages only apply to percent components
	}

	component := payroll.Component{
		ID:           id,
		Code:         code,
		Name:         name,
		Kind:         kind,
		Calc:         calc,
		PercentOf:    percentOf,
		Rate:         parseFloatValue(r.FormValue("rate")),
		Amount:       parseInt64(r.FormValue("amount")),
		SortOrder:    int(parseInt64(r.FormValue("sort_order"))),
		Active:       r.FormValue("active") != "",
		AppliesToAll: r.FormValue("applies_to_all") != "",
	}
	if component.ID == 0 {
		component.Active = true
	}

	switch err := a.Payroll.SaveComponent(r.Context(), principal.TenantID, a.payrollActor(r), component); {
	case err == nil:
		a.flash(r, "success", "Komponen payroll disimpan.")
	case errors.Is(err, payroll.ErrSystemRow):
		a.flash(r, "danger", "Komponen bawaan sistem hanya dapat diubah nominalnya.")
	case errors.Is(err, payroll.ErrConflict):
		a.flash(r, "danger", "Kode komponen sudah dipakai.")
	default:
		slog.Error("payroll: save component", "err", err)
		a.flash(r, "danger", "Gagal menyimpan komponen.")
	}
	http.Redirect(w, r, "/payroll/components", http.StatusSeeOther)
}

// PayrollComponentDelete removes a component (POST /payroll/components/{id}/delete).
func (a *App) PayrollComponentDelete(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	id := parseInt64(chi.URLParam(r, "id"))

	switch err := a.Payroll.DeleteComponent(r.Context(), principal.TenantID, id, a.payrollActor(r)); {
	case err == nil:
		a.flash(r, "success", "Komponen dihapus.")
	case errors.Is(err, payroll.ErrSystemRow):
		a.flash(r, "danger", "Komponen bawaan sistem tidak dapat dihapus.")
	default:
		slog.Error("payroll: delete component", "err", err)
		a.flash(r, "danger", "Gagal menghapus komponen.")
	}
	http.Redirect(w, r, "/payroll/components", http.StatusSeeOther)
}

// PayrollAssignmentAdd assigns a component value to one employee
// (POST /payroll/assignments).
func (a *App) PayrollAssignmentAdd(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	if err := r.ParseForm(); err != nil {
		a.renderError(w, r, http.StatusBadRequest, "Permintaan tidak valid", "Formulir tidak dapat dibaca.")
		return
	}

	employeeID := parseInt64(r.FormValue("employee_id"))
	componentID := parseInt64(r.FormValue("component_id"))
	if employeeID == 0 || componentID == 0 {
		a.flash(r, "danger", "Pilih karyawan dan komponen.")
		http.Redirect(w, r, "/payroll/components", http.StatusSeeOther)
		return
	}

	effective := strings.TrimSpace(r.FormValue("effective_from"))
	if effective == "" {
		effective = time.Now().In(jakartaLocation()).Format("2006-01-02")
	}
	effectiveDate, err := time.ParseInLocation("2006-01-02", effective, jakartaLocation())
	if err != nil {
		a.flash(r, "danger", "Tanggal berlaku tidak valid.")
		http.Redirect(w, r, "/payroll/components", http.StatusSeeOther)
		return
	}

	if err := a.Payroll.SaveAssignment(r.Context(), principal.TenantID, a.payrollActor(r), payroll.Assignment{
		ComponentID:   componentID,
		EmployeeID:    employeeID,
		Amount:        parseInt64(r.FormValue("amount")),
		Rate:          parseFloatValue(r.FormValue("rate")),
		EffectiveFrom: effectiveDate,
	}); err != nil {
		slog.Error("payroll: assignment", "err", err)
		a.flash(r, "danger", "Gagal menyimpan penetapan komponen.")
	} else {
		a.flash(r, "success", "Penetapan komponen disimpan.")
	}
	http.Redirect(w, r, "/payroll/components", http.StatusSeeOther)
}

// PayrollAssignmentDelete removes an assignment (POST /payroll/assignments/{id}/delete).
func (a *App) PayrollAssignmentDelete(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	id := parseInt64(chi.URLParam(r, "id"))

	if err := a.Payroll.DeleteAssignment(r.Context(), principal.TenantID, id, a.payrollActor(r)); err != nil {
		slog.Error("payroll: delete assignment", "err", err)
		a.flash(r, "danger", "Gagal menghapus penetapan.")
	} else {
		a.flash(r, "success", "Penetapan dihapus.")
	}
	http.Redirect(w, r, "/payroll/components", http.StatusSeeOther)
}

// MyPayslips lists the signed-in employee's payslips (GET /payslips).
func (a *App) MyPayslips(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)

	var (
		slips       []payroll.Payslip
		hasEmployee bool
		employee    hr.Employee
	)

	if emp, err := a.HR.GetEmployeeByUser(r.Context(), principal.TenantID, principal.UserID); err == nil {
		hasEmployee = true
		employee = emp

		slips, err = a.Payroll.ListPayslips(r.Context(), principal.TenantID, emp.ID, 0, 0)
		if err != nil {
			slog.Error("payslips: list", "err", err)
		}
	}

	// The page component does not take a pager (batch 3 dropped), so every payslip
	// is listed rather than a first page.
	a.render(w, r, http.StatusOK, views.PayslipsPage(
		a.page(r, "Slip Gaji", "/payslips"), slips, hasEmployee, employee, pdf.Available()))
}

// PayslipView renders one payslip as a printable document (GET /payslips/{id}).
func (a *App) PayslipView(w http.ResponseWriter, r *http.Request) {
	a.renderPayslip(w, r, false)
}

// PayslipPDF renders one payslip to PDF (GET /payslips/{id}/pdf).
func (a *App) PayslipPDF(w http.ResponseWriter, r *http.Request) {
	pdfBytes, filename, err := a.payslipPDF(r)
	if err != nil {
		if errors.Is(err, pdf.ErrNoBrowser) {
			a.flash(r, "warning", "PDF tidak tersedia di server ini (Chrome/Chromium tidak ditemukan). Gunakan Cetak / Simpan sebagai PDF dari browser.")
			id := chi.URLParam(r, "id")
			http.Redirect(w, r, "/payslips/"+id, http.StatusSeeOther)
			return
		}
		if errors.Is(err, payroll.ErrNotFound) || errors.Is(err, errPayslipForbidden) {
			a.renderError(w, r, http.StatusForbidden, "Akses ditolak", "Slip gaji tidak ditemukan atau bukan milik Anda.")
			return
		}
		slog.Error("payslip: pdf", "err", err)
		a.renderError(w, r, http.StatusInternalServerError, "Terjadi kesalahan", "Gagal membuat PDF slip gaji.")
		return
	}

	w.Header().Set("Content-Type", "application/pdf")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`inline; filename="%s"`, filename))
	_, _ = w.Write(pdfBytes)
}

var errPayslipForbidden = errors.New("payslip: forbidden")

func (a *App) renderPayslip(w http.ResponseWriter, r *http.Request, _ bool) {
	principal := a.principal(r)
	itemID := parseInt64(chi.URLParam(r, "id"))
	if itemID == 0 {
		a.renderError(w, r, http.StatusNotFound, "Tidak ditemukan", "Slip gaji tidak ditemukan.")
		return
	}

	item, period, err := a.authorizedPayslip(r, itemID)
	if err != nil {
		a.renderError(w, r, http.StatusForbidden, "Akses ditolak", "Slip gaji tidak ditemukan atau bukan milik Anda.")
		return
	}
	cfg, _ := a.Settings.Load(r.Context(), principal.TenantID)
	payment, hasPayment, err := a.Payroll.PaymentForItem(r.Context(), principal.TenantID, itemID)
	if err != nil {
		slog.Error("payslip: payment", "err", err)
	}
	bankAccount := a.employeeBankAccount(r, principal.TenantID, item.EmployeeID)

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	if err := views.PayslipDocument(views.PayslipData{
		Item:         item,
		Period:       period,
		Company:      cfg.Company.Name,
		CompanyLegal: cfg.Company.LegalName,
		Address:      cfg.Company.Address,
		Phone:        cfg.Company.Phone,
		Email:        cfg.Company.Email,
		Website:      cfg.Company.Website,
		EmployeeName: item.EmployeeName,
		BankAccount:  bankAccount,
		Payment:      paymentOrNil(payment, hasPayment),
		PDFAvailable: pdf.Available(),
	}).Render(r.Context(), w); err != nil {
		slog.Error("payslip: render", "err", err)
	}
}

// authorizedPayslip loads a payslip the caller may see: their own, or anything
// when they run payroll.
func (a *App) authorizedPayslip(r *http.Request, itemID int64) (payroll.Item, string, error) {
	principal := a.principal(r)

	item, err := a.Payroll.GetItem(r.Context(), principal.TenantID, itemID)
	if err != nil {
		return payroll.Item{}, "", err
	}
	period, err := a.Payroll.PeriodOf(r.Context(), principal.TenantID, itemID)
	if err != nil {
		return payroll.Item{}, "", err
	}

	if principal.Permissions.Has("hr.payroll.run") {
		return item, period, nil
	}
	employee, err := a.HR.GetEmployeeByUser(r.Context(), principal.TenantID, principal.UserID)
	if err != nil || employee.ID != item.EmployeeID {
		return payroll.Item{}, "", errPayslipForbidden
	}
	return item, period, nil
}

func (a *App) payslipPDF(r *http.Request) ([]byte, string, error) {
	principal := a.principal(r)
	itemID := parseInt64(chi.URLParam(r, "id"))

	item, period, err := a.authorizedPayslip(r, itemID)
	if err != nil {
		return nil, "", err
	}
	cfg, err := a.Settings.Load(r.Context(), principal.TenantID)
	if err != nil {
		return nil, "", err
	}

	payment, hasPayment, err := a.Payroll.PaymentForItem(r.Context(), principal.TenantID, itemID)
	if err != nil {
		slog.Error("payslip: payment", "err", err)
	}

	bankAccount := a.employeeBankAccount(r, principal.TenantID, item.EmployeeID)

	var buf bytes.Buffer
	if err := views.PayslipDocument(views.PayslipData{
		Item:         item,
		Period:       period,
		Company:      cfg.Company.Name,
		CompanyLegal: cfg.Company.LegalName,
		Address:      cfg.Company.Address,
		Phone:        cfg.Company.Phone,
		Email:        cfg.Company.Email,
		Website:      cfg.Company.Website,
		EmployeeName: item.EmployeeName,
		BankAccount:  bankAccount,
		Payment:      paymentOrNil(payment, hasPayment),
		PDFAvailable: false, // the PDF itself never shows the toolbar
	}).Render(r.Context(), &buf); err != nil {
		return nil, "", err
	}

	data, err := pdf.RenderHTMLToPDF(r.Context(), buf.Bytes())
	if err != nil {
		return nil, "", err
	}
	return data, fmt.Sprintf("slip-gaji-%s-%s.pdf", item.EmployeeNo, period), nil
}

// PayrollBatchPayslips prints every payslip of a period (GET /payroll/runs/{period}/payslips).
func (a *App) PayrollBatchPayslips(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	period := chi.URLParam(r, "period")

	run, err := a.Payroll.GetRun(r.Context(), principal.TenantID, period)
	if err != nil {
		a.renderError(w, r, http.StatusNotFound, "Tidak ditemukan", "Payroll periode ini belum dihitung.")
		return
	}
	cfg, _ := a.Settings.Load(r.Context(), principal.TenantID)

	slips := make([]views.PayslipData, 0, len(run.Items))
	for _, item := range run.Items {
		payment, hasPayment, _ := a.Payroll.PaymentForItem(r.Context(), principal.TenantID, item.ID)
		slips = append(slips, views.PayslipData{
			Item: item, Period: period, Company: cfg.Company.Name, CompanyLegal: cfg.Company.LegalName,
			Address: cfg.Company.Address, Phone: cfg.Company.Phone, Email: cfg.Company.Email,
			Website: cfg.Company.Website, EmployeeName: item.EmployeeName,
			Payment: paymentOrNil(payment, hasPayment),
		})
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := views.PayslipBatchDocument(slips).Render(r.Context(), w); err != nil {
		slog.Error("payslip batch: render", "err", err)
	}
}

func (a *App) payrollActor(r *http.Request) payroll.ActorInfo {
	info := a.actor(r)
	return payroll.ActorInfo{ID: info.ID, Name: info.Name, IP: info.IP, UserAgent: info.UserAgent}
}

func parseFloatValue(value string) float64 {
	value = strings.TrimSpace(strings.ReplaceAll(value, ",", "."))
	if value == "" {
		return 0
	}
	f, err := strconv.ParseFloat(value, 64)
	if err != nil {
		return 0
	}
	return f
}

// paymentOrNil keeps the view model simple when there is no payment yet.
func paymentOrNil(p payroll.Payment, ok bool) *payroll.Payment {
	if !ok {
		return nil
	}
	return &p
}

// employeeBankAccount resolves where the salary is transferred, for the payslip
// header. Missing data is not an error — the field simply renders as a dash.
func (a *App) employeeBankAccount(r *http.Request, tenantID, employeeID int64) string {
	employee, err := a.HR.GetEmployee(r.Context(), tenantID, employeeID)
	if err != nil {
		return ""
	}
	return employee.BankAccount
}

// enqueuePayrollNotifications tells each employee that their salary was paid.
// Text only: the payslip itself stays in the app (decision 2026-09-29).
func (a *App) enqueuePayrollNotifications(r *http.Request, tenantID int64, period string, actorID *int64) int {
	payments, err := a.Payroll.ListPayments(r.Context(), tenantID, period)
	if err != nil {
		slog.Error("payroll: notify payments", "err", err)
		return 0
	}

	queued := 0
	for _, payment := range payments {
		phone := a.employeePhone(r, tenantID, payment.EmployeeID)
		if phone == "" {
			slog.Info("payroll: employee has no phone, skipping notification", "employee", payment.EmployeeNo)
			continue
		}

		bank := a.employeeBankAccount(r, tenantID, payment.EmployeeID)
		count, err := a.Notify.EnqueueTo(r.Context(), tenantID, "payroll_paid", map[string]string{
			"employee":  payment.EmployeeNm,
			"period":    views.PayrollPeriodLabel(period),
			"amount":    views.RupiahLabel(payment.Amount),
			"bank":      bankLabel(bank),
			"paid_on":   payment.PaidOn.In(jakartaLocation()).Format("02 Jan 2006"),
			"reference": payment.Reference,
		}, phone, actorID)
		if err != nil {
			slog.Error("payroll: enqueue notification", "employee", payment.EmployeeNo, "err", err)
			continue
		}
		queued += count
	}
	return queued
}

// employeePhone looks up the employee's WhatsApp number.
func (a *App) employeePhone(r *http.Request, tenantID, employeeID int64) string {
	employee, err := a.HR.GetEmployee(r.Context(), tenantID, employeeID)
	if err != nil {
		return ""
	}
	return employee.Phone
}

// bankLabel keeps the message readable when no account is recorded.
func bankLabel(account string) string {
	if strings.TrimSpace(account) == "" {
		return "(rekening belum diisi)"
	}
	return account
}
