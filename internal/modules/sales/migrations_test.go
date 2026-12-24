package sales

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// TestFormListsMatchMigrations keeps the accepted form values in step with the
// database constraints. A value added to a migration but forgotten in the handler
// is silently replaced by the handler's fallback — that happened twice while
// building the registration marker, so it is checked mechanically now.
func TestFormListsMatchMigrations(t *testing.T) {
	dir := filepath.Join("..", "..", "..", "db", "migrations")

	cases := []struct {
		file      string
		constrain string
		want      []string
	}{
		{"0016_so_registration.up.sql", "sales_orders_payment_type_check", PaymentTypes()},
		{"0017_registration_payment.up.sql", "so_payments_kind_check", PaymentKinds()},
	}

	for _, tc := range cases {
		raw, err := os.ReadFile(filepath.Join(dir, tc.file))
		if err != nil {
			t.Fatalf("read %s: %v", tc.file, err)
		}
		sql := string(raw)

		idx := strings.Index(sql, tc.constrain)
		if idx < 0 {
			t.Fatalf("%s does not mention %s", tc.file, tc.constrain)
		}
		window := sql[idx:]
		if end := strings.Index(window, ");"); end > 0 {
			window = window[:end]
		}

		quoted := regexp.MustCompile(`'([a-z_]+)'`).FindAllStringSubmatch(window, -1)
		inDB := map[string]bool{}
		for _, m := range quoted {
			inDB[m[1]] = true
		}

		for _, want := range tc.want {
			if !inDB[want] {
				t.Errorf("%s: %s does not allow %q (the handler would accept a value the database rejects)",
					tc.file, tc.constrain, want)
			}
			delete(inDB, want)
		}
		for extra := range inDB {
			t.Errorf("%s: %s allows %q but the form never submits it",
				tc.file, tc.constrain, extra)
		}
	}
}
