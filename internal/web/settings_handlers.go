package web

import (
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	"axerp/internal/modules/requests"
	"axerp/internal/modules/settings"
	"axerp/web/views"
)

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
	if err := r.ParseForm(); err != nil {
		a.renderError(w, r, http.StatusBadRequest, "Permintaan tidak valid", "Formulir tidak dapat dibaca.")
		return
	}

	ctx, cancel := contextWithTimeout(r.Context())
	defer cancel()

	var (
		value any
		key   string
		err   error
	)

	switch section {
	case "company":
		key = settings.KeyCompany
		value = settings.Company{
			Name:      strings.TrimSpace(r.FormValue("name")),
			LegalName: strings.TrimSpace(r.FormValue("legal_name")),
			Address:   strings.TrimSpace(r.FormValue("address")),
			Phone:     strings.TrimSpace(r.FormValue("phone")),
			Email:     strings.TrimSpace(r.FormValue("email")),
			Website:   strings.TrimSpace(r.FormValue("website")),
			Timezone:  strings.TrimSpace(r.FormValue("timezone")),
		}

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
		a.flash(r, "success", "Pengaturan disimpan.")
	}
	http.Redirect(w, r, "/settings#"+section, http.StatusSeeOther)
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
