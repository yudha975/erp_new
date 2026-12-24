package views

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"time"
)

// staticDir is where Vite writes the bundle; the server serves it at /static/.
var staticDir = "web/dist"

// StaticDir is where the built frontend lives, relative to the working directory.
func StaticDir() string { return staticDir }

// assetVersion is appended to the built asset URLs as a query string. The filenames
// are stable (app.js, app.css), so without this a browser — or a proxy in front of the
// server — can keep serving the previous bundle after a deploy, which looks like the
// change was never applied. It stays empty until VersionAssets runs; the URLs then
// carry no query, so a missing build degrades to plain paths instead of breaking.
var assetVersion string

// AssetVersion is the version currently used for cache-busting asset URLs.
func AssetVersion() string { return assetVersion }

// assetURL returns the public path for a built asset, versioned when one is known.
func assetURL(path string) string {
	if assetVersion == "" {
		return path
	}
	return path + "?v=" + assetVersion
}

// VersionAssets fingerprints the built bundle into the asset URLs. Any rebuild changes
// the version; a missing bundle leaves it empty.
func VersionAssets() {
	h := sha256.New()
	for _, name := range []string{"app.js", "app.css"} {
		f, err := os.Open(filepath.Join(staticDir, "assets", name))
		if err != nil {
			return // assetVersion keeps its previous value
		}
		_, err = io.Copy(h, f)
		f.Close()
		if err != nil {
			return
		}
	}
	assetVersion = hex.EncodeToString(h.Sum(nil))[:12]
}

// nowLabel stamps the printed sheet. It is only rendered by the print-only header.
func nowLabel() string {
	return time.Now().In(jakarta()).Format("2 Jan 2006 15:04")
}
