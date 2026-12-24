package web

import (
	"encoding/base64"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"axerp/internal/modules/attendance"
	"axerp/internal/modules/hr"
	"axerp/internal/platform/audit"
	"axerp/internal/platform/authn"
	"axerp/internal/platform/db"
	"axerp/internal/platform/pagination"
	"axerp/internal/platform/storage"
	"axerp/web/views"
)

const maxSelfieBytes = 6 << 20 // 6 MiB

var (
	errNoEmployee       = errors.New("akun Anda belum terhubung ke data karyawan")
	errInactiveEmployee = errors.New("status karyawan Anda tidak aktif")
	errSelfieRequired   = errors.New("selfie wajib dilampirkan")
	errOutsideGeofence  = errors.New("Anda berada di luar radius absensi")
	errAlreadyClockedIn = errors.New("Anda sudah clock-in hari ini")
	errNoOpenRecord     = errors.New("belum ada clock-in yang bisa ditutup")
	errBadSelfie        = errors.New("format selfie tidak didukung (gunakan JPG/PNG)")
)

// AttendanceMine is the self-service clock station (GET /attendance).
func (a *App) AttendanceMine(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	loc := jakartaLocation()
	today := time.Now().In(loc)

	employee, err := a.HR.GetEmployeeByUser(r.Context(), principal.TenantID, principal.UserID)
	hasEmployee := err == nil
	if err != nil && !errors.Is(err, hr.ErrNotFound) {
		slog.Error("attendance: employee lookup", "err", err)
	}

	var (
		todayRecord attendance.Record
		hasToday    bool
		history     []attendance.Record
		corrections []attendance.Correction
		shift       hr.Shift
		hasShift    bool
	)
	if hasEmployee {
		todayRecord, hasToday, _ = a.Attendance.ForDate(r.Context(), principal.TenantID, employee.ID, today)
		history, _ = a.Attendance.ListForEmployee(r.Context(), principal.TenantID, employee.ID,
			today.AddDate(0, 0, -13), today)
		shift, hasShift, _ = a.HR.ShiftForDate(r.Context(), principal.TenantID, employee.ID, today)
		corrections, _ = a.Attendance.ListCorrections(r.Context(), principal.TenantID, "")
		if corrections != nil {
			own := corrections[:0]
			for _, c := range corrections {
				if c.EmployeeID == employee.ID {
					own = append(own, c)
				}
			}
			corrections = own
		}
	}

	cfg, err := a.Settings.Load(r.Context(), principal.TenantID)
	if err != nil {
		slog.Error("attendance: settings", "err", err)
		a.renderError(w, r, http.StatusInternalServerError, "Terjadi kesalahan", "Gagal memuat pengaturan absensi.")
		return
	}

	page := views.AttendancePage{
		Employee:       employee,
		HasEmployee:    hasEmployee,
		Shift:          shift,
		HasShift:       hasShift,
		Today:          todayRecord,
		HasToday:       hasToday,
		History:        history,
		Corrections:    corrections,
		SelfieRequired: cfg.Attendance.SelfieRequired,
		Geofence:       cfg.Geofence,
		CanOffline:     principal.Permissions.Has("hr.attendance.offline"),
		CanManage:      principal.Permissions.Has("hr.attendance.manage"),
	}

	a.render(w, r, http.StatusOK, views.AttendanceMinePage(a.page(r, "Absensi", "/attendance"), page))
}

type clockRequest struct {
	Direction   string
	CapturedAt  time.Time
	Lat         *float64
	Lng         *float64
	Accuracy    *float64
	SelfieBytes []byte
	SelfieMime  string
	SelfieName  string
}

