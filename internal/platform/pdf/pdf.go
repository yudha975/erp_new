// Package pdf renders HTML to PDF with a headless Chrome/Chromium binary.
//
// Payroll needs both a printable page and a PDF file (Decision #6). Rendering
// the same self-contained HTML through the browser keeps a single source of
// truth for the layout, with no PDF library to keep in sync.
package pdf

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"
)

// ErrNoBrowser means no Chrome/Chromium binary was found on this host; callers
// should fall back to the printable HTML view.
var ErrNoBrowser = errors.New("pdf: no headless browser available")

// candidates lists the usual install locations, in preference order.
func candidates() []string {
	if fromEnv := os.Getenv("AX_CHROME_PATH"); fromEnv != "" {
		return []string{fromEnv}
	}

	switch runtime.GOOS {
	case "darwin":
		return []string{
			"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
			"/Applications/Chromium.app/Contents/MacOS/Chromium",
			"/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge",
		}
	case "windows":
		return []string{
			`C:\Program Files\Google\Chrome\Application\chrome.exe`,
			`C:\Program Files (x86)\Google\Chrome\Application\chrome.exe`,
		}
	default:
		return []string{
			"google-chrome", "google-chrome-stable", "chromium", "chromium-browser", "headless-shell",
		}
	}
}

// Available reports whether a usable browser was found.
func Available() bool {
	_, err := binary()
	return err == nil
}

func binary() (string, error) {
	for _, candidate := range candidates() {
		if filepath.IsAbs(candidate) {
			if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
				return candidate, nil
			}
			continue
		}
		if path, err := exec.LookPath(candidate); err == nil {
			return path, nil
		}
	}
	return "", ErrNoBrowser
}

// RenderHTMLToPDF prints a self-contained HTML document to PDF.
func RenderHTMLToPDF(ctx context.Context, html []byte) ([]byte, error) {
	chrome, err := binary()
	if err != nil {
		return nil, err
	}

	workDir, err := os.MkdirTemp("", "ax-erp-pdf-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(workDir)

	htmlPath := filepath.Join(workDir, "document.html")
	pdfPath := filepath.Join(workDir, "document.pdf")
	if err := os.WriteFile(htmlPath, html, 0o600); err != nil {
		return nil, err
	}

	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, chrome,
		"--headless=new",
		"--disable-gpu",
		"--no-sandbox",
		"--no-first-run",
		"--no-default-browser-check",
		"--disable-extensions",
		"--disable-dev-shm-usage",
		"--run-all-compositor-stages-before-draw",
		"--virtual-time-budget=3000",
		"--no-pdf-header-footer",
		"--print-to-pdf="+pdfPath,
		"file://"+htmlPath,
	)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("pdf: render timed out: %w", err)
		}
		return nil, fmt.Errorf("pdf: render failed: %w (%s)", err, firstLine(stderr.String()))
	}

	pdf, err := os.ReadFile(pdfPath)
	if err != nil {
		return nil, fmt.Errorf("pdf: output missing: %w", err)
	}
	if len(pdf) == 0 {
		return nil, errors.New("pdf: empty output")
	}
	return pdf, nil
}

func firstLine(s string) string {
	for i, r := range s {
		if r == '\n' {
			return s[:i]
		}
	}
	if len(s) > 200 {
		return s[:200]
	}
	return s
}
