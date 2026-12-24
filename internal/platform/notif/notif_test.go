package notif

import "testing"

func TestRenderSubstitutesAndStrips(t *testing.T) {
	vars := map[string]string{"customer": "Budi", "address": "Jl. Merdeka 1"}

	got := Render("Halo {{customer}}, alamat {{address}} — {{tidak_ada}}", vars)
	want := "Halo Budi, alamat Jl. Merdeka 1 —"
	if got != want {
		t.Fatalf("Render = %q, want %q", got, want)
	}
}

func TestRenderCollapsesBlankLinesFromEmptyPlaceholders(t *testing.T) {
	got := Render("Baris satu\n\n{{kosong}}\n\nBaris dua", map[string]string{})
	want := "Baris satu\n\nBaris dua"
	if got != want {
		t.Fatalf("Render = %q, want %q", got, want)
	}
}

func TestRenderLeavesNoPlaceholderMarkers(t *testing.T) {
	got := Render("{{a}} {{ b }} {{}} {{c.d}}", map[string]string{"a": "satu"})
	for _, marker := range []string{"{{", "}}"} {
		if contains(got, marker) {
			t.Fatalf("Render left a placeholder marker in %q", got)
		}
	}
}

func contains(haystack, needle string) bool {
	for i := 0; i+len(needle) <= len(haystack); i++ {
		if haystack[i:i+len(needle)] == needle {
			return true
		}
	}
	return false
}
