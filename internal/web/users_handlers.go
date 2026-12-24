package web

import (
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	"axerp/internal/modules/identity"
	"axerp/internal/platform/auth"
	"axerp/internal/platform/pagination"
	"axerp/web/views"
)

var usernamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{2,31}$`)

// UsersList renders the user directory (GET /users).
func (a *App) UsersList(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	search := strings.TrimSpace(r.URL.Query().Get("q"))

	page, perPage := pagination.Request(r.URL.Query())
	total, err := a.Identity.CountUsers(r.Context(), principal.TenantID, search)
	if err != nil {
		slog.Error("users: count", "err", err)
	}
	pager := pagination.New(page, perPage, total)

	users, err := a.Identity.ListUsers(r.Context(), principal.TenantID, search, pager.Limit(), pager.Offset())
	if err != nil {
		slog.Error("users: list", "err", err)
		a.renderError(w, r, http.StatusInternalServerError, "Terjadi kesalahan", "Gagal memuat daftar pengguna.")
		return
	}
	roles, err := a.Identity.ListRoles(r.Context(), principal.TenantID)
	if err != nil {
		slog.Error("users: roles", "err", err)
		a.renderError(w, r, http.StatusInternalServerError, "Terjadi kesalahan", "Gagal memuat daftar peran.")
		return
	}
	a.render(w, r, http.StatusOK, views.UsersPage(
		a.page(r, "Pengguna", "/users"), users, roles, search, principal.Permissions.Has("sys.user.manage"), pager, r.URL.Query()))
}

// UserDetail renders one user: profile, roles and per-user overrides (GET /users/{id}).
func (a *App) UserDetail(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	id := parseInt64(chi.URLParam(r, "id"))
	if id == 0 {
		a.renderError(w, r, http.StatusNotFound, "Tidak ditemukan", "Pengguna tidak ditemukan.")
		return
	}

	user, err := a.Identity.GetUser(r.Context(), principal.TenantID, id)
	if err != nil {
		status := http.StatusInternalServerError
		if err == identity.ErrNotFound {
			status = http.StatusNotFound
		}
		a.renderError(w, r, status, "Tidak ditemukan", "Pengguna tidak ditemukan.")
		return
	}
	roles, err := a.Identity.ListRoles(r.Context(), principal.TenantID)
	if err != nil {
		slog.Error("user detail: roles", "err", err)
		a.renderError(w, r, http.StatusInternalServerError, "Terjadi kesalahan", "Gagal memuat peran.")
		return
	}
	a.render(w, r, http.StatusOK, views.UserDetailPage(
		a.page(r, "Detail Pengguna", "/users"), user, roles, principal.Permissions.Has("sys.user.manage")))
}

// UserCreate adds a user with a temporary password (POST /users).
func (a *App) UserCreate(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	if err := r.ParseForm(); err != nil {
		a.renderError(w, r, http.StatusBadRequest, "Permintaan tidak valid", "Formulir tidak dapat dibaca.")
		return
	}

	username := strings.ToLower(strings.TrimSpace(r.FormValue("username")))
	name := strings.TrimSpace(r.FormValue("name"))
	email := strings.TrimSpace(r.FormValue("email"))
	phone := strings.TrimSpace(r.FormValue("phone"))
	password := r.FormValue("password")
	roleIDs := formInt64List(r.Form["roles"])

	switch {
	case !usernamePattern.MatchString(username):
		a.flash(r, "danger", "Username harus 3–32 karakter: huruf kecil, angka, titik, garis bawah, atau strip.")
	case name == "":
		a.flash(r, "danger", "Nama wajib diisi.")
	case len(roleIDs) == 0:
		a.flash(r, "danger", "Pilih minimal satu peran.")
	default:
		if len(password) < 8 {
			a.flash(r, "danger", "Password awal minimal 8 karakter.")
			break
		}
		hash, err := auth.HashPassword(password)
		if err != nil {
			a.flash(r, "danger", "Gagal mengenkripsi password.")
			break
		}
		if _, err := a.Identity.CreateUser(r.Context(), principal.TenantID, a.actor(r), identity.CreateUserInput{
			Username: username, Email: email, Phone: phone, Name: name, RoleIDs: roleIDs,
		}, hash); err != nil {
			if err == identity.ErrConflict {
				a.flash(r, "danger", "Username sudah dipakai.")
				break
			}
			slog.Error("user create", "err", err)
			a.flash(r, "danger", "Gagal menyimpan pengguna.")
			break
		}
		a.flash(r, "success", "Pengguna "+name+" dibuat. Password harus diganti saat login pertama.")
	}

	http.Redirect(w, r, "/users", http.StatusSeeOther)
}

// UserUpdate saves profile fields and role assignments (POST /users/{id}).
func (a *App) UserUpdate(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	id := parseInt64(chi.URLParam(r, "id"))
	if err := r.ParseForm(); err != nil || id == 0 {
		a.renderError(w, r, http.StatusBadRequest, "Permintaan tidak valid", "Formulir tidak dapat dibaca.")
		return
	}

	name := strings.TrimSpace(r.FormValue("name"))
	if name == "" {
		a.flash(r, "danger", "Nama wajib diisi.")
		http.Redirect(w, r, "/users/"+strconv.FormatInt(id, 10), http.StatusSeeOther)
		return
	}

	if id == principal.UserID && r.FormValue("is_active") == "" {
		a.flash(r, "danger", "Anda tidak dapat menonaktifkan akun sendiri.")
		http.Redirect(w, r, "/users/"+strconv.FormatInt(id, 10), http.StatusSeeOther)
		return
	}

	err := a.Identity.UpdateUser(r.Context(), principal.TenantID, id, a.actor(r), identity.UpdateUserInput{
		Email:    strings.TrimSpace(r.FormValue("email")),
		Phone:    strings.TrimSpace(r.FormValue("phone")),
		Name:     name,
		IsActive: r.FormValue("is_active") != "",
		RoleIDs:  formInt64List(r.Form["roles"]),
	})
	if err != nil {
		slog.Error("user update", "err", err)
		a.flash(r, "danger", "Gagal menyimpan perubahan.")
	} else {
		a.flash(r, "success", "Perubahan disimpan.")
	}
	http.Redirect(w, r, "/users/"+strconv.FormatInt(id, 10), http.StatusSeeOther)
}

// UserResetPassword sets a temporary password and forces a change (POST /users/{id}/password).
func (a *App) UserResetPassword(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	id := parseInt64(chi.URLParam(r, "id"))
	if err := r.ParseForm(); err != nil || id == 0 {
		a.renderError(w, r, http.StatusBadRequest, "Permintaan tidak valid", "Formulir tidak dapat dibaca.")
		return
	}

	target := "/users/" + strconv.FormatInt(id, 10)
	password := r.FormValue("password")
	if len(password) < 8 {
		a.flash(r, "danger", "Password baru minimal 8 karakter.")
		http.Redirect(w, r, target, http.StatusSeeOther)
		return
	}

	hash, err := auth.HashPassword(password)
	if err != nil {
		a.flash(r, "danger", "Gagal mengenkripsi password.")
		http.Redirect(w, r, target, http.StatusSeeOther)
		return
	}
	if err := a.Identity.SetPassword(r.Context(), principal.TenantID, id, a.actor(r), hash, true,
		"Reset password oleh administrator"); err != nil {
		slog.Error("user reset password", "err", err)
		a.flash(r, "danger", "Gagal menyimpan password.")
	} else {
		a.flash(r, "success", "Password direset. Pengguna wajib menggantinya saat login.")
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

// UserPermissionsSave stores per-user grant/deny overrides (POST /users/{id}/permissions).
func (a *App) UserPermissionsSave(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	id := parseInt64(chi.URLParam(r, "id"))
	if err := r.ParseForm(); err != nil || id == 0 {
		a.renderError(w, r, http.StatusBadRequest, "Permintaan tidak valid", "Formulir tidak dapat dibaca.")
		return
	}

	var grants, denies []string
	for key, values := range r.Form {
		if !strings.HasPrefix(key, "perm:") || len(values) == 0 {
			continue
		}
		permKey := strings.TrimPrefix(key, "perm:")
		switch values[0] {
		case "grant":
			grants = append(grants, permKey)
		case "deny":
			denies = append(denies, permKey)
		}
	}

	if err := a.Identity.SetUserOverrides(r.Context(), principal.TenantID, id, a.actor(r), grants, denies); err != nil {
		slog.Error("user overrides", "err", err)
		a.flash(r, "danger", "Gagal menyimpan hak akses khusus.")
	} else {
		a.flash(r, "success", "Hak akses khusus disimpan.")
	}
	http.Redirect(w, r, "/users/"+strconv.FormatInt(id, 10), http.StatusSeeOther)
}
