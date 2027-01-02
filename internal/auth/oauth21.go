package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/nathanperkins/splitledger/internal/db/sqlc"
)

const (
	// OAuthScopeRead permits read-only MCP tool access.
	OAuthScopeRead = "ledger:read"
	// OAuthScopeWrite permits mutating MCP tool access.
	OAuthScopeWrite = "ledger:write"

	// OAuthAccessTokenTTL is the lifetime of issued OAuth 2.1 access tokens (1 hour).
	OAuthAccessTokenTTL = time.Hour
	// OAuthRefreshTokenTTL is the sliding lifetime of issued OAuth 2.1 refresh tokens (90 days).
	OAuthRefreshTokenTTL = 90 * 24 * time.Hour
	// OAuthMaxGrantLifetime caps the absolute lifetime of an OAuth grant from created_at (365 days).
	OAuthMaxGrantLifetime = 365 * 24 * time.Hour
	// OAuthAuthCodeTTL is the lifetime of authorization codes (5 minutes).
	OAuthAuthCodeTTL = 5 * time.Minute
	// OAuthPendingAuthTTL is the lifetime of server-side pending login/consent records (10 minutes).
	OAuthPendingAuthTTL = 10 * time.Minute

	// OAuthAuthMethodNone represents a public PKCE-only OAuth client.
	OAuthAuthMethodNone = "none"
	// OAuthAuthMethodPost authenticates confidential clients via form body credentials.
	OAuthAuthMethodPost = "client_secret_post"
	// OAuthAuthMethodBasic authenticates confidential clients via HTTP Basic Auth.
	OAuthAuthMethodBasic = "client_secret_basic"

	// OAuthPendingCookieName stores the signed pending-auth ID across Google login redirect.
	OAuthPendingCookieName = "splitledger_oauth_pending"
	// OAuthConsentCSRFCookieName stores the double-submit consent CSRF token.
	OAuthConsentCSRFCookieName = "splitledger_oauth_consent_csrf"
	// OAuthConsentDecisionPath scopes the consent CSRF cookie strictly to the decision endpoint.
	OAuthConsentDecisionPath = "/oauth/authorize/decision"

	oauthPendingPurpose     = "oauth_pending"
	oauthConsentCSRFPurpose = "oauth_consent_csrf"

	// MaxOAuthClientNameRunes caps registered DCR client_name length.
	MaxOAuthClientNameRunes = 120
)

var (
	// ErrInvalidRedirectURI indicates a redirect URI rejected by the allowlist.
	ErrInvalidRedirectURI = errors.New("invalid redirect URI")
	// ErrInvalidAuthMethod indicates an unsupported token_endpoint_auth_method.
	ErrInvalidAuthMethod = errors.New("unsupported token_endpoint_auth_method")
	// ErrInvalidScope indicates an unknown or empty scope list.
	ErrInvalidScope = errors.New("invalid scope")
	// ErrInvalidPendingAuth indicates a missing, tampered, or expired pending-auth cookie.
	ErrInvalidPendingAuth = errors.New("invalid pending auth token")
	// ErrInvalidConsentCSRF indicates a missing, tampered, expired, or unbound consent CSRF token.
	ErrInvalidConsentCSRF = errors.New("invalid consent CSRF token")
	// ErrInvalidBearerToken indicates a missing, revoked, expired, or disallowed Bearer token.
	ErrInvalidBearerToken = errors.New("invalid bearer token")

	codeVerifierRegexp  = regexp.MustCompile(`^[A-Za-z0-9\-._~]{43,128}$`)
	codeChallengeRegexp = regexp.MustCompile(`^[A-Za-z0-9\-_]{43}$`)
	opaqueIDRegexp      = regexp.MustCompile(`^[A-Za-z0-9\-_]{16,128}$`)

	allowedGoogleRedirectHosts = map[string]struct{}{
		"oauth-redirect.googleusercontent.com":         {},
		"oauth-redirect-sandbox.googleusercontent.com": {},
		"oauth-redirect-test.googleusercontent.com":    {},
	}

	allowedExactRedirectURIs = map[string]struct{}{
		"https://antigravity.google/oauth-callback":     {},
		"https://antigravity.google.com/oauth/callback": {},
	}

	// AllowedGoogleRedirectOrigins lists exact origins permitted in CSP form-action.
	AllowedGoogleRedirectOrigins = []string{
		"https://oauth-redirect.googleusercontent.com",
		"https://oauth-redirect-sandbox.googleusercontent.com",
		"https://oauth-redirect-test.googleusercontent.com",
	}
)

