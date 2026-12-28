package web

import (
	"testing"

	"axerp/internal/modules/settings"
)

func TestDetectFaviconType(t *testing.T) {
	pngBytes := []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A, 0x00, 0x00, 0x00, 0x0D}
	if ext, mime, ok := detectFaviconType(pngBytes); !ok || ext != "png" || mime != "image/png" {
		t.Fatalf("png: got (%q, %q, %v)", ext, mime, ok)
	}

	icoBytes := []byte{0x00, 0x00, 0x01, 0x00, 0x01, 0x00, 0x10, 0x10}
	if ext, mime, ok := detectFaviconType(icoBytes); !ok || ext != "ico" || mime != "image/x-icon" {
		t.Fatalf("ico: got (%q, %q, %v)", ext, mime, ok)
	}

	svgBytes := []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`)
	if _, _, ok := detectFaviconType(svgBytes); ok {
		t.Fatalf("svg must be rejected")
	}

	if _, _, ok := detectFaviconType(nil); ok {
		t.Fatalf("empty input must be rejected")
	}
}

func TestBrandFromCompany(t *testing.T) {
	// Fallback to Name when explicit title/header are empty.
	b := brandFromCompany(settings.Company{Name: "Ax Network"})
	if b.TitleText() != "Ax Network" || b.HeaderText() != "Ax Network" || b.SubtitleText() != "ISP Management" || b.MonogramText() != "AN" {
		t.Fatalf("fallback mismatch: %+v", b)
	}

	// Explicit branding values override defaults and version the favicon URL.
	b = brandFromCompany(settings.Company{
		Name:           "Ax Network",
		AppTitle:       "Nusantara Net",
		HeaderTitle:    "Nusantara",
		HeaderSubtitle: "Billing & NOC",
		FaviconKey:     "1/2026/12/abc.png",
		FaviconMime:    "image/png",
		FaviconVersion: "12345",
	})
	if b.TitleText() != "Nusantara Net" || b.HeaderText() != "Nusantara" || b.SubtitleText() != "Billing & NOC" {
		t.Fatalf("override mismatch: %+v", b)
	}
	if b.FaviconURL != "/branding/favicon?v=12345" || b.FaviconMime != "image/png" {
		t.Fatalf("unexpected favicon: url=%q mime=%q", b.FaviconURL, b.FaviconMime)
	}
}
