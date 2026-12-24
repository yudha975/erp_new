package web

import (
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"axerp/internal/modules/hr"
	"axerp/internal/modules/requests"
	"axerp/internal/platform/authn"
	"axerp/internal/platform/storage"
	"axerp/web/views"
)

const maxAttachmentBytes = 8 << 20 // 8 MiB

// RequestsMine is the employee self-service page (GET /requests).
func (a *App) RequestsMine(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	now := time.Now().In(jakartaLocation())

	data := views.RequestsPageData{}

	employee, err := a.HR.GetEmployeeByUser(r.Context(), principal.TenantID, principal.UserID)
	if err == nil {
		data.Employee = employee
		data.HasEmployee = true
		data.EmployeeIncomplete = employee.PositionID == nil && employee.DepartmentID == nil

		mine, err := a.Requests.ListMine(r.Context(), principal.TenantID, employee.ID)
		if err != nil {
			slog.Error("requests: list mine", "err", err)
		}
		data.Mine = mine

		balance, err := a.Requests.LeaveBalance(r.Context(), principal.TenantID, employee.ID, now.Year())
		if err != nil && !errors.Is(err, requests.ErrNotFound) {
			slog.Error("requests: balance", "err", err)
		}
		data.Balance = balance
	}

	flows, err := a.Requests.LoadFlows(r.Context(), principal.TenantID)
	if err != nil {
		slog.Error("requests: flows", "err", err)
	}
	data.Flows = flows

	a.render(w, r, http.StatusOK, views.RequestsMinePage(a.page(r, "Pengajuan", "/requests"), data))
}

// LeaveCreate submits a leave request (POST /requests/leave).
func (a *App) LeaveCreate(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	employee, ok := a.requireEmployee(w, r)
	if !ok {
		return
	}
	if err := parseFormOrMultipart(r, maxAttachmentBytes); err != nil {
		a.renderError(w, r, http.StatusBadRequest, "Permintaan tidak valid", "Formulir tidak dapat dibaca.")
		return
	}

	loc := jakartaLocation()
	leaveType := normalizeChoice(r.FormValue("leave_type"), []string{"annual", "special", "sick", "unpaid"}, "annual")
	start, errStart := time.ParseInLocation("2006-01-02", strings.TrimSpace(r.FormValue("start_date")), loc)
	end, errEnd := time.ParseInLocation("2006-01-02", strings.TrimSpace(r.FormValue("end_date")), loc)
	reason := strings.TrimSpace(r.FormValue("reason"))

	switch {
	case errStart != nil || errEnd != nil:
		a.flash(r, "danger", "Tanggal mulai dan selesai wajib diisi.")
		a.redirectRequests(w, r)
		return
	case end.Before(start):
		a.flash(r, "danger", "Tanggal selesai tidak boleh lebih awal dari tanggal mulai.")
		a.redirectRequests(w, r)
		return
	case reason == "":
		a.flash(r, "danger", "Alasan pengajuan wajib diisi.")
		a.redirectRequests(w, r)
		return
	}

	// Working days come from the shift that applies on the first day.
	workDays := "1,2,3,4,5"
	if shift, hasShift, err := a.HR.ShiftForDate(r.Context(), principal.TenantID, employee.ID, start); err == nil && hasShift {
		workDays = shift.WorkDays
	}
	days := requests.CountLeaveDays(start, end, workDays)

	attachmentID, err := a.saveAttachment(r, principal, "leave_attachment")
	if err != nil {
		a.flash(r, "danger", err.Error())
		a.redirectRequests(w, r)
		return
	}

	id, err := a.Requests.SubmitLeave(r.Context(), principal.TenantID, a.requestsActor(r), employee.ID, requests.LeaveInput{
		LeaveType:    leaveType,
		StartDate:    start,
		EndDate:      end,
		Days:         days,
		Reason:       reason,
		AttachmentID: attachmentID,
	})
	if err != nil {
		a.flash(r, "danger", requestSubmitMessage(err))
		a.redirectRequests(w, r)
		return
	}
	a.flash(r, "success", "Pengajuan cuti terkirim dan menunggu persetujuan.")
	http.Redirect(w, r, "/requests/"+strconv.FormatInt(id, 10), http.StatusSeeOther)
}