type oauthPendingPayload struct {
	PendingID string `json:"pid"`
	Exp       int64  `json:"exp"`
}

type oauthConsentCSRFPayload struct {
	UserID    string `json:"uid"`
	PendingID string `json:"pid"`
	Nonce     string `json:"n"`
	Exp       int64  `json:"exp"`
}

// BearerAuthResult describes a validated OAuth 2.1 Bearer access token.
type BearerAuthResult struct {
	GrantID    string
	ClientID   string
	User       sqlc.User
	Scopes     []string
	LastUsedAt sql.NullString
}

type oauthScopesContextKey struct{}
type oauthGrantIDContextKey struct{}

// WithOAuthScopes attaches granted OAuth scopes to ctx.
func WithOAuthScopes(ctx context.Context, scopes []string) context.Context {
	copied := make([]string, len(scopes))
	copy(copied, scopes)
	return context.WithValue(ctx, oauthScopesContextKey{}, copied)
}

// OAuthScopesFromContext returns the granted OAuth scopes attached to ctx, if any.
func OAuthScopesFromContext(ctx context.Context) ([]string, bool) {
	scopes, ok := ctx.Value(oauthScopesContextKey{}).([]string)
	if !ok {
		return nil, false
	}
	copied := make([]string, len(scopes))
	copy(copied, scopes)
	return copied, true
}

// WithOAuthGrantID attaches the OAuth grant ID to ctx.
func WithOAuthGrantID(ctx context.Context, grantID string) context.Context {
	return context.WithValue(ctx, oauthGrantIDContextKey{}, grantID)
}

// OAuthGrantIDFromContext returns the OAuth grant ID attached to ctx, if any.
func OAuthGrantIDFromContext(ctx context.Context) (string, bool) {
	id, ok := ctx.Value(oauthGrantIDContextKey{}).(string)
	if !ok || id == "" {
		return "", false
	}
	return id, true
}

// GenerateOpaqueToken generates 32 cryptographically random bytes encoded as unpadded base64url.
func GenerateOpaqueToken() (string, error) {
	var buf [32]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", fmt.Errorf("generate opaque token: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(buf[:]), nil
}

