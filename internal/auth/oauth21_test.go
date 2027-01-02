package auth

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
)

func TestPKCES256AndOpaqueTokens(t *testing.T) {
	verifier, err := GenerateOpaqueToken() // 43 chars base64url
	if err != nil {
		t.Fatalf("GenerateOpaqueToken: %v", err)
	}
	if !IsValidCodeVerifier(verifier) {
		t.Fatalf("expected generated 43-char verifier to be valid, got %q", verifier)
	}
	challenge := ComputePKCES256Challenge(verifier)
	if !IsValidCodeChallenge(challenge) {
		t.Fatalf("expected S256 challenge to be valid, got %q", challenge)
	}
	if !VerifyPKCES256(verifier, challenge) {
		t.Fatal("expected matching verifier/challenge to succeed")
	}
	if VerifyPKCES256(strings.Repeat("a", 43), challenge) {
		t.Fatal("expected wrong verifier to fail")
	}
	if VerifyPKCES256("too-short", challenge) {
		t.Fatal("expected too-short verifier to fail")
	}
	if IsValidCodeVerifier(strings.Repeat("a", 129)) {
		t.Fatal("expected 129-char verifier to fail RFC 7636 max length")
	}
	if IsValidCodeVerifier(strings.Repeat("a", 42) + "!") {
		t.Fatal("expected illegal character in verifier to fail")
	}
	if HashTokenSHA256("abc") != "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad" {
		t.Fatalf("unexpected SHA-256 hash: %s", HashTokenSHA256("abc"))
	}
}

