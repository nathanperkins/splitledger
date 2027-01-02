package api

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"

	"github.com/nathanperkins/splitledger/internal/aireview"
	"github.com/nathanperkins/splitledger/internal/auth"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/fx"
	"github.com/nathanperkins/splitledger/internal/push"
	"github.com/nathanperkins/splitledger/internal/receipt"
	"github.com/nathanperkins/splitledger/internal/reconcile"
	"github.com/nathanperkins/splitledger/internal/statement"
	"github.com/nathanperkins/splitledger/internal/storage"
)

// Deps supplies runtime dependencies for the HTTP API router.
// All fields may be nil when constructing the router solely to export OpenAPI.
type Deps struct {
	DB                  *sql.DB
	Queries             *sqlc.Queries
	Sessions            *auth.SessionManager
	OAuth               auth.OAuthConfig
	AllowedEmails       []string
	AdminEmails         []string
	Storage             storage.Adapter
	Receipts            receipt.Extractor
	AIReviewer          aireview.Reviewer
	StatementPDF        statement.PDFExtractor
	Push                *push.Service
	FXService           *fx.Service
	Env                 string
	DevAuth             bool
	MCPEnabled          bool
	PublicURL           string
	MCPHistoryDays      int
	MCPIconURL          string
	Quota               *QuotaConfig
	ReconciliationGuard *reconcile.Guard
	GroupEvents         *GroupEventHub
	ShutdownCtx         context.Context
	BuildVersion        string
	BuildCommit         string
}

type server struct {
	deps                      Deps
	devAuthEnabled            bool
	isProd                    bool
	publicURL                 string
	mcpIconURL                string
	mcpHistoryDays            int
	mcpSchemaCache            *mcp.SchemaCache
	allowedEmails             map[string]struct{}
	adminEmails               map[string]struct{}
	receiptSem                chan struct{}
	receiptLimiter            *receiptRateLimiter
	aiReviewSem               chan struct{}
	aiReviewLimiter           *receiptRateLimiter
	importSem                 chan struct{}
	importLimiter             *receiptRateLimiter
	pushSubLimiter            *receiptRateLimiter
	pushTestLimiter           *receiptRateLimiter
	notificationUnreadLimiter *receiptRateLimiter
	notificationReadLimiter   *receiptRateLimiter
	inviteCreateLimiter       *receiptRateLimiter
	inviteAccessLimiter       *receiptRateLimiter
	dupCheckLimiter           *receiptRateLimiter
	avatarLimiter             *receiptRateLimiter
	fxUserLimiter             *receiptRateLimiter
	oauthRegisterLimiter      *receiptRateLimiter
	oauthAuthorizeLimiter     *receiptRateLimiter
	oauthTokenLimiter         *receiptRateLimiter
	mcpLimiter                *receiptRateLimiter
	reconciliationRunLimiter  *receiptRateLimiter
	reconciliationGuard       *reconcile.Guard
	groupEvents               *GroupEventHub
	shutdownCtx               context.Context
	sseHeartbeatInterval      time.Duration
	geminiQuota               *geminiQuota
	uploadQuota               *uploadQuota
	maxAttachmentsBytes       int64
	mcpLastUsedMu             sync.Mutex
	mcpLastUsedAt             map[string]time.Time
	oauthCleanupMu            sync.Mutex
	oauthCleanupRunning       bool
	lastOAuthCleanup          time.Time
	idempotencyCleanupMu      sync.Mutex
	idempotencyCleanupRunning bool
	lastIdempotencyCleanup    time.Time
}

