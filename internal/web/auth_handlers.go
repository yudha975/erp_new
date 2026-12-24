package web

import (
	"log/slog"
	"net/http"
	"strings"
	"time"

	"axerp/internal/platform/audit"
	"axerp/internal/platform/auth"
	"axerp/internal/platform/db"
	"axerp/web/views"
)

const (
	maxLoginFailures = 5
	loginWindow      = 15 * time.Minute
)

// LoginPage renders the sign-in screen (GET /login).
func (a *App) LoginPage(w http.ResponseWriter, r *http.Request) {
	if a.Sessions.GetInt64(r.Context(), sessionUserID) != 0 {
		http.Redirect(w, r, "/dashboard", http.StatusSeeOther)
		return
	}
	notice := ""
	if r.URL.Query().Get("logout") == "1" {
		notice = "Anda telah keluar dari sistem."
	}
	a.render(w, r, http.StatusOK, views.LoginPage(a.guestPage(r, "Masuk"), "", "", notice))
}

// LoginSubmit authenticates a user (POST /login).
func (a *App) LoginSubmit(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		a.renderError(w, r, http.StatusBadRequest, "Permintaan tidak valid", "Formulir tidak dapat dibaca.")
		return
	}

	username := strings.TrimSpace(r.FormValue("username"))
	password := r.FormValue("password")
	ip := audit.ClientIP(r)

	reject := func(status int, msg string) {
		a.render(w, r, status, views.LoginPage(a.guestPage(r, "Masuk"), username, msg, ""))
	}

	if username == "" || password == "" {
		reject(http.StatusUnauthorized, "Username dan password wajib diisi.")
		return
	}

	failures, err := a.Identity.RecentFailures(r.Context(), username, ip, loginWindow)
	if err != nil {
		slog.Error("login: recent failures", "err", err)
	}
	if failures >= maxLoginFailures {
		_ = a.Identity.RecordLoginAttempt(r.Context(), username, ip, false)
		reject(http.StatusTooManyRequests,
			"Terlalu banyak percobaan gagal. Silakan coba lagi dalam 15 menit.")
		return
	}

	rec, found, err := a.Identity.LookupForAuth(r.Context(), username)
	if err != nil {
		slog.Error("login: lookup", "err", err)
		a.renderError(w, r, http.StatusInternalServerError, "Terjadi kesalahan", "Gagal memproses login.")
		return
	}

	if !found || !rec.IsActive || !auth.VerifyPassword(rec.PasswordHash, password) {
		_ = a.Identity.RecordLoginAttempt(r.Context(), username, ip, false)
		reject(http.StatusUnauthorized, "Username atau password salah. Silakan coba lagi.")
		return
	}

	_ = a.Identity.RecordLoginAttempt(r.Context(), username, ip, true)

	if err := a.Sessions.RenewToken(r.Context()); err != nil {
		slog.Error("login: renew token", "err", err)
	}
	a.Sessions.Put(r.Context(), sessionUserID, rec.ID)
	a.Sessions.Put(r.Context(), sessionTenantID, rec.TenantID)

	// Audit the successful sign-in inside the tenant boundary.
	if err := a.DB.WithTenant(r.Context(), rec.TenantID, func(q db.Querier) error {
		actorID := rec.ID
		return audit.Record(r.Context(), q, audit.Entry{
			TenantID: rec.TenantID, ActorID: &actorID, ActorName: rec.Name,
			Action: "auth.login", EntityType: "session", EntityID: rec.Username,
			Summary: "Masuk ke sistem", IP: ip, UserAgent: r.UserAgent(),
		})
	}); err != nil {
		slog.Error("login: audit", "err", err)
	}
	_ = a.Identity.TouchLogin(r.Context(), rec.TenantID, rec.ID)

	if rec.MustChangePassword {
		a.flash(r, "warning", "Password Anda baru diatur administrator. Silakan ganti terlebih dahulu.")
		http.Redirect(w, r, "/profile/password", http.StatusSeeOther)
		return
	}
	perms, err := a.Identity.EffectivePermissions(r.Context(), rec.TenantID, rec.ID)
	if err != nil {
		slog.Error("login: permissions", "err", err)
	}
	http.Redirect(w, r, landingPath(perms), http.StatusSeeOther)
}

// Logout destroys the session (POST /logout).
func (a *App) Logout(w http.ResponseWriter, r *http.Request) {
	if err := a.Sessions.Destroy(r.Context()); err != nil {
		slog.Error("logout: destroy", "err", err)
	}
	http.Redirect(w, r, "/login?logout=1", http.StatusSeeOther)
}

// ForgotPassword is a placeholder until the reset flow ships (needs WA/email).
func (a *App) ForgotPassword(w http.ResponseWriter, r *http.Request) {
	a.render(w, r, http.StatusOK, views.ForgotPasswordPage(a.guestPage(r, "Lupa Password")))
}

// Placeholder renders a not-yet-built module inside the real shell.
func (a *App) Placeholder(title string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		a.render(w, r, http.StatusOK, views.PlaceholderPage(a.page(r, title, r.URL.Path), title))
	}
}

func (a *App) renderError(w http.ResponseWriter, r *http.Request, status int, title, message string) {
	a.render(w, r, status, views.ErrorPage(a.page(r, title, ""), status, title, message))
}
