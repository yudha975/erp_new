package main

import (
	"regexp"
	"strings"
	"testing"

	"axerp/internal/modules/notify"
	"axerp/internal/platform/notif"
)

var bodyPlaceholder = regexp.MustCompile(`\{\{\s*([A-Za-z0-9_.]+)\s*\}\}`)

// TestTemplatePlaceholdersAreDocumented guards the setting a non-technical user
// edits by hand: every variable a real template body uses must be one the notify
// package advertises for that template, otherwise the templates page offers no
// guidance and the produced message keeps a raw {{placeholder}}.
func TestTemplatePlaceholdersAreDocumented(t *testing.T) {
	for _, tpl := range waTemplateSeeds {
		documented := map[string]string{}
		for _, ph := range notify.PlaceholdersFor(tpl.Key) {
			documented[ph.Key] = ph.Example
		}

		used := map[string]bool{}
		for _, match := range bodyPlaceholder.FindAllStringSubmatch(tpl.Body, -1) {
			key := match[1]
			used[key] = true
			example, ok := documented[key]
			if !ok {
				t.Errorf("%s: body uses {{%s}} but the notify package does not document it", tpl.Key, key)
				continue
			}
			if strings.TrimSpace(example) == "" {
				t.Errorf("%s: placeholder {{%s}} has no example value", tpl.Key, key)
			}
		}

		// The other direction is informational only: a documented variable the
		// default body happens not to use is still available to an operator who
		// rewrites the message, so it is not an error.
		for _, ph := range notify.PlaceholdersFor(tpl.Key) {
			if ph.Common || used[ph.Key] {
				continue
			}
			t.Logf("%s: %q is documented but unused in the default body", tpl.Key, ph.Key)
		}
	}
}

// TestTemplatesRenderClean fills each template with the documented examples and
// asserts nothing is left behind as a raw {{placeholder}}.
func TestTemplatesRenderClean(t *testing.T) {
	for _, tpl := range waTemplateSeeds {
		vars := map[string]string{}
		for _, ph := range notify.PlaceholdersFor(tpl.Key) {
			vars[ph.Key] = ph.Example
		}

		out := notif.Render(tpl.Body, vars)
		if left := bodyPlaceholder.FindAllString(out, -1); len(left) > 0 {
			t.Errorf("%s: rendered message still contains %v", tpl.Key, left)
		}
		if strings.TrimSpace(out) == "" {
			t.Errorf("%s: rendered message is empty", tpl.Key)
		}
	}
}

// TestTemplateKeysAreUnique keeps the seed list usable as a lookup table.
func TestTemplateKeysAreUnique(t *testing.T) {
	seen := map[string]bool{}
	for _, tpl := range waTemplateSeeds {
		if seen[tpl.Key] {
			t.Errorf("duplicate template key %q", tpl.Key)
		}
		seen[tpl.Key] = true
		if tpl.TargetMode == "" || tpl.Name == "" {
			t.Errorf("%s: name and target mode are required", tpl.Key)
		}
	}
}