// HealthResponse describes the JSON payload returned by GET /api/health.
type HealthResponse struct {
	Status  string `json:"status" doc:"Service health status"`
	Service string `json:"service" doc:"Service identifier"`
	Message string `json:"message" doc:"Human-readable status greeting"`
	Version string `json:"version,omitempty" doc:"Optional release version tag"`
	Commit  string `json:"commit,omitempty" doc:"Short Git commit SHA of this build"`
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

func normalizeEmailSet(list []string) map[string]struct{} {
	var out map[string]struct{}
	for _, raw := range list {
		email := strings.ToLower(strings.TrimSpace(raw))
		if email == "" {
			continue
		}
		if out == nil {
			out = make(map[string]struct{}, len(list))
		}
		out[email] = struct{}{}
	}
	return out
}

// NewRouter constructs the Chi router and Huma v2 API with all routes registered.
func NewRouter(deps Deps) (*chi.Mux, huma.API) {
	normEnv := strings.ToLower(strings.TrimSpace(deps.Env))
	isProd := normEnv == "production"
	publicURL := strings.TrimRight(strings.TrimSpace(deps.PublicURL), "/")
	mcpHistoryDays := deps.MCPHistoryDays
	if mcpHistoryDays <= 0 {
		mcpHistoryDays = defaultMCPHistoryDays
	}
	quotaCfg := DefaultQuotaConfig()
	if deps.Quota != nil {
		quotaCfg = *deps.Quota
	}
	reconcileGuard := deps.ReconciliationGuard
	if reconcileGuard == nil {
		reconcileGuard = &reconcile.Guard{}
	}
	groupEvents := deps.GroupEvents
	if groupEvents == nil {
		groupEvents = NewGroupEventHub()
	}
	shutdownCtx := deps.ShutdownCtx
	if shutdownCtx == nil {
		shutdownCtx = context.Background()
	}
	s := &server{
		deps:                      deps,
		devAuthEnabled:            deps.DevAuth && IsDevEnv(normEnv),
		isProd:                    isProd,
		publicURL:                 publicURL,
		mcpIconURL:                strings.TrimSpace(deps.MCPIconURL),
		mcpHistoryDays:            mcpHistoryDays,
		mcpSchemaCache:            mcp.NewSchemaCache(),
		allowedEmails:             normalizeEmailSet(deps.AllowedEmails),
		adminEmails:               normalizeEmailSet(deps.AdminEmails),
		receiptSem:                make(chan struct{}, maxConcurrentReceiptScans),
		receiptLimiter:            newReceiptRateLimiter(maxReceiptScansPerMin, receiptRateWindow),
		aiReviewSem:               make(chan struct{}, maxConcurrentAIReviews),
		aiReviewLimiter:           newReceiptRateLimiter(maxAIReviewsPerMin, aiReviewRateWindow),
		importSem:                 make(chan struct{}, maxConcurrentImportParses),
		importLimiter:             newReceiptRateLimiter(maxImportParsesPerMin, importRateWindow),
		pushSubLimiter:            newReceiptRateLimiter(maxPushSubscribesPerMin, pushSubRateWindow),
		pushTestLimiter:           newReceiptRateLimiter(maxPushTestsPerMin, pushTestRateWindow),
		notificationUnreadLimiter: newReceiptRateLimiter(maxNotificationUnreadPerMin, notificationUnreadRateWindow),
		notificationReadLimiter:   newReceiptRateLimiter(maxNotificationReadsPerMin, notificationReadRateWindow),
		inviteCreateLimiter:       newReceiptRateLimiter(maxInviteCreatesPerHour, inviteCreateRateWindow),
		inviteAccessLimiter:       newReceiptRateLimiter(maxInviteAccessesPerMin, inviteAccessRateWindow),
		dupCheckLimiter:           newReceiptRateLimiter(maxDuplicateChecksPerMin, duplicateCheckRateWindow),
		avatarLimiter:             newReceiptRateLimiter(maxAvatarUploadsMin, avatarRateWindow),
		fxUserLimiter:             newReceiptRateLimiter(quotaCfg.FXUserPerMinLimit, time.Minute),
		oauthRegisterLimiter:      newReceiptRateLimiter(maxOAuthRegistersPerHour, oauthRegisterRateWindow),
		oauthAuthorizeLimiter:     newReceiptRateLimiter(maxOAuthAuthorizeReqsPerMin, oauthAuthorizeRateWindow),
		oauthTokenLimiter:         newReceiptRateLimiter(maxOAuthTokenReqsPerMin, oauthTokenRateWindow),
		mcpLimiter:                newReceiptRateLimiter(maxMCPReqsPerMin, mcpRateWindow),
		reconciliationRunLimiter:  newReceiptRateLimiter(reconciliationRunLimit, reconciliationRunCooldown),
		reconciliationGuard:       reconcileGuard,
		groupEvents:               groupEvents,
		shutdownCtx:               shutdownCtx,
		sseHeartbeatInterval:      defaultSSEHeartbeatInterval,
		geminiQuota:               newGeminiQuota(quotaCfg.GeminiUserHourlyLimit, quotaCfg.GeminiUserDailyLimit, quotaCfg.GeminiGlobalDailyLimit),
		uploadQuota:               newUploadQuota(quotaCfg.UploadUserHourlyCount, quotaCfg.UploadUserDailyBytes),
		maxAttachmentsBytes:       quotaCfg.MaxAttachmentsBytes,
		mcpLastUsedAt:             make(map[string]time.Time),
	}

	r := chi.NewRouter()
	r.Use(middleware.Recoverer)
	r.Use(securityHeadersMiddleware(isProd))
	r.Use(csrfOriginMiddlewareWithOptions(deps.MCPEnabled))
	r.Use(authCacheHeadersMiddleware)
	if deps.Sessions != nil && deps.Queries != nil {
		authMW := auth.AuthMiddleware(deps.Sessions, deps.Queries)
		r.Use(func(next http.Handler) http.Handler {
			wrapped := authMW(next)
			return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if deps.MCPEnabled && (isMCPPath(req.URL.Path) || isOAuthMachinePath(req.URL.Path)) {
					next.ServeHTTP(w, req)
					return
				}
				wrapped.ServeHTTP(w, req)
			})
		})
	}
	r.Use(s.maintenanceModeMiddleware)

	cfg := huma.DefaultConfig("SplitLedger API", "0.1.0")
	humaAPI := humachi.New(r, cfg)

	s.registerHealthRoutes(humaAPI)
	s.registerMaintenanceRoutes(humaAPI)
	s.registerReconciliationRoutes(humaAPI)
	s.registerAuthRoutes(r, humaAPI)
	s.registerOAuthRoutes(r, humaAPI)
	s.registerAvatarRoutes(r)
	s.registerGroupRoutes(humaAPI)
	s.registerLiveRefreshRoutes(r)
	s.registerInviteRoutes(humaAPI)
	s.registerPushRoutes(humaAPI)
	s.registerNotificationRoutes(humaAPI)
	s.registerFXRoutes(humaAPI)
	s.registerExpenseRoutes(humaAPI)
	s.registerDuplicateRoutes(humaAPI)
	s.registerRefundRoutes(humaAPI)
	s.registerBudgetRoutes(humaAPI)
	s.registerSettlementRoutes(humaAPI)
	s.registerRecurringAndExportRoutes(humaAPI, r)
	s.registerReceiptRoutes(r, humaAPI)
	s.registerImportRoutes(r, humaAPI)
	s.registerAttachmentRoutes(r)
	s.registerMCPRoutes(r)
	registerRawRouteOpenAPI(humaAPI)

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

