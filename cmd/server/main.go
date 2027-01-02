package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/nathanperkins/splitledger/internal/aireview"
	"github.com/nathanperkins/splitledger/internal/api"
	"github.com/nathanperkins/splitledger/internal/auth"
	"github.com/nathanperkins/splitledger/internal/buildinfo"
	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/fx"
	"github.com/nathanperkins/splitledger/internal/push"
	"github.com/nathanperkins/splitledger/internal/receipt"
	"github.com/nathanperkins/splitledger/internal/reconcile"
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
	aiReviewer := aireview.NewGeminiReviewer(os.Getenv("GEMINI_API_KEY"), os.Getenv("GEMINI_MODEL"))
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

	publicURL := mcpCfg.PublicURL
	if publicURL == "" {
		publicURL, err = api.ResolvePublicURL(env, os.Getenv("PUBLIC_URL"))
		if err != nil {
			return fmt.Errorf("PUBLIC_URL configuration: %w", err)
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

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	groupEvents := api.NewGroupEventHub()
	defer groupEvents.Close()

	reconcileGuard := &reconcile.Guard{}
	buildInfo := buildinfo.Resolve()
	r, _ := api.NewRouter(api.Deps{
		DB:                  dbConn,
		Queries:             queries,
		Sessions:            sessions,
		OAuth:               oauthCfg,
		AllowedEmails:       allowedEmails,
		AdminEmails:         adminEmails,
		Storage:             localStore,
		Receipts:            receiptScanner,
		AIReviewer:          aiReviewer,
		StatementPDF:        statementPDF,
		Push:                pushSvc,
		FXService:           fxSvc,
		Env:                 env,
		DevAuth:             devAuth,
		MCPEnabled:          mcpCfg.Enabled,
		PublicURL:           publicURL,
		MCPHistoryDays:      mcpCfg.HistoryDays,
		MCPIconURL:          mcpIconURL,
		Quota:               &quotaCfg,
		ReconciliationGuard: reconcileGuard,
		GroupEvents:         groupEvents,
		ShutdownCtx:         ctx,
		BuildVersion:        buildInfo.Version,
		BuildCommit:         buildInfo.Commit,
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
		WriteTimeout:      60 * time.Second,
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
		log.Printf("SplitLedger server listening on http://%s (build=%s, env=%s, dev_auth=%t, allowed_emails=%d, admin_emails=%d)", displayAddr, buildInfo.Label(), env, devAuth, len(allowedEmails), len(adminEmails))
	} else {
		log.Printf("SplitLedger server listening on http://%s (build=%s, env=%s, dev_auth=%t)", displayAddr, buildInfo.Label(), env, devAuth)
	}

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
	waitReconcileWorker := reconcile.StartWorker(reconcileCtx, dbConn, pushSvc, adminEmails, reconcile.Config{
		Interval:     reconcile.DefaultInterval,
		InitialDelay: reconcile.DefaultInitialDelay,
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
		if err := os.MkdirAll(dir, 0o750); err != nil {
			return fmt.Errorf("create output directory: %w", err)
		}
	}

	data, err := json.MarshalIndent(spec, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal openapi spec: %w", err)
	}
	data = append(data, '\n')

	if err := os.WriteFile(targetPath, data, 0o600); err != nil {
		return fmt.Errorf("write openapi file: %w", err)
	}
	return nil
}

type mcpConfig = api.MCPConfig

func resolveMCPConfig(env, rawEnabled, rawPublicURL, rawHistoryDays string, oauthCfg auth.OAuthConfig) (mcpConfig, error) {
	return api.ResolveMCPConfig(env, rawEnabled, rawPublicURL, rawHistoryDays, oauthCfg)
}

func resolveMCPIconURL(raw string) (string, error) {
	return api.ResolveMCPIconURL(raw)
}

func mountSPA(r *chi.Mux, distDir string) {
	api.MountSPA(r, distDir)
}