func TestValidateRedirectURI(t *testing.T) {
	cases := []struct {
		name    string
		uri     string
		isProd  bool
		wantErr bool
	}{
		{"prod google /r/", "https://oauth-redirect.googleusercontent.com/r/splitledger", true, false},
		{"prod google /a/", "https://oauth-redirect.googleusercontent.com/a/splitledger", true, false},
		{"prod google sandbox /r/", "https://oauth-redirect-sandbox.googleusercontent.com/r/app1", true, false},
		{"prod google sandbox /a/", "https://oauth-redirect-sandbox.googleusercontent.com/a/app1", true, false},
		{"prod google test /r/", "https://oauth-redirect-test.googleusercontent.com/r/app2", true, false},
		{"prod google test /a/", "https://oauth-redirect-test.googleusercontent.com/a/app2", true, false},
		{"prod google explicit 443", "https://oauth-redirect.googleusercontent.com:443/r/app", true, false},
		{"prod antigravity local callback", "https://antigravity.google/oauth-callback", true, false},
		{"prod antigravity remote callback", "https://antigravity.google.com/oauth/callback", true, false},
		{"dev antigravity local callback", "https://antigravity.google/oauth-callback", false, false},
		{"dev antigravity remote callback", "https://antigravity.google.com/oauth/callback", false, false},
		{"prod antigravity trailing slash rejected", "https://antigravity.google/oauth-callback/", true, true},
		{"prod antigravity subpath rejected", "https://antigravity.google/oauth-callback/extra", true, true},
		{"prod antigravity wrong path rejected", "https://antigravity.google/other", true, true},
		{"prod antigravity swapped remote path rejected", "https://antigravity.google/oauth/callback", true, true},
		{"prod antigravity swapped local path rejected", "https://antigravity.google.com/oauth-callback", true, true},
		{"prod antigravity explicit 443 rejected", "https://antigravity.google:443/oauth-callback", true, true},
		{"prod antigravity non-default port rejected", "https://antigravity.google:8443/oauth-callback", true, true},
		{"prod antigravity http rejected", "http://antigravity.google/oauth-callback", true, true},
		{"prod antigravity query rejected", "https://antigravity.google/oauth-callback?foo=bar", true, true},
		{"prod antigravity fragment rejected", "https://antigravity.google/oauth-callback#frag", true, true},
		{"prod antigravity userinfo rejected", "https://user@antigravity.google/oauth-callback", true, true},
		{"prod antigravity lookalike host rejected", "https://antigravity.google.evil.com/oauth-callback", true, true},
		{"prod antigravity encoded path rejected", "https://antigravity.google/oauth%2dcallback", true, true},
		{"prod google non-default port", "https://oauth-redirect.googleusercontent.com:8443/r/app", true, true},
		{"prod google http rejected", "http://oauth-redirect.googleusercontent.com/r/app", true, true},
		{"prod google empty suffix", "https://oauth-redirect.googleusercontent.com/r/", true, true},
		{"prod google wrong prefix", "https://oauth-redirect.googleusercontent.com/x/app", true, true},
		{"prod evil host", "https://evil.example.com/callback", true, true},
		{"prod query string", "https://oauth-redirect.googleusercontent.com/r/app?foo=bar", true, true},
		{"prod fragment", "https://oauth-redirect.googleusercontent.com/r/app#frag", true, true},
		{"prod userinfo", "https://user@oauth-redirect.googleusercontent.com/r/app", true, true},
		{"prod backslash", `https://oauth-redirect.googleusercontent.com/r/app\evil`, true, true},
		{"prod dotdot", "https://oauth-redirect.googleusercontent.com/r/../a/app", true, true},
		{"prod encoded dot", "https://oauth-redirect.googleusercontent.com/r/%2e%2e/app", true, true},
		{"prod encoded slash", "https://oauth-redirect.googleusercontent.com/r/a%2fb", true, true},
		{"prod encoded slash uppercase", "https://oauth-redirect.googleusercontent.com/r/a%2Fb", true, true},
		{"prod wildcard", "https://oauth-redirect.googleusercontent.com/r/*", true, true},
		{"prod localhost rejected", "http://localhost:6274/oauth/callback", true, true},
		{"prod 127.0.0.1 rejected", "http://127.0.0.1:6274/oauth/callback", true, true},
		{"dev localhost allowed", "http://localhost:6274/oauth/callback", false, false},
		{"dev 127.0.0.1 allowed", "http://127.0.0.1:6274/oauth/callback", false, false},
		{"dev localhost lookalike rejected", "http://localhost.evil.com:6274/oauth/callback", false, true},
		{"dev 127.0.0.1 lookalike rejected", "http://127.0.0.1.evil.com:6274/oauth/callback", false, true},
		{"dev localhost missing port rejected", "http://localhost/oauth/callback", false, true},
		{"dev localhost query rejected", "http://localhost:6274/oauth/callback?x=1", false, true},
		{"dev localhost userinfo rejected", "http://localhost@evil.com:6274/cb", false, true},
		{"dev localhost traversal rejected", "http://localhost:6274/oauth/../cb", false, true},
		{"dev localhost double slash rejected", "http://localhost:6274//cb", false, true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateRedirectURI(tc.uri, tc.isProd)
			if tc.wantErr && err == nil {
				t.Fatalf("ValidateRedirectURI(%q, prod=%t) = nil, want error", tc.uri, tc.isProd)
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("ValidateRedirectURI(%q, prod=%t) unexpected error: %v", tc.uri, tc.isProd, err)
			}
		})
	}
}

func TestValidateResourceScopesAuthMethodAndBasicDecode(t *testing.T) {
	if !ValidateResourceURI("", "https://ledger.example.com") {
		t.Fatal("empty resource should be valid")
	}
	if !ValidateResourceURI("https://ledger.example.com/mcp", "https://ledger.example.com/") {
		t.Fatal("exact matching resource should be valid")
	}
	if ValidateResourceURI("https://other.example.com/mcp", "https://ledger.example.com") {
		t.Fatal("mismatched resource should be rejected")
	}

	if m, err := ValidateTokenEndpointAuthMethod(""); err != nil || m != OAuthAuthMethodBasic {
		t.Fatalf("default auth method = (%q, %v), want (%q, nil)", m, err, OAuthAuthMethodBasic)
	}
	if _, err := ValidateTokenEndpointAuthMethod("private_key_jwt"); err == nil {
		t.Fatal("expected unsupported auth method error")
	}

	if s, err := ParseAndValidateScopes("", true); err != nil || s != "ledger:read ledger:write" {
		t.Fatalf("default scopes = (%q, %v)", s, err)
	}
	if s, err := ParseAndValidateScopes("ledger:write ledger:read ledger:write", false); err != nil || s != "ledger:read ledger:write" {
		t.Fatalf("canonical scopes = (%q, %v)", s, err)
	}
	if _, err := ParseAndValidateScopes("ledger:admin", false); err == nil {
		t.Fatal("expected unknown scope error")
	}
	if !IsScopeSubset("ledger:read", "ledger:read ledger:write") {
		t.Fatal("expected downscoped subset to succeed")
	}
	if IsScopeSubset("ledger:read ledger:write", "ledger:read") {
		t.Fatal("expected scope escalation to fail")
	}

	decoded, err := DecodeRFC6749BasicCredential("client+id%3A1%2F2")
	if err != nil || decoded != "client id:1/2" {
		t.Fatalf("DecodeRFC6749BasicCredential = (%q, %v), want %q", decoded, err, "client id:1/2")
	}
}