// HashTokenSHA256 returns the lowercase hex-encoded SHA-256 hash of raw.
func HashTokenSHA256(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

// ConstantTimeEqual compares two strings in constant time.
func ConstantTimeEqual(a, b string) bool {
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

// IsValidOpaqueID reports whether id matches the expected opaque URL-safe ID format.
func IsValidOpaqueID(id string) bool {
	return opaqueIDRegexp.MatchString(id)
}

// IsValidCodeVerifier validates an RFC 7636 §4.1 PKCE code_verifier.
func IsValidCodeVerifier(verifier string) bool {
	return codeVerifierRegexp.MatchString(verifier)
}

// IsValidCodeChallenge validates an RFC 7636 S256 PKCE code_challenge (unpadded base64url SHA-256).
func IsValidCodeChallenge(challenge string) bool {
	return codeChallengeRegexp.MatchString(challenge)
}

// ComputePKCES256Challenge computes BASE64URL(SHA256(verifier)) without padding.
func ComputePKCES256Challenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// VerifyPKCES256 validates code_verifier format and matches its S256 digest against challenge in constant time.
func VerifyPKCES256(verifier, challenge string) bool {
	if !IsValidCodeVerifier(verifier) || !IsValidCodeChallenge(challenge) {
		return false
	}
	return ConstantTimeEqual(ComputePKCES256Challenge(verifier), challenge)
}

// ValidateRedirectURI enforces the strict RFC 7591 redirect URI allowlist.
func ValidateRedirectURI(raw string, isProd bool) error {
	if raw == "" || strings.TrimSpace(raw) != raw {
		return ErrInvalidRedirectURI
	}
	for i := 0; i < len(raw); i++ {
		b := raw[i]
		if b <= 0x20 || b == 0x7f || b == '\\' || b == '?' || b == '#' || b == '*' {
			return ErrInvalidRedirectURI
		}
	}
	lower := strings.ToLower(raw)
	if strings.Contains(raw, "..") ||
		strings.Contains(lower, "%2e") ||
		strings.Contains(lower, "%2f") ||
		strings.Contains(lower, "%5c") ||
		strings.Contains(lower, "%00") {
		return ErrInvalidRedirectURI
	}

	u, err := url.Parse(raw)
	if err != nil {
		return ErrInvalidRedirectURI
	}
	if u.User != nil || u.Opaque != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.RawFragment != "" {
		return ErrInvalidRedirectURI
	}

	if strings.Contains(u.Path, "//") {
		return ErrInvalidRedirectURI
	}

	host := u.Hostname()
	port := u.Port()

	if u.Scheme == "https" {
		if _, ok := allowedExactRedirectURIs[raw]; ok {
			return nil
		}
		if _, ok := allowedGoogleRedirectHosts[host]; ok {
			if port != "" && port != "443" {
				return ErrInvalidRedirectURI
			}
			var suffix string
			switch {
			case strings.HasPrefix(u.Path, "/r/"):
				suffix = strings.TrimPrefix(u.Path, "/r/")
			case strings.HasPrefix(u.Path, "/a/"):
				suffix = strings.TrimPrefix(u.Path, "/a/")
			default:
				return ErrInvalidRedirectURI
			}
			if suffix == "" || strings.HasPrefix(suffix, "/") {
				return ErrInvalidRedirectURI
			}
			return nil
		}
		return ErrInvalidRedirectURI
	}

	if !isProd && u.Scheme == "http" && (host == "localhost" || host == "127.0.0.1") {
		if port == "" {
			return ErrInvalidRedirectURI
		}
		portNum, err := strconv.Atoi(port)
		if err != nil || portNum < 1 || portNum > 65535 || strconv.Itoa(portNum) != port {
			return ErrInvalidRedirectURI
		}
		if !strings.HasPrefix(u.Path, "/") {
			return ErrInvalidRedirectURI
		}
		return nil
	}

	return ErrInvalidRedirectURI
}

// ValidateResourceURI validates an optional RFC 8707 resource parameter against <publicURL>/mcp.
func ValidateResourceURI(resource, publicURL string) bool {
	if resource == "" {
		return true
	}
	base := strings.TrimRight(strings.TrimSpace(publicURL), "/")
	if base == "" {
		return false
	}
	return resource == base+"/mcp"
}

// ValidateTokenEndpointAuthMethod validates and defaults token_endpoint_auth_method.
func ValidateTokenEndpointAuthMethod(method string) (string, error) {
	trimmed := strings.TrimSpace(method)
	if trimmed == "" {
		return OAuthAuthMethodBasic, nil
	}
	switch trimmed {
	case OAuthAuthMethodNone, OAuthAuthMethodPost, OAuthAuthMethodBasic:
		return trimmed, nil
	default:
		return "", ErrInvalidAuthMethod
	}
}

// ParseAndValidateScopes validates space-delimited OAuth scopes and returns a canonical string.
func ParseAndValidateScopes(raw string, defaultAll bool) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		if defaultAll {
			return OAuthScopeRead + " " + OAuthScopeWrite, nil
		}
		return "", ErrInvalidScope
	}
	var hasRead, hasWrite bool
	for _, tok := range strings.Fields(trimmed) {
		switch tok {
		case OAuthScopeRead:
			hasRead = true
		case OAuthScopeWrite:
			hasWrite = true
		default:
			return "", ErrInvalidScope
		}
	}
	var out []string
	if hasRead {
		out = append(out, OAuthScopeRead)
	}
	if hasWrite {
		out = append(out, OAuthScopeWrite)
	}
	if len(out) == 0 {
		return "", ErrInvalidScope
	}
	return strings.Join(out, " "), nil
}

