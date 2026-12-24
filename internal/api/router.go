package api

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"

	"github.com/nathanperkins/splitledger/internal/auth"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/push"
	"github.com/nathanperkins/splitledger/internal/receipt"
	"github.com/nathanperkins/splitledger/internal/statement"
	"github.com/nathanperkins/splitledger/internal/storage"
)

// Deps supplies runtime dependencies for the HTTP API router.
// All fields may be nil when constructing the router solely to export OpenAPI.
type Deps struct {
	DB            *sql.DB
	Queries       *sqlc.Queries
	Sessions      *auth.SessionManager
	OAuth         auth.OAuthConfig
	AllowedEmails []string
	Storage       storage.Adapter
	Receipts      receipt.Extractor
	StatementPDF  statement.PDFExtractor
	Push          *push.Service
	Env           string
	DevAuth       bool
}

type server struct {
	deps                Deps
	devAuthEnabled      bool
	isProd              bool
	allowedEmails       map[string]struct{}
	receiptSem          chan struct{}
	receiptLimiter      *receiptRateLimiter
	importSem           chan struct{}
	importLimiter       *receiptRateLimiter
	pushSubLimiter      *receiptRateLimiter
	inviteCreateLimiter *receiptRateLimiter
	inviteAccessLimiter *receiptRateLimiter
	dupCheckLimiter     *receiptRateLimiter
	avatarLimiter       *receiptRateLimiter
}

// HealthResponse describes the JSON payload returned by GET /api/health.
type HealthResponse struct {
	Status  string `json:"status" doc:"Service health status"`
	Service string `json:"service" doc:"Service identifier"`
	Message string `json:"message" doc:"Human-readable status greeting"`
}

// HealthOutput wraps the Huma response body for GET /api/health.
type HealthOutput struct {
	Body HealthResponse
}

// IsDevEnv reports whether normalized env permits explicit DEV_AUTH=true.
func IsDevEnv(normEnv string) bool {
	switch normEnv {
	case "development", "local", "test":
		return true
	default:
		return false
	}
}

// NewRouter constructs the Chi router and Huma v2 API with all routes registered.
func NewRouter(deps Deps) (*chi.Mux, huma.API) {
	normEnv := strings.ToLower(strings.TrimSpace(deps.Env))
	isProd := normEnv == "production"
	var allowedEmails map[string]struct{}
	for _, raw := range deps.AllowedEmails {
		email := strings.ToLower(strings.TrimSpace(raw))
		if email == "" {
			continue
		}
		if allowedEmails == nil {
			allowedEmails = make(map[string]struct{}, len(deps.AllowedEmails))
		}
		allowedEmails[email] = struct{}{}
	}
	s := &server{
		deps:                deps,
		devAuthEnabled:      deps.DevAuth && IsDevEnv(normEnv),
		isProd:              isProd,
		allowedEmails:       allowedEmails,
		receiptSem:          make(chan struct{}, maxConcurrentReceiptScans),
		receiptLimiter:      newReceiptRateLimiter(maxReceiptScansPerMin, receiptRateWindow),
		importSem:           make(chan struct{}, maxConcurrentImportParses),
		importLimiter:       newReceiptRateLimiter(maxImportParsesPerMin, importRateWindow),
		pushSubLimiter:      newReceiptRateLimiter(maxPushSubscribesPerMin, pushSubRateWindow),
		inviteCreateLimiter: newReceiptRateLimiter(maxInviteCreatesPerHour, inviteCreateRateWindow),
		inviteAccessLimiter: newReceiptRateLimiter(maxInviteAccessesPerMin, inviteAccessRateWindow),
		dupCheckLimiter:     newReceiptRateLimiter(maxDuplicateChecksPerMin, duplicateCheckRateWindow),
		avatarLimiter:       newReceiptRateLimiter(maxAvatarUploadsMin, avatarRateWindow),
	}

	r := chi.NewRouter()
	r.Use(middleware.Recoverer)
	r.Use(securityHeadersMiddleware(isProd))
	r.Use(csrfOriginMiddleware)
	r.Use(authCacheHeadersMiddleware)
	if deps.Sessions != nil && deps.Queries != nil {
		r.Use(auth.AuthMiddleware(deps.Sessions, deps.Queries))
	}

	cfg := huma.DefaultConfig("SplitLedger API", "0.1.0")
	humaAPI := humachi.New(r, cfg)

	s.registerHealthRoutes(humaAPI)
	s.registerAuthRoutes(r, humaAPI)
	s.registerAvatarRoutes(r)
	s.registerGroupRoutes(humaAPI)
	s.registerInviteRoutes(humaAPI)
	s.registerPushRoutes(humaAPI)
	s.registerExpenseRoutes(humaAPI)
	s.registerDuplicateRoutes(humaAPI)
	s.registerRefundRoutes(humaAPI)
	s.registerSettlementRoutes(humaAPI)
	s.registerRecurringAndExportRoutes(humaAPI, r)
	s.registerReceiptRoutes(r, humaAPI)
	s.registerImportRoutes(r, humaAPI)
	s.registerAttachmentRoutes(r)

	return r, humaAPI
}

