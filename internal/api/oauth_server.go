package api

import (
	"context"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"html/template"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/go-chi/chi/v5"

	"github.com/nathanperkins/splitledger/internal/auth"
	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
)

const (
	maxOAuthRegistersPerHour    = 10
	oauthRegisterRateWindow     = time.Hour
	maxOAuthAuthorizeReqsPerMin = 60
	oauthAuthorizeRateWindow    = time.Minute
	maxOAuthTokenReqsPerMin     = 60
	oauthTokenRateWindow        = time.Minute

	maxOAuthRegisterBodyBytes = 64 << 10 // 64 KiB
	maxOAuthFormBodyBytes     = 64 << 10 // 64 KiB
	maxOAuthDecisionBodyBytes = 16 << 10 // 16 KiB
	maxOAuthRedirectURIs      = 10
	maxOAuthStateLen          = 8192

	oauthCleanupInterval      = 5 * time.Minute
	oauthCleanupTimeout       = 5 * time.Second
	oauthUsedCodeRetention    = 24 * time.Hour
	oauthRevokedTokenRetain   = 30 * 24 * time.Hour
	oauthUnusedClientRetain   = 24 * time.Hour
	oauthMetadataCacheControl = "public, max-age=300"
)

// OAuthAppDTO describes an active OAuth grant returned by GET /api/auth/oauth-apps.
// Never includes token hashes or client secrets.
type OAuthAppDTO struct {
	ID               string  `json:"id" doc:"Unique OAuth grant identifier"`
	ClientName       string  `json:"client_name" doc:"Registered client display name"`
	Scope            string  `json:"scope" doc:"Space-delimited granted scopes"`
	CreatedAt        string  `json:"created_at" doc:"Grant creation timestamp (RFC3339)"`
	LastUsedAt       *string `json:"last_used_at" doc:"Last time the grant was used (RFC3339), or null"`
	RefreshExpiresAt string  `json:"refresh_expires_at" doc:"Sliding refresh expiration timestamp (RFC3339)"`
}

type oauthAppsOutput struct {
	Body struct {
		Apps []OAuthAppDTO `json:"apps" doc:"Active connected AI app grants for the signed-in user"`
	}
}

type revokeOAuthAppInput struct {
	GrantID string `path:"grantId" minLength:"1" maxLength:"128" doc:"OAuth grant ID to revoke"`
}

type revokeOAuthAppOutput struct {
	Body struct {
		OK bool `json:"ok"`
	}
}

type oauthRegisterRequest struct {
	ClientName              string   `json:"client_name"`
	RedirectURIs            []string `json:"redirect_uris"`
	GrantTypes              []string `json:"grant_types"`
	ResponseTypes           []string `json:"response_types"`
	Scope                   string   `json:"scope"`
	TokenEndpointAuthMethod string   `json:"token_endpoint_auth_method"`
}

type oauthRegisterResponse struct {
	ClientID                string   `json:"client_id"`
	ClientSecret            string   `json:"client_secret,omitempty"`
	ClientIDIssuedAt        int64    `json:"client_id_issued_at"`
	ClientName              string   `json:"client_name"`
	RedirectURIs            []string `json:"redirect_uris"`
	GrantTypes              []string `json:"grant_types"`
	ResponseTypes           []string `json:"response_types"`
	TokenEndpointAuthMethod string   `json:"token_endpoint_auth_method"`
	Scope                   string   `json:"scope,omitempty"`
}

type oauthTokenResponse struct {
	AccessToken  string `json:"access_token"`
	TokenType    string `json:"token_type"`
	ExpiresIn    int    `json:"expires_in"`
	RefreshToken string `json:"refresh_token,omitempty"`
	Scope        string `json:"scope"`
}

type oauthErrorResponse struct {
	Error            string `json:"error"`
	ErrorDescription string `json:"error_description,omitempty"`
}

type oauthConsentPageData struct {
	ClientName   string
	UserEmail    string
	RedirectHost string
	PendingID    string
	CSRFToken    string
	WriteAllowed bool
}

type oauthErrorPageData struct {
	Title   string
	Message string
}

type oauthRedirectPageData struct {
	RedirectURL  string
	RedirectHost string
}

var oauthConsentTemplate = template.Must(template.New("oauth_consent").Parse(`<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8" />
  <meta name="viewport" content="width=device-width, initial-scale=1" />
  <title>Authorize {{.ClientName}} — SplitLedger</title>
  <style>
    :root { color-scheme: dark; }
    * { box-sizing: border-box; }
    body {
      margin: 0;
      min-height: 100vh;
      display: flex;
      align-items: center;
      justify-content: center;
      padding: 20px;
      background: #161412;
      color: #f5efe8;
      font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, sans-serif;
      line-height: 1.5;
    }
    .card {
      width: 100%;
      max-width: 440px;
      background: #211e1a;
      border: 1px solid #433c34;
      border-radius: 16px;
      padding: 28px;
      box-shadow: 0 10px 30px rgba(0, 0, 0, 0.35);
    }
    .brand {
      display: flex;
      align-items: center;
      gap: 12px;
      margin-bottom: 18px;
    }
    .brand-name {
      font-size: 19px;
      font-weight: 700;
      color: #5eead4;
      letter-spacing: -0.01em;
    }
    h1 {
      font-size: 20px;
      margin: 0 0 6px;
      color: #f5efe8;
    }
    .meta {
      margin: 0 0 18px;
      font-size: 14px;
      color: #c4b9ad;
    }
    .meta strong { color: #f5efe8; }
    .account-pill {
      display: inline-block;
      margin-top: 6px;
      padding: 4px 10px;
      border-radius: 999px;
      background: #16302a;
      color: #5eead4;
      font-size: 13px;
      font-weight: 600;
    }
    .scopes {
      border: 1px solid #433c34;
      border-radius: 12px;
      padding: 12px 14px;
      margin: 18px 0;
      background: #2b2621;
    }
    .scope-item {
      display: flex;
      gap: 10px;
      align-items: flex-start;
      padding: 8px 0;
      font-size: 14px;
    }
    .scope-item + .scope-item {
      border-top: 1px solid #433c34;
    }
    .scope-item input {
      margin-top: 4px;
      width: 16px;
      height: 16px;
      accent-color: #5eead4;
      flex-shrink: 0;
    }
    .scope-title {
      font-weight: 600;
      color: #f5efe8;
    }
    .scope-badge {
      display: inline-block;
      margin-left: 6px;
      font-size: 11px;
      font-weight: 600;
      text-transform: uppercase;
      letter-spacing: 0.03em;
      color: #5eead4;
      background: #16302a;
      padding: 1px 6px;
      border-radius: 999px;
    }
    .scope-desc {
      display: block;
      color: #c4b9ad;
      font-size: 13px;
      margin-top: 2px;
    }
    .notice {
      font-size: 12.5px;
      color: #c4b9ad;
      background: #2b2621;
      border-left: 3px solid #e8b86d;
      padding: 10px 12px;
      border-radius: 6px;
      margin: 16px 0 20px;
    }
    .actions {
      display: flex;
      gap: 10px;
    }
    button {
      flex: 1;
      padding: 11px 16px;
      border-radius: 10px;
      font-size: 15px;
      font-weight: 600;
      cursor: pointer;
      border: 1px solid transparent;
    }
    .btn-allow {
      background: #5eead4;
      color: #0f2922;
    }
    .btn-allow:hover { background: #7cf0de; }
    .btn-cancel {
      background: #2b2621;
      color: #f5efe8;
      border-color: #433c34;
    }
    .btn-cancel:hover { background: #36302a; }
    .redirect-note {
      margin: 14px 0 0;
      font-size: 12px;
      color: #c4b9ad;
      text-align: center;
      word-break: break-all;
    }
  </style>
</head>
<body>
  <main class="card">
    <div class="brand">
      <svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 64" width="36" height="36" role="img" aria-label="SplitLedger icon">
        <rect width="64" height="64" rx="16" fill="#155e4d" />
        <rect x="13" y="15" width="16" height="34" rx="4" fill="#faf7f2" />
        <rect x="35" y="15" width="16" height="34" rx="4" fill="#e8b86d" />
        <path d="M32 12v40" stroke="#155e4d" stroke-width="2" stroke-dasharray="3 3" />
      </svg>
      <span class="brand-name">SplitLedger</span>
    </div>
    <h1>Connect {{.ClientName}}</h1>
    <p class="meta">
      <strong>{{.ClientName}}</strong> wants to access your SplitLedger account:
      <br />
      <span class="account-pill">{{.UserEmail}}</span>
    </p>
    <form method="post" action="/oauth/authorize/decision">
      <input type="hidden" name="pending_auth_id" value="{{.PendingID}}" />
      <input type="hidden" name="csrf_token" value="{{.CSRFToken}}" />
      <div class="scopes">
        <div class="scope-item">
          <input id="scope-read" type="checkbox" checked disabled />
          <label for="scope-read">
            <span class="scope-title">ledger:read</span>
            <span class="scope-badge">Required</span>
            <span class="scope-desc">View groups, balances, expenses, spending summaries, recurring bills, and Venmo links.</span>
          </label>
        </div>
        {{if .WriteAllowed}}
        <div class="scope-item">
          <input id="scope-write" type="checkbox" name="scope_write" value="ledger:write" checked />
          <label for="scope-write">
            <span class="scope-title">ledger:write</span>
            <span class="scope-desc">Create/edit/soft-delete/restore expenses, add refunds, confirm recurring bills, and record settlements. Uncheck for read-only access.</span>
          </label>
        </div>
        {{end}}
      </div>
      <div class="notice">
        Data returned to this connected AI app (such as merchant names, amounts, member names, notes, categories, and tags) leaves SplitLedger and may be stored in that AI app&#39;s history.
      </div>
      <div class="actions">
        <button class="btn-cancel" type="submit" name="decision" value="deny">Cancel</button>
        <button class="btn-allow" type="submit" name="decision" value="allow">Allow</button>
      </div>
    </form>
    <p class="redirect-note">After choosing, you will be redirected to <strong>{{.RedirectHost}}</strong>.</p>
  </main>
</body>
</html>
`))

