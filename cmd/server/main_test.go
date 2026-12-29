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
	"github.com/nathanperkins/splitledger/internal/auth"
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
		name             string
		method           string
		path             string
		wantStatus       int
		wantBodySubstr   string
		wantContentType  string
		wantCacheControl string
	}{
		{"root serves index", http.MethodGet, "/", http.StatusOK, "SplitLedger", "text/html", "no-cache"},
		{"index.html serves directly without redirect", http.MethodGet, "/index.html", http.StatusOK, "SplitLedger", "text/html", "no-cache"},
		{"static asset served", http.MethodGet, "/app.js", http.StatusOK, "console.log('ok')", "", ""},
		{"client route falls back to index", http.MethodGet, "/groups/household", http.StatusOK, "SplitLedger", "text/html", "no-cache"},
		{"group ledger deep route serves index", http.MethodGet, "/groups/g1/ledger", http.StatusOK, "SplitLedger", "text/html", "no-cache"},
		{"group ledger HEAD serves index headers", http.MethodHead, "/groups/g1/ledger", http.StatusOK, "", "text/html", "no-cache"},
		{"expense detail deep route serves index", http.MethodGet, "/groups/g1/expenses/e1", http.StatusOK, "SplitLedger", "text/html", "no-cache"},
		{"group settings deep route serves index", http.MethodGet, "/groups/g1/settings", http.StatusOK, "SplitLedger", "text/html", "no-cache"},
		{"settlement checkpoint deep route serves index", http.MethodGet, "/groups/g1/settlements/cp1", http.StatusOK, "SplitLedger", "text/html", "no-cache"},
		{"spending deep route serves index", http.MethodGet, "/groups/g1/spending", http.StatusOK, "SplitLedger", "text/html", "no-cache"},
		{"invite deep route serves index", http.MethodGet, "/invite/abc", http.StatusOK, "SplitLedger", "text/html", "no-cache"},
		{"unknown api route returns 404", http.MethodGet, "/api/does-not-exist", http.StatusNotFound, "", "", ""},
		{"mcp disabled GET returns 404", http.MethodGet, "/mcp", http.StatusNotFound, "", "", ""},
		{"mcp disabled HEAD returns 404", http.MethodHead, "/mcp", http.StatusNotFound, "", "", ""},
		{"mcp disabled subpath returns 404", http.MethodGet, "/mcp/foo", http.StatusNotFound, "", "", ""},
		{"oauth disabled authorize returns 404", http.MethodGet, "/oauth/authorize", http.StatusNotFound, "", "", ""},
		{"oauth disabled root returns 404", http.MethodGet, "/oauth", http.StatusNotFound, "", "", ""},
		{"oauth disabled double slash returns 404", http.MethodGet, "//oauth/authorize", http.StatusNotFound, "", "", ""},
		{"well-known protected resource disabled returns 404", http.MethodGet, "/.well-known/oauth-protected-resource", http.StatusNotFound, "", "", ""},
		{"well-known protected resource mcp disabled returns 404", http.MethodGet, "/.well-known/oauth-protected-resource/mcp", http.StatusNotFound, "", "", ""},
		{"well-known auth server disabled returns 404", http.MethodGet, "/.well-known/oauth-authorization-server", http.StatusNotFound, "", "", ""},
		{"non-GET route returns 404", http.MethodPost, "/groups/household", http.StatusNotFound, "", "", ""},
		{"non-GET group ledger route returns 404", http.MethodPost, "/groups/g1/ledger", http.StatusNotFound, "", "", ""},
		{"path traversal cannot escape distDir", http.MethodGet, "/../../etc/passwd", http.StatusOK, "SplitLedger", "text/html", "no-cache"},
		{"health endpoint still handled by API", http.MethodGet, "/api/health", http.StatusOK, "Hello from SplitLedger", "", ""},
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
			if tc.wantCacheControl != "" {
				if cc := rec.Header().Get("Cache-Control"); cc != tc.wantCacheControl {
					t.Fatalf("Cache-Control = %q, want %q", cc, tc.wantCacheControl)
				}
			} else if tc.path == "/app.js" {
				if cc := rec.Header().Get("Cache-Control"); cc != "" {
					t.Fatalf("static asset Cache-Control = %q, want empty", cc)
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
		shutdownStarted := make(chan struct{})
		srv := &http.Server{
			Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				close(started)
				<-release
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte("drained"))
			}),
		}
		srv.RegisterOnShutdown(func() {
			close(shutdownStarted)
		})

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
		startTimer := time.NewTimer(5 * time.Second)
		defer startTimer.Stop()
		select {
		case <-shutdownStarted:
		case err := <-serveErrCh:
			close(release)
			t.Fatalf("server exited before graceful shutdown began: %v", err)
		case <-startTimer.C:
			close(release)
			t.Fatal("timed out waiting for graceful shutdown to begin")
		}
		close(release)

		if err := <-respErrCh; err != nil {
			t.Fatalf("in-flight request failed: %v", err)
		}
		drainTimer := time.NewTimer(5 * time.Second)
		defer drainTimer.Stop()
		select {
		case err := <-serveErrCh:
			if err != nil {
				t.Fatalf("runServerWithListener returned error: %v", err)
			}
		case <-drainTimer.C:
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

func TestResolveMCPConfig(t *testing.T) {
	configuredOAuth := auth.OAuthConfig{
		ClientID:     "cid",
		ClientSecret: "csec",
		RedirectURL:  "https://ledger.example.com/api/auth/google/callback",
	}

	cases := []struct {
		name       string
		env        string
		enabled    string
		publicURL  string
		history    string
		oauth      auth.OAuthConfig
		wantErr    bool
		wantEnable bool
		wantURL    string
		wantDays   int
	}{
		{"disabled by default", "production", "", "", "", auth.OAuthConfig{}, false, false, "", 100},
		{"disabled allows empty public url", "production", "false", "", "", auth.OAuthConfig{}, false, false, "", 100},
		{"invalid bool fails", "production", "maybe", "", "", auth.OAuthConfig{}, true, false, "", 0},
		{"invalid history days zero fails", "development", "false", "", "0", auth.OAuthConfig{}, true, false, "", 0},
		{"invalid history days neg fails", "development", "false", "", "-5", auth.OAuthConfig{}, true, false, "", 0},
		{"invalid history days non-int fails", "development", "false", "", "abc", auth.OAuthConfig{}, true, false, "", 0},
		{"prod missing public url fails", "production", "true", "", "", configuredOAuth, true, false, "", 0},
		{"prod http fails", "production", "true", "http://ledger.example.com", "", configuredOAuth, true, false, "", 0},
		{"prod localhost http fails", "production", "true", "http://localhost:8080", "", configuredOAuth, true, false, "", 0},
		{"prod missing google oauth fails", "production", "true", "https://ledger.example.com", "", auth.OAuthConfig{}, true, false, "", 0},
		{"public url with path fails", "production", "true", "https://ledger.example.com/app", "", configuredOAuth, true, false, "", 0},
		{"public url with query fails", "production", "true", "https://ledger.example.com?a=1", "", configuredOAuth, true, false, "", 0},
		{"public url with fragment fails", "production", "true", "https://ledger.example.com#x", "", configuredOAuth, true, false, "", 0},
		{"public url with userinfo fails", "production", "true", "https://user@ledger.example.com", "", configuredOAuth, true, false, "", 0},
		{"prod valid trims trailing slash", "production", "true", "https://ledger.example.com/", "60", configuredOAuth, false, true, "https://ledger.example.com", 60},
		{"dev localhost http allowed", "development", "true", "http://localhost:8080/", "", auth.OAuthConfig{}, false, true, "http://localhost:8080", 100},
		{"dev 127.0.0.1 http allowed", "development", "true", "http://127.0.0.1:8080", "", auth.OAuthConfig{}, false, true, "http://127.0.0.1:8080", 100},
		{"dev non-localhost http fails", "development", "true", "http://example.com:8080", "", auth.OAuthConfig{}, true, false, "", 0},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := resolveMCPConfig(tc.env, tc.enabled, tc.publicURL, tc.history, tc.oauth)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("resolveMCPConfig() error = nil, want error")
				}
				return
			}
			if err != nil {
				t.Fatalf("resolveMCPConfig() unexpected error: %v", err)
			}
			if got.Enabled != tc.wantEnable || got.PublicURL != tc.wantURL || got.HistoryDays != tc.wantDays {
				t.Fatalf("resolveMCPConfig() = %+v, want enabled=%t url=%q days=%d", got, tc.wantEnable, tc.wantURL, tc.wantDays)
			}
		})
	}
}