// ClaimCreate submits an expense claim (POST /requests/claim).
func (a *App) ClaimCreate(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	employee, ok := a.requireEmployee(w, r)
	if !ok {
		return
	}
	if err := parseFormOrMultipart(r, maxAttachmentBytes); err != nil {
		a.renderError(w, r, http.StatusBadRequest, "Permintaan tidak valid", "Formulir tidak dapat dibaca.")
		return
	}

	loc := jakartaLocation()
	category := strings.TrimSpace(r.FormValue("category"))
	amount := parseInt64(r.FormValue("amount"))
	description := strings.TrimSpace(r.FormValue("description"))
	expenseDate, errDate := time.ParseInLocation("2006-01-02", strings.TrimSpace(r.FormValue("expense_date")), loc)

	switch {
	case category == "":
		a.flash(r, "danger", "Kategori klaim wajib diisi.")
		a.redirectRequests(w, r)
		return
	case amount <= 0:
		a.flash(r, "danger", "Nominal klaim harus lebih dari nol.")
		a.redirectRequests(w, r)
		return
	case errDate != nil:
		a.flash(r, "danger", "Tanggal pengeluaran wajib diisi.")
		a.redirectRequests(w, r)
		return
	case description == "":
		a.flash(r, "danger", "Keterangan klaim wajib diisi.")
		a.redirectRequests(w, r)
		return
	}

	receiptID, err := a.saveAttachment(r, principal, "claim_receipt")
	if err != nil {
		a.flash(r, "danger", err.Error())
		a.redirectRequests(w, r)
		return
	}
	// Proof is mandatory: a claim without a receipt cannot be verified by HR.
	if receiptID == nil {
		a.flash(r, "danger", "Bukti pengeluaran wajib dilampirkan (foto atau PDF).")
		a.redirectRequests(w, r)
		return
	}

	id, err := a.Requests.SubmitClaim(r.Context(), principal.TenantID, a.requestsActor(r), employee.ID, requests.ClaimInput{
		Category:    category,
		Amount:      amount,
		ExpenseDate: expenseDate,
		Description: description,
		ReceiptID:   receiptID,
	})
	if err != nil {
		a.flash(r, "danger", requestSubmitMessage(err))
		a.redirectRequests(w, r)
		return
	}
	a.flash(r, "success", "Klaim terkirim dan menunggu persetujuan.")
	http.Redirect(w, r, "/requests/"+strconv.FormatInt(id, 10), http.StatusSeeOther)
}

// KasbonCreate submits a cash-advance request (POST /requests/kasbon).
func (a *App) KasbonCreate(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	employee, ok := a.requireEmployee(w, r)
	if !ok {
		return
	}
	if err := r.ParseForm(); err != nil {
		a.renderError(w, r, http.StatusBadRequest, "Permintaan tidak valid", "Formulir tidak dapat dibaca.")
		return
	}

	principalAmount := parseInt64(r.FormValue("principal"))
	tenor := int(parseInt64(r.FormValue("tenor_months")))
	purpose := strings.TrimSpace(r.FormValue("purpose"))

	switch {
	case principalAmount <= 0:
		a.flash(r, "danger", "Nominal kasbon harus lebih dari nol.")
		a.redirectRequests(w, r)
		return
	case tenor < 1 || tenor > 24:
		a.flash(r, "danger", "Tenor harus antara 1 sampai 24 bulan.")
		a.redirectRequests(w, r)
		return
	case purpose == "":
		a.flash(r, "danger", "Tujuan kasbon wajib diisi.")
		a.redirectRequests(w, r)
		return
	}

	id, err := a.Requests.SubmitKasbon(r.Context(), principal.TenantID, a.requestsActor(r), employee.ID, requests.KasbonInput{
		Principal:   principalAmount,
		TenorMonths: tenor,
		Purpose:     purpose,
	})
	if err != nil {
		a.flash(r, "danger", requestSubmitMessage(err))
		a.redirectRequests(w, r)
		return
	}
	a.flash(r, "success", "Pengajuan kasbon terkirim dan menunggu persetujuan.")
	http.Redirect(w, r, "/requests/"+strconv.FormatInt(id, 10), http.StatusSeeOther)
}

