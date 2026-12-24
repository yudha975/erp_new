package finance_test

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// TestCashRefTypesAreAllowed catches a class of bug that has already bitten this
// project twice: a value the code writes into a column whose allowed list is defined
// in a migration. Posting a reimbursement with ref_type "claim" failed at runtime with
// a check-constraint violation — the transaction rolled back, so an approval silently
// did nothing. Every ref_type literal in the module tree is now checked against the
// list in the migrations.
func TestCashRefTypesAreAllowed(t *testing.T) {
	allowed := allowedRefTypes(t)

	// Only this package: it owns cash_transactions and sets the ref type for every
	// posting. Other modules use the name for their own ledgers (stock movements use
	// "wo" and "opname"), which have their own lists and are not this constraint.
	files, err := filepath.Glob("*.go")
	if err != nil || len(files) == 0 {
		t.Fatalf("no sources in the finance package: %v", err)
	}

	refRe := regexp.MustCompile(`RefType:\s*"([a-z_]+)"`)
	seen := 0
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatalf("read %s: %v", file, err)
		}
		for _, m := range refRe.FindAllStringSubmatch(string(raw), -1) {
			seen++
			if !allowed[m[1]] {
				t.Errorf("%s writes ref_type %q, which cash_transactions does not allow (allowed: %s)",
					filepath.Base(file), m[1], strings.Join(sortedKeys(allowed), ", "))
			}
		}
	}
	if seen < 3 {
		t.Fatalf("found only %d ref_type literals — the scan stopped working", seen)
	}
}

// allowedRefTypes reads every migration and returns the most recent list defined for
// the cash_transactions ref_type constraint, so a later migration widening the list is
// the one that decides.
func allowedRefTypes(t *testing.T) map[string]bool {
	t.Helper()

	files, err := filepath.Glob(filepath.Join("..", "..", "..", "db", "migrations", "*.up.sql"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no migrations found: %v", err)
	}

	allowed := map[string]bool{}
	found := false
	for _, file := range files {
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatalf("read %s: %v", file, err)
		}
		sql := string(raw)
		idx := strings.Index(sql, "cash_transactions_ref_type_check")
		if idx < 0 {
			continue
		}
		// The values follow the constraint definition.
		window := sql[idx:]
		if end := strings.Index(window, ");"); end > 0 {
			window = window[:end]
		}
		values := regexp.MustCompile(`'([a-z_]+)'`).FindAllStringSubmatch(window, -1)
		if len(values) < 5 {
			continue // this file only drops or names the constraint
		}
		allowed = map[string]bool{}
		for _, v := range values {
			allowed[v[1]] = true
		}
		found = true
	}
	if !found {
		t.Fatal("no migration defines the cash_transactions ref_type list")
	}
	return allowed
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j] < out[j-1]; j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out
}