var oauthErrorTemplate = template.Must(template.New("oauth_error").Parse(`<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8" />
  <meta name="viewport" content="width=device-width, initial-scale=1" />
  <title>{{.Title}} — SplitLedger</title>
  <style>
    :root { color-scheme: dark; }
    body {
      margin: 0;
      min-height: 100vh;
      display: flex;
      align-items: center;
      justify-content: center;
      padding: 20px;
      background: #161412;
      color: #f5efe8;
      font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, sans-serif;
    }
    .card {
      width: 100%;
      max-width: 420px;
      background: #211e1a;
      border: 1px solid #433c34;
      border-radius: 16px;
      padding: 28px;
      box-shadow: 0 10px 30px rgba(0, 0, 0, 0.35);
    }
    .brand { display: flex; align-items: center; gap: 10px; margin-bottom: 16px; }
    .brand-name { font-size: 18px; font-weight: 700; color: #5eead4; }
    h1 { font-size: 19px; margin: 0 0 8px; }
    p { margin: 0; font-size: 14px; color: #c4b9ad; line-height: 1.5; }
  </style>
</head>
<body>
  <main class="card">
    <div class="brand">
      <svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 64" width="32" height="32" role="img" aria-label="SplitLedger icon">
        <rect width="64" height="64" rx="16" fill="#155e4d" />
        <rect x="13" y="15" width="16" height="34" rx="4" fill="#faf7f2" />
        <rect x="35" y="15" width="16" height="34" rx="4" fill="#e8b86d" />
        <path d="M32 12v40" stroke="#155e4d" stroke-width="2" stroke-dasharray="3 3" />
      </svg>
      <span class="brand-name">SplitLedger</span>
    </div>
    <h1>{{.Title}}</h1>
    <p>{{.Message}}</p>
  </main>
</body>
</html>
`))

var oauthRedirectTemplate = template.Must(template.New("oauth_redirect").Parse(`<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8" />
  <meta name="viewport" content="width=device-width, initial-scale=1" />
  <meta http-equiv="refresh" content="0;url={{.RedirectURL}}" />
  <title>Redirecting — SplitLedger</title>
  <style>
    :root { color-scheme: dark; }
    body {
      margin: 0;
      min-height: 100vh;
      display: flex;
      align-items: center;
      justify-content: center;
      padding: 20px;
      background: #161412;
      color: #f5efe8;
      font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, sans-serif;
    }
    .card {
      width: 100%;
      max-width: 420px;
      background: #211e1a;
      border: 1px solid #433c34;
      border-radius: 16px;
      padding: 28px;
      box-shadow: 0 10px 30px rgba(0, 0, 0, 0.35);
    }
    .brand { display: flex; align-items: center; gap: 10px; margin-bottom: 16px; }
    .brand-name { font-size: 18px; font-weight: 700; color: #5eead4; }
    h1 { font-size: 19px; margin: 0 0 8px; }
    p { margin: 0 0 18px; font-size: 14px; color: #c4b9ad; line-height: 1.5; }
    .btn-continue {
      display: inline-block;
      padding: 10px 16px;
      border-radius: 10px;
      background: #5eead4;
      color: #0f2922;
      text-decoration: none;
      font-size: 14px;
      font-weight: 600;
    }
    .btn-continue:hover { background: #7cf0de; }
  </style>
</head>
<body>
  <main class="card">
    <div class="brand">
      <svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 64" width="32" height="32" role="img" aria-label="SplitLedger icon">
        <rect width="64" height="64" rx="16" fill="#155e4d" />
        <rect x="13" y="15" width="16" height="34" rx="4" fill="#faf7f2" />
        <rect x="35" y="15" width="16" height="34" rx="4" fill="#e8b86d" />
        <path d="M32 12v40" stroke="#155e4d" stroke-width="2" stroke-dasharray="3 3" />
      </svg>
      <span class="brand-name">SplitLedger</span>
    </div>
    <h1>Redirecting back to {{.RedirectHost}}</h1>
    <p>If you are not redirected automatically, continue below.</p>
    <a class="btn-continue" href="{{.RedirectURL}}">Continue</a>
  </main>
</body>
</html>
`))

func (s *server) registerOAuthRoutes(r *chi.Mux, humaAPI huma.API) {
	if !s.deps.MCPEnabled {
		return
	}

	// RFC 9728 Protected Resource Metadata
	r.Get("/.well-known/oauth-protected-resource", s.handleOAuthProtectedResourceMetadata)
	r.Get("/.well-known/oauth-protected-resource/mcp", s.handleOAuthProtectedResourceMetadata)
	r.Get("/.well-known/oauth-protected-resource/*", func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	})

	// RFC 8414 Authorization Server Metadata
	r.Get("/.well-known/oauth-authorization-server", s.handleOAuthAuthorizationServerMetadata)

	// RFC 7591 Dynamic Client Registration
	r.Post("/oauth/register", s.handleOAuthRegister)
	r.Options("/oauth/register", s.handleOAuthCORSPreflight)

	// OAuth 2.1 Authorization & Consent
	r.Get("/oauth/authorize", s.handleOAuthAuthorize)
	r.Post("/oauth/authorize/decision", s.handleOAuthAuthorizeDecision)

	// OAuth 2.1 Token Exchange & Refresh
	r.Post("/oauth/token", s.handleOAuthToken)
	r.Options("/oauth/token", s.handleOAuthCORSPreflight)

	// RFC 7009 Token Revocation
	r.Post("/oauth/revoke", s.handleOAuthRevoke)
	r.Options("/oauth/revoke", s.handleOAuthCORSPreflight)

	// In-app Connected AI Apps management API (cookie-authenticated)
	huma.Register(humaAPI, huma.Operation{
		OperationID: "list-oauth-apps",
		Method:      http.MethodGet,
		Path:        "/api/auth/oauth-apps",
		Summary:     "List connected AI apps",
		Description: "Lists active OAuth grants for the authenticated user without exposing token hashes or client secrets.",
		Tags:        []string{"Auth"},
	}, s.handleListOAuthApps)

	huma.Register(humaAPI, huma.Operation{
		OperationID: "revoke-oauth-app",
		Method:      http.MethodDelete,
		Path:        "/api/auth/oauth-apps/{grantId}",
		Summary:     "Revoke a connected AI app",
		Description: "Immediately revokes an active OAuth grant belonging to the authenticated user.",
		Tags:        []string{"Auth"},
	}, s.handleRevokeOAuthApp)
}

func (s *server) handleOAuthProtectedResourceMetadata(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", oauthMetadataCacheControl)
	payload := map[string]any{
		"resource":                 s.publicURL + "/mcp",
		"authorization_servers":    []string{s.publicURL},
		"scopes_supported":         []string{auth.OAuthScopeRead, auth.OAuthScopeWrite},
		"bearer_methods_supported": []string{"header"},
	}
	if logoURI := s.primaryMCPIconURL(); logoURI != "" {
		payload["logo_uri"] = logoURI
	}
	_ = json.NewEncoder(w).Encode(payload)
}