func TestPendingAuthAndConsentCSRFDomainSeparation(t *testing.T) {
	sm, err := NewSessionManager([]byte("0123456789abcdef0123456789abcdef"), true)
	if err != nil {
		t.Fatalf("NewSessionManager: %v", err)
	}

	pid, _ := GenerateOpaqueToken()
	nonce, _ := GenerateOpaqueToken()

	sessionTok, _ := sm.Sign("user-1")
	pendingTok, err := sm.SignPendingAuth(pid)
	if err != nil {
		t.Fatalf("SignPendingAuth: %v", err)
	}
	csrfTok, err := sm.SignConsentCSRF("user-1", pid, nonce)
	if err != nil {
		t.Fatalf("SignConsentCSRF: %v", err)
	}

	if got, err := sm.VerifyPendingAuth(pendingTok); err != nil || got != pid {
		t.Fatalf("VerifyPendingAuth = (%q, %v), want %q", got, err, pid)
	}
	if err := sm.VerifyConsentCSRF(csrfTok, "user-1", pid); err != nil {
		t.Fatalf("VerifyConsentCSRF unexpected error: %v", err)
	}

	// Cross-purpose confusion must fail.
	if _, err := sm.Verify(pendingTok); err == nil {
		t.Fatal("session Verify accepted pending token")
	}
	if _, err := sm.VerifyPendingAuth(sessionTok); err == nil {
		t.Fatal("VerifyPendingAuth accepted session token")
	}
	if _, err := sm.VerifyPendingAuth(csrfTok); err == nil {
		t.Fatal("VerifyPendingAuth accepted consent CSRF token")
	}
	if err := sm.VerifyConsentCSRF(pendingTok, "user-1", pid); err == nil {
		t.Fatal("VerifyConsentCSRF accepted pending token")
	}

	// Wrong user or pending ID must fail.
	if err := sm.VerifyConsentCSRF(csrfTok, "user-2", pid); err == nil {
		t.Fatal("VerifyConsentCSRF accepted mismatched user")
	}
	otherPID, _ := GenerateOpaqueToken()
	if err := sm.VerifyConsentCSRF(csrfTok, "user-1", otherPID); err == nil {
		t.Fatal("VerifyConsentCSRF accepted mismatched pending ID")
	}

	// Expiry check.
	base := time.Date(2026, 12, 26, 0, 0, 0, 0, time.UTC)
	sm.now = func() time.Time { return base }
	expPending, _ := sm.SignPendingAuth(pid)
	expCSRF, _ := sm.SignConsentCSRF("user-1", pid, nonce)
	sm.now = func() time.Time { return base.Add(OAuthPendingAuthTTL + time.Second) }
	if _, err := sm.VerifyPendingAuth(expPending); err == nil {
		t.Fatal("expected expired pending token to fail")
	}
	if err := sm.VerifyConsentCSRF(expCSRF, "user-1", pid); err == nil {
		t.Fatal("expected expired consent CSRF token to fail")
	}
}

