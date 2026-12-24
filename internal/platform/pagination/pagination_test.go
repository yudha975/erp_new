package pagination

import (
	"net/url"
	"reflect"
	"testing"
)

func TestRequestClamps(t *testing.T) {
	cases := []struct {
		query       string
		wantPage    int
		wantPerPage int
	}{
		{"", 1, DefaultPerPage},
		{"page=3&per_page=30", 3, 30},
		{"page=0&per_page=0", 1, DefaultPerPage},
		{"page=-4", 1, DefaultPerPage},
		{"page=abc&per_page=abc", 1, DefaultPerPage},
		{"per_page=1000", 1, MaxPerPage},
	}
	for _, tc := range cases {
		values, _ := url.ParseQuery(tc.query)
		page, perPage := Request(values)
		if page != tc.wantPage || perPage != tc.wantPerPage {
			t.Fatalf("Request(%q) = %d/%d, want %d/%d", tc.query, page, perPage, tc.wantPage, tc.wantPerPage)
		}
	}
}

// TestNewClampsToLastPage keeps a stale or hand-typed page number from showing an
// empty table: asking for page 99 of a 3-page list lands on page 3.
func TestNewClampsToLastPage(t *testing.T) {
	p := New(99, 25, 60)
	if p.Page != 3 || p.Pages() != 3 {
		t.Fatalf("page = %d of %d, want 3 of 3", p.Page, p.Pages())
	}
	if p.Offset() != 50 {
		t.Fatalf("offset = %d, want 50", p.Offset())
	}

	empty := New(2, 25, 0)
	if empty.Page != 1 || empty.Pages() != 1 || empty.From() != 0 || empty.To() != 0 {
		t.Fatalf("empty list should be page 1 of 1 with no rows: %+v", empty)
	}
}

func TestFromToAndFlags(t *testing.T) {
	first := New(1, 25, 60)
	if first.From() != 1 || first.To() != 25 || first.HasPrev() || !first.HasNext() {
		t.Fatalf("first page wrong: %+v from=%d to=%d", first, first.From(), first.To())
	}
	last := New(3, 25, 60)
	if last.From() != 51 || last.To() != 60 || !last.HasPrev() || last.HasNext() {
		t.Fatalf("last page wrong: %+v from=%d to=%d", last, last.From(), last.To())
	}
	if got := last.Label(); got != "Menampilkan 51–60 dari 60" {
		t.Fatalf("label = %q", got)
	}
}

// TestWindow pins the page numbers rendered: everything for a short list, and a
// windowed set with ellipses for a long one.
func TestWindow(t *testing.T) {
	short := New(2, 25, 100) // 4 pages
	if got := short.Window(); !reflect.DeepEqual(got, []int{1, 2, 3, 4}) {
		t.Fatalf("short window = %v", got)
	}

	long := New(10, 25, 1000) // 40 pages
	got := long.Window()
	if got[0] != 1 || got[len(got)-1] != 40 {
		t.Fatalf("window must reach the first and last page: %v", got)
	}
	if !reflect.DeepEqual(got, []int{1, 0, 9, 10, 11, 0, 40}) {
		t.Fatalf("window = %v", got)
	}
}

// TestLinksKeepFilters is the important one: a paged link that drops the filter is how
// "page 2" silently shows different data than page 1.
func TestLinksKeepFilters(t *testing.T) {
	values, _ := url.ParseQuery("q=listrik&status=aktif&page=1&per_page=25&empty=")
	p := New(2, 25, 100)

	next := p.WithPage("/finance", values, 3)
	parsed, err := url.Parse(next)
	if err != nil {
		t.Fatalf("bad link %q: %v", next, err)
	}
	q := parsed.Query()
	if q.Get("q") != "listrik" || q.Get("status") != "aktif" {
		t.Fatalf("filters dropped: %s", next)
	}
	if q.Get("page") != "3" || q.Get("per_page") != "25" {
		t.Fatalf("paging not set: %s", next)
	}
	if _, present := q["empty"]; present {
		t.Fatalf("empty values should be dropped: %s", next)
	}

	resized := p.WithPerPage("/finance", values, 50)
	if q := resized; q != "/finance?page=1&per_page=50&q=listrik&status=aktif" {
		t.Fatalf("per-page link = %q", q)
	}
}
