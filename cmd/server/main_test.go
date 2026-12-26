package main

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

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
		{"mcp disabled GET returns 404", http.MethodGet, "/mcp", http.StatusNotFound, "", ""},
		{"mcp disabled HEAD returns 404", http.MethodHead, "/mcp", http.StatusNotFound, "", ""},
		{"mcp disabled subpath returns 404", http.MethodGet, "/mcp/foo", http.StatusNotFound, "", ""},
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

func TestParseAllowedEmails(t *testing.T) {
	cases := []struct {
		name    string
		raw     string
		want    []string
		wantErr bool
	}{
		{"empty", "", nil, false},
		{"whitespace only fails closed", "   , ,  ", nil, true},
		{"invalid entry missing @", "alex@example.com, not-an-email", nil, true},
		{"invalid entry internal space", "alex smith@example.com", nil, true},
		{"normalizes and deduplicates", " Alex@Example.com, sam@example.com , alex@example.com ,", []string{"alex@example.com", "sam@example.com"}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseAllowedEmails(tc.raw)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("parseAllowedEmails(%q) error = nil, want error", tc.raw)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseAllowedEmails(%q) unexpected error: %v", tc.raw, err)
			}
			if !slices.Equal(got, tc.want) {
				t.Fatalf("parseAllowedEmails(%q) = %v, want %v", tc.raw, got, tc.want)
			}
		})
	}
}

func TestParseAdminEmails(t *testing.T) {
	cases := []struct {
		name    string
		raw     string
		want    []string
		wantErr bool
	}{
		{"empty", "", nil, false},
		{"whitespace only fails closed", "  , , ", nil, true},
		{"invalid entry missing @", "admin@example.com, bad", nil, true},
		{"invalid entry internal space", "bad admin@example.com", nil, true},
		{"normalizes and deduplicates", " Admin@Example.com, ops@example.com , admin@example.com ", []string{"admin@example.com", "ops@example.com"}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseAdminEmails(tc.raw)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("parseAdminEmails(%q) error = nil, want error", tc.raw)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseAdminEmails(%q) unexpected error: %v", tc.raw, err)
			}
			if !slices.Equal(got, tc.want) {
				t.Fatalf("parseAdminEmails(%q) = %v, want %v", tc.raw, got, tc.want)
			}
		})
	}
}

func TestResolveListenAddr(t *testing.T) {
	cases := []struct {
		bindAddr string
		port     string
		want     string
	}{
		{"", "8080", ":8080"},
		{"", ":9090", ":9090"},
		{"", "", ":8080"},
		{"127.0.0.1", "8080", "127.0.0.1:8080"},
		{"  127.0.0.1  ", " 9090 ", "127.0.0.1:9090"},
		{"::1", "8080", "[::1]:8080"},
		{"[::1]", "8080", "[::1]:8080"},
	}
	for _, tc := range cases {
		if got := resolveListenAddr(tc.bindAddr, tc.port); got != tc.want {
			t.Errorf("resolveListenAddr(%q, %q) = %q, want %q", tc.bindAddr, tc.port, got, tc.want)
		}
	}
}

func TestRunServerGracefulShutdown(t *testing.T) {
	t.Run("drains in-flight request before exit", func(t *testing.T) {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("listen ephemeral port: %v", err)
		}
		addr := ln.Addr().String()

		started := make(chan struct{})
		release := make(chan struct{})
		srv := &http.Server{
			Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				close(started)
				<-release
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte("drained"))
			}),
		}

		ctx, cancel := context.WithCancel(context.Background())
		serveErrCh := make(chan error, 1)
		go func() {
			serveErrCh <- runServerWithListener(ctx, srv, ln, 5*time.Second)
		}()

		respErrCh := make(chan error, 1)
		go func() {
			resp, reqErr := http.Get("http://" + addr)
			if reqErr != nil {
				respErrCh <- reqErr
				return
			}
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				respErrCh <- errors.New("unexpected status")
				return
			}
			respErrCh <- nil
		}()

		<-started
		cancel()
		time.Sleep(50 * time.Millisecond)
		close(release)

		if err := <-respErrCh; err != nil {
			t.Fatalf("in-flight request failed: %v", err)
		}
		select {
		case err := <-serveErrCh:
			if err != nil {
				t.Fatalf("runServerWithListener returned error: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for graceful shutdown")
		}
	})

	t.Run("returns deadline exceeded when request stalls past timeout", func(t *testing.T) {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("listen ephemeral port: %v", err)
		}
		addr := ln.Addr().String()

		started := make(chan struct{})
		release := make(chan struct{})
		defer close(release)
		srv := &http.Server{
			Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				close(started)
				<-release
				w.WriteHeader(http.StatusOK)
			}),
		}

		ctx, cancel := context.WithCancel(context.Background())
		serveErrCh := make(chan error, 1)
		go func() {
			serveErrCh <- runServerWithListener(ctx, srv, ln, 50*time.Millisecond)
		}()

		go func() {
			resp, reqErr := http.Get("http://" + addr)
			if reqErr == nil {
				_ = resp.Body.Close()
			}
		}()

		<-started
		cancel()

		select {
		case err := <-serveErrCh:
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("runServerWithListener error = %v, want context.DeadlineExceeded", err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for shutdown timeout error")
		}
	})
}
