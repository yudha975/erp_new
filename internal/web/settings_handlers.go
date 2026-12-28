package web

import (
	"bytes"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"axerp/internal/modules/requests"
	"axerp/internal/modules/settings"
	"axerp/internal/platform/storage"
	"axerp/web/views"
)

const maxFaviconBytes = 2 << 20 // 2 MB

// SettingsPage renders every tenant setting group (GET /settings).
func (a *App) SettingsPage(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	all, err := a.Settings.Load(r.Context(), principal.TenantID)
	if err != nil {
		slog.Error("settings: load", "err", err)
		a.renderError(w, r, http.StatusInternalServerError, "Terjadi kesalahan", "Gagal memuat pengaturan.")
		return
	}
	flows, err := a.Requests.LoadFlows(r.Context(), principal.TenantID)
	if err != nil {
		slog.Error("settings: flows", "err", err)
	}
	roles, err := a.Identity.ListRoles(r.Context(), principal.TenantID)
	if err != nil {
		slog.Error("settings: roles", "err", err)
	}
	a.render(w, r, http.StatusOK, views.SettingsPage(
		a.page(r, "Pengaturan", "/settings"), all, flows, roles, principal.Permissions.Has("sys.settings.write")))
}

// SettingsSave persists one settings group (POST /settings/{section}).
func (a *App) SettingsSave(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	section := chi.URLParam(r, "section")
	if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
		if err := r.ParseMultipartForm(maxFaviconBytes + (1 << 20)); err != nil {
			a.renderError(w, r, http.StatusBadRequest, "Permintaan tidak valid", "Formulir atau berkas unggahan terlalu besar.")
			return
		}
	} else if err := r.ParseForm(); err != nil {
		a.renderError(w, r, http.StatusBadRequest, "Permintaan tidak valid", "Formulir tidak dapat dibaca.")
		return
	}

	ctx, cancel := contextWithTimeout(r.Context())
	defer cancel()

	var (
		value         any
		key           string
		err           error
		oldFaviconKey string
	)

	switch section {
	case "company":
		key = settings.KeyCompany
		existing, loadErr := a.Settings.Load(ctx, principal.TenantID)
		if loadErr != nil {
			slog.Error("settings: load existing company", "err", loadErr)
			a.flash(r, "danger", "Gagal membaca pengaturan perusahaan saat ini.")
			http.Redirect(w, r, "/settings#company", http.StatusSeeOther)
			return
		}
		company := settings.Company{
			Name:           strings.TrimSpace(r.FormValue("name")),
			LegalName:      strings.TrimSpace(r.FormValue("legal_name")),
			Address:        strings.TrimSpace(r.FormValue("address")),
			Phone:          strings.TrimSpace(r.FormValue("phone")),
			Email:          strings.TrimSpace(r.FormValue("email")),
			Website:        strings.TrimSpace(r.FormValue("website")),
			Timezone:       strings.TrimSpace(r.FormValue("timezone")),
			AppTitle:       strings.TrimSpace(r.FormValue("app_title")),
			HeaderTitle:    strings.TrimSpace(r.FormValue("header_title")),
			HeaderSubtitle: strings.TrimSpace(r.FormValue("header_subtitle")),
			FaviconKey:     existing.Company.FaviconKey,
			FaviconMime:    existing.Company.FaviconMime,
			FaviconVersion: existing.Company.FaviconVersion,
		}

		if r.FormValue("remove_favicon") != "" && company.FaviconKey != "" {
			oldFaviconKey = company.FaviconKey
			company.FaviconKey = ""
			company.FaviconMime = ""
			company.FaviconVersion = ""
		}

		if file, header, fileErr := r.FormFile("favicon"); fileErr == nil {
			defer file.Close()
			if header.Size > maxFaviconBytes {
				a.flash(r, "danger", "Ukuran favicon maksimal 2 MB.")
				http.Redirect(w, r, "/settings#company", http.StatusSeeOther)
				return
			}
			data, readErr := io.ReadAll(io.LimitReader(file, maxFaviconBytes+1))
			if readErr != nil || len(data) > maxFaviconBytes {
				a.flash(r, "danger", "Gagal membaca berkas favicon (maksimal 2 MB).")
				http.Redirect(w, r, "/settings#company", http.StatusSeeOther)
				return
			}
			ext, mime, ok := detectFaviconType(data)
			if !ok {
				a.flash(r, "danger", "Format favicon harus PNG, JPG, WEBP, GIF, atau ICO.")
				http.Redirect(w, r, "/settings#company", http.StatusSeeOther)
				return
			}
			storageKey := storage.NewKey(principal.TenantID, ext)
			if _, putErr := a.Files.Put(ctx, storageKey, bytes.NewReader(data)); putErr != nil {
				slog.Error("settings: save favicon", "err", putErr)
				a.flash(r, "danger", "Gagal menyimpan berkas favicon.")
				http.Redirect(w, r, "/settings#company", http.StatusSeeOther)
				return
			}
			if existing.Company.FaviconKey != "" && existing.Company.FaviconKey != storageKey {
				oldFaviconKey = existing.Company.FaviconKey
			}
			company.FaviconKey = storageKey
			company.FaviconMime = mime
			company.FaviconVersion = fmt.Sprintf("%d", time.Now().UnixNano())
		} else if fileErr != http.ErrMissingFile {
			slog.Error("settings: read favicon field", "err", fileErr)
			a.flash(r, "danger", "Gagal membaca unggahan favicon.")
			http.Redirect(w, r, "/settings#company", http.StatusSeeOther)
			return
		}
		value = company

	case "geofence":
		key = settings.KeyGeofence
		value = settings.Geofence{
			Enabled: r.FormValue("enabled") != "",
			Lat:     parseFloat(r.FormValue("lat")),
			Lng:     parseFloat(r.FormValue("lng")),
			RadiusM: int(parseInt64(r.FormValue("radius_m"))),
			Mode:    normalizeChoice(r.FormValue("mode"), []string{"flag", "block"}, "flag"),
		}

	case "payroll":
		key = settings.KeyPayroll
		divisor := int(parseInt64(r.FormValue("absence_divisor")))
		if divisor != 22 && divisor != 26 {
			divisor = 22
		}
		value = settings.Payroll{
			LateFineAmount: parseInt64(r.FormValue("late_fine_amount")),
			AbsenceDivisor: divisor,
			PayrollDay:     int(parseInt64(r.FormValue("payroll_day"))),
		}

	case "attendance":
		key = settings.KeyAttendance
		value = settings.Attendance{
			SelfieRequired: r.FormValue("selfie_required") != "",
			GraceMinutes:   int(parseInt64(r.FormValue("grace_minutes"))),
			OfflineRoles:   r.Form["offline_roles"],
		}

	case "numbering":
		// Fields are keyed per code (seq_prefix_<code>) so checkbox rows cannot
		// shift the alignment the way parallel arrays would.
		codes := r.Form["seq_code"]
		seqs := make([]settings.Sequence, 0, len(codes))
		for _, code := range codes {
			padding := int(parseInt64(r.FormValue("seq_padding_" + code)))
			if padding < 1 || padding > 10 {
				padding = 4
			}
			seqs = append(seqs, settings.Sequence{
				Code:        code,
				Prefix:      strings.ToUpper(strings.TrimSpace(r.FormValue("seq_prefix_" + code))),
				Padding:     padding,
				ResetYearly: r.FormValue("seq_reset_"+code) != "",
			})
		}
		err = a.Settings.SaveSequences(ctx, principal.TenantID, a.settingsActor(r), seqs)

	case "approvals":
		flows := map[string][]string{}
		for _, requestType := range []string{requests.TypeLeave, requests.TypeClaim, requests.TypeKasbon} {
			levels := make([]string, 0, 3)
			for _, level := range r.Form["flow_"+requestType] {
				if level = strings.TrimSpace(level); level != "" {
					levels = append(levels, level)
				}
			}
			flows[requestType] = levels
		}
		if err := requests.ValidateFlows(flows); err != nil {
			a.flash(r, "danger", err.Error())
			http.Redirect(w, r, "/settings#approvals", http.StatusSeeOther)
			return
		}
		err = a.Requests.SaveFlows(ctx, principal.TenantID, a.requestsActor(r), flows)

	default:
		a.renderError(w, r, http.StatusNotFound, "Tidak ditemukan", "Bagian pengaturan tidak dikenal.")
		return
	}

	if err == nil && value != nil {
		err = a.Settings.SaveSection(ctx, principal.TenantID, key, value, a.settingsActor(r))
	}
	if err != nil {
		slog.Error("settings: save", "section", section, "err", err)
		a.flash(r, "danger", "Gagal menyimpan pengaturan.")
	} else {
		if section == "company" {
			a.invalidateCompanyCache(principal.TenantID)
			if oldFaviconKey != "" {
				if delErr := a.Files.Delete(ctx, oldFaviconKey); delErr != nil {
					slog.Warn("settings: delete old favicon", "key", oldFaviconKey, "err", delErr)
				}
			}
		}
		a.flash(r, "success", "Pengaturan disimpan.")
	}
	http.Redirect(w, r, "/settings#"+section, http.StatusSeeOther)
}