func TestResolveMCPIconURL(t *testing.T) {
	cases := []struct {
		name    string
		raw     string
		want    string
		wantErr bool
	}{
		{"empty allowed", "", "", false},
		{"whitespace allowed", "   ", "", false},
		{"google drive direct url", "https://lh3.googleusercontent.com/d/abc123", "https://lh3.googleusercontent.com/d/abc123", false},
		{"gcs url", "https://storage.googleapis.com/my-bucket/icon-512.png", "https://storage.googleapis.com/my-bucket/icon-512.png", false},
		{"http rejected", "http://example.com/icon.png", "", true},
		{"data uri rejected", "data:image/png;base64,AAAA", "", true},
		{"userinfo rejected", "https://user@example.com/icon.png", "", true},
		{"fragment rejected", "https://example.com/icon.png#x", "", true},
		{"internal space rejected", "https://example.com/my icon.png", "", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := resolveMCPIconURL(tc.raw)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("resolveMCPIconURL(%q) error = nil, want error", tc.raw)
				}
				return
			}
			if err != nil {
				t.Fatalf("resolveMCPIconURL(%q) unexpected error: %v", tc.raw, err)
			}
			if got != tc.want {
				t.Fatalf("resolveMCPIconURL(%q) = %q, want %q", tc.raw, got, tc.want)
			}
		})
	}
}

