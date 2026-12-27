package api

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/nathanperkins/splitledger/internal/auth"
	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
)

const (
	maxMCPReqsPerMin          = 120
	mcpRateWindow             = time.Minute
	maxMCPRequestBodyBytes    = 1 << 20 // 1 MiB
	mcpLastUsedUpdateInterval = time.Minute

	mcpServerVersion = "0.1.0"

	mcpServerInstructions = "SplitLedger tracks shared expenses, balances, recurring bills, and spending summaries. " +
		"Fetch group IDs, members, categories, and default splits when unknown. " +
		"Pass decimal amounts (e.g. \"42.50\" USD, \"1500\" JPY); never pre-multiply. " +
		"Omit split_mode and splits unless overriding the default (or existing split on update). " +
		"On updates, field replaces; field_add/field_remove (or field_set) merge. " +
		"Check duplicates first; on possible_duplicate, show matches and retry with force: true only after confirmation. " +
		"For recurring bills: spot repeats with search_expenses, check list_recurring_bills, create with create_recurring_bills, and link past charges via link_expenses_to_recurring_bill. " +
		"Confirm writes with a concise human-readable breakdown (names, decimal amounts, split). " +
		"Detail is bounded by mcp_window; share SplitLedger links for older settled items and monthly aggregates for full history. " +
		"Include Venmo links for USD balances and share returned URLs."
)

// mcpWriteToolNames lists all mutating MCP tools so read-only callers receive a
// structured insufficient_scope error even when invoking a write tool directly.
var mcpWriteToolNames = map[string]struct{}{
	"add_expenses":                        {},
	"update_expenses":                     {},
	"delete_expenses":                     {},
	"restore_expenses":                    {},
	"add_refunds":                         {},
	"update_refunds":                      {},
	"delete_refunds":                      {},
	"record_settlement":                   {},
	"delete_settlement":                   {},
	"confirm_recurring_bill":              {},
	"skip_recurring_bill":                 {},
	"create_recurring_bills":              {},
	"update_recurring_bills":              {},
	"stop_recurring_bills":                {},
	"link_expenses_to_recurring_bill":     {},
	"unlink_expenses_from_recurring_bill": {},
	"update_group_categories":             {},
	"add_comments":                        {},
}

func (s *server) registerMCPRoutes(r *chi.Mux) {
	if !s.deps.MCPEnabled {
		return
	}

	httpHandler := mcp.NewStreamableHTTPHandler(s.newMCPServerForRequest, &mcp.StreamableHTTPOptions{
		Stateless:    true,
		JSONResponse: true,
		// Behind cloudflared, requests arrive from 127.0.0.1 with the public Host header;
		// mcpMiddleware enforces strict exact Origin validation against PUBLIC_URL.
		DisableLocalhostProtection: true,
		MaxRequestBodyBytes:        maxMCPRequestBodyBytes,
	})

	protected := s.mcpMiddleware(httpHandler)
	r.Handle("/mcp", protected)
	r.Handle("/mcp/", protected)
}

func inferMCPIconMIMEType(iconURL string) string {
	u, err := url.Parse(iconURL)
	pathLower := strings.ToLower(iconURL)
	if err == nil {
		pathLower = strings.ToLower(u.Path)
	}
	switch {
	case strings.HasSuffix(pathLower, ".svg"):
		return "image/svg+xml"
	case strings.HasSuffix(pathLower, ".jpg"), strings.HasSuffix(pathLower, ".jpeg"):
		return "image/jpeg"
	case strings.HasSuffix(pathLower, ".webp"):
		return "image/webp"
	default:
		return "image/png"
	}
}

func (s *server) primaryMCPIconURL() string {
	if s.mcpIconURL != "" {
		return s.mcpIconURL
	}
	if s.publicURL != "" {
		return s.publicURL + "/icon-512.png"
	}
	return ""
}

