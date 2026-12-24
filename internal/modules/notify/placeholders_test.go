package notify

import "testing"

func TestEveryTemplateHasPlaceholders(t *testing.T) {
	keys := []string{
		"ticket_created", "ticket_claimed", "ticket_done",
		"request_submitted", "request_approved", "request_rejected", "payroll_paid",
	}
	for _, key := range keys {
		list := PlaceholdersFor(key)
		if len(list) == 0 {
			t.Fatalf("template %s has no documented placeholders", key)
		}

		// Common variables must be reachable from every template.
		var hasCompany, hasDate bool
		for _, ph := range list {
			if ph.Key == "company" {
				hasCompany = true
			}
			if ph.Key == "date" {
				hasDate = true
			}
		}
		if !hasCompany || !hasDate {
			t.Fatalf("template %s is missing a common placeholder: %+v", key, list)
		}
	}
}

func TestWithCommonVarsFillsOnlyMissing(t *testing.T) {
	vars := withCommonVars("Ax Network", map[string]string{"company": "Sudah Diisi"})
	if vars["company"] != "Sudah Diisi" {
		t.Fatalf("existing value must win, got %q", vars["company"])
	}
	if vars["date"] == "" || vars["time"] == "" {
		t.Fatalf("date/time should be filled: %+v", vars)
	}
}