func (s *server) handleOAuthAuthorizationServerMetadata(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", oauthMetadataCacheControl)
	payload := map[string]any{
		"issuer":                                         s.publicURL,
		"authorization_endpoint":                         s.publicURL + "/oauth/authorize",
		"token_endpoint":                                 s.publicURL + "/oauth/token",
		"registration_endpoint":                          s.publicURL + "/oauth/register",
		"revocation_endpoint":                            s.publicURL + "/oauth/revoke",
		"response_types_supported":                       []string{"code"},
		"grant_types_supported":                          []string{"authorization_code", "refresh_token"},
		"code_challenge_methods_supported":               []string{"S256"},
		"token_endpoint_auth_methods_supported":          []string{auth.OAuthAuthMethodNone, auth.OAuthAuthMethodPost, auth.OAuthAuthMethodBasic},
		"scopes_supported":                               []string{auth.OAuthScopeRead, auth.OAuthScopeWrite},
		"authorization_response_iss_parameter_supported": true,
	}
	if logoURI := s.primaryMCPIconURL(); logoURI != "" {
		payload["logo_uri"] = logoURI
	}
	_ = json.NewEncoder(w).Encode(payload)
}

// isAllowlistedNonProdCORSOrigin permits only exact localhost/127.0.0.1 HTTP origins in non-prod.
func (s *server) isAllowlistedNonProdCORSOrigin(origin string) bool {
	if s.isProd || origin == "" {
		return false
	}
	u, err := url.Parse(origin)
	if err != nil || u.Scheme != "http" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Path != "" {
		return false
	}
	host := u.Hostname()
	if host != "localhost" && host != "127.0.0.1" {
		return false
	}
	if port := u.Port(); port != "" {
		portNum, err := strconv.Atoi(port)
		if err != nil || portNum < 1 || portNum > 65535 {
			return false
		}
	}
	return true
}

func (s *server) applyOAuthCORSHeaders(w http.ResponseWriter, r *http.Request) {
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin == "" || !s.isAllowlistedNonProdCORSOrigin(origin) {
		return
	}
	h := w.Header()
	h.Set("Access-Control-Allow-Origin", origin)
	h.Add("Vary", "Origin")
}

func (s *server) handleOAuthCORSPreflight(w http.ResponseWriter, r *http.Request) {
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if s.isProd || origin == "" || !s.isAllowlistedNonProdCORSOrigin(origin) {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	h := w.Header()
	h.Set("Access-Control-Allow-Origin", origin)
	h.Set("Access-Control-Allow-Methods", "POST, OPTIONS")
	h.Set("Access-Control-Allow-Headers", "Content-Type, Authorization")
	h.Set("Access-Control-Max-Age", "300")
	h.Add("Vary", "Origin")
	w.WriteHeader(http.StatusNoContent)
}

// extractClientIPKey reads CF-Connecting-IP only when r.RemoteAddr is loopback,
// and buckets IPv6 addresses by /64 prefix to prevent trivial per-address evasion.
func extractClientIPKey(r *http.Request) string {
	remoteHost := r.RemoteAddr
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		remoteHost = host
	}
	remoteAddr, err := netip.ParseAddr(strings.TrimSpace(remoteHost))
	if err != nil {
		return remoteHost
	}
	remoteAddr = remoteAddr.Unmap()
	effective := remoteAddr
	if remoteAddr.IsLoopback() {
		if cfRaw := strings.TrimSpace(r.Header.Get("CF-Connecting-IP")); cfRaw != "" {
			if cfAddr, parseErr := netip.ParseAddr(cfRaw); parseErr == nil {
				effective = cfAddr.Unmap()
			}
		}
	}
	if effective.Is6() {
		return netip.PrefixFrom(effective, 64).Masked().String()
	}
	return effective.String()
}

func setOAuthNoStore(w http.ResponseWriter) {
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("Pragma", "no-cache")
}

func writeOAuthJSON(w http.ResponseWriter, status int, payload any) {
	setOAuthNoStore(w)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeOAuthError(w http.ResponseWriter, status int, code, desc string) {
	writeOAuthJSON(w, status, oauthErrorResponse{
		Error:            code,
		ErrorDescription: desc,
	})
}

func (s *server) checkOAuthRateLimit(w http.ResponseWriter, r *http.Request, limiter *receiptRateLimiter) bool {
	if limiter == nil {
		return true
	}
	key := extractClientIPKey(r)
	ok, retryAfter := limiter.allow(key)
	if !ok {
		w.Header().Set("Retry-After", strconv.Itoa(retryAfter))
		writeOAuthError(w, http.StatusTooManyRequests, "slow_down", "rate limit exceeded")
		return false
	}
	return true
}

func (s *server) oauthConsentCSP() string {
	return "default-src 'none'; style-src 'unsafe-inline'; base-uri 'none'; frame-ancestors 'none'; form-action 'self'"
}

func (s *server) renderOAuthErrorPage(w http.ResponseWriter, status int, title, msg string) {
	setOAuthNoStore(w)
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("X-Frame-Options", "DENY")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; base-uri 'none'; frame-ancestors 'none'")
	w.WriteHeader(status)
	_ = oauthErrorTemplate.Execute(w, oauthErrorPageData{
		Title:   title,
		Message: msg,
	})
}

func (s *server) renderOAuthRedirectPage(w http.ResponseWriter, redirectURL, redirectHost string) {
	setOAuthNoStore(w)
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("X-Frame-Options", "DENY")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; base-uri 'none'; frame-ancestors 'none'; form-action 'none'")
	w.WriteHeader(http.StatusOK)
	_ = oauthRedirectTemplate.Execute(w, oauthRedirectPageData{
		RedirectURL:  redirectURL,
		RedirectHost: redirectHost,
	})
}

func (s *server) handleOAuthRegister(w http.ResponseWriter, r *http.Request) {
	s.applyOAuthCORSHeaders(w, r)
	if !s.checkOAuthRateLimit(w, r, s.oauthRegisterLimiter) {
		return
	}
	if s.deps.Queries == nil {
		writeOAuthError(w, http.StatusServiceUnavailable, "server_error", "database unavailable")
		return
	}

	rawBody, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxOAuthRegisterBodyBytes))
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeOAuthError(w, http.StatusRequestEntityTooLarge, "invalid_client_metadata", "request body too large")
			return
		}
		writeOAuthError(w, http.StatusBadRequest, "invalid_client_metadata", "failed to read request body")
		return
	}

	var req oauthRegisterRequest
	if err := json.Unmarshal(rawBody, &req); err != nil {
		writeOAuthError(w, http.StatusBadRequest, "invalid_client_metadata", "invalid JSON payload")
		return
	}

	authMethod, err := auth.ValidateTokenEndpointAuthMethod(req.TokenEndpointAuthMethod)
	if err != nil {
		writeOAuthError(w, http.StatusBadRequest, "invalid_client_metadata", "unsupported token_endpoint_auth_method")
		return
	}

	if len(req.RedirectURIs) == 0 || len(req.RedirectURIs) > maxOAuthRedirectURIs {
		writeOAuthError(w, http.StatusBadRequest, "invalid_redirect_uri", "redirect_uris must contain 1 to 10 entries")
		return
	}
	seenURIs := make(map[string]struct{}, len(req.RedirectURIs))
	redirectURIs := make([]string, 0, len(req.RedirectURIs))
	for _, rawURI := range req.RedirectURIs {
		if err := auth.ValidateRedirectURI(rawURI, s.isProd); err != nil {
			writeOAuthError(w, http.StatusBadRequest, "invalid_redirect_uri", "redirect_uri is not allowed")
			return
		}
		if _, dup := seenURIs[rawURI]; !dup {
			seenURIs[rawURI] = struct{}{}
			redirectURIs = append(redirectURIs, rawURI)
		}
	}

	grantTypes := req.GrantTypes
	if len(grantTypes) == 0 {
		grantTypes = []string{"authorization_code", "refresh_token"}
	} else {
		for _, gt := range grantTypes {
			if gt != "authorization_code" && gt != "refresh_token" {
				writeOAuthError(w, http.StatusBadRequest, "invalid_client_metadata", "unsupported grant_type")
				return
			}
		}
	}

	responseTypes := req.ResponseTypes
	if len(responseTypes) == 0 {
		responseTypes = []string{"code"}
	} else {
		for _, rt := range responseTypes {
			if rt != "code" {
				writeOAuthError(w, http.StatusBadRequest, "invalid_client_metadata", "unsupported response_type")
				return
			}
		}
	}

	scope := ""
	if strings.TrimSpace(req.Scope) != "" {
		validatedScope, serr := auth.ParseAndValidateScopes(req.Scope, false)
		if serr != nil {
			writeOAuthError(w, http.StatusBadRequest, "invalid_client_metadata", "unsupported scope")
			return
		}
		scope = validatedScope
	}

	clientName := sanitizeOAuthClientName(req.ClientName)
	if clientName == "" {
		clientName = "Connected App"
	}

	clientID, err := auth.GenerateOpaqueToken()
	if err != nil {
		log.Printf("oauth register generate client_id failed: %v", err)
		writeOAuthError(w, http.StatusInternalServerError, "server_error", "failed to register client")
		return
	}

	var (
		plainSecret string
		secretHash  sql.NullString
	)
	if authMethod != auth.OAuthAuthMethodNone {
		plainSecret, err = auth.GenerateOpaqueToken()
		if err != nil {
			log.Printf("oauth register generate client_secret failed: %v", err)
			writeOAuthError(w, http.StatusInternalServerError, "server_error", "failed to register client")
			return
		}
		secretHash = sql.NullString{String: auth.HashTokenSHA256(plainSecret), Valid: true}
	}

	urisJSON, err := json.Marshal(redirectURIs)
	if err != nil {
		writeOAuthError(w, http.StatusInternalServerError, "server_error", "failed to encode redirect_uris")
		return
	}
	grantTypesJSON, err := json.Marshal(grantTypes)
	if err != nil {
		writeOAuthError(w, http.StatusInternalServerError, "server_error", "failed to encode grant_types")
		return
	}

	now := time.Now().UTC()
	nowStr := now.Format(db.FixedWidthRFC3339Layout)
	_, err = s.deps.Queries.CreateOAuthClient(r.Context(), sqlc.CreateOAuthClientParams{
		ID:                      clientID,
		ClientName:              clientName,
		ClientSecretHash:        secretHash,
		RedirectUrisJson:        string(urisJSON),
		GrantTypesJson:          string(grantTypesJSON),
		Scope:                   scope,
		TokenEndpointAuthMethod: authMethod,
		CreatedAt:               nowStr,
	})
	if err != nil {
		log.Printf("oauth register db insert failed: %v", err)
		writeOAuthError(w, http.StatusInternalServerError, "server_error", "failed to register client")
		return
	}

	s.maybeCleanupOAuth(now)

	writeOAuthJSON(w, http.StatusCreated, oauthRegisterResponse{
		ClientID:                clientID,
		ClientSecret:            plainSecret,
		ClientIDIssuedAt:        now.Unix(),
		ClientName:              clientName,
		RedirectURIs:            redirectURIs,
		GrantTypes:              grantTypes,
		ResponseTypes:           responseTypes,
		TokenEndpointAuthMethod: authMethod,
		Scope:                   scope,
	})
}