func (s *server) mcpImplementation() *mcp.Implementation {
	impl := &mcp.Implementation{
		Name:        "SplitLedger",
		Title:       "SplitLedger",
		Description: "Shared household and group expense ledger for splitting bills and receipts, tracking balances and who owes what, settling up, managing recurring bills, and reviewing monthly spending summaries.",
		Version:     mcpServerVersion,
	}
	if s.publicURL != "" {
		impl.WebsiteURL = s.publicURL
	}
	var icons []mcp.Icon
	if s.mcpIconURL != "" {
		mimeType := inferMCPIconMIMEType(s.mcpIconURL)
		sizes := []string{"512x512"}
		if mimeType == "image/svg+xml" {
			sizes = []string{"any"}
		}
		icons = append(icons, mcp.Icon{
			Source:   s.mcpIconURL,
			MIMEType: mimeType,
			Sizes:    sizes,
		})
	}
	if s.publicURL != "" {
		png512 := s.publicURL + "/icon-512.png"
		if png512 != s.mcpIconURL {
			icons = append(icons, mcp.Icon{
				Source:   png512,
				MIMEType: "image/png",
				Sizes:    []string{"512x512"},
			})
		}
		icons = append(icons,
			mcp.Icon{
				Source:   s.publicURL + "/icon-192.png",
				MIMEType: "image/png",
				Sizes:    []string{"192x192"},
			},
			mcp.Icon{
				Source:   s.publicURL + "/logo.svg",
				MIMEType: "image/svg+xml",
				Sizes:    []string{"any"},
			},
		)
	}
	if len(icons) > 0 {
		impl.Icons = icons
	}
	return impl
}

func (s *server) newMCPServerForRequest(r *http.Request) *mcp.Server {
	scopes, _ := auth.OAuthScopesFromContext(r.Context())
	hasRead := slices.Contains(scopes, auth.OAuthScopeRead)
	hasWrite := slices.Contains(scopes, auth.OAuthScopeWrite)

	caps := &mcp.ServerCapabilities{
		Tools: &mcp.ToolCapabilities{ListChanged: false},
	}
	if hasRead {
		caps.Resources = &mcp.ResourceCapabilities{ListChanged: false}
	}

	srv := mcp.NewServer(s.mcpImplementation(), &mcp.ServerOptions{
		Instructions: mcpServerInstructions,
		SchemaCache:  s.mcpSchemaCache,
		Capabilities: caps,
		SetCacheable: func(_ context.Context, _ mcp.Request, c *mcp.Cacheable) {
			// Capabilities, tools, and resources vary by the caller's OAuth scopes.
			c.CacheScope = "private"
			c.TTLMs = 0
		},
	})

	srv.AddReceivingMiddleware(s.mcpScopeGuardMiddleware(hasRead, hasWrite))

	if hasRead {
		s.registerMCPReadTools(srv)
		s.registerMCPExtraReadTools(srv)
		s.registerMCPRecurringReadTools(srv)
		s.registerMCPUICards(srv)
	}
	if hasWrite {
		s.registerMCPWriteTools(srv, hasRead)
		s.registerMCPExtraWriteTools(srv)
		s.registerMCPRecurringWriteTools(srv)
	}
	return srv
}

type mcpRateLimitCheckedKey struct{}

func (s *server) mcpScopeGuardMiddleware(hasRead, hasWrite bool) mcp.Middleware {
	return func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			if method == "tools/call" && req != nil {
				if checked, _ := ctx.Value(mcpRateLimitCheckedKey{}).(bool); !checked && s.mcpLimiter != nil {
					if user, ok := auth.UserFromContext(ctx); ok {
						if allowed, _ := s.mcpLimiter.allow(user.ID); !allowed {
							return nil, mcpTerminalJSONRPCError("rate_limited", "rate limit exceeded")
						}
					}
				}
				if params, ok := req.GetParams().(*mcp.CallToolParamsRaw); ok && params != nil {
					if _, isWrite := mcpWriteToolNames[params.Name]; isWrite && !hasWrite {
						res, _, _ := mcpInsufficientScopeResult(auth.OAuthScopeWrite)
						return res, nil
					}
					if _, isWrite := mcpWriteToolNames[params.Name]; !isWrite && !hasRead {
						res, _, _ := mcpInsufficientScopeResult(auth.OAuthScopeRead)
						return res, nil
					}
				}
			}
			return next(ctx, method, req)
		}
	}
}

