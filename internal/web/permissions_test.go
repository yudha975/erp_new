package web_test

import (
	"context"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"testing"

	"axerp/internal/platform/config"
	"axerp/internal/platform/db"
	"axerp/internal/web"
)

// The permission matrix. It boots the real application against the throwaway test database
// and asks each seeded role for pages and actions, so a route guard that is missing,
// misnamed, or attached to the wrong permission fails here rather than in production.
//
//	psql -d postgres -f db/setup_test.sql
//	MIGRATE_DATABASE_URL=...axerp_test go run ./cmd/migrate
//	DATABASE_URL=...axerp_test go run ./cmd/seed
//	TEST_DATABASE_URL=... TEST_OWNER_URL=... go test ./internal/web/ -run Permissions
//
// It depends on the seeded roles and their demo passwords, which is acceptable for a
// throwaway database and is why the surrounding audit also probes by hand.
func TestPermissions(t *testing.T) {
	appURL := os.Getenv("TEST_DATABASE_URL")
	ownerURL := os.Getenv("TEST_OWNER_URL")
	if appURL == "" || ownerURL == "" {
		t.Skip("set TEST_DATABASE_URL and TEST_OWNER_URL to run the permission matrix")
	}

	ctx := context.Background()
	database, err := db.New(ctx, appURL)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer database.Close()

	application, err := web.NewApp(config.Config{
		Env:                "test",
		DatabaseURL:        appURL,
		MigrateDatabaseURL: ownerURL,
		SessionSecret:      "test-session-secret-not-used-in-production-32",
		CSRFSecret:         "test-csrf-secret-not-used-in-production-32b",
		StorageRoot:        os.TempDir() + "/axerp-test-uploads",
	}, database)
	if err != nil {
		t.Fatalf("build app: %v", err)
	}

	server := httptest.NewServer(application.Router)
	defer server.Close()

	// Pages a role may open, and pages it must be refused.
	cases := []struct {
		name string
		user string
		pass string
		// want200 are paths the role must be able to open.
		want200 []string
		// want403 are paths it must be refused outright.
		want403 []string
		// postsAllowed are actions it must be allowed to reach (any status but 403).
		postsAllowed []string
		// postsDenied are actions it must not reach.
		postsDenied []string
	}{
		{
			name: "owner", user: "owner", pass: "admin123",
			want200: []string{"/dashboard", "/reports", "/bonuses", "/fees", "/my-fees",
				"/inventory", "/inventory/new", "/assets", "/assets/new", "/work-orders"},
		},
		{
			name: "technician", user: "teknisi", pass: "tek123",
			// Field work only: their jobs, materials, notes, their own fees.
			want200: []string{"/dashboard", "/work-orders", "/my-fees", "/assets", "/inventory",
				"/inventory/1", "/tickets"},
			// Office surfaces and the master-data screens are closed to them.
			want403: []string{"/bonuses", "/fees", "/reports", "/assets/new", "/assets/master",
				"/inventory/new", "/inventory/master", "/customers/new", "/customers/packages",
				"/customers/import", "/sales-orders", "/employees", "/roles"},
			postsAllowed: []string{"/work-orders/999999/materials", "/work-orders/999999/notes"},
			postsDenied: []string{"/work-orders/999999/schedule", "/work-orders/999999/activate",
				"/work-orders/999999/technical", "/work-orders/999999/cancel",
				"/work-orders/999999/assets", "/inventory/stock", "/assets/999999"},
		},
		{
			name: "admin_cs", user: "cs", pass: "cs123",
			want200: []string{"/customers/new", "/customers/packages", "/customers/import",
				"/sales-orders", "/work-orders", "/bonuses", "/fees", "/my-fees"},
			// Admin/CS moves stock but does not own the item master.
			want403:      []string{"/inventory/new", "/inventory/master", "/assets/new", "/assets/master", "/roles"},
			postsAllowed: []string{"/fees/payouts/999999/approve"},
			postsDenied:  []string{"/fees/payouts/999999/pay", "/fees/payouts/999999/void"},
		},
		{
			name: "hr_admin", user: "hr", pass: "hr123",
			want200: []string{"/employees", "/payroll", "/bonuses", "/fees", "/reports", "/my-fees"},
			want403: []string{"/customers", "/inventory", "/assets", "/roles", "/users"},
			// HR sees fee data but neither approves nor pays it out.
			postsDenied: []string{"/fees/payouts/999999/approve", "/fees/payouts/999999/pay"},
		},
		{
			name: "staff", user: "staff", pass: "staff123",
			want200: []string{"/dashboard", "/attendance", "/requests", "/my-fees", "/profile"},
			want403: []string{"/employees", "/reports", "/bonuses", "/fees", "/inventory", "/assets",
				"/customers", "/work-orders", "/roles", "/users"},
			postsDenied: []string{"/inventory/stock", "/bonuses", "/fees/entitlements"},
		},
		{
			name: "freelance", user: "freelance", pass: "free123",
			want200: []string{"/work-orders", "/tickets", "/my-fees", "/attendance"},
			want403: []string{"/bonuses", "/fees", "/reports", "/inventory", "/assets", "/customers",
				"/customers/new", "/sales-orders"},
			postsDenied: []string{"/work-orders/999999/materials", "/work-orders/999999/notes"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			client, token := signIn(t, server.URL, tc.user, tc.pass)

			for _, path := range tc.want200 {
				if code := get(t, client, server.URL+path); code != http.StatusOK {
					t.Errorf("GET %s as %s = %d, want 200", path, tc.name, code)
				}
			}
			for _, path := range tc.want403 {
				if code := get(t, client, server.URL+path); code != http.StatusForbidden {
					t.Errorf("GET %s as %s = %d, want 403", path, tc.name, code)
				}
			}
			for _, path := range tc.postsAllowed {
				code := post(t, client, server.URL+path, token)
				if code == http.StatusForbidden {
					t.Errorf("POST %s as %s = 403, but this role is supposed to reach it", path, tc.name)
				}
			}
			for _, path := range tc.postsDenied {
				if code := post(t, client, server.URL+path, token); code != http.StatusForbidden {
					t.Errorf("POST %s as %s = %d, want 403", path, tc.name, code)
				}
			}
		})
	}
}

