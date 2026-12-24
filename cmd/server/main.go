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
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/nathanperkins/splitledger/internal/api"
	"github.com/nathanperkins/splitledger/internal/auth"
	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/push"
	"github.com/nathanperkins/splitledger/internal/receipt"
	"github.com/nathanperkins/splitledger/internal/seed"
	"github.com/nathanperkins/splitledger/internal/statement"
	"github.com/nathanperkins/splitledger/internal/storage"
)

func main() {
	exportOpenAPI := flag.String("export-openapi", "", "Write formatted OpenAPI JSON to the given path and exit")
	flag.Parse()

	if *exportOpenAPI != "" {
		_, humaAPI := api.NewRouter(api.Deps{})
		if err := writeOpenAPI(*exportOpenAPI, humaAPI.OpenAPI()); err != nil {
			log.Fatalf("export openapi: %v", err)
		}
		return
	}

	env := strings.ToLower(strings.TrimSpace(envOrDefault("ENV", "development")))
	isProd := env == "production"
	devAuth := resolveDevAuth(os.Getenv("DEV_AUTH"), env)

	sessionSecret, err := resolveSessionSecret(os.Getenv("SESSION_SECRET"), isProd)
	if err != nil {
		log.Fatalf("session configuration: %v", err)
	}
	sessions, err := auth.NewSessionManager(sessionSecret, isProd)
	if err != nil {
		log.Fatalf("init session manager: %v", err)
	}

	dbPath := envOrDefault("DATABASE_PATH", "data/splitledger.db")
	dbConn, err := db.Open(context.Background(), dbPath)
	if err != nil {
		log.Fatalf("open database %q: %v", dbPath, err)
	}
	defer func() { _ = dbConn.Close() }()

	attachmentsDir := envOrDefault("ATTACHMENTS_DIR", "data/attachments")
	localStore, err := storage.NewLocalStorage(attachmentsDir)
	if err != nil {
		log.Fatalf("open attachments dir %q: %v", attachmentsDir, err)
	}
	defer func() { _ = localStore.Close() }()

	oauthCfg := auth.OAuthConfig{
		ClientID:     os.Getenv("GOOGLE_CLIENT_ID"),
		ClientSecret: os.Getenv("GOOGLE_CLIENT_SECRET"),
		RedirectURL:  os.Getenv("GOOGLE_REDIRECT_URL"),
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
		}
	} else if vapidPub != "" || vapidPriv != "" {
		log.Printf("WARNING: both VAPID_PUBLIC_KEY and VAPID_PRIVATE_KEY are required; Web Push disabled")
	}

	r, _ := api.NewRouter(api.Deps{
		DB:           dbConn,
		Queries:      queries,
		Sessions:     sessions,
		OAuth:        oauthCfg,
		Storage:      localStore,
		Receipts:     receiptScanner,
		StatementPDF: statementPDF,
		Push:         pushSvc,
		Env:          env,
		DevAuth:      devAuth,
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
			log.Fatalf("seed demo data: %v", err)
		}
		if seeded {
			log.Printf("seeded demo users, Household, Tahoe Trip, and Costa Rica Trip groups")
		}
	}

	const distDir = "web/dist"
	if info, err := os.Stat(distDir); err == nil && info.IsDir() {
		mountSPA(r, distDir)
	}

	port := envOrDefault("PORT", "8080")
	srv := &http.Server{
		Addr:              ":" + port,
		Handler:           r,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      45 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	if devAuth {
		log.Printf("WARNING: DEV_AUTH is enabled (env=%s); /api/auth/dev-switch is active", env)
	}
	log.Printf("SplitLedger server listening on http://localhost:%s (env=%s, dev_auth=%t)", port, env, devAuth)
	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatalf("server failed: %v", err)
	}
}

func envOrDefault(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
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
		http.ServeContent(w, req, "index.html", modTime, bytes.NewReader(indexBytes))
	})
}
