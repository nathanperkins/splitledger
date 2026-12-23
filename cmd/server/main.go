package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/nathanperkins/splitledger/internal/api"
)

func main() {
	exportOpenAPI := flag.String("export-openapi", "", "Write formatted OpenAPI JSON to the given path and exit")
	flag.Parse()

	r, humaAPI := api.NewRouter()

	if *exportOpenAPI != "" {
		if err := writeOpenAPI(*exportOpenAPI, humaAPI.OpenAPI()); err != nil {
			log.Fatalf("export openapi: %v", err)
		}
		return
	}

	const distDir = "web/dist"
	if info, err := os.Stat(distDir); err == nil && info.IsDir() {
		mountSPA(r, distDir)
	}

	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}

	srv := &http.Server{
		Addr:              ":" + port,
		Handler:           r,
		ReadHeaderTimeout: 10 * time.Second,
	}

	log.Printf("SplitLedger server listening on http://localhost:%s", port)
	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatalf("server failed: %v", err)
	}
}

func writeOpenAPI(targetPath string, spec any) error {
	if dir := filepath.Dir(targetPath); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("create output directory: %w", err)
		}
	}

	data, err := json.MarshalIndent(spec, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal openapi spec: %w", err)
	}
	data = append(data, '\n')

	if err := os.WriteFile(targetPath, data, 0o644); err != nil {
		return fmt.Errorf("write openapi file: %w", err)
	}
	return nil
}

func mountSPA(r *chi.Mux, distDir string) {
	distFS := os.DirFS(distDir)
	fileServer := http.FileServer(http.FS(distFS))

	r.NotFound(func(w http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodGet && req.Method != http.MethodHead {
			http.NotFound(w, req)
			return
		}
		if req.URL.Path == "/api" || strings.HasPrefix(req.URL.Path, "/api/") {
			http.NotFound(w, req)
			return
		}

		rel := strings.TrimPrefix(path.Clean("/"+req.URL.Path), "/")
		if rel != "" && rel != "index.html" {
			if info, err := fs.Stat(distFS, rel); err == nil && !info.IsDir() {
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
		http.ServeContent(w, req, "index.html", modTime, bytes.NewReader(indexBytes))
	})
}