func securityHeadersMiddleware(isProd bool) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			h := w.Header()
			h.Set("X-Content-Type-Options", "nosniff")
			h.Set("X-Frame-Options", "DENY")
			h.Set("Referrer-Policy", "strict-origin-when-cross-origin")
			if isProd {
				h.Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
			}
			next.ServeHTTP(w, r)
		})
	}
}

func csrfOriginMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
			if strings.EqualFold(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site")), "cross-site") {
				http.Error(w, "cross-site request forbidden", http.StatusForbidden)
				return
			}
			if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" {
				u, err := url.Parse(origin)
				if err != nil || u.Host == "" || !strings.EqualFold(u.Host, r.Host) {
					http.Error(w, "cross-origin request forbidden", http.StatusForbidden)
					return
				}
			}
		}
		next.ServeHTTP(w, r)
	})
}

func authCacheHeadersMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		if p == "/api/auth/session" ||
			p == "/api/auth/me" ||
			p == "/api/auth/me/avatar" ||
			p == "/api/auth/dev-users" ||
			p == "/api/receipts/config" ||
			strings.HasPrefix(p, "/api/push/") ||
			strings.HasPrefix(p, "/api/invites/") ||
			p == "/api/import-drafts" ||
			strings.HasPrefix(p, "/api/import-drafts/") ||
			(strings.HasPrefix(p, "/api/groups/") && strings.HasSuffix(p, "/invites")) ||
			(strings.HasPrefix(p, "/api/groups/") && strings.HasSuffix(p, "/expenses/check-duplicates")) ||
			(strings.HasPrefix(p, "/api/groups/") && strings.HasSuffix(p, "/imports/parse")) ||
			(strings.HasPrefix(p, "/api/groups/") && strings.HasSuffix(p, "/imports/splitwise/inspect")) ||
			(strings.HasPrefix(p, "/api/groups/") && strings.HasSuffix(p, "/imports/splitwise/parse")) {
			h := w.Header()
			h.Set("Cache-Control", "private, no-store")
			h.Add("Vary", "Cookie")
		}
		next.ServeHTTP(w, r)
	})
}

func isSQLiteUniqueConstraintError(err error) bool {
	var sqErr *sqlite.Error
	if !errors.As(err, &sqErr) {
		return false
	}
	code := sqErr.Code()
	return code == sqlite3.SQLITE_CONSTRAINT_UNIQUE || code == sqlite3.SQLITE_CONSTRAINT_PRIMARYKEY
}

func (s *server) registerHealthRoutes(humaAPI huma.API) {
	huma.Register(humaAPI, huma.Operation{
		OperationID: "get-health",
		Method:      http.MethodGet,
		Path:        "/api/health",
		Summary:     "Health check",
		Description: "Returns service health and greeting metadata.",
		Tags:        []string{"System"},
	}, func(_ context.Context, _ *struct{}) (*HealthOutput, error) {
		return &HealthOutput{
			Body: HealthResponse{
				Status:  "ok",
				Service: "splitledger",
				Message: "Hello from SplitLedger",
			},
		}, nil
	})
}