// ApprovalsInbox is the approver queue with history (GET /requests/approvals).
func (a *App) ApprovalsInbox(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)

	inbox, err := a.Requests.Inbox(r.Context(), principal.TenantID, principal.RoleCodes)
	if err != nil {
		slog.Error("requests: inbox", "err", err)
		a.renderError(w, r, http.StatusInternalServerError, "Terjadi kesalahan", "Gagal memuat antrean persetujuan.")
		return
	}

	statusFilter := r.URL.Query().Get("status")
	typeFilter := r.URL.Query().Get("type")
	history, err := a.Requests.ListAll(r.Context(), principal.TenantID, statusFilter, typeFilter)
	if err != nil {
		slog.Error("requests: history", "err", err)
		a.renderError(w, r, http.StatusInternalServerError, "Terjadi kesalahan", "Gagal memuat riwayat pengajuan.")
		return
	}

	flows, _ := a.Requests.LoadFlows(r.Context(), principal.TenantID)

	a.render(w, r, http.StatusOK, views.ApprovalsPage(a.page(r, "Persetujuan", "/requests/approvals"), views.ApprovalsPageData{
		Inbox:        inbox,
		History:      history,
		Flows:        flows,
		StatusFilter: statusFilter,
		TypeFilter:   typeFilter,
	}))
}

// RequestDetail shows one request with its timeline (GET /requests/{id}).
func (a *App) RequestDetail(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	id := parseInt64(chi.URLParam(r, "id"))
	if id == 0 {
		a.renderError(w, r, http.StatusNotFound, "Tidak ditemukan", "Pengajuan tidak ditemukan.")
		return
	}

	detail, err := a.Requests.Detail(r.Context(), principal.TenantID, id)
	if err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, requests.ErrNotFound) {
			status = http.StatusNotFound
		}
		a.renderError(w, r, status, "Tidak ditemukan", "Pengajuan tidak ditemukan.")
		return
	}

	// Employees see their own requests; HR sees everything.
	canManage := principal.Permissions.Has("hr.request.manage")
	isOwner := false
	if employee, err := a.HR.GetEmployeeByUser(r.Context(), principal.TenantID, principal.UserID); err == nil {
		isOwner = employee.ID == detail.Request.EmployeeID
	}
	if !canManage && !isOwner {
		a.renderError(w, r, http.StatusForbidden, "Akses ditolak", "Anda tidak berhak membuka pengajuan ini.")
		return
	}

	a.render(w, r, http.StatusOK, views.RequestDetailPage(a.page(r, "Detail Pengajuan", "/requests"), views.RequestDetailData{
		Detail:    detail,
		CanDecide: canManage && detail.Request.Status == "pending",
		CanCancel: isOwner && detail.Request.Status == "pending",
	}))
}

