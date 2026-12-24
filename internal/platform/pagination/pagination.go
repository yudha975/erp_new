// Package pagination holds the one page model every list in the app uses.
//
// Lists are driven by query parameters (`page`, `per_page`), so paging survives a
// refresh, the browser's back button and a copied link. The filter values stay in the
// same query string, which is why the helpers here rebuild links from the existing
// query instead of building them from scratch.
package pagination

import (
	"fmt"
	"net/url"
	"strconv"
)

const (
	// DefaultPerPage is the page size when the request does not ask for one.
	DefaultPerPage = 15
	// MaxPerPage caps what a request may ask for, so a crafted link cannot ask the
	// database for everything at once.
	MaxPerPage = 200
)

// AllowedPerPage are the sizes offered in the pager.
var AllowedPerPage = []int{15, 30, 50}

// Params is the resolved state of one paged list.
type Params struct {
	Page    int
	PerPage int
	Total   int
}

// Request reads `page` and `per_page` from a query string, clamping both to sane
// values. Anything unparsable falls back to the default, which keeps a hand-typed
// URL from erroring.
func Request(values url.Values) (page, perPage int) {
	page = atoiDefault(values.Get("page"), 1)
	if page < 1 {
		page = 1
	}

	perPage = atoiDefault(values.Get("per_page"), DefaultPerPage)
	if perPage < 1 {
		perPage = DefaultPerPage
	}
	if perPage > MaxPerPage {
		perPage = MaxPerPage
	}
	return page, perPage
}

// New resolves a requested page against the real total, so a page number past the end
// shows the last page instead of an empty table.
func New(page, perPage, total int) Params {
	if perPage < 1 {
		perPage = DefaultPerPage
	}
	if perPage > MaxPerPage {
		perPage = MaxPerPage
	}
	if page < 1 {
		page = 1
	}
	if pages := pagesFor(total, perPage); page > pages {
		page = pages
	}
	return Params{Page: page, PerPage: perPage, Total: total}
}

// Offset is the SQL OFFSET for this page.
func (p Params) Offset() int {
	if p.Page < 2 {
		return 0
	}
	return (p.Page - 1) * p.PerPage
}

// Limit is the SQL LIMIT for this page.
func (p Params) Limit() int {
	if p.PerPage < 1 {
		return DefaultPerPage
	}
	return p.PerPage
}

// Pages is the number of pages (at least 1, so an empty list still shows "1 / 1").
func (p Params) Pages() int { return pagesFor(p.Total, p.PerPage) }

// From/To are the 1-based row numbers shown, for the "menampilkan x–y dari n" label.
func (p Params) From() int {
	if p.Total == 0 {
		return 0
	}
	return p.Offset() + 1
}

func (p Params) To() int {
	to := p.Offset() + p.PerPage
	if to > p.Total {
		return p.Total
	}
	return to
}

func (p Params) HasPrev() bool { return p.Page > 1 }
func (p Params) HasNext() bool { return p.Page < p.Pages() }

// Window is the small set of page numbers to render around the current page, with
// the first and last page always reachable. A zero in the slice is an ellipsis.
func (p Params) Window() []int {
	const span = 1
	pages := p.Pages()
	if pages <= 7 {
		out := make([]int, 0, pages)
		for i := 1; i <= pages; i++ {
			out = append(out, i)
		}
		return out
	}

	seen := map[int]bool{}
	var out []int
	add := func(n int) {
		if n < 1 || n > pages || seen[n] {
			return
		}
		seen[n] = true
		out = append(out, n)
	}

	add(1)
	if p.Page-span > 2 {
		out = append(out, 0)
	}
	for n := p.Page - span; n <= p.Page+span; n++ {
		add(n)
	}
	if p.Page+span < pages-1 {
		out = append(out, 0)
	}
	add(pages)
	return out
}

// WithPage rebuilds the current URL for another page, keeping every filter.
func (p Params) WithPage(base string, query url.Values, page int) string {
	return link(base, query, page, p.PerPage)
}

// WithPerPage rebuilds the current URL with another page size (back to page 1, since
// the row numbers shift).
func (p Params) WithPerPage(base string, query url.Values, perPage int) string {
	return link(base, query, 1, perPage)
}

func (p Params) Label() string {
	if p.Total == 0 {
		return "Tidak ada data"
	}
	return fmt.Sprintf("Menampilkan %d–%d dari %d", p.From(), p.To(), p.Total)
}

// link sets page/per_page on a copy of the query so filters are preserved.
func link(base string, query url.Values, page, perPage int) string {
	values := url.Values{}
	for key, list := range query {
		for _, value := range list {
			if value != "" {
				values.Add(key, value)
			}
		}
	}
	values.Set("page", strconv.Itoa(page))
	values.Set("per_page", strconv.Itoa(perPage))
	return base + "?" + values.Encode()
}

func pagesFor(total, perPage int) int {
	if perPage < 1 {
		perPage = DefaultPerPage
	}
	if total <= 0 {
		return 1
	}
	pages := total / perPage
	if total%perPage != 0 {
		pages++
	}
	return pages
}

func atoiDefault(raw string, fallback int) int {
	if raw == "" {
		return fallback
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		return fallback
	}
	return n
}