func isMCPPath(p string) bool {
	return p == "/mcp" || p == "/mcp/"
}

func isOAuthMachinePath(p string) bool {
	switch p {
	case "/oauth/register", "/oauth/token", "/oauth/revoke":
		return true
	default:
		return false
	}
}

func csrfOriginMiddlewareWithOptions(mcpEnabled bool) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// /mcp uses Bearer auth only and enforces exact Origin validation against PUBLIC_URL.
			// OAuth machine endpoints do not use cookie authentication; they accept
			// non-browser and allowlisted cross-origin OAuth client calls.
			if mcpEnabled && (isMCPPath(r.URL.Path) || isOAuthMachinePath(r.URL.Path)) {
				next.ServeHTTP(w, r)
				return
			}
			// Enforce same-origin cookie CSRF protection on /api/* and POST /oauth/authorize/decision
			// (and all other non-exempt mutating routes).
			switch r.Method {
			case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
				secFetchSite := strings.TrimSpace(r.Header.Get("Sec-Fetch-Site"))
				origin := strings.TrimSpace(r.Header.Get("Origin"))
				if strings.EqualFold(secFetchSite, "cross-site") {
					log.Printf("csrf rejected: method=%q path=%q host=%q origin=%q sec_fetch_site=%q reason=cross_site", r.Method, r.URL.Path, r.Host, origin, secFetchSite)
					http.Error(w, "cross-site request forbidden", http.StatusForbidden)
					return
				}
				if origin != "" {
					u, err := url.Parse(origin)
					if err != nil || u.Host == "" || !strings.EqualFold(u.Host, r.Host) {
						log.Printf("csrf rejected: method=%q path=%q host=%q origin=%q sec_fetch_site=%q reason=origin_mismatch", r.Method, r.URL.Path, r.Host, origin, secFetchSite)
						http.Error(w, "cross-origin request forbidden", http.StatusForbidden)
						return
					}
				}
			}
			next.ServeHTTP(w, r)
		})
	}
}

func authCacheHeadersMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		if strings.HasPrefix(p, "/api/") && p != "/api/health" {
			h := w.Header()
			h.Set("Cache-Control", "private, no-store")
			h.Set("Vary", "Cookie")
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
				Version: strings.TrimSpace(s.deps.BuildVersion),
				Commit:  strings.TrimSpace(s.deps.BuildCommit),
			},
		}, nil
	})
}