// RequestDecide approves or rejects a pending request (POST /requests/{id}/decide).
func (a *App) RequestDecide(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	id := parseInt64(chi.URLParam(r, "id"))
	if err := r.ParseForm(); err != nil || id == 0 {
		a.renderError(w, r, http.StatusBadRequest, "Permintaan tidak valid", "Formulir tidak dapat dibaca.")
		return
	}

	target := "/requests/" + strconv.FormatInt(id, 10)
	note := strings.TrimSpace(r.FormValue("note"))
	decision := r.FormValue("decision")

	actor := a.requestsActor(r)
	var err error
	switch decision {
	case "approve":
		opts := requests.DecisionOptions{WorkDaysCSV: a.leaveWorkDays(r, principal, id)}
		_, err = a.Requests.Approve(r.Context(), principal.TenantID, id, actor, note, opts)
	case "reject":
		_, err = a.Requests.Reject(r.Context(), principal.TenantID, id, actor, note)
	default:
		a.flash(r, "danger", "Keputusan tidak dikenal.")
		http.Redirect(w, r, target, http.StatusSeeOther)
		return
	}

	switch {
	case err == nil && decision == "approve":
		a.flash(r, "success", "Pengajuan disetujui.")
	case err == nil:
		a.flash(r, "warning", "Pengajuan ditolak.")
	case errors.Is(err, requests.ErrNoteNeeded):
		a.flash(r, "danger", "Penolakan wajib menyertakan alasan.")
	case errors.Is(err, requests.ErrNotEligible):
		a.flash(r, "danger", "Anda bukan penyetuju untuk tahap ini.")
	case errors.Is(err, requests.ErrNotPending):
		a.flash(r, "warning", "Pengajuan ini sudah diputuskan sebelumnya.")
	default:
		slog.Error("requests: decide", "err", err)
		a.flash(r, "danger", "Gagal memproses keputusan.")
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

// RequestCancel withdraws a pending request (POST /requests/{id}/cancel).
func (a *App) RequestCancel(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	id := parseInt64(chi.URLParam(r, "id"))
	if id == 0 {
		a.renderError(w, r, http.StatusBadRequest, "Permintaan tidak valid", "Pengajuan tidak ditemukan.")
		return
	}

	detail, err := a.Requests.Detail(r.Context(), principal.TenantID, id)
	if err != nil {
		a.renderError(w, r, http.StatusNotFound, "Tidak ditemukan", "Pengajuan tidak ditemukan.")
		return
	}

	if employee, err := a.HR.GetEmployeeByUser(r.Context(), principal.TenantID, principal.UserID); err != nil || employee.ID != detail.Request.EmployeeID {
		a.renderError(w, r, http.StatusForbidden, "Akses ditolak", "Hanya pemohon yang dapat membatalkan pengajuan.")
		return
	}

	if _, err := a.Requests.Cancel(r.Context(), principal.TenantID, id, a.requestsActor(r)); err != nil {
		if errors.Is(err, requests.ErrNotPending) {
			a.flash(r, "warning", "Pengajuan sudah tidak berstatus menunggu.")
		} else {
			slog.Error("requests: cancel", "err", err)
			a.flash(r, "danger", "Gagal membatalkan pengajuan.")
		}
	} else {
		a.flash(r, "success", "Pengajuan dibatalkan.")
	}
	http.Redirect(w, r, "/requests/"+strconv.FormatInt(id, 10), http.StatusSeeOther)
}

// ---------------------------------------------------------------- helpers

// parseFormOrMultipart accepts both enctypes: the browser forms are multipart
// (they may carry an attachment), but the same endpoints must not reject a plain
// urlencoded post.
func parseFormOrMultipart(r *http.Request, maxMemory int64) error {
	// Dispatch on Content-Type: ParseMultipartForm consumes the body before
	// failing on a urlencoded request, so it cannot be used as a fallback.
	if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
		return r.ParseMultipartForm(maxMemory)
	}
	return r.ParseForm()
}

func (a *App) requestsActor(r *http.Request) requests.ActorInfo {
	principal := a.principal(r)
	info := a.actor(r)
	return requests.ActorInfo{
		ID: info.ID, Name: info.Name, RoleCodes: principal.RoleCodes,
		IP: info.IP, UserAgent: info.UserAgent,
	}
}

// requireEmployee resolves the caller's employment record. When the account has
// none it is created on the spot: every user may submit leave, claims and kasbon
// (client rule), so a missing record must not block the request — HR completes the
// profile afterwards.
func (a *App) requireEmployee(w http.ResponseWriter, r *http.Request) (hr.Employee, bool) {
	principal := a.principal(r)
	employee, err := a.HR.GetEmployeeByUser(r.Context(), principal.TenantID, principal.UserID)
	if err == nil {
		return employee, true
	}
	if !errors.Is(err, hr.ErrNotFound) {
		slog.Error("requests: employee lookup", "user", principal.UserID, "err", err)
		a.flash(r, "danger", "Gagal memuat data karyawan Anda. Coba lagi sebentar.")
		a.redirectRequests(w, r)
		return hr.Employee{}, false
	}

	info := a.actor(r)
	employee, err = a.HR.EnsureEmployeeForUser(r.Context(), principal.TenantID, principal.UserID,
		employeeTypeForRoles(principal.RoleCodes), hr.ActorInfo{
			ID: info.ID, Name: info.Name, IP: info.IP, UserAgent: info.UserAgent,
		})
	if err != nil {
		slog.Error("requests: provision employee", "user", principal.UserID, "err", err)
		a.flash(r, "danger", "Gagal menyiapkan data karyawan Anda. Hubungi HR.")
		a.redirectRequests(w, r)
		return hr.Employee{}, false
	}

	// No flash here: the submitting handler sets its own success message right
	// after, and the requests page shows the incomplete-record notice instead.
	return employee, true
}

// employeeTypeForRoles picks a sensible employment type for an auto-created
// record. Anything ambiguous defaults to permanent; HR corrects it.
func employeeTypeForRoles(roleCodes []string) string {
	for _, code := range roleCodes {
		if code == "freelance" {
			return "freelance"
		}
	}
	return "permanent"
}

func (a *App) redirectRequests(w http.ResponseWriter, r *http.Request) {
	http.Redirect(w, r, "/requests", http.StatusSeeOther)
}

// leaveWorkDays resolves the shift work days for a leave request's first day.
func (a *App) leaveWorkDays(r *http.Request, principal authn.Principal, requestID int64) string {
	detail, err := a.Requests.Detail(r.Context(), principal.TenantID, requestID)
	if err != nil || detail.Leave == nil {
		return ""
	}
	shift, hasShift, err := a.HR.ShiftForDate(r.Context(), principal.TenantID, detail.Request.EmployeeID, detail.Leave.StartDate)
	if err != nil || !hasShift {
		return ""
	}
	return shift.WorkDays
}

// saveAttachment stores an optional uploaded file (leave note, claim receipt).
func (a *App) saveAttachment(r *http.Request, principal authn.Principal, kind string) (*int64, error) {
	// Attachments only exist on multipart posts; anything else simply has none.
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
		return nil, nil
	}

	file, header, err := r.FormFile("attachment")
	if err != nil {
		if errors.Is(err, http.ErrMissingFile) {
			return nil, nil
		}
		return nil, errors.New("gagal membaca lampiran")
	}
	defer file.Close()

	if header.Size > maxAttachmentBytes {
		return nil, errors.New("ukuran lampiran terlalu besar (maks 8 MB)")
	}
	data, err := io.ReadAll(io.LimitReader(file, maxAttachmentBytes))
	if err != nil {
		return nil, errors.New("gagal membaca lampiran")
	}
	if len(data) == 0 {
		return nil, nil
	}

	mime, ext, err := normalizeAttachmentMime(data, header.Header.Get("Content-Type"))
	if err != nil {
		return nil, err
	}

	key := storage.NewKey(principal.TenantID, ext)
	size, err := a.Files.Put(r.Context(), key, strings.NewReader(string(data)))
	if err != nil {
		return nil, errors.New("gagal menyimpan lampiran")
	}
	id, err := a.Attendance.CreateFile(r.Context(), principal.TenantID, principal.UserID, key,
		header.Filename, mime, kind, size)
	if err != nil {
		return nil, errors.New("gagal mencatat lampiran")
	}
	return &id, nil
}

// normalizeAttachmentMime accepts images and PDFs for request attachments.
func normalizeAttachmentMime(data []byte, declared string) (mime, ext string, err error) {
	sniffed := http.DetectContentType(data)
	combined := sniffed + " " + declared
	switch {
	case strings.Contains(combined, "image/jpeg"):
		return "image/jpeg", "jpg", nil
	case strings.Contains(combined, "image/png"):
		return "image/png", "png", nil
	case strings.Contains(combined, "image/webp"):
		return "image/webp", "webp", nil
	case strings.Contains(combined, "application/pdf"):
		return "application/pdf", "pdf", nil
	default:
		return "", "", errors.New("lampiran harus berupa gambar (JPG/PNG) atau PDF")
	}
}

func requestSubmitMessage(err error) string {
	switch {
	case errors.Is(err, requests.ErrKasbonLimit):
		return "Masih ada kasbon yang berjalan. Lunasi dulu sebelum mengajukan kasbon baru."
	case errors.Is(err, requests.ErrNoFlow):
		return "Alur persetujuan belum dikonfigurasi. Hubungi administrator."
	default:
		slog.Error("requests: submit", "err", err)
		return "Gagal mengirim pengajuan."
	}
}