func clientAllowsRedirectURI(client sqlc.OauthClient, redirectURI string, isProd bool) bool {
	if err := auth.ValidateRedirectURI(redirectURI, isProd); err != nil {
		return false
	}
	var uris []string
	if err := json.Unmarshal([]byte(client.RedirectUrisJson), &uris); err != nil {
		return false
	}
	for _, u := range uris {
		if u == redirectURI {
			return true
		}
	}
	return false
}

func clientAllowsGrantType(client sqlc.OauthClient, grantType string) bool {
	var grants []string
	if err := json.Unmarshal([]byte(client.GrantTypesJson), &grants); err != nil {
		return false
	}
	for _, g := range grants {
		if g == grantType {
			return true
		}
	}
	return false
}

func (s *server) handleOAuthAuthorize(w http.ResponseWriter, r *http.Request) {
	if s.deps.Queries == nil || s.deps.Sessions == nil {
		s.renderOAuthErrorPage(w, http.StatusServiceUnavailable, "Service unavailable", "OAuth authorization is temporarily unavailable.")
		return
	}

	now := time.Now().UTC()
	nowStr := now.Format(db.FixedWidthRFC3339Layout)
	q := r.URL.Query()

	var (
		pending sqlc.OauthPendingAuth
		client  sqlc.OauthClient
	)

	if pendingID := strings.TrimSpace(q.Get("pending")); pendingID != "" {
		if !auth.IsValidOpaqueID(pendingID) {
			s.renderOAuthErrorPage(w, http.StatusBadRequest, "Invalid request", "The authorization request is invalid or has expired.")
			return
		}
		row, err := s.deps.Queries.GetOAuthPendingAuth(r.Context(), pendingID)
		if err != nil || row.ExpiresAt <= nowStr {
			s.renderOAuthErrorPage(w, http.StatusBadRequest, "Request expired", "The authorization request is invalid or has expired. Please start again from your app.")
			return
		}
		c, err := s.deps.Queries.GetOAuthClient(r.Context(), row.ClientID)
		if err != nil || !clientAllowsRedirectURI(c, row.RedirectUri, s.isProd) {
			s.renderOAuthErrorPage(w, http.StatusBadRequest, "Invalid client", "The client application or redirect URI is not valid.")
			return
		}
		pending = row
		client = c
	} else {
		if s.oauthAuthorizeLimiter != nil {
			if ok, retryAfter := s.oauthAuthorizeLimiter.allow(extractClientIPKey(r)); !ok {
				w.Header().Set("Retry-After", strconv.Itoa(retryAfter))
				s.renderOAuthErrorPage(w, http.StatusTooManyRequests, "Too many requests", "Please wait a moment before starting another authorization request.")
				return
			}
		}

		clientID := strings.TrimSpace(q.Get("client_id"))
		redirectURI := q.Get("redirect_uri")
		responseType := q.Get("response_type")
		codeChallenge := q.Get("code_challenge")
		codeChallengeMethod := q.Get("code_challenge_method")
		resource := q.Get("resource")
		rawScope := q.Get("scope")
		state := q.Get("state")

		if clientID == "" || redirectURI == "" {
			s.renderOAuthErrorPage(w, http.StatusBadRequest, "Invalid request", "Missing required client_id or redirect_uri parameter.")
			return
		}
		c, err := s.deps.Queries.GetOAuthClient(r.Context(), clientID)
		if err != nil {
			s.renderOAuthErrorPage(w, http.StatusBadRequest, "Invalid client", "Unknown client_id.")
			return
		}
		if !clientAllowsRedirectURI(c, redirectURI, s.isProd) {
			s.renderOAuthErrorPage(w, http.StatusBadRequest, "Invalid redirect URI", "The redirect_uri does not match a registered allowlisted URI for this client.")
			return
		}
		if responseType != "code" {
			s.renderOAuthErrorPage(w, http.StatusBadRequest, "Unsupported response type", "Only response_type=code is supported.")
			return
		}
		if codeChallengeMethod != "S256" || !auth.IsValidCodeChallenge(codeChallenge) {
			s.renderOAuthErrorPage(w, http.StatusBadRequest, "Invalid PKCE challenge", "PKCE with code_challenge_method=S256 and a valid code_challenge is required.")
			return
		}
		if !auth.ValidateResourceURI(resource, s.publicURL) {
			s.renderOAuthErrorPage(w, http.StatusBadRequest, "Invalid resource", "The requested resource target is not supported.")
			return
		}
		var scope string
		if strings.TrimSpace(rawScope) == "" && strings.TrimSpace(c.Scope) != "" {
			scope = c.Scope
		} else {
			scope, err = auth.ParseAndValidateScopes(rawScope, true)
			if err != nil {
				s.renderOAuthErrorPage(w, http.StatusBadRequest, "Invalid scope", "The requested scope is not supported.")
				return
			}
		}
		if strings.TrimSpace(c.Scope) != "" && !auth.IsScopeSubset(scope, c.Scope) {
			s.renderOAuthErrorPage(w, http.StatusBadRequest, "Invalid scope", "The requested scope exceeds the scope registered for this client.")
			return
		}
		if len(state) > maxOAuthStateLen {
			s.renderOAuthErrorPage(w, http.StatusBadRequest, "Invalid state", "The state parameter is too long.")
			return
		}

		pid, err := auth.GenerateOpaqueToken()
		if err != nil {
			log.Printf("oauth authorize generate pending id failed: %v", err)
			s.renderOAuthErrorPage(w, http.StatusInternalServerError, "Server error", "Failed to start authorization.")
			return
		}
		var resCol sql.NullString
		if resource != "" {
			resCol = sql.NullString{String: resource, Valid: true}
		}
		row, err := s.deps.Queries.CreateOAuthPendingAuth(r.Context(), sqlc.CreateOAuthPendingAuthParams{
			ID:            pid,
			ClientID:      c.ID,
			RedirectUri:   redirectURI,
			State:         state,
			Scope:         scope,
			CodeChallenge: codeChallenge,
			Resource:      resCol,
			ExpiresAt:     now.Add(auth.OAuthPendingAuthTTL).Format(db.FixedWidthRFC3339Layout),
			CreatedAt:     nowStr,
		})
		if err != nil {
			log.Printf("oauth authorize insert pending auth failed: %v", err)
			s.renderOAuthErrorPage(w, http.StatusInternalServerError, "Server error", "Failed to start authorization.")
			return
		}
		s.maybeCleanupOAuth(now)
		pending = row
		client = c
	}

	user, ok := auth.UserFromContext(r.Context())
	if !ok {
		signed, err := s.deps.Sessions.SignPendingAuth(pending.ID)
		if err != nil {
			log.Printf("oauth authorize sign pending cookie failed: %v", err)
			s.renderOAuthErrorPage(w, http.StatusInternalServerError, "Server error", "Failed to redirect to sign-in.")
			return
		}
		auth.SetPendingAuthCookie(w, signed, s.isProd)
		setOAuthNoStore(w)
		http.Redirect(w, r, "/api/auth/google/login", http.StatusFound)
		return
	}

	if !s.isEmailAllowed(user.Email) {
		s.renderOAuthErrorPage(w, http.StatusForbidden, "Access denied", "Your email address is not allowed to authorize apps on this SplitLedger instance.")
		return
	}

	nonce, err := auth.GenerateOpaqueToken()
	if err != nil {
		log.Printf("oauth authorize generate csrf nonce failed: %v", err)
		s.renderOAuthErrorPage(w, http.StatusInternalServerError, "Server error", "Failed to render consent page.")
		return
	}
	csrfToken, err := s.deps.Sessions.SignConsentCSRF(user.ID, pending.ID, nonce)
	if err != nil {
		log.Printf("oauth authorize sign csrf token failed: %v", err)
		s.renderOAuthErrorPage(w, http.StatusInternalServerError, "Server error", "Failed to render consent page.")
		return
	}
	auth.SetConsentCSRFCookie(w, csrfToken, s.isProd)

	redirectHost := pending.RedirectUri
	if parsed, err := url.Parse(pending.RedirectUri); err == nil && parsed.Host != "" {
		redirectHost = parsed.Host
	}

	setOAuthNoStore(w)
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("X-Frame-Options", "DENY")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "same-origin")
	h.Set("Content-Security-Policy", s.oauthConsentCSP())
	w.WriteHeader(http.StatusOK)
	_ = oauthConsentTemplate.Execute(w, oauthConsentPageData{
		ClientName:   client.ClientName,
		UserEmail:    user.Email,
		RedirectHost: redirectHost,
		PendingID:    pending.ID,
		CSRFToken:    csrfToken,
		WriteAllowed: auth.HasScope(pending.Scope, auth.OAuthScopeWrite),
	})
}