// BrandingFavicon serves the active tenant's uploaded favicon/app icon
// (GET /branding/favicon). Authenticated requests use the session's tenant;
// unauthenticated pages such as /login fall back to the first active tenant.
func (a *App) BrandingFavicon(w http.ResponseWriter, r *http.Request) {
	tenantID := a.Sessions.GetInt64(r.Context(), sessionTenantID)
	if tenantID <= 0 {
		tenantID = a.defaultTenantID(r.Context())
	}
	if tenantID <= 0 {
		http.NotFound(w, r)
		return
	}
	company := a.companySettings(r.Context(), tenantID)
	if strings.TrimSpace(company.FaviconKey) == "" {
		http.NotFound(w, r)
		return
	}
	f, err := a.Files.Open(r.Context(), company.FaviconKey)
	if err != nil {
		slog.Warn("branding: open favicon", "key", company.FaviconKey, "err", err)
		http.NotFound(w, r)
		return
	}
	defer f.Close()

	mime := strings.TrimSpace(company.FaviconMime)
	if mime == "" {
		mime = "application/octet-stream"
	}
	w.Header().Set("Content-Type", mime)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "public, max-age=3600")
	_, _ = io.Copy(w, f)
}

func detectFaviconType(data []byte) (ext, mime string, ok bool) {
	if len(data) == 0 {
		return "", "", false
	}
	// ICO header: 00 00 01 00
	if len(data) >= 4 && data[0] == 0x00 && data[1] == 0x00 && data[2] == 0x01 && data[3] == 0x00 {
		return "ico", "image/x-icon", true
	}
	sniffed := http.DetectContentType(data)
	switch sniffed {
	case "image/png":
		return "png", "image/png", true
	case "image/jpeg":
		return "jpg", "image/jpeg", true
	case "image/webp":
		return "webp", "image/webp", true
	case "image/gif":
		return "gif", "image/gif", true
	default:
		return "", "", false
	}
}

func parseFloat(s string) float64 {
	f, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil {
		return 0
	}
	return f
}

func normalizeChoice(value string, allowed []string, fallback string) string {
	for _, a := range allowed {
		if value == a {
			return value
		}
	}
	return fallback
}
