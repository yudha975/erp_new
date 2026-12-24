package web

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"log/slog"
	"net/http"
	"strings"

	"axerp/web/views"
)

// CSRF protection: a synchronizer token stored in the server-side session and
// mirrored in every form (plus an X-CSRF-Token header for fetch calls).
//
// Scoped deliberately to the session rather than an origin/referer check: the
// app is also opened from embedded browsers and mobile webviews that strip
// Referer and sometimes Origin, and those must not be locked out. A token that
// is only readable by the same-origin page is the same guarantee without the
// false negatives.

// maxMultipartMemory matches the attachment limit used by the handlers.
const maxMultipartMemory = 8 << 20

const (
	csrfFieldName  = "csrf_token"
	csrfHeaderName = "X-CSRF-Token"
	csrfSessionKey = "csrf"
)

func (a *App) csrfToken(r *http.Request) string {
	if token := a.Sessions.GetString(r.Context(), csrfSessionKey); token != "" {
		return token
	}
	token := newRandomToken()
	a.Sessions.Put(r.Context(), csrfSessionKey, token)
	return token
}

func newRandomToken() string {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		// crypto/rand failing is fatal for session integrity; panic is handled by
		// the Recoverer middleware and surfaces as a 500.
		panic("csrf: rand: " + err.Error())
	}
	return base64.RawURLEncoding.EncodeToString(buf)
}

// csrfProtect rejects unsafe methods whose token does not match the session.
func (a *App) csrfProtect(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions, http.MethodTrace:
			a.csrfToken(r) // make sure a token exists for the rendered form
			next.ServeHTTP(w, r)
			return
		}

		// A machine caller has no session and therefore no CSRF token: scripts/backup.sh
		// authenticates with the shared bearer secret instead, which the backup endpoint
		// checks again with a constant-time compare. Only that one secret is honoured, and
		// only when it is configured — a browser form post to the same path still needs a
		// real CSRF token, so this is not a hole in the web UI.
		if secret := strings.TrimSpace(a.Cfg.BackupAlertToken); secret != "" {
			provided := strings.TrimSpace(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
			if provided != "" && subtle.ConstantTimeCompare([]byte(provided), []byte(secret)) == 1 {
				next.ServeHTTP(w, r)
				return
			}
		}

		expected := a.Sessions.GetString(r.Context(), csrfSessionKey)
		provided := r.Header.Get(csrfHeaderName)
		if provided == "" {
			// ParseForm does NOT read a multipart body, so uploads have to be
			// parsed as multipart or their token would look missing.
			if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
				if err := r.ParseMultipartForm(maxMultipartMemory); err == nil {
					provided = r.FormValue(csrfFieldName)
				}
			} else if err := r.ParseForm(); err == nil {
				provided = r.FormValue(csrfFieldName)
			}
		}

		if expected == "" || provided == "" ||
			subtle.ConstantTimeCompare([]byte(expected), []byte(provided)) != 1 {
			slog.Warn("csrf rejected", "path", r.URL.Path, "method", r.Method)
			a.render(w, r, http.StatusForbidden, views.ErrorPage(
				a.plainPage("Sesi kedaluwarsa"), http.StatusForbidden,
				"Sesi kedaluwarsa",
				"Token keamanan tidak valid. Muat ulang halaman lalu coba lagi."))
			return
		}

		next.ServeHTTP(w, r)
	})
}