func (s *server) handleOAuthAuthorizeDecision(w http.ResponseWriter, r *http.Request) {
	setOAuthNoStore(w)
	if s.deps.Queries == nil || s.deps.Sessions == nil {
		s.renderOAuthErrorPage(w, http.StatusServiceUnavailable, "Service unavailable", "OAuth authorization is temporarily unavailable.")
		return
	}

	user, ok := auth.UserFromContext(r.Context())
	if !ok {
		s.renderOAuthErrorPage(w, http.StatusUnauthorized, "Sign-in required", "Please sign in before responding to an authorization request.")
		return
	}
	if !s.isEmailAllowed(user.Email) {
		auth.ClearConsentCSRFCookie(w, s.isProd)
		s.renderOAuthErrorPage(w, http.StatusForbidden, "Access denied", "Your email address is not allowed to authorize apps on this SplitLedger instance.")
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxOAuthDecisionBodyBytes)
	if err := r.ParseForm(); err != nil {
		auth.ClearConsentCSRFCookie(w, s.isProd)
		s.renderOAuthErrorPage(w, http.StatusBadRequest, "Invalid request", "Failed to parse consent form.")
		return
	}

	pendingID := strings.TrimSpace(r.PostForm.Get("pending_auth_id"))
	formCSRF := r.PostForm.Get("csrf_token")
	csrfCookie, cookieErr := r.Cookie(auth.OAuthConsentCSRFCookieName)
	auth.ClearConsentCSRFCookie(w, s.isProd)

	if cookieErr != nil || csrfCookie.Value == "" || formCSRF == "" || !auth.IsValidOpaqueID(pendingID) {
		s.renderOAuthErrorPage(w, http.StatusForbidden, "Invalid CSRF token", "This authorization form could not be verified. Please try again.")
		return
	}
	if !auth.ConstantTimeEqual(csrfCookie.Value, formCSRF) {
		s.renderOAuthErrorPage(w, http.StatusForbidden, "Invalid CSRF token", "This authorization form could not be verified. Please try again.")
		return
	}
	if err := s.deps.Sessions.VerifyConsentCSRF(formCSRF, user.ID, pendingID); err != nil {
		s.renderOAuthErrorPage(w, http.StatusForbidden, "Invalid CSRF token", "This authorization form expired or does not match your session.")
		return
	}

	now := time.Now().UTC()
	nowStr := now.Format(db.FixedWidthRFC3339Layout)
	pending, err := s.deps.Queries.ConsumeOAuthPendingAuth(r.Context(), pendingID)
	if err != nil || pending.ExpiresAt <= nowStr {
		s.renderOAuthErrorPage(w, http.StatusBadRequest, "Request expired", "This authorization request has already been used or has expired.")
		return
	}

	client, err := s.deps.Queries.GetOAuthClient(r.Context(), pending.ClientID)
	if err != nil || !clientAllowsRedirectURI(client, pending.RedirectUri, s.isProd) {
		s.renderOAuthErrorPage(w, http.StatusBadRequest, "Invalid client", "The client application or redirect URI is no longer valid.")
		return
	}

	redirectURL, err := url.Parse(pending.RedirectUri)
	if err != nil {
		s.renderOAuthErrorPage(w, http.StatusBadRequest, "Invalid redirect URI", "The registered redirect URI is invalid.")
		return
	}
	rq := redirectURL.Query()
	if pending.State != "" {
		rq.Set("state", pending.State)
	}
	if s.publicURL != "" {
		rq.Set("iss", s.publicURL)
	}

	redirectHost := redirectURL.Host
	if redirectHost == "" {
		redirectHost = pending.RedirectUri
	}

	if r.PostForm.Get("decision") != "allow" {
		rq.Set("error", "access_denied")
		redirectURL.RawQuery = rq.Encode()
		s.renderOAuthRedirectPage(w, redirectURL.String(), redirectHost)
		return
	}

	grantedScope := auth.OAuthScopeRead
	if auth.HasScope(pending.Scope, auth.OAuthScopeWrite) && r.PostForm.Get("scope_write") == auth.OAuthScopeWrite {
		grantedScope = auth.OAuthScopeRead + " " + auth.OAuthScopeWrite
	}

	plainCode, err := auth.GenerateOpaqueToken()
	if err != nil {
		log.Printf("oauth decision generate auth code failed: %v", err)
		s.renderOAuthErrorPage(w, http.StatusInternalServerError, "Server error", "Failed to issue authorization code.")
		return
	}

	_, err = s.deps.Queries.CreateOAuthAuthCode(r.Context(), sqlc.CreateOAuthAuthCodeParams{
		CodeHash:      auth.HashTokenSHA256(plainCode),
		ClientID:      client.ID,
		UserID:        user.ID,
		RedirectUri:   pending.RedirectUri,
		Scope:         grantedScope,
		CodeChallenge: pending.CodeChallenge,
		Resource:      pending.Resource,
		ExpiresAt:     now.Add(auth.OAuthAuthCodeTTL).Format(db.FixedWidthRFC3339Layout),
		CreatedAt:     nowStr,
	})
	if err != nil {
		log.Printf("oauth decision insert auth code failed: %v", err)
		s.renderOAuthErrorPage(w, http.StatusInternalServerError, "Server error", "Failed to issue authorization code.")
		return
	}

	rq.Set("code", plainCode)
	redirectURL.RawQuery = rq.Encode()
	s.renderOAuthRedirectPage(w, redirectURL.String(), redirectHost)
}

