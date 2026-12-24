package web

import (
	"axerp/internal/platform/period"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"axerp/internal/modules/hr"
	"axerp/internal/modules/identity"
	"axerp/internal/platform/auth"
	"axerp/internal/platform/authn"
	"axerp/web/views"
)

// Dashboard renders the KPI overview (GET /dashboard).
func (a *App) Dashboard(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	mode := period.Parse(query.Get("period"))
	rng := period.For(mode, period.ParseKey(query.Get("ref"), jakartaLocation(), time.Now().In(jakartaLocation())))

	a.render(w, r, http.StatusOK, views.Dashboard(a.page(r, "Dashboard", "/dashboard"),
		a.dashboardData(r.Context(), a.principal(r).TenantID, rng)))
}

// Profile shows the signed-in user's own account (GET /profile).
func (a *App) Profile(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	user, err := a.Identity.GetUser(r.Context(), principal.TenantID, principal.UserID)
	if err != nil {
		slog.Error("profile: load user", "err", err)
		a.renderError(w, r, http.StatusInternalServerError, "Terjadi kesalahan", "Gagal memuat profil.")
		return
	}
	a.render(w, r, http.StatusOK, views.ProfilePage(a.page(r, "Profil Saya", "/profile"), user, a.employeeForUser(r, principal)))
}

// employeeForUser loads the caller's employment record for the self-service card.
func (a *App) employeeForUser(r *http.Request, principal authn.Principal) *hr.Employee {
	employee, err := a.HR.GetEmployeeByUser(r.Context(), principal.TenantID, principal.UserID)
	if err != nil {
		if !errors.Is(err, hr.ErrNotFound) {
			slog.Error("profile: employee lookup", "err", err)
		}
		return nil
	}
	return &employee
}

// ProfileUpdate saves name/email/phone for the signed-in user (POST /profile).
func (a *App) ProfileUpdate(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	if err := r.ParseForm(); err != nil {
		a.renderError(w, r, http.StatusBadRequest, "Permintaan tidak valid", "Formulir tidak dapat dibaca.")
		return
	}

	name := strings.TrimSpace(r.FormValue("name"))
	if name == "" {
		a.flash(r, "danger", "Nama wajib diisi.")
		http.Redirect(w, r, "/profile", http.StatusSeeOther)
		return
	}

	// Reload the current roles so a self-edit never drops them.
	current, err := a.Identity.GetUser(r.Context(), principal.TenantID, principal.UserID)
	if err != nil {
		slog.Error("profile: load user", "err", err)
		a.renderError(w, r, http.StatusInternalServerError, "Terjadi kesalahan", "Gagal menyimpan profil.")
		return
	}

	err = a.Identity.UpdateUser(r.Context(), principal.TenantID, principal.UserID, a.actor(r), identity.UpdateUserInput{
		Email:    strings.TrimSpace(r.FormValue("email")),
		Phone:    strings.TrimSpace(r.FormValue("phone")),
		Name:     name,
		IsActive: current.IsActive,
		RoleIDs:  current.RoleIDs,
	})
	if err != nil {
		slog.Error("profile: update", "err", err)
		a.flash(r, "danger", "Gagal menyimpan profil.")
	} else {
		a.flash(r, "success", "Profil diperbarui.")
	}
	http.Redirect(w, r, "/profile", http.StatusSeeOther)
}

// PasswordForm renders the change-password page (GET /profile/password).
func (a *App) PasswordForm(w http.ResponseWriter, r *http.Request) {
	forced := a.principal(r).MustChangePassword
	a.render(w, r, http.StatusOK, views.PasswordPage(a.page(r, "Ganti Password", "/profile/password"), forced))
}

// PasswordChange validates and stores a new password (POST /profile/password).
func (a *App) PasswordChange(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	if err := r.ParseForm(); err != nil {
		a.renderError(w, r, http.StatusBadRequest, "Permintaan tidak valid", "Formulir tidak dapat dibaca.")
		return
	}

	current := r.FormValue("current_password")
	next := r.FormValue("new_password")
	confirm := r.FormValue("confirm_password")

	fail := func(msg string) {
		a.flash(r, "danger", msg)
		http.Redirect(w, r, "/profile/password", http.StatusSeeOther)
	}

	if msg, ok := validatePassword(next, confirm); !ok {
		fail(msg)
		return
	}

	rec, found, err := a.Identity.LookupForAuth(r.Context(), principal.Username)
	if err != nil || !found {
		fail("Gagal memverifikasi akun.")
		return
	}
	if !auth.VerifyPassword(rec.PasswordHash, current) {
		fail("Password saat ini tidak cocok.")
		return
	}

	hash, err := auth.HashPassword(next)
	if err != nil {
		fail("Gagal mengenkripsi password.")
		return
	}
	if err := a.Identity.SetPassword(r.Context(), principal.TenantID, principal.UserID, a.actor(r),
		hash, false, "Mengganti password sendiri"); err != nil {
		slog.Error("password: set", "err", err)
		fail("Gagal menyimpan password.")
		return
	}

	a.flash(r, "success", "Password berhasil diganti.")
	http.Redirect(w, r, landingPath(a.principal(r).Permissions), http.StatusSeeOther)
}

func validatePassword(pw, confirm string) (string, bool) {
	if len(pw) < 8 {
		return "Password minimal 8 karakter.", false
	}
	if pw != confirm {
		return "Konfirmasi password tidak sama.", false
	}
	if strings.EqualFold(pw, "password") || strings.EqualFold(pw, "password123") {
		return "Password terlalu mudah ditebak.", false
	}
	return "", true
}