// processClock is the single path every clock event takes — online, offline sync
// or manual — so geofence, selfie and lateness rules can never be bypassed by
// choosing a different endpoint.
func (a *App) processClock(r *http.Request, principal authn.Principal, req clockRequest, source string) (attendance.Record, string, error) {
	ctx := r.Context()
	loc := jakartaLocation()
	now := time.Now()

	employee, err := a.HR.GetEmployeeByUser(ctx, principal.TenantID, principal.UserID)
	if errors.Is(err, hr.ErrNotFound) {
		return attendance.Record{}, "", errNoEmployee
	}
	if err != nil {
		return attendance.Record{}, "", err
	}
	if employee.Status != "active" {
		return attendance.Record{}, "", errInactiveEmployee
	}

	cfg, err := a.Settings.Load(ctx, principal.TenantID)
	if err != nil {
		return attendance.Record{}, "", err
	}

	if req.Direction != "in" && req.Direction != "out" {
		return attendance.Record{}, "", errors.New("arah absensi tidak dikenal")
	}
	if cfg.Attendance.SelfieRequired && len(req.SelfieBytes) == 0 {
		return attendance.Record{}, "", errSelfieRequired
	}

	localNow := now.In(loc)
	workDate := time.Date(localNow.Year(), localNow.Month(), localNow.Day(), 0, 0, 0, 0, loc)

	open, hasOpen, err := a.Attendance.OpenRecord(ctx, principal.TenantID, employee.ID)
	if err != nil {
		return attendance.Record{}, "", err
	}

	switch req.Direction {
	case "in":
		if hasOpen {
			return open, "Anda sudah clock-in dan belum clock-out.", errAlreadyClockedIn
		}
	case "out":
		if !hasOpen {
			return attendance.Record{}, "", errNoOpenRecord
		}
		// A night shift closes on the next calendar day: keep the original date.
		workDate = open.WorkDate
	}

	shift, hasShift, err := a.HR.ShiftForDate(ctx, principal.TenantID, employee.ID, workDate)
	if err != nil {
		return attendance.Record{}, "", err
	}

	var selfieID *int64
	if len(req.SelfieBytes) > 0 {
		mime, ext, err := normalizeSelfieMime(req.SelfieBytes, req.SelfieMime)
		if err != nil {
			return attendance.Record{}, "", err
		}
		key := storage.NewKey(principal.TenantID, ext)
		size, err := a.Files.Put(ctx, key, strings.NewReader(string(req.SelfieBytes)))
		if err != nil {
			return attendance.Record{}, "", fmt.Errorf("simpan selfie: %w", err)
		}
		id, err := a.Attendance.CreateFile(ctx, principal.TenantID, principal.UserID, key,
			req.SelfieName, mime, selfieKind(req.Direction), size)
		if err != nil {
			return attendance.Record{}, "", err
		}
		selfieID = &id
	}

	geofence := attendance.Geofence{
		Enabled: cfg.Geofence.Enabled,
		Lat:     cfg.Geofence.Lat,
		Lng:     cfg.Geofence.Lng,
		RadiusM: float64(cfg.Geofence.RadiusM),
		Mode:    cfg.Geofence.Mode,
	}
	distance, geofenceState := attendance.EvaluateGeofence(geofence, req.Lat, req.Lng)
	if geofenceState == "outside" && geofence.Mode == "block" {
		return attendance.Record{}, "", errOutsideGeofence
	}

	flags := attendance.Anomalies(attendance.AnomalyInput{
		Source:        source,
		CapturedAt:    req.CapturedAt,
		ReceivedAt:    now,
		AccuracyM:     req.Accuracy,
		GeofenceState: geofenceState,
		DistanceM:     distance,
	})

	grace := cfg.Attendance.GraceMinutes
	if hasShift {
		grace = shift.GraceMinutes
	}

	input := attendance.ClockInput{
		EmployeeID:    employee.ID,
		WorkDate:      workDate,
		At:            now,
		CapturedAt:    req.CapturedAt,
		Lat:           req.Lat,
		Lng:           req.Lng,
		AccuracyM:     req.Accuracy,
		DistanceM:     distance,
		GeofenceState: geofenceState,
		SelfieFileID:  selfieID,
		Source:        source,
		Anomalies:     flags,
	}

	var (
		record  attendance.Record
		message string
	)
	if req.Direction == "in" {
		if hasShift {
			shiftID := shift.ID
			input.ShiftID = &shiftID
		}

		if hasShift && !hr.IsWorkday(shift.WorkDays, workDate) {
			input.Status = "day_off"
		} else {
			input.Status = "present"
			if hasShift {
				if start, _, ok := attendance.ShiftWindow(workDate, shift.StartTime, shift.EndTime, loc); ok {
					input.LateMinutes = attendance.LateMinutes(start, grace, now)
					if input.LateMinutes > 0 {
						input.Status = "late"
					}
				}
			}
		}

		record, err = a.Attendance.ClockIn(ctx, principal.TenantID, input)
		if err == nil {
			message = "Clock-in tercatat pukul " + now.In(loc).Format("15:04")
			if input.LateMinutes > 0 {
				message += fmt.Sprintf(" (terlambat %d menit)", input.LateMinutes)
			}
		}
	} else {
		if hasShift {
			if _, end, ok := attendance.ShiftWindow(workDate, shift.StartTime, shift.EndTime, loc); ok {
				input.EarlyLeaveMinutes = attendance.EarlyLeaveMinutes(end, now)
			}
		}
		record, err = a.Attendance.ClockOut(ctx, principal.TenantID, open.ID, input)
		if err == nil {
			message = "Clock-out tercatat pukul " + now.In(loc).Format("15:04")
		}
	}
	if err != nil {
		return attendance.Record{}, "", err
	}

	action := "hr.attendance.clock_in"
	if req.Direction == "out" {
		action = "hr.attendance.clock_out"
	}
	actorID := principal.UserID
	if err := a.DB.WithTenant(ctx, principal.TenantID, func(q db.Querier) error {
		return audit.Record(ctx, q, audit.Entry{
			TenantID: principal.TenantID, ActorID: &actorID, ActorName: principal.Name,
			Action: action, EntityType: "attendance", EntityID: strconv.FormatInt(employee.ID, 10),
			Summary: message, IP: audit.ClientIP(r), UserAgent: r.UserAgent(),
		})
	}); err != nil {
		slog.Error("attendance: audit", "err", err)
	}

	return record, message, nil
}

