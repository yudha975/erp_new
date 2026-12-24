package web

import (
	"crypto/subtle"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
)

// BackupAlert receives the result of the nightly backup and announces it through the
// WhatsApp pipeline, so the outcome lands in the delivery log the operator already
// watches (client decision, 3 Oct 2026).
//
// It is called by scripts/backup.sh, not by a person: it authenticates with a shared
// bearer token instead of a session and cookie, and is registered outside the session
// middleware. With no token configured the endpoint does not exist at all.
func (a *App) BackupAlert(w http.ResponseWriter, r *http.Request) {
	token := strings.TrimSpace(a.Cfg.BackupAlertToken)
	if token == "" {
		http.NotFound(w, r)
		return
	}

	got := strings.TrimSpace(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
	if subtle.ConstantTimeCompare([]byte(got), []byte(token)) != 1 {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "formulir tidak dapat dibaca", http.StatusBadRequest)
		return
	}

	status := strings.TrimSpace(r.FormValue("status"))
	if status == "" {
		status = "TIDAK DIKETAHUI"
	}
	vars := map[string]string{
		"status": status,
		"file":   firstNonEmpty(r.FormValue("file"), "-"),
		"size":   firstNonEmpty(r.FormValue("size"), "-"),
		"rows":   firstNonEmpty(r.FormValue("rows"), "-"),
		"message": firstNonEmpty(r.FormValue("message"),
			"Tidak ada keterangan."),
	}

	// One tenant in practice; the alert is infrastructure, not tenant business data.
	var tenantID int64
	if err := a.DB.Pool.QueryRow(r.Context(),
		`SELECT id FROM tenants ORDER BY id LIMIT 1`).Scan(&tenantID); err != nil {
		slog.Error("backup alert: no tenant", "err", err)
		http.Error(w, "tidak ada tenant", http.StatusInternalServerError)
		return
	}

	queued, err := a.Notify.Enqueue(r.Context(), tenantID, "backup_result", vars, nil)
	if err != nil {
		slog.Error("backup alert: enqueue", "err", err)
		http.Error(w, "gagal menjadwalkan notifikasi", http.StatusInternalServerError)
		return
	}

	// queued==0 is normal when WhatsApp is switched off: the result is still accepted so a
	// disabled gateway never makes the backup job itself look failed.
	slog.Info("backup alert", "status", status, "file", vars["file"], "queued", queued)
	w.WriteHeader(http.StatusAccepted)
	_, _ = fmt.Fprintf(w, "queued=%d\n", queued)
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
