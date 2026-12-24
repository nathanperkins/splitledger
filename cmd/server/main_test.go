package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nathanperkins/splitledger/internal/api"
)

func TestMountSPA(t *testing.T) {
	distDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(distDir, "index.html"), []byte("<!doctype html><h1>SplitLedger</h1>"), 0o644); err != nil {
		t.Fatalf("write index.html: %v", err)
	}
	if err := os.WriteFile(filepath.Join(distDir, "app.js"), []byte("console.log('ok');"), 0o644); err != nil {
		t.Fatalf("write app.js: %v", err)
	}

	r, _ := api.NewRouter(api.Deps{})
	mountSPA(r, distDir)

	cases := []struct {
		name            string
		method          string
		path            string
		wantStatus      int
		wantBodySubstr  string
		wantContentType string
	}{
		{"root serves index", http.MethodGet, "/", http.StatusOK, "SplitLedger", "text/html"},
		{"index.html serves directly without redirect", http.MethodGet, "/index.html", http.StatusOK, "SplitLedger", "text/html"},
		{"static asset served", http.MethodGet, "/app.js", http.StatusOK, "console.log('ok')", ""},
		{"client route falls back to index", http.MethodGet, "/groups/household", http.StatusOK, "SplitLedger", "text/html"},
		{"group ledger deep route serves index", http.MethodGet, "/groups/g1/ledger", http.StatusOK, "SplitLedger", "text/html"},
		{"group ledger HEAD serves index headers", http.MethodHead, "/groups/g1/ledger", http.StatusOK, "", "text/html"},
		{"expense detail deep route serves index", http.MethodGet, "/groups/g1/expenses/e1", http.StatusOK, "SplitLedger", "text/html"},
		{"group settings deep route serves index", http.MethodGet, "/groups/g1/settings", http.StatusOK, "SplitLedger", "text/html"},
		{"settlement checkpoint deep route serves index", http.MethodGet, "/groups/g1/settlements/cp1", http.StatusOK, "SplitLedger", "text/html"},
		{"spending deep route serves index", http.MethodGet, "/groups/g1/spending", http.StatusOK, "SplitLedger", "text/html"},
		{"invite deep route serves index", http.MethodGet, "/invite/abc", http.StatusOK, "SplitLedger", "text/html"},
		{"unknown api route returns 404", http.MethodGet, "/api/does-not-exist", http.StatusNotFound, "", ""},
		{"non-GET route returns 404", http.MethodPost, "/groups/household", http.StatusNotFound, "", ""},
		{"non-GET group ledger route returns 404", http.MethodPost, "/groups/g1/ledger", http.StatusNotFound, "", ""},
		{"path traversal cannot escape distDir", http.MethodGet, "/../../etc/passwd", http.StatusOK, "SplitLedger", "text/html"},
		{"health endpoint still handled by API", http.MethodGet, "/api/health", http.StatusOK, "Hello from SplitLedger", ""},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.path, nil)
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, req)
			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d (body=%q)", rec.Code, tc.wantStatus, rec.Body.String())
			}
			if tc.wantContentType != "" {
				ct := rec.Header().Get("Content-Type")
				if !strings.HasPrefix(ct, tc.wantContentType) {
					t.Fatalf("Content-Type = %q, want prefix %q", ct, tc.wantContentType)
				}
			}
			if tc.wantBodySubstr != "" && !strings.Contains(rec.Body.String(), tc.wantBodySubstr) {
				t.Fatalf("body %q does not contain %q", rec.Body.String(), tc.wantBodySubstr)
			}
		})
	}
}

func TestWriteOpenAPI(t *testing.T) {
	_, humaAPI := api.NewRouter(api.Deps{})
	outPath := filepath.Join(t.TempDir(), "nested", "openapi.json")
	if err := writeOpenAPI(outPath, humaAPI.OpenAPI()); err != nil {
		t.Fatalf("writeOpenAPI: %v", err)
	}
	raw, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("read written openapi: %v", err)
	}
	var parsed map[string]any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatalf("invalid json: %v", err)
	}
	if _, ok := parsed["openapi"]; !ok {
		t.Fatalf("missing openapi key in %s", string(raw))
	}
}

func TestResolveDevAuthAndSessionSecret(t *testing.T) {
	cases := []struct {
		raw  string
		env  string
		want bool
	}{
		{"", "development", false},
		{"true", "development", true},
		{"true", "local", true},
		{"true", "test", true},
		{"true", "production", false},
		{"true", "staging", false},
		{"false", "development", false},
		{"notabool", "development", false},
	}
	for _, tc := range cases {
		if got := resolveDevAuth(tc.raw, tc.env); got != tc.want {
			t.Errorf("resolveDevAuth(%q, %q) = %t, want %t", tc.raw, tc.env, got, tc.want)
		}
	}

	if _, err := resolveSessionSecret("   short-secret                  ", true); err == nil {
		t.Fatal("expected padded short prod secret to be rejected")
	}
	if _, err := resolveSessionSecret("   ", true); err == nil {
		t.Fatal("expected whitespace-only prod secret to be rejected")
	}
	got, err := resolveSessionSecret("  0123456789abcdef0123456789abcdef  ", true)
	if err != nil {
		t.Fatalf("valid prod secret rejected: %v", err)
	}
	if len(got) != 32 {
		t.Fatalf("trimmed secret len = %d, want 32", len(got))
	}
}