func (s *server) authenticateOAuthClient(w http.ResponseWriter, r *http.Request) (sqlc.OauthClient, bool) {
	authHeader := strings.TrimSpace(r.Header.Get("Authorization"))
	hasAuthHeader := authHeader != ""
	var (
		hasBasic    bool
		basicID     string
		basicSecret string
	)
	if hasAuthHeader {
		scheme, encoded, ok := strings.Cut(authHeader, " ")
		if !ok || !strings.EqualFold(scheme, "Basic") {
			w.Header().Set("WWW-Authenticate", `Basic realm="splitledger"`)
			writeOAuthError(w, http.StatusUnauthorized, "invalid_client", "unsupported client authentication scheme")
			return sqlc.OauthClient{}, false
		}
		decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(encoded))
		if err != nil {
			w.Header().Set("WWW-Authenticate", `Basic realm="splitledger"`)
			writeOAuthError(w, http.StatusUnauthorized, "invalid_client", "malformed Basic authentication header")
			return sqlc.OauthClient{}, false
		}
		rawID, rawSecret, hasColon := strings.Cut(string(decoded), ":")
		if !hasColon {
			w.Header().Set("WWW-Authenticate", `Basic realm="splitledger"`)
			writeOAuthError(w, http.StatusUnauthorized, "invalid_client", "malformed Basic credentials")
			return sqlc.OauthClient{}, false
		}
		id, err := auth.DecodeRFC6749BasicCredential(rawID)
		if err != nil {
			w.Header().Set("WWW-Authenticate", `Basic realm="splitledger"`)
			writeOAuthError(w, http.StatusUnauthorized, "invalid_client", "invalid client_id encoding")
			return sqlc.OauthClient{}, false
		}
		sec, err := auth.DecodeRFC6749BasicCredential(rawSecret)
		if err != nil {
			w.Header().Set("WWW-Authenticate", `Basic realm="splitledger"`)
			writeOAuthError(w, http.StatusUnauthorized, "invalid_client", "invalid client_secret encoding")
			return sqlc.OauthClient{}, false
		}
		hasBasic = true
		basicID = id
		basicSecret = sec
	}

	formID := r.PostForm.Get("client_id")
	hasFormSecret := r.PostForm.Has("client_secret")
	formSecret := r.PostForm.Get("client_secret")

	if hasBasic && hasFormSecret {
		w.Header().Set("WWW-Authenticate", `Basic realm="splitledger"`)
		writeOAuthError(w, http.StatusUnauthorized, "invalid_client", "multiple client authentication methods provided")
		return sqlc.OauthClient{}, false
	}

	var clientID string
	switch {
	case hasBasic:
		if formID != "" && formID != basicID {
			w.Header().Set("WWW-Authenticate", `Basic realm="splitledger"`)
			writeOAuthError(w, http.StatusUnauthorized, "invalid_client", "client_id mismatch")
			return sqlc.OauthClient{}, false
		}
		clientID = basicID
	default:
		clientID = formID
	}

	if clientID == "" {
		writeOAuthError(w, http.StatusUnauthorized, "invalid_client", "missing client_id")
		return sqlc.OauthClient{}, false
	}

	client, err := s.deps.Queries.GetOAuthClient(r.Context(), clientID)
	if err != nil {
		if hasBasic {
			w.Header().Set("WWW-Authenticate", `Basic realm="splitledger"`)
		}
		writeOAuthError(w, http.StatusUnauthorized, "invalid_client", "unknown client")
		return sqlc.OauthClient{}, false
	}

	switch client.TokenEndpointAuthMethod {
	case auth.OAuthAuthMethodNone:
		if hasBasic || hasFormSecret {
			writeOAuthError(w, http.StatusUnauthorized, "invalid_client", "public client must not supply client_secret")
			return sqlc.OauthClient{}, false
		}
		return client, true

	case auth.OAuthAuthMethodPost:
		if hasBasic || !hasFormSecret || formSecret == "" || !client.ClientSecretHash.Valid {
			writeOAuthError(w, http.StatusUnauthorized, "invalid_client", "invalid client credentials")
			return sqlc.OauthClient{}, false
		}
		gotHash := auth.HashTokenSHA256(formSecret)
		if subtle.ConstantTimeCompare([]byte(gotHash), []byte(client.ClientSecretHash.String)) != 1 {
			writeOAuthError(w, http.StatusUnauthorized, "invalid_client", "invalid client credentials")
			return sqlc.OauthClient{}, false
		}
		return client, true

	case auth.OAuthAuthMethodBasic:
		if !hasBasic || basicSecret == "" || !client.ClientSecretHash.Valid {
			w.Header().Set("WWW-Authenticate", `Basic realm="splitledger"`)
			writeOAuthError(w, http.StatusUnauthorized, "invalid_client", "HTTP Basic client authentication required")
			return sqlc.OauthClient{}, false
		}
		gotHash := auth.HashTokenSHA256(basicSecret)
		if subtle.ConstantTimeCompare([]byte(gotHash), []byte(client.ClientSecretHash.String)) != 1 {
			w.Header().Set("WWW-Authenticate", `Basic realm="splitledger"`)
			writeOAuthError(w, http.StatusUnauthorized, "invalid_client", "invalid client credentials")
			return sqlc.OauthClient{}, false
		}
		return client, true

	default:
		writeOAuthError(w, http.StatusUnauthorized, "invalid_client", "unsupported client auth method")
		return sqlc.OauthClient{}, false
	}
}

func (s *server) handleOAuthToken(w http.ResponseWriter, r *http.Request) {
	s.applyOAuthCORSHeaders(w, r)
	setOAuthNoStore(w)
	if !s.checkOAuthRateLimit(w, r, s.oauthTokenLimiter) {
		return
	}
	if s.deps.DB == nil || s.deps.Queries == nil {
		writeOAuthError(w, http.StatusServiceUnavailable, "server_error", "database unavailable")
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxOAuthFormBodyBytes)
	if err := r.ParseForm(); err != nil {
		writeOAuthError(w, http.StatusBadRequest, "invalid_request", "invalid form body")
		return
	}

	client, ok := s.authenticateOAuthClient(w, r)
	if !ok {
		return
	}

	if resource := r.PostForm.Get("resource"); !auth.ValidateResourceURI(resource, s.publicURL) {
		writeOAuthError(w, http.StatusBadRequest, "invalid_target", "unsupported resource")
		return
	}

	switch r.PostForm.Get("grant_type") {
	case "authorization_code":
		s.handleOAuthAuthorizationCodeGrant(w, r, client)
	case "refresh_token":
		s.handleOAuthRefreshTokenGrant(w, r, client)
	default:
		writeOAuthError(w, http.StatusBadRequest, "unsupported_grant_type", "only authorization_code and refresh_token are supported")
	}
}

