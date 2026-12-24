package web

import (
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"axerp/internal/modules/identity"
	"axerp/web/views"
)

const auditPageSize = 25

// AuditLog renders the audit trail with search and pagination (GET /audit-log).
func (a *App) AuditLog(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	search := strings.TrimSpace(r.URL.Query().Get("q"))
	page := 1
	if p, err := strconv.Atoi(r.URL.Query().Get("page")); err == nil && p > 0 {
		page = p
	}

	rows, total, err := a.Identity.AuditPage(r.Context(), principal.TenantID, identity.AuditFilter{
		Search:   search,
		Page:     page,
		PageSize: auditPageSize,
	})
	if err != nil {
		slog.Error("audit: list", "err", err)
		a.renderError(w, r, http.StatusInternalServerError, "Terjadi kesalahan", "Gagal memuat jejak audit.")
		return
	}

	pages := (total + auditPageSize - 1) / auditPageSize
	if pages < 1 {
		pages = 1
	}

	a.render(w, r, http.StatusOK,
		views.AuditPageView(a.page(r, "Jejak Audit", "/audit-log"), rows, search, page, pages, total))
}