// SplitScopes splits a canonical space-delimited scope string into a slice.
func SplitScopes(scope string) []string {
	return strings.Fields(strings.TrimSpace(scope))
}

// HasScope reports whether scopeList contains required.
func HasScope(scopeList, required string) bool {
	for _, s := range strings.Fields(scopeList) {
		if s == required {
			return true
		}
	}
	return false
}

// IsScopeSubset reports whether every scope in requested is present in granted.
func IsScopeSubset(requested, granted string) bool {
	grantedSet := make(map[string]struct{})
	for _, s := range strings.Fields(granted) {
		grantedSet[s] = struct{}{}
	}
	reqFields := strings.Fields(requested)
	if len(reqFields) == 0 {
		return false
	}
	for _, s := range reqFields {
		if _, ok := grantedSet[s]; !ok {
			return false
		}
	}
	return true
}

// DecodeRFC6749BasicCredential decodes an HTTP Basic Auth credential component
// according to RFC 6749 §2.3.1 (application/x-www-form-urlencoded decoding).
func DecodeRFC6749BasicCredential(val string) (string, error) {
	return url.QueryUnescape(val)
}

// SignPendingAuth creates a domain-separated signed token for an opaque pending_auth_id.
func (m *SessionManager) SignPendingAuth(pendingID string) (string, error) {
	if !IsValidOpaqueID(pendingID) {
		return "", ErrInvalidPendingAuth
	}
	payload := oauthPendingPayload{
		PendingID: pendingID,
		Exp:       m.now().UTC().Add(OAuthPendingAuthTTL).Unix(),
	}
	return m.signPurposePayload(oauthPendingPurpose, payload)
}

// VerifyPendingAuth validates a signed pending-auth token and returns the pending_auth_id.
func (m *SessionManager) VerifyPendingAuth(token string) (string, error) {
	var payload oauthPendingPayload
	if err := m.verifyPurposePayload(oauthPendingPurpose, token, &payload); err != nil {
		return "", ErrInvalidPendingAuth
	}
	if !IsValidOpaqueID(payload.PendingID) || m.now().UTC().Unix() >= payload.Exp {
		return "", ErrInvalidPendingAuth
	}
	return payload.PendingID, nil
}

// SignConsentCSRF creates a domain-separated HMAC token bound to userID, pendingID, and a random nonce.
func (m *SessionManager) SignConsentCSRF(userID, pendingID, nonce string) (string, error) {
	if strings.TrimSpace(userID) == "" || !IsValidOpaqueID(pendingID) || strings.TrimSpace(nonce) == "" {
		return "", ErrInvalidConsentCSRF
	}
	payload := oauthConsentCSRFPayload{
		UserID:    userID,
		PendingID: pendingID,
		Nonce:     nonce,
		Exp:       m.now().UTC().Add(OAuthPendingAuthTTL).Unix(),
	}
	return m.signPurposePayload(oauthConsentCSRFPurpose, payload)
}

