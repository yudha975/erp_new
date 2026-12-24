package web

import (
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	"axerp/internal/modules/identity"
	"axerp/web/views"
)

var roleCodePattern = regexp.MustCompile(`^[a-z][a-z0-9_]{2,31}$`)

// RolesList renders the role/permission matrix (GET /roles).
func (a *App) RolesList(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	roles, err := a.Identity.ListRoles(r.Context(), principal.TenantID)
	if err != nil {
		slog.Error("roles: list", "err", err)
		a.renderError(w, r, http.StatusInternalServerError, "Terjadi kesalahan", "Gagal memuat daftar peran.")
		return
	}
	a.render(w, r, http.StatusOK, views.RolesPage(
		a.page(r, "Peran & Hak Akses", "/roles"), roles, principal.Permissions.Has("sys.role.manage")))
}

// RoleCreate adds a custom role (POST /roles).
func (a *App) RoleCreate(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	if err := r.ParseForm(); err != nil {
		a.renderError(w, r, http.StatusBadRequest, "Permintaan tidak valid", "Formulir tidak dapat dibaca.")
		return
	}

	code := strings.ToLower(strings.TrimSpace(r.FormValue("code")))
	name := strings.TrimSpace(r.FormValue("name"))
	description := strings.TrimSpace(r.FormValue("description"))

	switch {
	case !roleCodePattern.MatchString(code):
		a.flash(r, "danger", "Kode peran harus huruf kecil, angka, atau garis bawah (3–32 karakter).")
	case name == "":
		a.flash(r, "danger", "Nama peran wajib diisi.")
	default:
		if _, err := a.Identity.CreateRole(r.Context(), principal.TenantID, a.actor(r), code, name, description); err != nil {
			if err == identity.ErrConflict {
				a.flash(r, "danger", "Kode peran sudah dipakai.")
			} else {
				slog.Error("role create", "err", err)
				a.flash(r, "danger", "Gagal menyimpan peran.")
			}
			break
		}
		a.flash(r, "success", "Peran "+name+" dibuat.")
	}
	http.Redirect(w, r, "/roles", http.StatusSeeOther)
}

// RoleUpdate renames a role (POST /roles/{id}).
func (a *App) RoleUpdate(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	id := parseInt64(chi.URLParam(r, "id"))
	if err := r.ParseForm(); err != nil || id == 0 {
		a.renderError(w, r, http.StatusBadRequest, "Permintaan tidak valid", "Formulir tidak dapat dibaca.")
		return
	}
	name := strings.TrimSpace(r.FormValue("name"))
	if name == "" {
		a.flash(r, "danger", "Nama peran wajib diisi.")
		http.Redirect(w, r, "/roles", http.StatusSeeOther)
		return
	}
	if err := a.Identity.UpdateRole(r.Context(), principal.TenantID, id, a.actor(r), name,
		strings.TrimSpace(r.FormValue("description"))); err != nil {
		slog.Error("role update", "err", err)
		a.flash(r, "danger", "Gagal menyimpan peran.")
	} else {
		a.flash(r, "success", "Peran diperbarui.")
	}
	http.Redirect(w, r, "/roles", http.StatusSeeOther)
}

// RolePermissionsSave replaces a role's permission set (POST /roles/{id}/permissions).
func (a *App) RolePermissionsSave(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	id := parseInt64(chi.URLParam(r, "id"))
	if err := r.ParseForm(); err != nil || id == 0 {
		a.renderError(w, r, http.StatusBadRequest, "Permintaan tidak valid", "Formulir tidak dapat dibaca.")
		return
	}

	keys := r.Form["perm"]
	if err := a.Identity.SetRolePermissions(r.Context(), principal.TenantID, id, a.actor(r), keys); err != nil {
		if err == identity.ErrSystemRow {
			a.flash(r, "danger", "Hak akses peran Owner tidak dapat diubah.")
		} else {
			slog.Error("role permissions", "err", err)
			a.flash(r, "danger", "Gagal menyimpan hak akses peran.")
		}
	} else {
		a.flash(r, "success", "Hak akses peran disimpan.")
	}
	http.Redirect(w, r, "/roles", http.StatusSeeOther)
}

// RoleDelete removes a custom role (POST /roles/{id}/delete).
func (a *App) RoleDelete(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	id := parseInt64(chi.URLParam(r, "id"))
	if id == 0 {
		a.renderError(w, r, http.StatusBadRequest, "Permintaan tidak valid", "Peran tidak ditemukan.")
		return
	}

	switch err := a.Identity.DeleteRole(r.Context(), principal.TenantID, id, a.actor(r)); {
	case err == nil:
		a.flash(r, "success", "Peran dihapus.")
	case err == identity.ErrSystemRow:
		a.flash(r, "danger", "Peran bawaan sistem tidak dapat dihapus.")
	case err == identity.ErrConflict:
		a.flash(r, "danger", "Peran masih dipakai pengguna. Lepaskan dulu dari semua pengguna.")
	default:
		slog.Error("role delete", "err", err)
		a.flash(r, "danger", "Gagal menghapus peran.")
	}
	http.Redirect(w, r, "/roles", http.StatusSeeOther)
}

var _ = strconv.Itoa