// AttendanceClock handles the online clock-in/out from the browser (POST /attendance/clock).
func (a *App) AttendanceClock(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)

	if err := r.ParseMultipartForm(maxSelfieBytes + (1 << 20)); err != nil {
		a.jsonError(w, http.StatusBadRequest, "Formulir tidak dapat dibaca.")
		return
	}

	req := clockRequest{
		Direction:  r.FormValue("direction"),
		CapturedAt: parseTimeOr(r.FormValue("captured_at"), time.Now()),
		Lat:        parseOptionalFloat(r.FormValue("lat")),
		Lng:        parseOptionalFloat(r.FormValue("lng")),
		Accuracy:   parseOptionalFloat(r.FormValue("accuracy")),
	}

	if file, header, err := r.FormFile("selfie"); err == nil {
		defer file.Close()
		if header.Size > maxSelfieBytes {
			a.jsonError(w, http.StatusBadRequest, "Ukuran selfie terlalu besar (maks 6 MB).")
			return
		}
		data, err := io.ReadAll(io.LimitReader(file, maxSelfieBytes))
		if err != nil {
			a.jsonError(w, http.StatusBadRequest, "Gagal membaca selfie.")
			return
		}
		req.SelfieBytes = data
		req.SelfieName = header.Filename
		req.SelfieMime = header.Header.Get("Content-Type")
	}

	record, message, err := a.processClock(r, principal, req, "web")
	if err != nil {
		a.jsonError(w, clockErrorStatus(err), err.Error())
		return
	}
	a.json(w, http.StatusOK, map[string]any{
		"ok":      true,
		"message": message,
		"record":  recordPayload(record),
	})
}