// signIn logs in and returns a client whose jar holds the session, plus that session's
// CSRF token. Tokens are session-bound, so every role needs its own.
func signIn(t *testing.T, base, user, pass string) (*http.Client, string) {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatalf("cookie jar: %v", err)
	}
	// Do not follow redirects: the login reply itself is the assertion (303), and a
	// followed redirect would also hide a 303 that should have been a 403.
	client := &http.Client{
		Jar:           jar,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}

	token := csrfFrom(t, client, base+"/login")
	form := url.Values{"csrf_token": {token}, "username": {user}, "password": {pass}}
	resp, err := client.PostForm(base+"/login", form)
	if err != nil {
		t.Fatalf("login %s: %v", user, err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("login %s = %d, want 303", user, resp.StatusCode)
	}

	// A page this role can open, to pick up its session's token for the POST probes.
	token = csrfFrom(t, client, base+"/profile")
	if token == "" {
		t.Fatalf("%s: no CSRF token found after login", user)
	}
	return client, token
}

var csrfRe = regexp.MustCompile(`name="csrf_token" value="([^"]+)"`)

func csrfFrom(t *testing.T, client *http.Client, page string) string {
	t.Helper()
	resp, err := client.Get(page)
	if err != nil {
		t.Fatalf("GET %s: %v", page, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		t.Fatalf("read %s: %v", page, err)
	}
	if m := csrfRe.FindSubmatch(body); m != nil {
		return string(m[1])
	}
	return ""
}

func get(t *testing.T, client *http.Client, target string) int {
	t.Helper()
	resp, err := client.Get(target)
	if err != nil {
		t.Fatalf("GET %s: %v", target, err)
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
	resp.Body.Close()
	return resp.StatusCode
}

// post sends a form with only the CSRF token: handlers reject it for missing fields, which
// is fine — the status we care about is whether the permission layer let it through.
func post(t *testing.T, client *http.Client, target, token string) int {
	t.Helper()
	resp, err := client.PostForm(target, url.Values{"csrf_token": {token}})
	if err != nil {
		t.Fatalf("POST %s: %v", target, err)
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
	resp.Body.Close()
	return resp.StatusCode
}