func (s *server) mcpMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")

		// Never trust any pre-attached cookie user on /mcp.
		ctx := auth.WithUser(r.Context(), nil)

		// Reject cross-site Fetch Metadata and multi-value or mismatched Origin headers.
		if strings.EqualFold(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site")), "cross-site") {
			writeMCPHTTPJSON(w, http.StatusForbidden, map[string]string{
				"error": "cross-site request forbidden",
			})
			return
		}
		originVals := r.Header.Values("Origin")
		if len(originVals) > 1 {
			writeMCPHTTPJSON(w, http.StatusForbidden, map[string]string{
				"error": "cross-origin request forbidden",
			})
			return
		}
		if len(originVals) == 1 {
			if origin := strings.TrimSpace(originVals[0]); origin != "" {
				if !matchesExactOrigin(origin, s.publicURL) {
					writeMCPHTTPJSON(w, http.StatusForbidden, map[string]string{
						"error": "cross-origin request forbidden",
					})
					return
				}
			}
		}

		// Maintenance mode always blocks /mcp (including admin accounts).
		if s.deps.Queries != nil {
			status, err := s.loadMaintenanceStatus(ctx)
			if err != nil {
				log.Printf("mcp maintenance lookup failed: %v", err)
				w.Header().Set("Retry-After", strconv.Itoa(minRetryAfterSeconds))
				writeMCPHTTPJSON(w, http.StatusServiceUnavailable, map[string]string{
					"error": "Service temporarily unavailable.",
				})
				return
			}
			if status.Enabled {
				retryAfter := computeRetryAfterSeconds(status.ETA, time.Now().UTC())
				msg := "Service is currently unavailable due to scheduled maintenance."
				if status.Message != "" {
					msg = status.Message
				}
				w.Header().Set("Retry-After", strconv.Itoa(retryAfter))
				writeMCPHTTPJSON(w, http.StatusServiceUnavailable, maintenanceErrorResponse{
					Error: msg,
					Maintenance: MaintenanceBlockDTO{
						Enabled:                 true,
						Message:                 status.Message,
						StartedAt:               status.StartedAt,
						ExpectedDurationMinutes: status.ExpectedDurationMinutes,
						ETA:                     status.ETA,
					},
				})
				return
			}
		}

		// Strictly authenticate via Authorization: Bearer <access_token>.
		rawToken, ok := extractBearerToken(r.Header.Get("Authorization"))
		if !ok {
			s.writeMCPUnauthorized(w, "Bearer access token required")
			return
		}

		now := time.Now().UTC()
		res, err := auth.ValidateBearerToken(ctx, s.deps.Queries, s.allowedEmails, rawToken, now)
		if err != nil {
			s.writeMCPUnauthorized(w, "Invalid or expired access token")
			return
		}

		// Reject JSON-RPC array batch requests to prevent rate-limit bypass.
		if r.Method == http.MethodPost && r.Body != nil {
			body, readErr := io.ReadAll(io.LimitReader(r.Body, maxMCPRequestBodyBytes+1))
			_ = r.Body.Close()
			if readErr != nil {
				writeMCPHTTPJSON(w, http.StatusBadRequest, map[string]string{
					"error": "failed to read request body",
				})
				return
			}
			if int64(len(body)) > maxMCPRequestBodyBytes {
				writeMCPHTTPJSON(w, http.StatusRequestEntityTooLarge, map[string]string{
					"error": "request body too large",
				})
				return
			}
			if bytes.HasPrefix(bytes.TrimSpace(body), []byte("[")) {
				writeMCPHTTPJSON(w, http.StatusBadRequest, map[string]string{
					"error": "JSON-RPC batch requests are not supported",
				})
				return
			}
			r.Body = io.NopCloser(bytes.NewReader(body))
		}

		// Per-user rate limit on /mcp (120/min).
		if s.mcpLimiter != nil {
			if allowed, retryAfter := s.mcpLimiter.allow(res.User.ID); !allowed {
				w.Header().Set("Retry-After", strconv.Itoa(retryAfter))
				writeMCPHTTPJSON(w, http.StatusTooManyRequests, map[string]string{
					"error": "rate limit exceeded",
				})
				return
			}
			ctx = context.WithValue(ctx, mcpRateLimitCheckedKey{}, true)
		}

		// Throttle last_used_at writes to at most once per minute per grant (POST only).
		if r.Method == http.MethodPost {
			s.maybeTouchOAuthLastUsed(ctx, res, now)
		}

		userCopy := res.User
		ctx = auth.WithUser(ctx, &userCopy)
		ctx = auth.WithOAuthScopes(ctx, res.Scopes)
		ctx = auth.WithOAuthGrantID(ctx, res.GrantID)

		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func (s *server) writeMCPUnauthorized(w http.ResponseWriter, msg string) {
	metadataURL := s.publicURL + "/.well-known/oauth-protected-resource"
	w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Bearer realm="splitledger", resource_metadata=%q`, metadataURL))
	writeMCPHTTPJSON(w, http.StatusUnauthorized, map[string]string{
		"error":             "invalid_token",
		"error_description": msg,
	})
}

func (s *server) maybeTouchOAuthLastUsed(ctx context.Context, res *auth.BearerAuthResult, now time.Time) {
	if s.deps.Queries == nil || res == nil {
		return
	}
	if res.LastUsedAt.Valid && strings.TrimSpace(res.LastUsedAt.String) != "" {
		if prev, err := parseRFC3339Flexible(strings.TrimSpace(res.LastUsedAt.String)); err == nil {
			if now.Sub(prev) < mcpLastUsedUpdateInterval {
				return
			}
		}
	}

	s.mcpLastUsedMu.Lock()
	if s.mcpLastUsedAt == nil {
		s.mcpLastUsedAt = make(map[string]time.Time)
	}
	if prev, ok := s.mcpLastUsedAt[res.GrantID]; ok && now.Sub(prev) < mcpLastUsedUpdateInterval {
		s.mcpLastUsedMu.Unlock()
		return
	}
	if len(s.mcpLastUsedAt) > 1000 {
		for k, v := range s.mcpLastUsedAt {
			if now.Sub(v) >= mcpLastUsedUpdateInterval {
				delete(s.mcpLastUsedAt, k)
			}
		}
	}
	s.mcpLastUsedAt[res.GrantID] = now
	s.mcpLastUsedMu.Unlock()

	ts := now.Format(db.FixedWidthRFC3339Layout)
	var failed bool
	if err := s.deps.Queries.TouchOAuthTokenLastUsed(ctx, sqlc.TouchOAuthTokenLastUsedParams{
		LastUsedAt: sql.NullString{String: ts, Valid: true},
		ID:         res.GrantID,
	}); err != nil {
		failed = true
		log.Printf("mcp touch oauth token last_used_at failed: %v", err)
	}
	if err := s.deps.Queries.TouchOAuthClientLastUsed(ctx, sqlc.TouchOAuthClientLastUsedParams{
		LastUsedAt: sql.NullString{String: ts, Valid: true},
		ID:         res.ClientID,
	}); err != nil {
		failed = true
		log.Printf("mcp touch oauth client last_used_at failed: %v", err)
	}
	if failed {
		s.mcpLastUsedMu.Lock()
		if cur, ok := s.mcpLastUsedAt[res.GrantID]; ok && cur.Equal(now) {
			delete(s.mcpLastUsedAt, res.GrantID)
		}
		s.mcpLastUsedMu.Unlock()
	}
}

func extractBearerToken(authHeader string) (string, bool) {
	trimmed := strings.TrimSpace(authHeader)
	if trimmed == "" {
		return "", false
	}
	scheme, token, found := strings.Cut(trimmed, " ")
	if !found || !strings.EqualFold(scheme, "Bearer") {
		return "", false
	}
	tok := strings.TrimSpace(token)
	if tok == "" || strings.ContainsAny(tok, " \t\r\n") {
		return "", false
	}
	return tok, true
}

func matchesExactOrigin(origin, expectedBase string) bool {
	if origin == "" || expectedBase == "" {
		return false
	}
	got, err := url.Parse(origin)
	if err != nil || got.User != nil || got.Opaque != "" || got.Host == "" {
		return false
	}
	if got.Path != "" || got.RawQuery != "" || got.ForceQuery || got.Fragment != "" || got.RawFragment != "" {
		return false
	}
	exp, err := url.Parse(expectedBase)
	if err != nil || exp.Host == "" {
		return false
	}
	if !strings.EqualFold(got.Scheme, exp.Scheme) {
		return false
	}
	if !strings.EqualFold(got.Hostname(), exp.Hostname()) {
		return false
	}
	return effectivePort(got.Scheme, got.Port()) == effectivePort(exp.Scheme, exp.Port())
}

func effectivePort(scheme, port string) string {
	if port != "" {
		return port
	}
	switch strings.ToLower(scheme) {
	case "https":
		return "443"
	case "http":
		return "80"
	default:
		return ""
	}
}

func writeMCPHTTPJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}
