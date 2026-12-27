package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/nathanperkins/splitledger/internal/api"
	"github.com/nathanperkins/splitledger/internal/auth"
	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/fx"
	"github.com/nathanperkins/splitledger/internal/push"
	"github.com/nathanperkins/splitledger/internal/receipt"
	"github.com/nathanperkins/splitledger/internal/seed"
	"github.com/nathanperkins/splitledger/internal/statement"
	"github.com/nathanperkins/splitledger/internal/storage"
)

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	exportOpenAPI := flag.String("export-openapi", "", "Write formatted OpenAPI JSON to the given path and exit")
	flag.Parse()

	if *exportOpenAPI != "" {
		_, humaAPI := api.NewRouter(api.Deps{})
		if err := writeOpenAPI(*exportOpenAPI, humaAPI.OpenAPI()); err != nil {
			return fmt.Errorf("export openapi: %w", err)
		}
		return nil
	}

	env := strings.ToLower(strings.TrimSpace(envOrDefault("ENV", "development")))
	isProd := env == "production"
	devAuth := resolveDevAuth(os.Getenv("DEV_AUTH"), env)

	sessionSecret, err := resolveSessionSecret(os.Getenv("SESSION_SECRET"), isProd)
	if err != nil {
		return fmt.Errorf("session configuration: %w", err)
	}
	sessions, err := auth.NewSessionManager(sessionSecret, isProd)
	if err != nil {
		return fmt.Errorf("init session manager: %w", err)
	}

	dbPath := envOrDefault("DATABASE_PATH", "data/splitledger.db")
	dbConn, err := db.Open(context.Background(), dbPath)
	if err != nil {
		return fmt.Errorf("open database %q: %w", dbPath, err)
	}
	defer func() {
		if closeErr := dbConn.Close(); closeErr != nil {
			log.Printf("close database %q: %v", dbPath, closeErr)
		}
	}()

	attachmentsDir := envOrDefault("ATTACHMENTS_DIR", "data/attachments")
	localStore, err := storage.NewLocalStorage(attachmentsDir)
	if err != nil {
		return fmt.Errorf("open attachments dir %q: %w", attachmentsDir, err)
	}
	defer func() {
		if closeErr := localStore.Close(); closeErr != nil {
			log.Printf("close attachments dir %q: %v", attachmentsDir, closeErr)
		}
	}()

	oauthCfg := auth.OAuthConfig{
		ClientID:     os.Getenv("GOOGLE_CLIENT_ID"),
		ClientSecret: os.Getenv("GOOGLE_CLIENT_SECRET"),
		RedirectURL:  os.Getenv("GOOGLE_REDIRECT_URL"),
	}

	allowedEmails, err := parseAllowedEmails(os.Getenv("ALLOWED_EMAILS"))
	if err != nil {
		return fmt.Errorf("ALLOWED_EMAILS configuration: %w", err)
	}
	adminEmails, err := parseAdminEmails(os.Getenv("ADMIN_EMAILS"))
	if err != nil {
		return fmt.Errorf("ADMIN_EMAILS configuration: %w", err)
	}
	allowAnyEmail, _ := strconv.ParseBool(strings.TrimSpace(os.Getenv("ALLOW_ANY_EMAIL")))
	if isProd && oauthCfg.Configured() && len(allowedEmails) == 0 && !allowAnyEmail {
		return fmt.Errorf("ALLOWED_EMAILS must be set in production when Google OAuth is configured (or set ALLOW_ANY_EMAIL=true)")
	}

	receiptScanner := receipt.NewScanner(os.Getenv("GEMINI_API_KEY"), os.Getenv("GEMINI_MODEL"))
	statementPDF := statement.NewGeminiPDFExtractor(os.Getenv("GEMINI_API_KEY"), os.Getenv("GEMINI_MODEL"))

	queries := sqlc.New(dbConn)
	var pushSvc *push.Service
	vapidPub := strings.TrimSpace(os.Getenv("VAPID_PUBLIC_KEY"))
	vapidPriv := strings.TrimSpace(os.Getenv("VAPID_PRIVATE_KEY"))
	vapidSubj := strings.TrimSpace(os.Getenv("VAPID_SUBJECT"))
	if vapidPub != "" && vapidPriv != "" {
		sender, err := push.NewWebPushSender(vapidPub, vapidPriv, vapidSubj)
		if err != nil {
			log.Printf("WARNING: disabling Web Push due to invalid VAPID config: %v", err)
		} else {
			pushSvc = push.NewService(push.NewSQLCStore(queries), sender, vapidPub)
			subj := vapidSubj
			if subj == "" {
				subj = "notifications@splitledger.app"
			}
			log.Printf("Web Push enabled (subject=%s)", subj)
		}
	} else if vapidPub != "" || vapidPriv != "" {
		log.Printf("WARNING: both VAPID_PUBLIC_KEY and VAPID_PRIVATE_KEY are required; Web Push disabled")
	}

	mcpCfg, err := resolveMCPConfig(
		env,
		os.Getenv("MCP_ENABLED"),
		os.Getenv("PUBLIC_URL"),
		os.Getenv("MCP_HISTORY_DAYS"),
		oauthCfg,
	)
	if err != nil {
		return fmt.Errorf("MCP configuration: %w", err)
	}
	var mcpIconURL string
	if mcpCfg.Enabled {
		mcpIconURL, err = resolveMCPIconURL(os.Getenv("MCP_ICON_URL"))
		if err != nil {
			return fmt.Errorf("MCP configuration: %w", err)
		}
	}

	quotaCfg, err := resolveQuotaConfig(os.Getenv)
	if err != nil {
		return fmt.Errorf("quota configuration: %w", err)
	}

	fxSvc := fx.NewService(
		queries,
		fx.WithOutboundLimiter(quotaCfg.FXGlobalPerMinLimit, time.Minute),
	)

	reconcileGuard := &api.ReconciliationGuard{}
	r, _ := api.NewRouter(api.Deps{
		DB:                  dbConn,
		Queries:             queries,
		Sessions:            sessions,
		OAuth:               oauthCfg,
		AllowedEmails:       allowedEmails,
		AdminEmails:         adminEmails,
		Storage:             localStore,
		Receipts:            receiptScanner,
		StatementPDF:        statementPDF,
		Push:                pushSvc,
		FXService:           fxSvc,
		Env:                 env,
		DevAuth:             devAuth,
		MCPEnabled:          mcpCfg.Enabled,
		PublicURL:           mcpCfg.PublicURL,
		MCPHistoryDays:      mcpCfg.HistoryDays,
		MCPIconURL:          mcpIconURL,
		Quota:               &quotaCfg,
		ReconciliationGuard: reconcileGuard,
	})

	if devAuth {
		seeded, err := seed.RunIfDevEmpty(context.Background(), seed.Options{
			DB:             dbConn,
			Queries:        queries,
			Sessions:       sessions,
			Router:         r,
			DevAuthEnabled: devAuth,
			SeedDemoEnv:    os.Getenv("SEED_DEMO"),
		})
		if err != nil {
			return fmt.Errorf("seed demo data: %w", err)
		}
		if seeded {
			log.Printf("seeded demo users, Household, Tahoe Trip, Costa Rica Trip, and Japan Trip groups")
		}
	}

	const distDir = "web/dist"
	if info, err := os.Stat(distDir); err == nil && info.IsDir() {
		mountSPA(r, distDir)
	}

	bindAddr := os.Getenv("BIND_ADDR")
	port := envOrDefault("PORT", "8080")
	listenAddr := resolveListenAddr(bindAddr, port)
	srv := &http.Server{
		Addr:              listenAddr,
		Handler:           r,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      45 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	if devAuth {
		log.Printf("WARNING: DEV_AUTH is enabled (env=%s); /api/auth/dev-switch is active", env)
	}
	displayAddr := listenAddr
	if strings.HasPrefix(listenAddr, ":") {
		displayAddr = "localhost" + listenAddr
	}
	if len(allowedEmails) > 0 || len(adminEmails) > 0 {
		log.Printf("SplitLedger server listening on http://%s (env=%s, dev_auth=%t, allowed_emails=%d, admin_emails=%d)", displayAddr, env, devAuth, len(allowedEmails), len(adminEmails))
	} else {
		log.Printf("SplitLedger server listening on http://%s (env=%s, dev_auth=%t)", displayAddr, env, devAuth)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	gcCtx, stopGCWorker := context.WithCancel(context.Background())
	waitGCWorker := api.StartAttachmentGCWorker(gcCtx, dbConn, localStore, api.AttachmentGCConfig{
		MinAge:       api.DefaultAttachmentGCMinAge,
		Interval:     api.DefaultAttachmentGCInterval,
		InitialDelay: api.DefaultAttachmentGCInitialDelay,
	})
	defer func() {
		stopGCWorker()
		waitGCWorker()
	}()

	reconcileCtx, stopReconcileWorker := context.WithCancel(context.Background())
	waitReconcileWorker := api.StartReconciliationWorker(reconcileCtx, dbConn, pushSvc, adminEmails, api.ReconciliationConfig{
		Interval:     api.DefaultReconciliationInterval,
		InitialDelay: api.DefaultReconciliationInitialDelay,
		Guard:        reconcileGuard,
	})
	defer func() {
		stopReconcileWorker()
		waitReconcileWorker()
	}()

	var stopPushWorker context.CancelFunc
	waitPushWorker := func() {}
	if pushSvc != nil && pushSvc.Enabled() {
		var pushWorkerCtx context.Context
		pushWorkerCtx, stopPushWorker = context.WithCancel(context.Background())
		waitPushWorker = api.StartPushDebounceWorker(pushWorkerCtx, dbConn, pushSvc, api.PushDebounceTickInterval)
		defer func() {
			stopPushWorker()
			waitPushWorker()
		}()
	}

	serverErr := runServer(ctx, srv, 10*time.Second)
	stopGCWorker()
	waitGCWorker()
	stopReconcileWorker()
	waitReconcileWorker()
	if pushSvc != nil && pushSvc.Enabled() {
		stopPushWorker()
		waitPushWorker()
		flushCtx, flushCancel := context.WithTimeout(context.Background(), 8*time.Second)
		flushed := api.FlushPendingPushNotifications(flushCtx, dbConn, pushSvc, true)
		flushCancel()
		if flushed > 0 {
			log.Printf("flushed %d pending push notification burst(s) during shutdown", flushed)
		}
	}
	if serverErr != nil {
		return fmt.Errorf("server error: %w", serverErr)
	}
	return nil
}

func parseAllowedEmails(raw string) ([]string, error) {
	return parseEmailAllowlist("ALLOWED_EMAILS", raw)
}

func parseAdminEmails(raw string) ([]string, error) {
	return parseEmailAllowlist("ADMIN_EMAILS", raw)
}

func parseEmailAllowlist(envName, raw string) ([]string, error) {
	if raw == "" {
		return nil, nil
	}
	seen := make(map[string]struct{})
	var out []string
	for _, part := range strings.Split(raw, ",") {
		email := strings.ToLower(strings.TrimSpace(part))
		if email == "" {
			continue
		}
		local, domain, ok := strings.Cut(email, "@")
		if !ok || local == "" || domain == "" || strings.ContainsAny(email, " \t\r\n") {
			return nil, fmt.Errorf("invalid email entry in %s", envName)
		}
		if _, exists := seen[email]; exists {
			continue
		}
		seen[email] = struct{}{}
		out = append(out, email)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%s is set but contains no valid email addresses", envName)
	}
	return out, nil
}

func resolveListenAddr(bindAddr, port string) string {
	p := strings.TrimPrefix(strings.TrimSpace(port), ":")
	if p == "" {
		p = "8080"
	}
	host := strings.TrimSpace(bindAddr)
	host = strings.TrimPrefix(host, "[")
	host = strings.TrimSuffix(host, "]")
	if host == "" {
		return ":" + p
	}
	return net.JoinHostPort(host, p)
}

func runServer(ctx context.Context, srv *http.Server, shutdownTimeout time.Duration) error {
	ln, err := net.Listen("tcp", srv.Addr)
	if err != nil {
		return fmt.Errorf("listen %s: %w", srv.Addr, err)
	}
	return runServerWithListener(ctx, srv, ln, shutdownTimeout)
}

func runServerWithListener(ctx context.Context, srv *http.Server, ln net.Listener, shutdownTimeout time.Duration) error {
	errCh := make(chan error, 1)
	go func() {
		if err := srv.Serve(ln); err != nil && err != http.ErrServerClosed {
			errCh <- err
			return
		}
		errCh <- nil
	}()

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
		log.Printf("shutdown signal received; draining connections (timeout=%s)", shutdownTimeout)
		shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
		defer cancel()
		shutdownErr := srv.Shutdown(shutdownCtx)
		serveErr := <-errCh
		if shutdownErr != nil {
			return shutdownErr
		}
		return serveErr
	}
}

