package api

import (
	"bytes"
	"io/fs"
	"net/http"
	"os"
	"path"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
)

// MountSPA serves built frontend static assets and falls back to index.html for client-side routes,
// failing closed with 404 for /api, /mcp, /oauth, and /.well-known/oauth-* paths.
func MountSPA(r *chi.Mux, distDir string) {
	distFS := os.DirFS(distDir)
	fileServer := http.FileServer(http.FS(distFS))

	r.NotFound(func(w http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodGet && req.Method != http.MethodHead {
			http.NotFound(w, req)
			return
		}
		cleaned := path.Clean("/" + req.URL.Path)
		if cleaned == "/api" || strings.HasPrefix(cleaned, "/api/") ||
			cleaned == "/mcp" || strings.HasPrefix(cleaned, "/mcp/") ||
			cleaned == "/oauth" || strings.HasPrefix(cleaned, "/oauth/") ||
			strings.HasPrefix(cleaned, "/.well-known/oauth-") {
			http.NotFound(w, req)
			return
		}

		rel := strings.TrimPrefix(cleaned, "/")
		if rel != "" && rel != "index.html" {
			if info, err := fs.Stat(distFS, rel); err == nil && !info.IsDir() {
				if rel == "sw.js" {
					w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
					w.Header().Set("Cache-Control", "no-cache")
				} else if strings.HasPrefix(rel, "assets/") {
					w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
				}
				fileServer.ServeHTTP(w, req)
				return
			}
		}

		indexBytes, err := fs.ReadFile(distFS, "index.html")
		if err != nil {
			http.NotFound(w, req)
			return
		}

		var modTime time.Time
		if info, err := fs.Stat(distFS, "index.html"); err == nil {
			modTime = info.ModTime()
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		http.ServeContent(w, req, "index.html", modTime, bytes.NewReader(indexBytes))
	})
}