func (s *server) handleOAuthAuthorizationCodeGrant(w http.ResponseWriter, r *http.Request, client sqlc.OauthClient) {
	plainCode := r.PostForm.Get("code")
	redirectURI := r.PostForm.Get("redirect_uri")
	codeVerifier := r.PostForm.Get("code_verifier")

	if plainCode == "" || redirectURI == "" || codeVerifier == "" {
		writeOAuthError(w, http.StatusBadRequest, "invalid_request", "code, redirect_uri, and code_verifier are required")
		return
	}
	if !auth.IsValidCodeVerifier(codeVerifier) {
		writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "invalid code_verifier format")
		return
	}

	now := time.Now().UTC()
	nowStr := now.Format(db.FixedWidthRFC3339Layout)
	codeHash := auth.HashTokenSHA256(plainCode)

	authCode, err := s.deps.Queries.GetOAuthAuthCode(r.Context(), codeHash)
	if err != nil {
		writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "invalid authorization code")
		return
	}

	// OAuth 2.1 §4.1.2: replaying an already-used authorization code revokes any grant minted from it.
	if authCode.UsedAt.Valid && strings.TrimSpace(authCode.UsedAt.String) != "" {
		if _, revErr := s.deps.Queries.RevokeOAuthTokensBySourceCodeHash(r.Context(), sqlc.RevokeOAuthTokensBySourceCodeHashParams{
			RevokedAt:      sql.NullString{String: nowStr, Valid: true},
			SourceCodeHash: sql.NullString{String: codeHash, Valid: true},
		}); revErr != nil {
			log.Printf("oauth replay revocation failed: %v", revErr)
		}
		log.Printf("oauth authorization code replay detected for client_id=%q; revoked associated grant", authCode.ClientID)
		writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "authorization code already used")
		return
	}

	if authCode.ExpiresAt <= nowStr {
		writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "authorization code expired")
		return
	}
	if authCode.ClientID != client.ID || authCode.RedirectUri != redirectURI {
		writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "authorization code does not match client or redirect_uri")
		return
	}
	if !auth.VerifyPKCES256(codeVerifier, authCode.CodeChallenge) {
		writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "PKCE verification failed")
		return
	}

	user, err := s.deps.Queries.GetUserByID(r.Context(), authCode.UserID)
	if err != nil || user.IsStub == 1 || !s.isEmailAllowed(user.Email) {
		writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "user is not permitted")
		return
	}

	accessToken, err := auth.GenerateOpaqueToken()
	if err != nil {
		log.Printf("oauth token generate access token failed: %v", err)
		writeOAuthError(w, http.StatusInternalServerError, "server_error", "failed to issue tokens")
		return
	}
	issueRefresh := clientAllowsGrantType(client, "refresh_token")
	var (
		refreshToken     string
		refreshTokenHash sql.NullString
	)
	accessExpiresAt := now.Add(auth.OAuthAccessTokenTTL)
	refreshExpiresAt := accessExpiresAt
	if issueRefresh {
		refreshToken, err = auth.GenerateOpaqueToken()
		if err != nil {
			log.Printf("oauth token generate refresh token failed: %v", err)
			writeOAuthError(w, http.StatusInternalServerError, "server_error", "failed to issue tokens")
			return
		}
		refreshTokenHash = sql.NullString{String: auth.HashTokenSHA256(refreshToken), Valid: true}
		refreshExpiresAt = now.Add(auth.OAuthRefreshTokenTTL)
	}
	grantID, err := auth.GenerateOpaqueToken()
	if err != nil {
		log.Printf("oauth token generate grant id failed: %v", err)
		writeOAuthError(w, http.StatusInternalServerError, "server_error", "failed to issue tokens")
		return
	}

	var replayed bool
	err = s.runWriteTx(r.Context(), func(txCtx context.Context, q *sqlc.Queries) error {
		affected, uerr := q.MarkOAuthAuthCodeUsed(txCtx, sqlc.MarkOAuthAuthCodeUsedParams{
			UsedAt:   sql.NullString{String: nowStr, Valid: true},
			CodeHash: codeHash,
		})
		if uerr != nil {
			return uerr
		}
		if affected == 0 {
			replayed = true
			if _, rerr := q.RevokeOAuthTokensBySourceCodeHash(txCtx, sqlc.RevokeOAuthTokensBySourceCodeHashParams{
				RevokedAt:      sql.NullString{String: nowStr, Valid: true},
				SourceCodeHash: sql.NullString{String: codeHash, Valid: true},
			}); rerr != nil {
				return rerr
			}
			return nil
		}

		_, cerr := q.CreateOAuthToken(txCtx, sqlc.CreateOAuthTokenParams{
			ID:               grantID,
			ClientID:         client.ID,
			UserID:           user.ID,
			SourceCodeHash:   sql.NullString{String: codeHash, Valid: true},
			Scope:            authCode.Scope,
			AccessTokenHash:  auth.HashTokenSHA256(accessToken),
			RefreshTokenHash: refreshTokenHash,
			AccessExpiresAt:  accessExpiresAt.Format(db.FixedWidthRFC3339Layout),
			RefreshExpiresAt: refreshExpiresAt.Format(db.FixedWidthRFC3339Layout),
			CreatedAt:        nowStr,
			LastUsedAt:       sql.NullString{String: nowStr, Valid: true},
		})
		if cerr != nil {
			return cerr
		}
		return q.TouchOAuthClientLastUsed(txCtx, sqlc.TouchOAuthClientLastUsedParams{
			LastUsedAt: sql.NullString{String: nowStr, Valid: true},
			ID:         client.ID,
		})
	})
	if err != nil {
		log.Printf("oauth authorization_code tx failed: %v", err)
		writeOAuthError(w, http.StatusInternalServerError, "server_error", "failed to issue tokens")
		return
	}
	if replayed {
		log.Printf("oauth authorization code concurrent replay detected for client_id=%q; revoked associated grant", authCode.ClientID)
		writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "authorization code already used")
		return
	}

	s.maybeCleanupOAuth(now)

	writeOAuthJSON(w, http.StatusOK, oauthTokenResponse{
		AccessToken:  accessToken,
		TokenType:    "Bearer",
		ExpiresIn:    int(auth.OAuthAccessTokenTTL.Seconds()),
		RefreshToken: refreshToken,
		Scope:        authCode.Scope,
	})
}

type oauthGrantTxError struct {
	status int
	code   string
	desc   string
}

func (e oauthGrantTxError) Error() string { return e.code + ": " + e.desc }

func (s *server) handleOAuthRefreshTokenGrant(w http.ResponseWriter, r *http.Request, client sqlc.OauthClient) {
	if !clientAllowsGrantType(client, "refresh_token") {
		writeOAuthError(w, http.StatusBadRequest, "unauthorized_client", "client is not authorized for refresh_token grant")
		return
	}

	plainRefresh := r.PostForm.Get("refresh_token")
	if plainRefresh == "" {
		writeOAuthError(w, http.StatusBadRequest, "invalid_request", "refresh_token is required")
		return
	}

	rawScope := strings.TrimSpace(r.PostForm.Get("scope"))
	var parsedReqScope string
	if rawScope != "" {
		var serr error
		parsedReqScope, serr = auth.ParseAndValidateScopes(rawScope, false)
		if serr != nil {
			writeOAuthError(w, http.StatusBadRequest, "invalid_scope", "requested scope is invalid")
			return
		}
	}

	newAccessToken, err := auth.GenerateOpaqueToken()
	if err != nil {
		log.Printf("oauth refresh generate access token failed: %v", err)
		writeOAuthError(w, http.StatusInternalServerError, "server_error", "failed to refresh token")
		return
	}

	// Confidential clients keep non-rotating refresh tokens (required for Gemini persistent linking);
	// public ("none") clients rotate refresh tokens on every refresh per OAuth 2.1 §4.3.1.
	rotateRefresh := client.TokenEndpointAuthMethod == auth.OAuthAuthMethodNone
	returnedRefresh := plainRefresh
	if rotateRefresh {
		rotated, gerr := auth.GenerateOpaqueToken()
		if gerr != nil {
			log.Printf("oauth refresh generate rotated refresh token failed: %v", gerr)
			writeOAuthError(w, http.StatusInternalServerError, "server_error", "failed to refresh token")
			return
		}
		returnedRefresh = rotated
	}
	returnedRefreshHash := sql.NullString{String: auth.HashTokenSHA256(returnedRefresh), Valid: true}
	lookupHash := sql.NullString{String: auth.HashTokenSHA256(plainRefresh), Valid: true}

	now := time.Now().UTC()
	nowStr := now.Format(db.FixedWidthRFC3339Layout)

	var effectiveScope string
	err = s.runWriteTx(r.Context(), func(txCtx context.Context, q *sqlc.Queries) error {
		grant, gerr := q.GetOAuthTokenByRefreshHash(txCtx, lookupHash)
		if gerr != nil || grant.ClientID != client.ID {
			return oauthGrantTxError{http.StatusBadRequest, "invalid_grant", "invalid refresh token"}
		}
		if grant.RevokedAt.Valid && strings.TrimSpace(grant.RevokedAt.String) != "" {
			return oauthGrantTxError{http.StatusBadRequest, "invalid_grant", "refresh token revoked"}
		}
		if grant.RefreshExpiresAt <= nowStr {
			return oauthGrantTxError{http.StatusBadRequest, "invalid_grant", "refresh token expired"}
		}

		createdAt, perr := parseRFC3339Flexible(grant.CreatedAt)
		if perr != nil {
			return oauthGrantTxError{http.StatusBadRequest, "invalid_grant", "invalid grant timestamp"}
		}
		maxGrantExpiry := createdAt.UTC().Add(auth.OAuthMaxGrantLifetime)
		if !maxGrantExpiry.After(now) {
			return oauthGrantTxError{http.StatusBadRequest, "invalid_grant", "grant reached maximum lifetime"}
		}
		nextRefreshExpiry := now.Add(auth.OAuthRefreshTokenTTL)
		if nextRefreshExpiry.After(maxGrantExpiry) {
			nextRefreshExpiry = maxGrantExpiry
		}

		effectiveScope = grant.Scope
		if parsedReqScope != "" {
			if !auth.IsScopeSubset(parsedReqScope, grant.Scope) {
				return oauthGrantTxError{http.StatusBadRequest, "invalid_scope", "requested scope exceeds original grant"}
			}
			effectiveScope = parsedReqScope
		}

		user, uerr := q.GetUserByID(txCtx, grant.UserID)
		if uerr != nil || user.IsStub == 1 || !s.isEmailAllowed(user.Email) {
			return oauthGrantTxError{http.StatusBadRequest, "invalid_grant", "user is not permitted"}
		}

		affected, rerr := q.RefreshOAuthToken(txCtx, sqlc.RefreshOAuthTokenParams{
			AccessTokenHash:    auth.HashTokenSHA256(newAccessToken),
			RefreshTokenHash:   returnedRefreshHash,
			AccessExpiresAt:    now.Add(auth.OAuthAccessTokenTTL).Format(db.FixedWidthRFC3339Layout),
			RefreshExpiresAt:   nextRefreshExpiry.Format(db.FixedWidthRFC3339Layout),
			Scope:              effectiveScope,
			LastUsedAt:         sql.NullString{String: nowStr, Valid: true},
			ID:                 grant.ID,
			RefreshExpiresAt_2: nowStr,
			Scope_2:            grant.Scope,
		})
		if rerr != nil {
			return rerr
		}
		if affected == 0 {
			return oauthGrantTxError{http.StatusBadRequest, "invalid_grant", "refresh token is no longer active"}
		}
		return q.TouchOAuthClientLastUsed(txCtx, sqlc.TouchOAuthClientLastUsedParams{
			LastUsedAt: sql.NullString{String: nowStr, Valid: true},
			ID:         client.ID,
		})
	})
	if err != nil {
		var txErr oauthGrantTxError
		if errors.As(err, &txErr) {
			writeOAuthError(w, txErr.status, txErr.code, txErr.desc)
			return
		}
		log.Printf("oauth refresh tx failed: %v", err)
		writeOAuthError(w, http.StatusInternalServerError, "server_error", "failed to refresh token")
		return
	}

	writeOAuthJSON(w, http.StatusOK, oauthTokenResponse{
		AccessToken:  newAccessToken,
		TokenType:    "Bearer",
		ExpiresIn:    int(auth.OAuthAccessTokenTTL.Seconds()),
		RefreshToken: returnedRefresh,
		Scope:        effectiveScope,
	})
}