type syncEntry struct {
	Direction  string   `json:"direction"`
	CapturedAt string   `json:"captured_at"`
	Lat        *float64 `json:"lat"`
	Lng        *float64 `json:"lng"`
	Accuracy   *float64 `json:"accuracy"`
	Selfie     string   `json:"selfie"` // data URL or raw base64
	SelfieName string   `json:"selfie_name"`
}

type syncRequest struct {
	Entries []syncEntry `json:"entries"`
}

// AttendanceSync accepts queued offline clock events (POST /attendance/sync).
func (a *App) AttendanceSync(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)

	var payload syncRequest
	body, err := io.ReadAll(io.LimitReader(r.Body, 40<<20))
	if err != nil {
		a.jsonError(w, http.StatusBadRequest, "Gagal membaca payload.")
		return
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		a.jsonError(w, http.StatusBadRequest, "Payload tidak valid.")
		return
	}
	if len(payload.Entries) == 0 {
		a.json(w, http.StatusOK, map[string]any{"ok": true, "results": []any{}})
		return
	}

	type result struct {
		Index   int    `json:"index"`
		OK      bool   `json:"ok"`
		Message string `json:"message"`
	}
	results := make([]result, 0, len(payload.Entries))

	for i, entry := range payload.Entries {
		var selfie []byte
		if entry.Selfie != "" {
			data, _, err := decodeDataPayload(entry.Selfie)
			if err != nil {
				results = append(results, result{Index: i, OK: false, Message: "Selfie tidak terbaca"})
				continue
			}
			selfie = data
		}

		req := clockRequest{
			Direction:   entry.Direction,
			CapturedAt:  parseTimeOr(entry.CapturedAt, time.Now()),
			Lat:         entry.Lat,
			Lng:         entry.Lng,
			Accuracy:    entry.Accuracy,
			SelfieBytes: selfie,
			SelfieName:  entry.SelfieName,
		}

		_, message, err := a.processClock(r, principal, req, "offline_sync")
		if err != nil {
			results = append(results, result{Index: i, OK: false, Message: err.Error()})
			continue
		}
		results = append(results, result{Index: i, OK: true, Message: message})
	}

	a.json(w, http.StatusOK, map[string]any{"ok": true, "results": results})
}

// AttendanceRecap is the HR recap + correction queue (GET /attendance/recap).
func (a *App) AttendanceRecap(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	filter := recapFilterFromQuery(r)

	page, perPage := pagination.Request(r.URL.Query())
	total, err := a.Attendance.CountRecap(r.Context(), principal.TenantID, filter)
	if err != nil {
		slog.Error("attendance: count recap", "err", err)
	}
	pager := pagination.New(page, perPage, total)
	filter.Limit, filter.Offset = pager.Limit(), pager.Offset()

	records, err := a.Attendance.Recap(r.Context(), principal.TenantID, filter)
	if err != nil {
		slog.Error("attendance: recap", "err", err)
		a.renderError(w, r, http.StatusInternalServerError, "Terjadi kesalahan", "Gagal memuat rekap absensi.")
		return
	}
	employees, err := a.HR.ListEmployees(r.Context(), principal.TenantID, hr.EmployeeFilter{})
	if err != nil {
		slog.Error("attendance: employees", "err", err)
		a.renderError(w, r, http.StatusInternalServerError, "Terjadi kesalahan", "Gagal memuat karyawan.")
		return
	}
	departments, _ := a.HR.ListDepartments(r.Context(), principal.TenantID)
	corrections, _ := a.Attendance.ListCorrections(r.Context(), principal.TenantID, "pending")

	view := views.AttendanceRecapPageData{
		Records:     records,
		Employees:   employees,
		Departments: departments,
		Corrections: corrections,
		Filter:      filter,
		Summary:     views.SummarizeAttendance(records),
		Pager:       pager,
		Query:       r.URL.Query(),
	}
	a.render(w, r, http.StatusOK, views.AttendanceRecapPage(a.page(r, "Rekap Absensi", "/attendance"), view))
}

