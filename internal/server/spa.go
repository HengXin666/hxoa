package server

import (
	"bytes"
	"io/fs"
	"net/http"
	"path"
	"strings"
)

// assetExts are file types the panel loads itself; a miss on one is a 404, never the page.
var assetExts = map[string]bool{
	".js": true, ".mjs": true, ".css": true, ".map": true, ".json": true, ".txt": true, ".wasm": true,
	".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".svg": true, ".ico": true, ".webp": true,
	".woff": true, ".woff2": true, ".ttf": true,
}

// spa serves the built panel. A GET for any other non-API, non-asset path is a
// view route and gets index.html.
func spa(static fs.FS) http.Handler {
	files := http.FileServer(http.FS(static))
	index, _ := fs.ReadFile(static, "index.html")
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := strings.TrimPrefix(r.URL.Path, "/")
		switch {
		case p == "api" || strings.HasPrefix(p, "api/") || p == "v1" || strings.HasPrefix(p, "v1/"):
			writeJSON(w, 404, map[string]any{"ok": false, "error": "not found"})
		case p != "" && p != "index.html" && isFile(static, p):
			if strings.HasPrefix(p, "assets/") {
				w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			} else {
				w.Header().Set("Cache-Control", "no-cache")
			}
			files.ServeHTTP(w, r)
		case (r.Method == http.MethodGet || r.Method == http.MethodHead) && !strings.HasPrefix(p, "assets/") && !assetExts[strings.ToLower(path.Ext(p))]:
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Cache-Control", "no-cache")
			w.Write(withBase(index, r.URL.Path))
		default:
			http.NotFound(w, r)
		}
	})
}

func isFile(static fs.FS, p string) bool {
	fi, err := fs.Stat(static, p)
	return err == nil && !fi.IsDir()
}

// withBase points the page's relative URLs (assets, api/) at the panel root
// with a relative <base>, so a deep path works also behind a proxy prefix.
func withBase(index []byte, urlPath string) []byte {
	base := "./"
	if n := strings.Count(urlPath, "/") - 1; n > 0 {
		base = strings.Repeat("../", n)
	}
	return bytes.Replace(index, []byte("<head>"), []byte(`<head><base href="`+base+`" />`), 1)
}