func TestValidateBearerToken(t *testing.T) {
	ctx := context.Background()
	sqlDB, err := db.Open(ctx, ":memory:")
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer func() { _ = sqlDB.Close() }()
	q := sqlc.New(sqlDB)

	now := time.Now().UTC()
	nowStr := now.Format(db.FixedWidthRFC3339Layout)

	_, err = q.CreateUser(ctx, sqlc.CreateUserParams{ID: "u_alex", Email: "alex@example.com", Name: "Alex", CreatedAt: nowStr})
	if err != nil {
		t.Fatalf("create alex: %v", err)
	}
	_, err = q.CreateStubUser(ctx, sqlc.CreateStubUserParams{ID: "u_stub", Email: "stub@example.com", Name: "Stub", CreatedAt: nowStr})
	if err != nil {
		t.Fatalf("create stub: %v", err)
	}
	_, err = q.CreateOAuthClient(ctx, sqlc.CreateOAuthClientParams{
		ID: "c1", ClientName: "Gemini", RedirectUrisJson: `["https://oauth-redirect.googleusercontent.com/r/app"]`,
		GrantTypesJson: `["authorization_code","refresh_token"]`, Scope: "",
		TokenEndpointAuthMethod: OAuthAuthMethodNone, CreatedAt: nowStr,
	})
	if err != nil {
		t.Fatalf("create client: %v", err)
	}

	rawAccess, _ := GenerateOpaqueToken()
	rawRefresh, _ := GenerateOpaqueToken()
	_, err = q.CreateOAuthToken(ctx, sqlc.CreateOAuthTokenParams{
		ID: "g1", ClientID: "c1", UserID: "u_alex", Scope: "ledger:read ledger:write",
		AccessTokenHash:  HashTokenSHA256(rawAccess),
		RefreshTokenHash: sql.NullString{String: HashTokenSHA256(rawRefresh), Valid: true},
		AccessExpiresAt:  now.Add(time.Hour).Format(db.FixedWidthRFC3339Layout),
		RefreshExpiresAt: now.Add(90 * 24 * time.Hour).Format(db.FixedWidthRFC3339Layout),
		CreatedAt:        nowStr,
	})
	if err != nil {
		t.Fatalf("create token: %v", err)
	}

	allowed := map[string]struct{}{"alex@example.com": {}}
	res, err := ValidateBearerToken(ctx, q, allowed, rawAccess, now)
	if err != nil {
		t.Fatalf("ValidateBearerToken unexpected error: %v", err)
	}
	if res.GrantID != "g1" || res.User.ID != "u_alex" || len(res.Scopes) != 2 {
		t.Fatalf("unexpected bearer auth result: %+v", res)
	}

	// Removed from ALLOWED_EMAILS -> rejected immediately.
	if _, err := ValidateBearerToken(ctx, q, map[string]struct{}{"sam@example.com": {}}, rawAccess, now); err == nil {
		t.Fatal("expected disallowed email to fail")
	}
	// Expired -> rejected.
	if _, err := ValidateBearerToken(ctx, q, allowed, rawAccess, now.Add(2*time.Hour)); err == nil {
		t.Fatal("expected expired access token to fail")
	}
	// Revoked -> rejected.
	if _, err := q.RevokeOAuthTokenByIDAndUser(ctx, sqlc.RevokeOAuthTokenByIDAndUserParams{
		RevokedAt: sql.NullString{String: nowStr, Valid: true}, ID: "g1", UserID: "u_alex",
	}); err != nil {
		t.Fatalf("revoke: %v", err)
	}
	if _, err := ValidateBearerToken(ctx, q, allowed, rawAccess, now); err == nil {
		t.Fatal("expected revoked access token to fail")
	}
	// Stub user -> rejected.
	stubAccess, _ := GenerateOpaqueToken()
	stubRefresh, _ := GenerateOpaqueToken()
	_, err = q.CreateOAuthToken(ctx, sqlc.CreateOAuthTokenParams{
		ID: "g_stub", ClientID: "c1", UserID: "u_stub", Scope: "ledger:read",
		AccessTokenHash:  HashTokenSHA256(stubAccess),
		RefreshTokenHash: sql.NullString{String: HashTokenSHA256(stubRefresh), Valid: true},
		AccessExpiresAt:  now.Add(time.Hour).Format(db.FixedWidthRFC3339Layout),
		RefreshExpiresAt: now.Add(90 * 24 * time.Hour).Format(db.FixedWidthRFC3339Layout),
		CreatedAt:        nowStr,
	})
	if err != nil {
		t.Fatalf("create stub token: %v", err)
	}
	if _, err := ValidateBearerToken(ctx, q, nil, stubAccess, now); err == nil {
		t.Fatal("expected stub user bearer token to fail")
	}
}