// AttendanceExport streams the filtered recap as CSV (GET /attendance/export.csv).
func (a *App) AttendanceExport(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	records, err := a.Attendance.Recap(r.Context(), principal.TenantID, recapFilterFromQuery(r))
	if err != nil {
		slog.Error("attendance: export", "err", err)
		a.renderError(w, r, http.StatusInternalServerError, "Terjadi kesalahan", "Gagal mengekspor absensi.")
		return
	}

	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="absensi-%s.csv"`, time.Now().Format("20060102")))

	cw := csv.NewWriter(w)
	_ = cw.Write([]string{"Tanggal", "No. Karyawan", "Nama", "Departemen", "Shift", "Masuk", "Keluar", "Terlambat (menit)", "Status", "Sumber", "Jarak (m)", "Catatan"})
	for _, rec := range records {
		_ = cw.Write([]string{
			rec.WorkDate.Format("2006-01-02"), rec.EmployeeNo, rec.EmployeeNm, rec.Department, rec.ShiftName,
			formatClock(rec.ClockInAt), formatClock(rec.ClockOutAt), strconv.Itoa(rec.LateMinutes),
			attendance.StatusLabel(rec.Status), attendance.SourceLabel(rec.ClockInSource),
			formatDistance(rec.ClockInDistance), strings.Join(flagLabels(rec.AnomalyFlags), "; "),
		})
	}
	cw.Flush()
}

// AttendanceRecordEdit renders the HR correction form (GET /attendance/records/{id}).
func (a *App) AttendanceRecordEdit(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	id := parseInt64(chi.URLParam(r, "id"))
	if id == 0 {
		a.renderError(w, r, http.StatusNotFound, "Tidak ditemukan", "Catatan absensi tidak ditemukan.")
		return
	}

	record, err := a.Attendance.GetRecord(r.Context(), principal.TenantID, id)
	if err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, attendance.ErrNotFound) {
			status = http.StatusNotFound
		}
		a.renderError(w, r, status, "Tidak ditemukan", "Catatan absensi tidak ditemukan.")
		return
	}
	a.render(w, r, http.StatusOK, views.AttendanceRecordPage(a.page(r, "Koreksi Absensi", "/attendance"), views.AttendanceRecordData{Record: record}))
}

// AttendanceRecordUpdate applies an HR correction (POST /attendance/records/{id}).
func (a *App) AttendanceRecordUpdate(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	id := parseInt64(chi.URLParam(r, "id"))
	if err := r.ParseForm(); err != nil || id == 0 {
		a.renderError(w, r, http.StatusBadRequest, "Permintaan tidak valid", "Formulir tidak dapat dibaca.")
		return
	}

	loc := jakartaLocation()

	patch := attendance.RecordPatch{
		Status:      normalizeChoice(r.FormValue("status"), []string{"present", "late", "leave", "sick", "absent", "holiday", "day_off"}, "present"),
		LateMinutes: int(parseInt64(r.FormValue("late_minutes"))),
		Note:        strings.TrimSpace(r.FormValue("note")),
		Reason:      strings.TrimSpace(r.FormValue("reason")),
	}
	if t := parseLocalDateTime(r.FormValue("clock_in_at"), loc); t != nil {
		patch.ClockIn = t
	}
	if t := parseLocalDateTime(r.FormValue("clock_out_at"), loc); t != nil {
		patch.ClockOut = t
	}
	if patch.Reason == "" {
		patch.Reason = "Koreksi manual oleh HR"
	}

	if err := a.Attendance.UpdateByHR(r.Context(), principal.TenantID, id, a.attendanceActor(r), patch); err != nil {
		slog.Error("attendance: update", "err", err)
		a.flash(r, "danger", "Gagal menyimpan koreksi.")
	} else {
		a.flash(r, "success", "Koreksi absensi disimpan dan tercatat di jejak audit.")
	}
	http.Redirect(w, r, "/attendance/records/"+strconv.FormatInt(id, 10), http.StatusSeeOther)
}

// AttendanceCorrectionRequest lets an employee ask HR to fix their record
// (POST /attendance/corrections).
func (a *App) AttendanceCorrectionRequest(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	if err := r.ParseForm(); err != nil {
		a.renderError(w, r, http.StatusBadRequest, "Permintaan tidak valid", "Formulir tidak dapat dibaca.")
		return
	}

	employee, err := a.HR.GetEmployeeByUser(r.Context(), principal.TenantID, principal.UserID)
	if err != nil {
		a.flash(r, "danger", errNoEmployee.Error())
		http.Redirect(w, r, "/attendance", http.StatusSeeOther)
		return
	}

	loc := jakartaLocation()
	workDate, err := time.ParseInLocation("2006-01-02", strings.TrimSpace(r.FormValue("work_date")), loc)
	if err != nil {
		a.flash(r, "danger", "Tanggal koreksi tidak valid.")
		http.Redirect(w, r, "/attendance", http.StatusSeeOther)
		return
	}

	reason := strings.TrimSpace(r.FormValue("reason"))
	if reason == "" {
		a.flash(r, "danger", "Alasan koreksi wajib diisi.")
		http.Redirect(w, r, "/attendance", http.StatusSeeOther)
		return
	}

	clockIn := timeOnDate(workDate, r.FormValue("clock_in"), loc)
	clockOut := timeOnDate(workDate, r.FormValue("clock_out"), loc)
	if clockIn == nil && clockOut == nil {
		a.flash(r, "danger", "Isi minimal salah satu jam masuk atau keluar.")
		http.Redirect(w, r, "/attendance", http.StatusSeeOther)
		return
	}

	note := strings.TrimSpace(r.FormValue("note"))
	if err := a.Attendance.RequestCorrection(r.Context(), principal.TenantID, employee.ID, principal.UserID,
		workDate, reason, note, clockIn, clockOut); err != nil {
		slog.Error("attendance: correction request", "err", err)
		a.flash(r, "danger", "Gagal mengirim pengajuan koreksi.")
	} else {
		a.flash(r, "success", "Pengajuan koreksi terkirim. Menunggu persetujuan HR.")
	}
	http.Redirect(w, r, "/attendance", http.StatusSeeOther)
}

// AttendanceCorrectionDecide approves or rejects a queued correction
// (POST /attendance/corrections/{id}/decide).
func (a *App) AttendanceCorrectionDecide(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	id := parseInt64(chi.URLParam(r, "id"))
	if err := r.ParseForm(); err != nil || id == 0 {
		a.renderError(w, r, http.StatusBadRequest, "Permintaan tidak valid", "Formulir tidak dapat dibaca.")
		return
	}

	approve := r.FormValue("decision") == "approve"
	note := strings.TrimSpace(r.FormValue("note"))

	switch err := a.Attendance.DecideCorrection(r.Context(), principal.TenantID, id, a.attendanceActor(r), approve, note); {
	case err == nil:
		if approve {
			a.flash(r, "success", "Koreksi disetujui dan diterapkan.")
		} else {
			a.flash(r, "warning", "Koreksi ditolak.")
		}
	case errors.Is(err, attendance.ErrAlreadyDone):
		a.flash(r, "warning", "Pengajuan ini sudah diputuskan sebelumnya.")
	default:
		slog.Error("attendance: decide correction", "err", err)
		a.flash(r, "danger", "Gagal memproses pengajuan.")
	}
	http.Redirect(w, r, "/attendance/recap", http.StatusSeeOther)
}

// FileServe streams an uploaded file with tenant + permission checks
// (GET /files/{id}).
func (a *App) FileServe(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	id := parseInt64(chi.URLParam(r, "id"))
	if id == 0 {
		http.NotFound(w, r)
		return
	}

	info, err := a.Attendance.GetFile(r.Context(), principal.TenantID, id)
	if err != nil {
		http.NotFound(w, r)
		return
	}

	// hr.attendance.view is a self-service permission — everyone holds it for their
	// own data. Access is granted to: the uploader, HR (attendance or request
	// management), or the employee the attendance record belongs to.
	allowed := principal.Permissions.Has("hr.attendance.manage") ||
		principal.Permissions.Has("hr.request.manage") ||
		(info.UploadedBy != nil && *info.UploadedBy == principal.UserID)
	if !allowed {
		if employee, err := a.HR.GetEmployeeByUser(r.Context(), principal.TenantID, principal.UserID); err == nil {
			if own, err := a.Attendance.FileBelongsToEmployee(r.Context(), principal.TenantID, id, employee.ID); err == nil {
				allowed = own
			}
		}
	}
	if !allowed {
		a.renderError(w, r, http.StatusForbidden, "Akses ditolak", "Anda tidak berhak membuka berkas ini.")
		return
	}

	f, err := a.Files.Open(r.Context(), info.StorageKey)
	if err != nil {
		slog.Error("files: open", "key", info.StorageKey, "err", err)
		http.NotFound(w, r)
		return
	}
	defer f.Close()

	w.Header().Set("Content-Type", info.Mime)
	w.Header().Set("Cache-Control", "private, max-age=3600")
	_, _ = io.Copy(w, f)
}

// ---------------------------------------------------------------- helpers

func (a *App) json(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(payload); err != nil {
		slog.Error("json encode", "err", err)
	}
}

func (a *App) jsonError(w http.ResponseWriter, status int, message string) {
	a.json(w, status, map[string]any{"ok": false, "message": message})
}

func clockErrorStatus(err error) int {
	switch {
	case errors.Is(err, errAlreadyClockedIn), errors.Is(err, errNoOpenRecord):
		return http.StatusConflict
	case errors.Is(err, errNoEmployee), errors.Is(err, errInactiveEmployee),
		errors.Is(err, errSelfieRequired), errors.Is(err, errOutsideGeofence), errors.Is(err, errBadSelfie):
		return http.StatusBadRequest
	default:
		return http.StatusInternalServerError
	}
}

func recordPayload(rec attendance.Record) map[string]any {
	loc := jakartaLocation()
	payload := map[string]any{
		"id":              rec.ID,
		"work_date":       rec.WorkDate.Format("2006-01-02"),
		"status":          rec.Status,
		"status_label":    attendance.StatusLabel(rec.Status),
		"late_minutes":    rec.LateMinutes,
		"geofence_state":  rec.GeofenceState,
		"anomaly_flags":   rec.AnomalyFlags,
		"clock_in_source": attendance.SourceLabel(rec.ClockInSource),
	}
	if rec.ClockInAt != nil {
		payload["clock_in_at"] = rec.ClockInAt.In(loc).Format("15:04")
	}
	if rec.ClockOutAt != nil {
		payload["clock_out_at"] = rec.ClockOutAt.In(loc).Format("15:04")
	}
	if rec.ClockInDistance != nil {
		payload["distance_m"] = int(*rec.ClockInDistance)
	}
	return payload
}

func (a *App) attendanceActor(r *http.Request) attendance.ActorInfo {
	info := a.actor(r)
	return attendance.ActorInfo{ID: info.ID, Name: info.Name, IP: info.IP, UserAgent: info.UserAgent}
}

func recapFilterFromQuery(r *http.Request) attendance.RecapFilter {
	loc := jakartaLocation()
	now := time.Now().In(loc)

	from, err := time.ParseInLocation("2006-01-02", r.URL.Query().Get("from"), loc)
	if err != nil {
		from = time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, loc)
	}
	to, err := time.ParseInLocation("2006-01-02", r.URL.Query().Get("to"), loc)
	if err != nil {
		to = now
	}
	if to.Before(from) {
		from, to = to, from
	}
	return attendance.RecapFilter{
		From:         from,
		To:           to,
		EmployeeID:   parseInt64(r.URL.Query().Get("employee")),
		DepartmentID: parseInt64(r.URL.Query().Get("dept")),
		Status:       r.URL.Query().Get("status"),
	}
}

func jakartaLocation() *time.Location {
	loc, err := time.LoadLocation("Asia/Jakarta")
	if err != nil {
		return time.FixedZone("WIB", 7*3600)
	}
	return loc
}

func selfieKind(direction string) string {
	if direction == "out" {
		return "selfie_out"
	}
	return "selfie_in"
}

func normalizeSelfieMime(data []byte, declared string) (mime string, ext string, err error) {
	sniffed := http.DetectContentType(data)
	switch {
	case strings.HasPrefix(sniffed, "image/jpeg"), strings.HasPrefix(declared, "image/jpeg"):
		return "image/jpeg", "jpg", nil
	case strings.HasPrefix(sniffed, "image/png"), strings.HasPrefix(declared, "image/png"):
		return "image/png", "png", nil
	case strings.HasPrefix(sniffed, "image/webp"), strings.HasPrefix(declared, "image/webp"):
		return "image/webp", "webp", nil
	default:
		return "", "", errBadSelfie
	}
}

func decodeDataPayload(s string) ([]byte, string, error) {
	if strings.HasPrefix(s, "data:") {
		comma := strings.Index(s, ",")
		if comma < 0 {
			return nil, "", errors.New("payload data tidak valid")
		}
		meta := s[len("data:"):comma]
		mime := strings.SplitN(meta, ";", 2)[0]
		raw, err := base64.StdEncoding.DecodeString(s[comma+1:])
		return raw, mime, err
	}
	raw, err := base64.StdEncoding.DecodeString(s)
	return raw, "image/jpeg", err
}

func parseTimeOr(value string, fallback time.Time) time.Time {
	if t, err := time.Parse(time.RFC3339, value); err == nil {
		return t
	}
	if t, err := time.Parse(time.RFC3339Nano, value); err == nil {
		return t
	}
	return fallback
}

func parseOptionalFloat(value string) *float64 {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil
	}
	f, err := strconv.ParseFloat(value, 64)
	if err != nil {
		return nil
	}
	return &f
}

// parseLocalDateTime reads a datetime-local input as Jakarta wall time.
func parseLocalDateTime(value string, loc *time.Location) *time.Time {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil
	}
	for _, layout := range []string{"2006-01-02T15:04", "2006-01-02T15:04:05", "2006-01-02 15:04"} {
		if t, err := time.ParseInLocation(layout, value, loc); err == nil {
			return &t
		}
	}
	return nil
}

// timeOnDate turns an HH:MM input into a timestamp on the given date.
func timeOnDate(date time.Time, hhmm string, loc *time.Location) *time.Time {
	hhmm = strings.TrimSpace(hhmm)
	if len(hhmm) != 5 || hhmm[2] != ':' {
		return nil
	}
	t, err := time.ParseInLocation("15:04", hhmm, loc)
	if err != nil {
		return nil
	}
	combined := time.Date(date.Year(), date.Month(), date.Day(), t.Hour(), t.Minute(), 0, 0, loc)
	return &combined
}

func formatClock(t *time.Time) string {
	if t == nil {
		return ""
	}
	return t.In(jakartaLocation()).Format("15:04")
}

func formatDistance(d *float64) string {
	if d == nil {
		return ""
	}
	return strconv.Itoa(int(*d))
}

func flagLabels(flags []string) []string {
	out := make([]string, 0, len(flags))
	for _, f := range flags {
		out = append(out, attendance.FlagLabel(f))
	}
	return out
}