func envOrDefault(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func resolveQuotaConfig(getenv func(string) string) (api.QuotaConfig, error) {
	cfg := api.DefaultQuotaConfig()
	var err error
	if cfg.GeminiUserHourlyLimit, err = parseNonNegIntEnv(getenv, "GEMINI_USER_HOURLY_LIMIT", cfg.GeminiUserHourlyLimit); err != nil {
		return api.QuotaConfig{}, err
	}
	if cfg.GeminiUserDailyLimit, err = parseNonNegIntEnv(getenv, "GEMINI_USER_DAILY_LIMIT", cfg.GeminiUserDailyLimit); err != nil {
		return api.QuotaConfig{}, err
	}
	if cfg.GeminiGlobalDailyLimit, err = parseNonNegIntEnv(getenv, "GEMINI_GLOBAL_DAILY_LIMIT", cfg.GeminiGlobalDailyLimit); err != nil {
		return api.QuotaConfig{}, err
	}
	if cfg.UploadUserHourlyCount, err = parseNonNegIntEnv(getenv, "UPLOAD_USER_HOURLY_COUNT", cfg.UploadUserHourlyCount); err != nil {
		return api.QuotaConfig{}, err
	}
	if cfg.UploadUserDailyBytes, err = parseNonNegInt64Env(getenv, "UPLOAD_USER_DAILY_BYTES", cfg.UploadUserDailyBytes); err != nil {
		return api.QuotaConfig{}, err
	}
	if cfg.MaxAttachmentsBytes, err = parseNonNegInt64Env(getenv, "MAX_ATTACHMENTS_BYTES", cfg.MaxAttachmentsBytes); err != nil {
		return api.QuotaConfig{}, err
	}
	if cfg.FXUserPerMinLimit, err = parseNonNegIntEnv(getenv, "FX_USER_PER_MIN_LIMIT", cfg.FXUserPerMinLimit); err != nil {
		return api.QuotaConfig{}, err
	}
	if cfg.FXGlobalPerMinLimit, err = parseNonNegIntEnv(getenv, "FX_GLOBAL_PER_MIN_LIMIT", cfg.FXGlobalPerMinLimit); err != nil {
		return api.QuotaConfig{}, err
	}
	return cfg, nil
}

func parseNonNegIntEnv(getenv func(string) string, key string, fallback int) (int, error) {
	raw := strings.TrimSpace(getenv(key))
	if raw == "" {
		return fallback, nil
	}
	v, err := strconv.Atoi(raw)
	if err != nil || v < 0 {
		return 0, fmt.Errorf("%s must be a non-negative integer (got %q)", key, raw)
	}
	return v, nil
}

func parseNonNegInt64Env(getenv func(string) string, key string, fallback int64) (int64, error) {
	raw := strings.TrimSpace(getenv(key))
	if raw == "" {
		return fallback, nil
	}
	v, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || v < 0 {
		return 0, fmt.Errorf("%s must be a non-negative integer (got %q)", key, raw)
	}
	return v, nil
}

func resolveDevAuth(raw, normEnv string) bool {
	if !api.IsDevEnv(normEnv) {
		return false
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return false
	}
	enabled, err := strconv.ParseBool(trimmed)
	if err != nil {
		return false
	}
	return enabled
}

func resolveSessionSecret(raw string, isProd bool) ([]byte, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed != "" {
		secret := []byte(trimmed)
		if isProd && len(secret) < 32 {
			return nil, fmt.Errorf("SESSION_SECRET must be at least 32 bytes in production")
		}
		return secret, nil
	}
	if isProd {
		return nil, fmt.Errorf("SESSION_SECRET is required in production")
	}
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return nil, fmt.Errorf("generate ephemeral dev session secret: %w", err)
	}
	log.Printf("note: SESSION_SECRET unset; generated ephemeral random secret for %s mode", "development")
	return buf, nil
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

type mcpConfig struct {
	Enabled     bool
	PublicURL   string
	HistoryDays int
}

const defaultMCPHistoryDays = 100

func resolveMCPConfig(env, rawEnabled, rawPublicURL, rawHistoryDays string, oauthCfg auth.OAuthConfig) (mcpConfig, error) {
	cfg := mcpConfig{
		HistoryDays: defaultMCPHistoryDays,
	}

	if trimmedDays := strings.TrimSpace(rawHistoryDays); trimmedDays != "" {
		days, err := strconv.Atoi(trimmedDays)
		if err != nil || days < 1 {
			return mcpConfig{}, fmt.Errorf("MCP_HISTORY_DAYS must be a positive integer (>= 1)")
		}
		cfg.HistoryDays = days
	}

	trimmedEnabled := strings.TrimSpace(rawEnabled)
	if trimmedEnabled == "" {
		return cfg, nil
	}
	enabled, err := strconv.ParseBool(trimmedEnabled)
	if err != nil {
		return mcpConfig{}, fmt.Errorf("MCP_ENABLED must be a boolean (got %q)", trimmedEnabled)
	}
	if !enabled {
		return cfg, nil
	}
	cfg.Enabled = true

	normEnv := strings.ToLower(strings.TrimSpace(env))
	isProd := normEnv == "production"

	pub := strings.TrimRight(strings.TrimSpace(rawPublicURL), "/")
	if pub == "" {
		return mcpConfig{}, fmt.Errorf("PUBLIC_URL is required when MCP_ENABLED=true")
	}
	u, err := url.Parse(pub)
	if err != nil || u.Host == "" || u.Opaque != "" {
		return mcpConfig{}, fmt.Errorf("PUBLIC_URL must be a valid origin URL")
	}
	if u.User != nil {
		return mcpConfig{}, fmt.Errorf("PUBLIC_URL must not contain userinfo")
	}
	if u.Path != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.RawFragment != "" {
		return mcpConfig{}, fmt.Errorf("PUBLIC_URL must not contain a path, query, or fragment")
	}

	switch u.Scheme {
	case "https":
		// Allowed in all environments.
	case "http":
		if isProd {
			return mcpConfig{}, fmt.Errorf("PUBLIC_URL must use https:// when ENV=production and MCP_ENABLED=true")
		}
		host := u.Hostname()
		if host != "localhost" && host != "127.0.0.1" {
			return mcpConfig{}, fmt.Errorf("PUBLIC_URL with http:// is only allowed for localhost or 127.0.0.1 in non-production environments")
		}
	default:
		return mcpConfig{}, fmt.Errorf("PUBLIC_URL must use https:// (or http://localhost / http://127.0.0.1 in non-production)")
	}

	if port := u.Port(); port != "" {
		portNum, err := strconv.Atoi(port)
		if err != nil || portNum < 1 || portNum > 65535 {
			return mcpConfig{}, fmt.Errorf("PUBLIC_URL has an invalid port")
		}
	}

	if isProd && !oauthCfg.Configured() {
		return mcpConfig{}, fmt.Errorf("Google OAuth (GOOGLE_CLIENT_ID, GOOGLE_CLIENT_SECRET, GOOGLE_REDIRECT_URL) must be configured in production when MCP_ENABLED=true")
	}

	cfg.PublicURL = u.Scheme + "://" + u.Host
	return cfg, nil
}

func resolveMCPIconURL(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	for i := 0; i < len(trimmed); i++ {
		if trimmed[i] <= 0x20 || trimmed[i] == 0x7f {
			return "", fmt.Errorf("MCP_ICON_URL must not contain whitespace or control characters")
		}
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Host == "" || u.Opaque != "" {
		return "", fmt.Errorf("MCP_ICON_URL must be a valid https:// URL")
	}
	if u.Scheme != "https" {
		return "", fmt.Errorf("MCP_ICON_URL must use https://")
	}
	if u.User != nil {
		return "", fmt.Errorf("MCP_ICON_URL must not contain userinfo")
	}
	if u.Fragment != "" || u.RawFragment != "" {
		return "", fmt.Errorf("MCP_ICON_URL must not contain a fragment")
	}
	return u.String(), nil
}

func mountSPA(r *chi.Mux, distDir string) {
	distFS := os.DirFS(distDir)
	fileServer := http.FileServer(http.FS(distFS))

	r.NotFound(func(w http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodGet && req.Method != http.MethodHead {
			http.NotFound(w, req)
			return
		}
		cleaned := path.Clean("/" + req.URL.Path)
		if cleaned == "/api" || strings.HasPrefix(cleaned, "/api/") {
			http.NotFound(w, req)
			return
		}
		if cleaned == "/mcp" || strings.HasPrefix(cleaned, "/mcp/") {
			http.NotFound(w, req)
			return
		}
		if cleaned == "/oauth" || strings.HasPrefix(cleaned, "/oauth/") {
			http.NotFound(w, req)
			return
		}
		if strings.HasPrefix(cleaned, "/.well-known/oauth-") {
			http.NotFound(w, req)
			return
		}

		rel := strings.TrimPrefix(cleaned, "/")
		if rel != "" && rel != "index.html" {
			if info, err := fs.Stat(distFS, rel); err == nil && !info.IsDir() {
				if rel == "sw.js" {
					w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
					w.Header().Set("Cache-Control", "no-cache")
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
