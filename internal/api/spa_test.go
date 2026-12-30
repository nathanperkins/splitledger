package api

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
)

func TestSPACacheControlHeaders(t *testing.T) {
	distDir := t.TempDir()
	assetsDir := filepath.Join(distDir, "assets")
	if err := os.MkdirAll(assetsDir, 0o755); err != nil {
		t.Fatalf("mkdir assets: %v", err)
	}
	if err := os.WriteFile(filepath.Join(distDir, "index.html"), []byte("<!doctype html><html></html>"), 0o644); err != nil {
		t.Fatalf("write index.html: %v", err)
	}
	if err := os.WriteFile(filepath.Join(distDir, "sw.js"), []byte("/* sw */"), 0o644); err != nil {
		t.Fatalf("write sw.js: %v", err)
	}
	if err := os.WriteFile(filepath.Join(assetsDir, "index-abc123.js"), []byte("export {};"), 0o644); err != nil {
		t.Fatalf("write asset: %v", err)
	}

	r := chi.NewRouter()
	MountSPA(r, distDir)

	cases := []struct {
		name            string
		path            string
		wantCache       string
		wantContentType string
	}{
		{
			name:            "service worker",
			path:            "/sw.js",
			wantCache:       "no-cache",
			wantContentType: "application/javascript",
		},
		{
			name:            "direct index.html",
			path:            "/index.html",
			wantCache:       "no-cache",
			wantContentType: "text/html",
		},
		{
			name:            "root",
			path:            "/",
			wantCache:       "no-cache",
			wantContentType: "text/html",
		},
		{
			name:            "spa fallback route",
			path:            "/groups/demo/ledger",
			wantCache:       "no-cache",
			wantContentType: "text/html",
		},
		{
			name:            "prefix lookalike apikey",
			path:            "/apikey",
			wantCache:       "no-cache",
			wantContentType: "text/html",
		},
		{
			name:            "prefix lookalike mcpfoo",
			path:            "/mcpfoo",
			wantCache:       "no-cache",
			wantContentType: "text/html",
		},
		{
			name:            "prefix lookalike oauth2",
			path:            "/oauth2",
			wantCache:       "no-cache",
			wantContentType: "text/html",
		},
		{
			name:      "hashed asset",
			path:      "/assets/index-abc123.js",
			wantCache: "public, max-age=31536000, immutable",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, tc.path, nil)
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, req)

			if rec.Code != http.StatusOK {
				t.Fatalf("GET %s: got status %d, want 200", tc.path, rec.Code)
			}
			if got := rec.Header().Get("Cache-Control"); got != tc.wantCache {
				t.Fatalf("GET %s: Cache-Control = %q, want %q", tc.path, got, tc.wantCache)
			}
			if tc.wantContentType != "" {
				if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, tc.wantContentType) {
					t.Fatalf("GET %s: Content-Type = %q, want substring %q", tc.path, ct, tc.wantContentType)
				}
			}
		})
	}

	for _, blocked := range []string{"/api", "/api/missing", "/mcp", "/mcp/x", "/oauth", "/oauth/token", "/.well-known/oauth-authorization-server"} {
		t.Run("blocked "+blocked, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, blocked, nil)
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, req)
			if rec.Code != http.StatusNotFound {
				t.Fatalf("GET %s: got status %d, want 404", blocked, rec.Code)
			}
		})
	}
}