func (s *server) handleOAuthRevoke(w http.ResponseWriter, r *http.Request) {
	s.applyOAuthCORSHeaders(w, r)
	setOAuthNoStore(w)
	if !s.checkOAuthRateLimit(w, r, s.oauthTokenLimiter) {
		return
	}
	if s.deps.Queries == nil {
		writeOAuthError(w, http.StatusServiceUnavailable, "server_error", "database unavailable")
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxOAuthFormBodyBytes)
	if err := r.ParseForm(); err != nil {
		writeOAuthError(w, http.StatusBadRequest, "invalid_request", "invalid form body")
		return
	}

	client, ok := s.authenticateOAuthClient(w, r)
	if !ok {
		return
	}

	token := r.PostForm.Get("token")
	if token != "" {
		hash := auth.HashTokenSHA256(token)
		hint := r.PostForm.Get("token_type_hint")
		grant, err := s.lookupGrantForRevocation(r.Context(), hash, hint)
		if err == nil && grant.ClientID == client.ID && (!grant.RevokedAt.Valid || strings.TrimSpace(grant.RevokedAt.String) == "") {
			nowStr := time.Now().UTC().Format(db.FixedWidthRFC3339Layout)
			if _, revErr := s.deps.Queries.RevokeOAuthTokenByID(r.Context(), sqlc.RevokeOAuthTokenByIDParams{
				RevokedAt: sql.NullString{String: nowStr, Valid: true},
				ID:        grant.ID,
				ClientID:  client.ID,
			}); revErr != nil {
				log.Printf("oauth revoke db update failed: %v", revErr)
			}
		}
	}

	// RFC 7009 §2.2: always return 200 OK for valid authenticated requests to avoid probing.
	w.WriteHeader(http.StatusOK)
}

func (s *server) lookupGrantForRevocation(ctx context.Context, hash, hint string) (sqlc.OauthToken, error) {
	nullHash := sql.NullString{String: hash, Valid: true}
	if hint == "refresh_token" {
		if g, err := s.deps.Queries.GetOAuthTokenByRefreshHash(ctx, nullHash); err == nil {
			return g, nil
		}
		return s.deps.Queries.GetOAuthTokenByAccessHash(ctx, hash)
	}
	if g, err := s.deps.Queries.GetOAuthTokenByAccessHash(ctx, hash); err == nil {
		return g, nil
	}
	return s.deps.Queries.GetOAuthTokenByRefreshHash(ctx, nullHash)
}

func (s *server) handleListOAuthApps(ctx context.Context, _ *struct{}) (*oauthAppsOutput, error) {
	user, ok := auth.UserFromContext(ctx)
	if !ok {
		return nil, huma.Error401Unauthorized("authentication required")
	}
	if s.deps.Queries == nil {
		return nil, huma.Error503ServiceUnavailable("database unavailable")
	}

	nowStr := time.Now().UTC().Format(db.FixedWidthRFC3339Layout)
	rows, err := s.deps.Queries.ListActiveOAuthTokensByUser(ctx, sqlc.ListActiveOAuthTokensByUserParams{
		UserID:           user.ID,
		RefreshExpiresAt: nowStr,
	})
	if err != nil {
		log.Printf("list oauth apps failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to list connected apps")
	}

	out := &oauthAppsOutput{}
	out.Body.Apps = make([]OAuthAppDTO, 0, len(rows))
	for _, row := range rows {
		var lastUsed *string
		if row.LastUsedAt.Valid && strings.TrimSpace(row.LastUsedAt.String) != "" {
			v := row.LastUsedAt.String
			lastUsed = &v
		}
		out.Body.Apps = append(out.Body.Apps, OAuthAppDTO{
			ID:               row.ID,
			ClientName:       row.ClientName,
			Scope:            row.Scope,
			CreatedAt:        row.CreatedAt,
			LastUsedAt:       lastUsed,
			RefreshExpiresAt: row.RefreshExpiresAt,
		})
	}
	return out, nil
}

func (s *server) handleRevokeOAuthApp(ctx context.Context, in *revokeOAuthAppInput) (*revokeOAuthAppOutput, error) {
	user, ok := auth.UserFromContext(ctx)
	if !ok {
		return nil, huma.Error401Unauthorized("authentication required")
	}
	if s.deps.Queries == nil {
		return nil, huma.Error503ServiceUnavailable("database unavailable")
	}

	grantID := strings.TrimSpace(in.GrantID)
	nowStr := time.Now().UTC().Format(db.FixedWidthRFC3339Layout)
	affected, err := s.deps.Queries.RevokeOAuthTokenByIDAndUser(ctx, sqlc.RevokeOAuthTokenByIDAndUserParams{
		RevokedAt: sql.NullString{String: nowStr, Valid: true},
		ID:        grantID,
		UserID:    user.ID,
	})
	if err != nil {
		log.Printf("revoke oauth app failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to revoke connected app")
	}
	if affected == 0 {
		return nil, huma.Error404NotFound("connected app not found")
	}

	out := &revokeOAuthAppOutput{}
	out.Body.OK = true
	return out, nil
}

func (s *server) maybeCleanupOAuth(now time.Time) {
	s.oauthCleanupMu.Lock()
	if s.oauthCleanupRunning || (!s.lastOAuthCleanup.IsZero() && now.Sub(s.lastOAuthCleanup) < oauthCleanupInterval) {
		s.oauthCleanupMu.Unlock()
		return
	}
	s.oauthCleanupRunning = true
	s.oauthCleanupMu.Unlock()

	cleanupCtx, cancel := context.WithTimeout(context.Background(), oauthCleanupTimeout)
	defer cancel()

	err := s.cleanupExpiredOAuthData(cleanupCtx, now)

	s.oauthCleanupMu.Lock()
	s.oauthCleanupRunning = false
	if err == nil {
		s.lastOAuthCleanup = now
	}
	s.oauthCleanupMu.Unlock()

	if err != nil {
		log.Printf("oauth opportunistic cleanup failed: %v", err)
	}
}

func (s *server) cleanupExpiredOAuthData(ctx context.Context, now time.Time) error {
	if s.deps.Queries == nil {
		return nil
	}
	nowUTC := now.UTC()
	nowStr := nowUTC.Format(db.FixedWidthRFC3339Layout)
	usedCodeCutoff := nowUTC.Add(-oauthUsedCodeRetention).Format(db.FixedWidthRFC3339Layout)
	revokedTokenCutoff := nowUTC.Add(-oauthRevokedTokenRetain).Format(db.FixedWidthRFC3339Layout)
	unusedClientCutoff := nowUTC.Add(-oauthUnusedClientRetain).Format(db.FixedWidthRFC3339Layout)

	if _, err := s.deps.Queries.DeleteExpiredOAuthPendingAuths(ctx, nowStr); err != nil {
		return err
	}
	if _, err := s.deps.Queries.DeleteExpiredOrUsedOAuthAuthCodes(ctx, sqlc.DeleteExpiredOrUsedOAuthAuthCodesParams{
		ExpiresAt: nowStr,
		UsedAt:    sql.NullString{String: usedCodeCutoff, Valid: true},
	}); err != nil {
		return err
	}
	if _, err := s.deps.Queries.DeleteOldRevokedOrExpiredOAuthTokens(ctx, sqlc.DeleteOldRevokedOrExpiredOAuthTokensParams{
		RevokedAt:        sql.NullString{String: revokedTokenCutoff, Valid: true},
		RefreshExpiresAt: nowStr,
	}); err != nil {
		return err
	}
	if _, err := s.deps.Queries.DeleteUnusedOAuthClients(ctx, sqlc.DeleteUnusedOAuthClientsParams{
		CreatedAt: unusedClientCutoff,
		ExpiresAt: nowStr,
	}); err != nil {
		return err
	}
	return nil
}