func TestResolveQuotaConfig(t *testing.T) {
	defaults, err := resolveQuotaConfig(func(string) string { return "" })
	if err != nil {
		t.Fatalf("defaults unexpected error: %v", err)
	}
	if defaults != api.DefaultQuotaConfig() {
		t.Fatalf("defaults = %+v, want %+v", defaults, api.DefaultQuotaConfig())
	}

	envMap := map[string]string{
		"GEMINI_USER_HOURLY_LIMIT":  "10",
		"GEMINI_USER_DAILY_LIMIT":   "40",
		"GEMINI_GLOBAL_DAILY_LIMIT": "0",
		"UPLOAD_USER_HOURLY_COUNT":  "15",
		"UPLOAD_USER_DAILY_BYTES":   "1048576",
		"MAX_ATTACHMENTS_BYTES":     "5242880",
		"FX_USER_PER_MIN_LIMIT":     "20",
		"FX_GLOBAL_PER_MIN_LIMIT":   "50",
	}
	got, err := resolveQuotaConfig(func(k string) string { return envMap[k] })
	if err != nil {
		t.Fatalf("overrides unexpected error: %v", err)
	}
	if got.GeminiUserHourlyLimit != 10 || got.GeminiUserDailyLimit != 40 || got.GeminiGlobalDailyLimit != 0 ||
		got.UploadUserHourlyCount != 15 || got.UploadUserDailyBytes != 1048576 || got.MaxAttachmentsBytes != 5242880 ||
		got.FXUserPerMinLimit != 20 || got.FXGlobalPerMinLimit != 50 {
		t.Fatalf("unexpected overrides: %+v", got)
	}

	for _, key := range []string{
		"GEMINI_USER_HOURLY_LIMIT",
		"GEMINI_USER_DAILY_LIMIT",
		"GEMINI_GLOBAL_DAILY_LIMIT",
		"UPLOAD_USER_HOURLY_COUNT",
		"UPLOAD_USER_DAILY_BYTES",
		"MAX_ATTACHMENTS_BYTES",
		"FX_USER_PER_MIN_LIMIT",
		"FX_GLOBAL_PER_MIN_LIMIT",
	} {
		for _, bad := range []string{"-1", "abc"} {
			if _, err := resolveQuotaConfig(func(k string) string {
				if k == key {
					return bad
				}
				return ""
			}); err == nil {
				t.Errorf("expected error for %s=%q", key, bad)
			}
		}
	}
}