// VerifyConsentCSRF verifies that token is validly signed, unexpired, and bound to expectedUserID and expectedPendingID.
func (m *SessionManager) VerifyConsentCSRF(token, expectedUserID, expectedPendingID string) error {
	var payload oauthConsentCSRFPayload
	if err := m.verifyPurposePayload(oauthConsentCSRFPurpose, token, &payload); err != nil {
		return ErrInvalidConsentCSRF
	}
	if payload.UserID == "" || payload.PendingID == "" || payload.Nonce == "" {
		return ErrInvalidConsentCSRF
	}
	if m.now().UTC().Unix() >= payload.Exp {
		return ErrInvalidConsentCSRF
	}
	if !ConstantTimeEqual(payload.UserID, expectedUserID) || !ConstantTimeEqual(payload.PendingID, expectedPendingID) {
		return ErrInvalidConsentCSRF
	}
	return nil
}

// SetPendingAuthCookie writes the signed HttpOnly pending-auth cookie.
func SetPendingAuthCookie(w http.ResponseWriter, signedToken string, isProd bool) {
	http.SetCookie(w, &http.Cookie{
		Name:     OAuthPendingCookieName,
		Value:    signedToken,
		Path:     "/",
		MaxAge:   int(OAuthPendingAuthTTL.Seconds()),
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   isProd,
	})
}

// ClearPendingAuthCookie clears the pending-auth cookie.
func ClearPendingAuthCookie(w http.ResponseWriter, isProd bool) {
	http.SetCookie(w, &http.Cookie{
		Name:     OAuthPendingCookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   isProd,
	})
}

// SetConsentCSRFCookie writes the double-submit consent CSRF cookie scoped to /oauth/authorize/decision.
func SetConsentCSRFCookie(w http.ResponseWriter, token string, isProd bool) {
	http.SetCookie(w, &http.Cookie{
		Name:     OAuthConsentCSRFCookieName,
		Value:    token,
		Path:     OAuthConsentDecisionPath,
		MaxAge:   int(OAuthPendingAuthTTL.Seconds()),
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   isProd,
	})
}

// ClearConsentCSRFCookie clears the double-submit consent CSRF cookie.
func ClearConsentCSRFCookie(w http.ResponseWriter, isProd bool) {
	http.SetCookie(w, &http.Cookie{
		Name:     OAuthConsentCSRFCookieName,
		Value:    "",
		Path:     OAuthConsentDecisionPath,
		MaxAge:   -1,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   isProd,
	})
}

// ValidateBearerToken looks up an opaque access token by SHA-256 hash and enforces
// non-revoked status, unexpired access_expires_at, non-stub user, and allowedEmails.
func ValidateBearerToken(
	ctx context.Context,
	queries *sqlc.Queries,
	allowedEmails map[string]struct{},
	rawToken string,
	now time.Time,
) (*BearerAuthResult, error) {
	token := strings.TrimSpace(rawToken)
	if token == "" || queries == nil {
		return nil, ErrInvalidBearerToken
	}

	grant, err := queries.GetOAuthTokenByAccessHash(ctx, HashTokenSHA256(token))
	if err != nil {
		return nil, ErrInvalidBearerToken
	}
	if grant.RevokedAt.Valid && strings.TrimSpace(grant.RevokedAt.String) != "" {
		return nil, ErrInvalidBearerToken
	}
	exp, err := time.Parse(time.RFC3339Nano, grant.AccessExpiresAt)
	if err != nil {
		exp, err = time.Parse(time.RFC3339, grant.AccessExpiresAt)
		if err != nil {
			return nil, ErrInvalidBearerToken
		}
	}
	if !exp.After(now.UTC()) {
		return nil, ErrInvalidBearerToken
	}

	user, err := queries.GetUserByID(ctx, grant.UserID)
	if err != nil || user.IsStub == 1 {
		return nil, ErrInvalidBearerToken
	}
	if len(allowedEmails) > 0 {
		if _, ok := allowedEmails[strings.ToLower(strings.TrimSpace(user.Email))]; !ok {
			return nil, ErrInvalidBearerToken
		}
	}

	return &BearerAuthResult{
		GrantID:    grant.ID,
		ClientID:   grant.ClientID,
		User:       user,
		Scopes:     SplitScopes(grant.Scope),
		LastUsedAt: grant.LastUsedAt,
	}, nil
}
