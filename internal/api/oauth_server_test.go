package api

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/nathanperkins/splitledger/internal/auth"
	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
)

type oauthTestHarness struct {
	router   *chi.Mux
	srvDB    *sql.DB
	queries  *sqlc.Queries
	sessions *auth.SessionManager
	alex     sqlc.User
	sam      sqlc.User
}

func newOAuthTestHarness(t *testing.T, env string, mcpEnabled bool, publicURL string, allowedEmails []string, oauthCfg auth.OAuthConfig) *oauthTestHarness {
	t.Helper()
	ctx := context.Background()
	sqlDB := openTestDB(t)

	queries := sqlc.New(sqlDB)
	now := db.NowRFC3339()
	alex, err := queries.CreateUser(ctx, sqlc.CreateUserParams{
		ID: "u_alex", Email: "alex@example.com", Name: "Alex", CreatedAt: now,
	})
	if err != nil {
		t.Fatalf("seed alex: %v", err)
	}
	sam, err := queries.CreateUser(ctx, sqlc.CreateUserParams{
		ID: "u_sam", Email: "sam@example.com", Name: "Sam", CreatedAt: now,
	})
	if err != nil {
		t.Fatalf("seed sam: %v", err)
	}

	sessions, err := auth.NewSessionManager([]byte("0123456789abcdef0123456789abcdef"), env == "production")
	if err != nil {
		t.Fatalf("new session manager: %v", err)
	}

	r, _ := NewRouter(Deps{
		DB:            sqlDB,
		Queries:       queries,
		Sessions:      sessions,
		OAuth:         oauthCfg,
		AllowedEmails: allowedEmails,
		Env:           env,
		MCPEnabled:    mcpEnabled,
		PublicURL:     publicURL,
	})
	return &oauthTestHarness{
		router:   r,
		srvDB:    sqlDB,
		queries:  queries,
		sessions: sessions,
		alex:     alex,
		sam:      sam,
	}
}

func (h *oauthTestHarness) sessionCookie(t *testing.T, userID string) *http.Cookie {
	t.Helper()
	tok, err := h.sessions.Sign(userID)
	if err != nil {
		t.Fatalf("sign session: %v", err)
	}
	return h.sessions.BuildCookie(tok)
}

func (h *oauthTestHarness) registerClient(t *testing.T, payload map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	raw, _ := json.Marshal(payload)
	req := httptest.NewRequest(http.MethodPost, "/oauth/register", bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.router.ServeHTTP(rec, req)
	return rec
}

var (
	hiddenPendingRe = regexp.MustCompile(`name="pending_auth_id"\s+value="([^"]+)"`)
	hiddenCSRFRe    = regexp.MustCompile(`name="csrf_token"\s+value="([^"]+)"`)
	metaRefreshRe   = regexp.MustCompile(`<meta\s+http-equiv="refresh"\s+content="0;url=([^"]+)"`)
	continueHrefRe  = regexp.MustCompile(`<a\s+class="btn-continue"\s+href="([^"]+)"`)
)

func extractConsentForm(t *testing.T, body string, cookies []*http.Cookie) (pendingID, csrfToken string, csrfCookie *http.Cookie) {
	t.Helper()
	pm := hiddenPendingRe.FindStringSubmatch(body)
	cm := hiddenCSRFRe.FindStringSubmatch(body)
	if len(pm) != 2 || len(cm) != 2 {
		t.Fatalf("failed to extract hidden form fields from consent page:\n%s", body)
	}
	for _, c := range cookies {
		if c.Name == auth.OAuthConsentCSRFCookieName {
			csrfCookie = c
			break
		}
	}
	if csrfCookie == nil {
		t.Fatal("missing consent CSRF cookie on GET /oauth/authorize")
	}
	return pm[1], cm[1], csrfCookie
}

func extractOAuthRedirectURL(t *testing.T, rec *httptest.ResponseRecorder) *url.URL {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("oauth decision redirect page: got %d, want 200 body=%s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("Cache-Control") != "no-store" || rec.Header().Get("Referrer-Policy") != "no-referrer" || rec.Header().Get("X-Frame-Options") != "DENY" {
		t.Fatalf("unexpected redirect page security headers: CC=%q RP=%q XFO=%q",
			rec.Header().Get("Cache-Control"), rec.Header().Get("Referrer-Policy"), rec.Header().Get("X-Frame-Options"))
	}
	body := rec.Body.String()
	mm := metaRefreshRe.FindStringSubmatch(body)
	am := continueHrefRe.FindStringSubmatch(body)
	if len(mm) != 2 || len(am) != 2 {
		t.Fatalf("missing meta-refresh or continue link in redirect page:\n%s", body)
	}
	if mm[1] != am[1] {
		t.Fatalf("meta-refresh URL %q != continue link URL %q", mm[1], am[1])
	}
	u, err := url.Parse(html.UnescapeString(mm[1]))
	if err != nil {
		t.Fatalf("parse redirect URL %q: %v", mm[1], err)
	}
	return u
}

func TestOAuthDisabledReturns404(t *testing.T) {
	h := newOAuthTestHarness(t, "production", false, "https://ledger.example.com", nil, auth.OAuthConfig{})
	for _, tc := range []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/.well-known/oauth-protected-resource"},
		{http.MethodGet, "/.well-known/oauth-protected-resource/mcp"},
		{http.MethodGet, "/.well-known/oauth-authorization-server"},
		{http.MethodPost, "/oauth/register"},
		{http.MethodGet, "/oauth/authorize"},
		{http.MethodPost, "/oauth/authorize/decision"},
		{http.MethodPost, "/oauth/token"},
		{http.MethodPost, "/oauth/revoke"},
		{http.MethodGet, "/api/auth/oauth-apps"},
		{http.MethodDelete, "/api/auth/oauth-apps/g1"},
		{http.MethodPost, "/mcp"},
	} {
		req := httptest.NewRequest(tc.method, tc.path, nil)
		rec := httptest.NewRecorder()
		h.router.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("%s %s with MCP_ENABLED=false: got %d, want 404", tc.method, tc.path, rec.Code)
		}
	}
}

func TestOAuthDiscoveryMetadata(t *testing.T) {
	h := newOAuthTestHarness(t, "production", true, "https://ledger.example.com/", nil, auth.OAuthConfig{})

	for _, path := range []string{"/.well-known/oauth-protected-resource", "/.well-known/oauth-protected-resource/mcp"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		h.router.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s: got %d, want 200", path, rec.Code)
		}
		if cc := rec.Header().Get("Cache-Control"); cc != "public, max-age=300" {
			t.Fatalf("GET %s Cache-Control = %q, want public, max-age=300", path, cc)
		}
		var meta map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &meta); err != nil {
			t.Fatalf("decode %s: %v", path, err)
		}
		if meta["resource"] != "https://ledger.example.com/mcp" {
			t.Fatalf("unexpected resource: %v", meta["resource"])
		}
		servers, _ := meta["authorization_servers"].([]any)
		if len(servers) != 1 || servers[0] != "https://ledger.example.com" {
			t.Fatalf("unexpected authorization_servers: %v", meta["authorization_servers"])
		}
	}

	// Unknown subpath returns 404.
	req404 := httptest.NewRequest(http.MethodGet, "/.well-known/oauth-protected-resource/other", nil)
	rec404 := httptest.NewRecorder()
	h.router.ServeHTTP(rec404, req404)
	if rec404.Code != http.StatusNotFound {
		t.Fatalf("unknown protected resource subpath: got %d, want 404", rec404.Code)
	}

	// Authorization server metadata.
	asReq := httptest.NewRequest(http.MethodGet, "/.well-known/oauth-authorization-server", nil)
	asRec := httptest.NewRecorder()
	h.router.ServeHTTP(asRec, asReq)
	if asRec.Code != http.StatusOK {
		t.Fatalf("GET authorization-server metadata: got %d, want 200", asRec.Code)
	}
	if cc := asRec.Header().Get("Cache-Control"); cc != "public, max-age=300" {
		t.Fatalf("authorization-server Cache-Control = %q", cc)
	}
	var asMeta map[string]any
	if err := json.Unmarshal(asRec.Body.Bytes(), &asMeta); err != nil {
		t.Fatalf("decode as metadata: %v", err)
	}
	if asMeta["issuer"] != "https://ledger.example.com" ||
		asMeta["registration_endpoint"] != "https://ledger.example.com/oauth/register" ||
		asMeta["authorization_endpoint"] != "https://ledger.example.com/oauth/authorize" ||
		asMeta["token_endpoint"] != "https://ledger.example.com/oauth/token" ||
		asMeta["revocation_endpoint"] != "https://ledger.example.com/oauth/revoke" ||
		asMeta["authorization_response_iss_parameter_supported"] != true {
		t.Fatalf("unexpected AS metadata: %+v", asMeta)
	}
}

func TestOAuthDCRValidationAndDefaultAuthMethod(t *testing.T) {
	h := newOAuthTestHarness(t, "production", true, "https://ledger.example.com", nil, auth.OAuthConfig{})

	// Omitted token_endpoint_auth_method defaults to client_secret_basic and caps client_name to 120 chars.
	longName := strings.Repeat("A", 160)
	rec := h.registerClient(t, map[string]any{
		"client_name":   longName,
		"redirect_uris": []string{"https://oauth-redirect.googleusercontent.com/r/splitledger"},
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("DCR valid google URI: got %d body=%s", rec.Code, rec.Body.String())
	}
	var reg oauthRegisterResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &reg); err != nil {
		t.Fatalf("decode DCR response: %v", err)
	}
	if reg.TokenEndpointAuthMethod != auth.OAuthAuthMethodBasic || reg.ClientSecret == "" {
		t.Fatalf("expected default client_secret_basic with generated secret, got %+v", reg)
	}
	if len([]rune(reg.ClientName)) != 120 {
		t.Fatalf("expected client_name capped to 120 runes, got %d", len([]rune(reg.ClientName)))
	}
	// Only SHA-256 hash stored in DB.
	stored, err := h.queries.GetOAuthClient(context.Background(), reg.ClientID)
	if err != nil {
		t.Fatalf("GetOAuthClient: %v", err)
	}
	if stored.ClientSecretHash.String == reg.ClientSecret || stored.ClientSecretHash.String != auth.HashTokenSHA256(reg.ClientSecret) {
		t.Fatal("expected SHA-256 hash of client_secret in DB")
	}

	// Reject unsupported auth method.
	badMethod := h.registerClient(t, map[string]any{
		"redirect_uris":              []string{"https://oauth-redirect.googleusercontent.com/r/splitledger"},
		"token_endpoint_auth_method": "client_secret_jwt",
	})
	if badMethod.Code != http.StatusBadRequest || !strings.Contains(badMethod.Body.String(), "invalid_client_metadata") {
		t.Fatalf("unsupported auth method: got %d body=%s", badMethod.Code, badMethod.Body.String())
	}

	// Reject disallowed URIs in production.
	for _, badURI := range []string{
		"https://evil.example.com/callback",
		"https://oauth-redirect.googleusercontent.com/r/splitledger?foo=bar",
		"https://oauth-redirect.googleusercontent.com/r/../a/splitledger",
		"https://oauth-redirect.googleusercontent.com/r/%2e%2e/splitledger",
		"https://oauth-redirect.googleusercontent.com/r/foo%2fbar",
		"http://localhost:6274/oauth/callback",
		"http://localhost.evil.com:6274/oauth/callback",
	} {
		r := h.registerClient(t, map[string]any{"redirect_uris": []string{badURI}})
		if r.Code != http.StatusBadRequest || !strings.Contains(r.Body.String(), "invalid_redirect_uri") {
			t.Fatalf("expected invalid_redirect_uri for %q, got %d body=%s", badURI, r.Code, r.Body.String())
		}
	}
}

func TestOAuthInvalidAuthorizeRendersLocal400NoRedirect(t *testing.T) {
	h := newOAuthTestHarness(t, "production", true, "https://ledger.example.com", nil, auth.OAuthConfig{})
	verifier, _ := auth.GenerateOpaqueToken()
	challenge := auth.ComputePKCES256Challenge(verifier)

	// Unknown client_id.
	req := httptest.NewRequest(http.MethodGet, "/oauth/authorize?client_id=unknown&redirect_uri=https://evil.example.com/cb&response_type=code&code_challenge="+challenge+"&code_challenge_method=S256", nil)
	rec := httptest.NewRecorder()
	h.router.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest || rec.Header().Get("Location") != "" {
		t.Fatalf("unknown client_id: got %d Location=%q", rec.Code, rec.Header().Get("Location"))
	}

	// Register valid client.
	regRec := h.registerClient(t, map[string]any{
		"client_name":                "Gemini",
		"redirect_uris":              []string{"https://oauth-redirect.googleusercontent.com/r/splitledger"},
		"token_endpoint_auth_method": "none",
	})
	var reg oauthRegisterResponse
	_ = json.Unmarshal(regRec.Body.Bytes(), &reg)

	cases := []struct {
		name  string
		query url.Values
	}{
		{"unregistered redirect_uri", url.Values{
			"client_id": {reg.ClientID}, "redirect_uri": {"https://oauth-redirect.googleusercontent.com/r/other"},
			"response_type": {"code"}, "code_challenge": {challenge}, "code_challenge_method": {"S256"},
		}},
		{"plain PKCE method", url.Values{
			"client_id": {reg.ClientID}, "redirect_uri": {reg.RedirectURIs[0]},
			"response_type": {"code"}, "code_challenge": {challenge}, "code_challenge_method": {"plain"},
		}},
		{"invalid resource", url.Values{
			"client_id": {reg.ClientID}, "redirect_uri": {reg.RedirectURIs[0]},
			"response_type": {"code"}, "code_challenge": {challenge}, "code_challenge_method": {"S256"},
			"resource": {"https://other.example.com/mcp"},
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "/oauth/authorize?"+tc.query.Encode(), nil)
			w := httptest.NewRecorder()
			h.router.ServeHTTP(w, r)
			if w.Code != http.StatusBadRequest || w.Header().Get("Location") != "" {
				t.Fatalf("%s: got %d Location=%q", tc.name, w.Code, w.Header().Get("Location"))
			}
		})
	}
}

func TestOAuthUnauthenticatedPendingGoogleLoginAndConsentCSRF(t *testing.T) {
	oauthCfg := auth.OAuthConfig{
		ExchangeAndVerify: func(_ context.Context, _ string) (auth.GoogleIdentity, error) {
			return auth.GoogleIdentity{
				Sub:           "g_alex",
				Email:         "alex@example.com",
				Name:          "Alex",
				EmailVerified: true,
			}, nil
		},
	}
	h := newOAuthTestHarness(t, "production", true, "https://ledger.example.com", []string{"alex@example.com", "sam@example.com"}, oauthCfg)

	regRec := h.registerClient(t, map[string]any{
		"client_name":                `<script>alert(1)</script>`,
		"redirect_uris":              []string{"https://oauth-redirect.googleusercontent.com/r/splitledger"},
		"token_endpoint_auth_method": "none",
	})
	var reg oauthRegisterResponse
	_ = json.Unmarshal(regRec.Body.Bytes(), &reg)

	verifier, _ := auth.GenerateOpaqueToken()
	challenge := auth.ComputePKCES256Challenge(verifier)

	// Unauthenticated GET /oauth/authorize -> stores pending auth, sets signed cookie, redirects to /api/auth/google/login (NO return_to).
	authReq := httptest.NewRequest(http.MethodGet, "/oauth/authorize?"+url.Values{
		"client_id":             {reg.ClientID},
		"redirect_uri":          {reg.RedirectURIs[0]},
		"response_type":         {"code"},
		"code_challenge":        {challenge},
		"code_challenge_method": {"S256"},
		"state":                 {"st-123"},
		"resource":              {"https://ledger.example.com/mcp"},
	}.Encode(), nil)
	authRec := httptest.NewRecorder()
	h.router.ServeHTTP(authRec, authReq)
	if authRec.Code != http.StatusFound {
		t.Fatalf("unauth authorize: got %d, want 302", authRec.Code)
	}
	loc := authRec.Header().Get("Location")
	if loc != "/api/auth/google/login" || strings.Contains(loc, "return_to") {
		t.Fatalf("unexpected login redirect Location=%q", loc)
	}
	var pendingCookie *http.Cookie
	for _, c := range authRec.Result().Cookies() {
		if c.Name == auth.OAuthPendingCookieName {
			pendingCookie = c
			break
		}
	}
	if pendingCookie == nil || !pendingCookie.HttpOnly || !pendingCookie.Secure {
		t.Fatalf("expected HttpOnly Secure pending cookie, got %+v", pendingCookie)
	}

	// Simulate Google login start + callback with pending cookie present.
	loginReq := httptest.NewRequest(http.MethodGet, "/api/auth/google/login", nil)
	loginRec := httptest.NewRecorder()
	h.router.ServeHTTP(loginRec, loginReq)
	var stateCookie *http.Cookie
	for _, c := range loginRec.Result().Cookies() {
		if c.Name == auth.OAuthStateCookieName {
			stateCookie = c
			break
		}
	}
	if stateCookie == nil {
		t.Fatal("missing Google OAuth state cookie")
	}

	cbReq := httptest.NewRequest(http.MethodGet, "/api/auth/google/callback?code=g_code&state="+url.QueryEscape(stateCookie.Value), nil)
	cbReq.AddCookie(stateCookie)
	cbReq.AddCookie(pendingCookie)
	cbRec := httptest.NewRecorder()
	h.router.ServeHTTP(cbRec, cbReq)
	if cbRec.Code != http.StatusFound {
		t.Fatalf("google callback: got %d body=%s", cbRec.Code, cbRec.Body.String())
	}
	resumeLoc := cbRec.Header().Get("Location")
	if !strings.HasPrefix(resumeLoc, "/oauth/authorize?pending=") {
		t.Fatalf("expected callback redirect to /oauth/authorize?pending=..., got %q", resumeLoc)
	}
	var (
		sessionCookie        *http.Cookie
		clearedPendingCookie *http.Cookie
	)
	for _, c := range cbRec.Result().Cookies() {
		switch c.Name {
		case auth.SessionCookieName:
			sessionCookie = c
		case auth.OAuthPendingCookieName:
			clearedPendingCookie = c
		}
	}
	if sessionCookie == nil {
		t.Fatal("expected session cookie after Google callback")
	}
	if clearedPendingCookie == nil || clearedPendingCookie.MaxAge >= 0 {
		t.Fatalf("expected pending cookie to be cleared, got %+v", clearedPendingCookie)
	}

	// Resume consent page -> verify XSS escaping, SplitLedger branding, CSP form-action, X-Frame-Options, Cache-Control.
	consentReq := httptest.NewRequest(http.MethodGet, resumeLoc, nil)
	consentReq.AddCookie(sessionCookie)
	consentRec := httptest.NewRecorder()
	h.router.ServeHTTP(consentRec, consentReq)
	if consentRec.Code != http.StatusOK {
		t.Fatalf("resume consent: got %d body=%s", consentRec.Code, consentRec.Body.String())
	}
	body := consentRec.Body.String()
	if strings.Contains(body, "<script>alert(1)</script>") || !strings.Contains(body, "&lt;script&gt;alert(1)&lt;/script&gt;") {
		t.Fatalf("client_name was not HTML-escaped in consent page:\n%s", body)
	}
	if !strings.Contains(body, "SplitLedger") || !strings.Contains(body, "#155e4d") || !strings.Contains(body, "alex@example.com") {
		t.Fatalf("consent page missing SplitLedger branding/icon/email")
	}
	if consentRec.Header().Get("X-Frame-Options") != "DENY" || consentRec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("unexpected consent security headers: XFO=%q CC=%q", consentRec.Header().Get("X-Frame-Options"), consentRec.Header().Get("Cache-Control"))
	}
	csp := consentRec.Header().Get("Content-Security-Policy")
	if !strings.Contains(csp, "form-action 'self'") || strings.Contains(csp, "oauth-redirect.googleusercontent.com") {
		t.Fatalf("expected tightened CSP form-action 'self', got: %q", csp)
	}
	if rp := consentRec.Header().Get("Referrer-Policy"); rp != "same-origin" {
		t.Fatalf("expected Referrer-Policy: same-origin on consent page, got %q", rp)
	}

	pendingID, csrfToken, csrfCookie := extractConsentForm(t, body, consentRec.Result().Cookies())

	// Invalid CSRF token -> 403.
	badForm := url.Values{"pending_auth_id": {pendingID}, "csrf_token": {"wrong"}, "decision": {"allow"}}
	badReq := httptest.NewRequest(http.MethodPost, "/oauth/authorize/decision", strings.NewReader(badForm.Encode()))
	badReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	badReq.AddCookie(sessionCookie)
	badReq.AddCookie(csrfCookie)
	badRec := httptest.NewRecorder()
	h.router.ServeHTTP(badRec, badReq)
	if badRec.Code != http.StatusForbidden {
		t.Fatalf("invalid consent CSRF: got %d, want 403", badRec.Code)
	}

	// Cross-origin POST /api/* -> 403.
	xOrigAPIReq := httptest.NewRequest(http.MethodPost, "https://ledger.example.com/api/auth/logout", nil)
	xOrigAPIReq.Host = "ledger.example.com"
	xOrigAPIReq.Header.Set("Origin", "https://evil.example.com")
	xOrigAPIRec := httptest.NewRecorder()
	h.router.ServeHTTP(xOrigAPIRec, xOrigAPIReq)
	if xOrigAPIRec.Code != http.StatusForbidden {
		t.Fatalf("cross-origin API request: got %d, want 403", xOrigAPIRec.Code)
	}

	// Cross-origin POST /oauth/authorize/decision even with valid CSRF token -> 403.
	xOrigForm := url.Values{"pending_auth_id": {pendingID}, "csrf_token": {csrfToken}, "decision": {"allow"}}
	xOrigReq := httptest.NewRequest(http.MethodPost, "https://ledger.example.com/oauth/authorize/decision", strings.NewReader(xOrigForm.Encode()))
	xOrigReq.Host = "ledger.example.com"
	xOrigReq.Header.Set("Origin", "https://evil.example.com")
	xOrigReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	xOrigReq.AddCookie(sessionCookie)
	xOrigReq.AddCookie(csrfCookie)
	xOrigRec := httptest.NewRecorder()
	h.router.ServeHTTP(xOrigRec, xOrigReq)
	if xOrigRec.Code != http.StatusForbidden {
		t.Fatalf("cross-origin consent decision: got %d, want 403", xOrigRec.Code)
	}
}

func TestOAuthFullPKCEFlowNonRotatingRefreshAndReplayRevocation(t *testing.T) {
	h := newOAuthTestHarness(t, "production", true, "https://ledger.example.com", []string{"alex@example.com"}, auth.OAuthConfig{})
	alexCookie := h.sessionCookie(t, h.alex.ID)

	regRec := h.registerClient(t, map[string]any{
		"client_name":                "Gemini",
		"redirect_uris":              []string{"https://oauth-redirect.googleusercontent.com/r/splitledger"},
		"token_endpoint_auth_method": "none",
	})
	var reg oauthRegisterResponse
	_ = json.Unmarshal(regRec.Body.Bytes(), &reg)

	verifier, _ := auth.GenerateOpaqueToken()
	challenge := auth.ComputePKCES256Challenge(verifier)

	// Authorize + approve both scopes.
	authReq := httptest.NewRequest(http.MethodGet, "/oauth/authorize?"+url.Values{
		"client_id":             {reg.ClientID},
		"redirect_uri":          {reg.RedirectURIs[0]},
		"response_type":         {"code"},
		"code_challenge":        {challenge},
		"code_challenge_method": {"S256"},
		"state":                 {"xyz"},
	}.Encode(), nil)
	authReq.AddCookie(alexCookie)
	authRec := httptest.NewRecorder()
	h.router.ServeHTTP(authRec, authReq)
	pendingID, csrfToken, csrfCookie := extractConsentForm(t, authRec.Body.String(), authRec.Result().Cookies())

	decForm := url.Values{
		"pending_auth_id": {pendingID},
		"csrf_token":      {csrfToken},
		"decision":        {"allow"},
		"scope_write":     {"ledger:write"},
	}
	decReq := httptest.NewRequest(http.MethodPost, "/oauth/authorize/decision", strings.NewReader(decForm.Encode()))
	decReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	decReq.AddCookie(alexCookie)
	decReq.AddCookie(csrfCookie)
	decRec := httptest.NewRecorder()
	h.router.ServeHTTP(decRec, decReq)
	redirURL := extractOAuthRedirectURL(t, decRec)
	code := redirURL.Query().Get("code")
	if code == "" || redirURL.Query().Get("state") != "xyz" || redirURL.Query().Get("iss") != "https://ledger.example.com" {
		t.Fatalf("unexpected redirect query: %s", redirURL.String())
	}

	// Cancel decision -> error=access_denied with state and RFC 9207 iss.
	cancelAuthReq := httptest.NewRequest(http.MethodGet, "/oauth/authorize?"+url.Values{
		"client_id":             {reg.ClientID},
		"redirect_uri":          {reg.RedirectURIs[0]},
		"response_type":         {"code"},
		"code_challenge":        {challenge},
		"code_challenge_method": {"S256"},
		"state":                 {"cancel-state"},
	}.Encode(), nil)
	cancelAuthReq.AddCookie(alexCookie)
	cancelAuthRec := httptest.NewRecorder()
	h.router.ServeHTTP(cancelAuthRec, cancelAuthReq)
	cancelPendingID, cancelCSRF, cancelCSRFCookie := extractConsentForm(t, cancelAuthRec.Body.String(), cancelAuthRec.Result().Cookies())

	cancelDecForm := url.Values{
		"pending_auth_id": {cancelPendingID},
		"csrf_token":      {cancelCSRF},
		"decision":        {"cancel"},
	}
	cancelDecReq := httptest.NewRequest(http.MethodPost, "/oauth/authorize/decision", strings.NewReader(cancelDecForm.Encode()))
	cancelDecReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	cancelDecReq.AddCookie(alexCookie)
	cancelDecReq.AddCookie(cancelCSRFCookie)
	cancelDecRec := httptest.NewRecorder()
	h.router.ServeHTTP(cancelDecRec, cancelDecReq)
	cancelRedirURL := extractOAuthRedirectURL(t, cancelDecRec)
	if cancelRedirURL.Query().Get("error") != "access_denied" ||
		cancelRedirURL.Query().Get("state") != "cancel-state" ||
		cancelRedirURL.Query().Get("iss") != "https://ledger.example.com" {
		t.Fatalf("unexpected cancel redirect query: %s", cancelRedirURL.String())
	}

	// Wrong PKCE verifier -> invalid_grant (without consuming code).
	badVerifier, _ := auth.GenerateOpaqueToken()
	badTokForm := url.Values{
		"grant_type":    {"authorization_code"},
		"client_id":     {reg.ClientID},
		"code":          {code},
		"redirect_uri":  {reg.RedirectURIs[0]},
		"code_verifier": {badVerifier},
	}
	badTokReq := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader(badTokForm.Encode()))
	badTokReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	badTokRec := httptest.NewRecorder()
	h.router.ServeHTTP(badTokRec, badTokReq)
	if badTokRec.Code != http.StatusBadRequest || !strings.Contains(badTokRec.Body.String(), "invalid_grant") {
		t.Fatalf("bad verifier: got %d body=%s", badTokRec.Code, badTokRec.Body.String())
	}

	// Valid PKCE verifier -> issues 1h access token + 90d refresh token.
	tokForm := url.Values{
		"grant_type":    {"authorization_code"},
		"client_id":     {reg.ClientID},
		"code":          {code},
		"redirect_uri":  {reg.RedirectURIs[0]},
		"code_verifier": {verifier},
	}
	tokReq := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader(tokForm.Encode()))
	tokReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	tokRec := httptest.NewRecorder()
	h.router.ServeHTTP(tokRec, tokReq)
	if tokRec.Code != http.StatusOK {
		t.Fatalf("token exchange: got %d body=%s", tokRec.Code, tokRec.Body.String())
	}
	if tokRec.Header().Get("Cache-Control") != "no-store" || tokRec.Header().Get("Pragma") != "no-cache" {
		t.Fatalf("missing no-store/no-cache headers: CC=%q Pragma=%q", tokRec.Header().Get("Cache-Control"), tokRec.Header().Get("Pragma"))
	}
	var tokResp oauthTokenResponse
	if err := json.Unmarshal(tokRec.Body.Bytes(), &tokResp); err != nil {
		t.Fatalf("decode token response: %v", err)
	}
	if tokResp.ExpiresIn != 3600 || tokResp.TokenType != "Bearer" || tokResp.Scope != "ledger:read ledger:write" {
		t.Fatalf("unexpected token response: %+v", tokResp)
	}

	// Verify ONLY SHA-256 hashes are stored in SQLite.
	var storedCodeHash string
	if err := h.srvDB.QueryRow(`SELECT code_hash FROM oauth_auth_codes LIMIT 1`).Scan(&storedCodeHash); err != nil {
		t.Fatalf("query auth code: %v", err)
	}
	if storedCodeHash != auth.HashTokenSHA256(code) || storedCodeHash == code {
		t.Fatal("authorization code not hashed with SHA-256")
	}
	var storedAccessHash, storedRefreshHash string
	if err := h.srvDB.QueryRow(`SELECT access_token_hash, refresh_token_hash FROM oauth_tokens LIMIT 1`).Scan(&storedAccessHash, &storedRefreshHash); err != nil {
		t.Fatalf("query oauth_tokens: %v", err)
	}
	if storedAccessHash != auth.HashTokenSHA256(tokResp.AccessToken) || storedRefreshHash != auth.HashTokenSHA256(tokResp.RefreshToken) {
		t.Fatal("tokens not hashed with SHA-256")
	}

	// Backdate refresh_expires_at slightly so we can verify sliding extension.
	oldRefreshExp := time.Now().UTC().Add(30 * 24 * time.Hour).Format(db.FixedWidthRFC3339Layout)
	if _, err := h.srvDB.Exec(`UPDATE oauth_tokens SET refresh_expires_at = ?`, oldRefreshExp); err != nil {
		t.Fatalf("backdate refresh_expires_at: %v", err)
	}

	// Scope escalation on refresh -> rejected with invalid_scope (after testing downscope below).
	escForm := url.Values{
		"grant_type":    {"refresh_token"},
		"client_id":     {reg.ClientID},
		"refresh_token": {tokResp.RefreshToken},
		"scope":         {"ledger:read ledger:admin"},
	}
	escReq := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader(escForm.Encode()))
	escReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	escRec := httptest.NewRecorder()
	h.router.ServeHTTP(escRec, escReq)
	if escRec.Code != http.StatusBadRequest || !strings.Contains(escRec.Body.String(), "invalid_scope") {
		t.Fatalf("invalid refresh scope: got %d body=%s", escRec.Code, escRec.Body.String())
	}

	// Refresh with downscope to ledger:read on public ("none") client ->
	// returns NEW access_token, ROTATED refresh_token, extended 90d expiry.
	refForm := url.Values{
		"grant_type":    {"refresh_token"},
		"client_id":     {reg.ClientID},
		"refresh_token": {tokResp.RefreshToken},
		"scope":         {"ledger:read"},
	}
	refReq := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader(refForm.Encode()))
	refReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	refRec := httptest.NewRecorder()
	h.router.ServeHTTP(refRec, refReq)
	if refRec.Code != http.StatusOK {
		t.Fatalf("refresh token: got %d body=%s", refRec.Code, refRec.Body.String())
	}
	var refResp oauthTokenResponse
	_ = json.Unmarshal(refRec.Body.Bytes(), &refResp)
	if refResp.RefreshToken == "" || refResp.RefreshToken == tokResp.RefreshToken {
		t.Fatal("expected public client refresh_token to rotate per OAuth 2.1 §4.3.1")
	}
	if refResp.AccessToken == tokResp.AccessToken {
		t.Fatal("expected new access_token on refresh")
	}
	if refResp.Scope != "ledger:read" {
		t.Fatalf("expected downscoped ledger:read, got %q", refResp.Scope)
	}
	// Prior refresh token from public client is immediately invalid after rotation.
	oldRefReq := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader(refForm.Encode()))
	oldRefReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	oldRefRec := httptest.NewRecorder()
	h.router.ServeHTTP(oldRefRec, oldRefReq)
	if oldRefRec.Code != http.StatusBadRequest || !strings.Contains(oldRefRec.Body.String(), "invalid_grant") {
		t.Fatalf("rotated-away refresh token: got %d body=%s", oldRefRec.Code, oldRefRec.Body.String())
	}
	// Old access token is immediately invalid.
	if _, err := auth.ValidateBearerToken(context.Background(), h.queries, nil, tokResp.AccessToken, time.Now().UTC()); err == nil {
		t.Fatal("expected prior access token to be invalidated after refresh")
	}
	// Verify refresh expiry was extended past oldRefreshExp.
	var newRefreshExp string
	if err := h.srvDB.QueryRow(`SELECT refresh_expires_at FROM oauth_tokens LIMIT 1`).Scan(&newRefreshExp); err != nil {
		t.Fatalf("query refresh_expires_at: %v", err)
	}
	if newRefreshExp <= oldRefreshExp {
		t.Fatalf("expected refresh_expires_at extended past %s, got %s", oldRefreshExp, newRefreshExp)
	}

	// Scope escalation from downscoped grant -> rejected with invalid_scope.
	reEscForm := url.Values{
		"grant_type":    {"refresh_token"},
		"client_id":     {reg.ClientID},
		"refresh_token": {refResp.RefreshToken},
		"scope":         {"ledger:read ledger:write"},
	}
	reEscReq := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader(reEscForm.Encode()))
	reEscReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	reEscRec := httptest.NewRecorder()
	h.router.ServeHTTP(reEscRec, reEscReq)
	if reEscRec.Code != http.StatusBadRequest || !strings.Contains(reEscRec.Body.String(), "invalid_scope") {
		t.Fatalf("refresh escalation: got %d body=%s", reEscRec.Code, reEscRec.Body.String())
	}

	// Replay original authorization code -> rejected with invalid_grant AND revokes the issued grant!
	replayReq := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader(tokForm.Encode()))
	replayReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	replayRec := httptest.NewRecorder()
	h.router.ServeHTTP(replayRec, replayReq)
	if replayRec.Code != http.StatusBadRequest || !strings.Contains(replayRec.Body.String(), "invalid_grant") {
		t.Fatalf("code replay: got %d body=%s", replayRec.Code, replayRec.Body.String())
	}
	if _, err := auth.ValidateBearerToken(context.Background(), h.queries, nil, refResp.AccessToken, time.Now().UTC()); err == nil {
		t.Fatal("expected grant minted from replayed code to be revoked")
	}
}

func TestOAuthConfidentialClientsAndRevocation(t *testing.T) {
	h := newOAuthTestHarness(t, "production", true, "https://ledger.example.com", nil, auth.OAuthConfig{})
	alexCookie := h.sessionCookie(t, h.alex.ID)

	regA := h.registerClient(t, map[string]any{
		"client_name":                "Client A",
		"redirect_uris":              []string{"https://oauth-redirect.googleusercontent.com/r/client-a"},
		"token_endpoint_auth_method": "client_secret_basic",
	})
	var clientA oauthRegisterResponse
	_ = json.Unmarshal(regA.Body.Bytes(), &clientA)

	regB := h.registerClient(t, map[string]any{
		"client_name":                "Client B",
		"redirect_uris":              []string{"https://oauth-redirect.googleusercontent.com/r/client-b"},
		"token_endpoint_auth_method": "client_secret_post",
	})
	var clientB oauthRegisterResponse
	_ = json.Unmarshal(regB.Body.Bytes(), &clientB)

	// Mint grant for client A.
	verifier, _ := auth.GenerateOpaqueToken()
	challenge := auth.ComputePKCES256Challenge(verifier)
	authReq := httptest.NewRequest(http.MethodGet, "/oauth/authorize?"+url.Values{
		"client_id": {clientA.ClientID}, "redirect_uri": {clientA.RedirectURIs[0]},
		"response_type": {"code"}, "code_challenge": {challenge}, "code_challenge_method": {"S256"},
	}.Encode(), nil)
	authReq.AddCookie(alexCookie)
	authRec := httptest.NewRecorder()
	h.router.ServeHTTP(authRec, authReq)
	pendingID, csrfToken, csrfCookie := extractConsentForm(t, authRec.Body.String(), authRec.Result().Cookies())
	decReq := httptest.NewRequest(http.MethodPost, "/oauth/authorize/decision", strings.NewReader(url.Values{
		"pending_auth_id": {pendingID}, "csrf_token": {csrfToken}, "decision": {"allow"},
	}.Encode()))
	decReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	decReq.AddCookie(alexCookie)
	decReq.AddCookie(csrfCookie)
	decRec := httptest.NewRecorder()
	h.router.ServeHTTP(decRec, decReq)
	u := extractOAuthRedirectURL(t, decRec)
	code := u.Query().Get("code")

	basicAuth := "Basic " + base64.StdEncoding.EncodeToString([]byte(url.QueryEscape(clientA.ClientID)+":"+url.QueryEscape(clientA.ClientSecret)))
	tokReq := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader(url.Values{
		"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {clientA.RedirectURIs[0]}, "code_verifier": {verifier},
	}.Encode()))
	tokReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	tokReq.Header.Set("Authorization", basicAuth)
	tokRec := httptest.NewRecorder()
	h.router.ServeHTTP(tokRec, tokReq)
	if tokRec.Code != http.StatusOK {
		t.Fatalf("basic auth token exchange: got %d body=%s", tokRec.Code, tokRec.Body.String())
	}
	var tok oauthTokenResponse
	_ = json.Unmarshal(tokRec.Body.Bytes(), &tok)

	// Confidential client refresh keeps the EXACT SAME non-rotating refresh_token and caps expiry at created_at + 365d.
	nearCapCreatedAt := time.Now().UTC().Add(-(auth.OAuthMaxGrantLifetime - 10*24*time.Hour)).Format(db.FixedWidthRFC3339Layout)
	if _, err := h.srvDB.Exec(`UPDATE oauth_tokens SET created_at = ? WHERE client_id = ?`, nearCapCreatedAt, clientA.ClientID); err != nil {
		t.Fatalf("backdate created_at near cap: %v", err)
	}
	confRefReq := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader(url.Values{
		"grant_type": {"refresh_token"}, "refresh_token": {tok.RefreshToken},
	}.Encode()))
	confRefReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	confRefReq.Header.Set("Authorization", basicAuth)
	confRefRec := httptest.NewRecorder()
	h.router.ServeHTTP(confRefRec, confRefReq)
	if confRefRec.Code != http.StatusOK {
		t.Fatalf("confidential refresh: got %d body=%s", confRefRec.Code, confRefRec.Body.String())
	}
	var confRef oauthTokenResponse
	_ = json.Unmarshal(confRefRec.Body.Bytes(), &confRef)
	if confRef.RefreshToken != tok.RefreshToken {
		t.Fatal("confidential client refresh rotated; expected non-rotating refresh token")
	}
	var cappedExp string
	if err := h.srvDB.QueryRow(`SELECT refresh_expires_at FROM oauth_tokens WHERE client_id = ?`, clientA.ClientID).Scan(&cappedExp); err != nil {
		t.Fatalf("query capped refresh_expires_at: %v", err)
	}
	createdParsed, _ := time.Parse(time.RFC3339Nano, nearCapCreatedAt)
	wantCap := createdParsed.Add(auth.OAuthMaxGrantLifetime).Format(db.FixedWidthRFC3339Layout)
	if cappedExp != wantCap {
		t.Fatalf("expected refresh_expires_at capped at %s, got %s", wantCap, cappedExp)
	}
	tok.AccessToken = confRef.AccessToken

	// Client B attempting to revoke Client A's token -> 200 OK no-op.
	revBReq := httptest.NewRequest(http.MethodPost, "/oauth/revoke", strings.NewReader(url.Values{
		"client_id": {clientB.ClientID}, "client_secret": {clientB.ClientSecret}, "token": {tok.AccessToken},
	}.Encode()))
	revBReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	revBRec := httptest.NewRecorder()
	h.router.ServeHTTP(revBRec, revBReq)
	if revBRec.Code != http.StatusOK {
		t.Fatalf("cross-client revoke: got %d, want 200", revBRec.Code)
	}
	if _, err := auth.ValidateBearerToken(context.Background(), h.queries, nil, tok.AccessToken, time.Now().UTC()); err != nil {
		t.Fatalf("client A token should remain active after client B revoke: %v", err)
	}

	// Client A wrong secret on refresh -> 401 invalid_client.
	wrongBasic := "Basic " + base64.StdEncoding.EncodeToString([]byte(clientA.ClientID+":wrong-secret"))
	badRefReq := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader(url.Values{
		"grant_type": {"refresh_token"}, "refresh_token": {tok.RefreshToken},
	}.Encode()))
	badRefReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	badRefReq.Header.Set("Authorization", wrongBasic)
	badRefRec := httptest.NewRecorder()
	h.router.ServeHTTP(badRefRec, badRefReq)
	if badRefRec.Code != http.StatusUnauthorized || !strings.Contains(badRefRec.Body.String(), "invalid_client") {
		t.Fatalf("wrong secret refresh: got %d body=%s", badRefRec.Code, badRefRec.Body.String())
	}

	// Past absolute max grant lifetime (created_at + 365d <= now) -> refresh rejected with invalid_grant.
	pastCapCreatedAt := time.Now().UTC().Add(-(auth.OAuthMaxGrantLifetime + time.Hour)).Format(db.FixedWidthRFC3339Layout)
	if _, err := h.srvDB.Exec(`UPDATE oauth_tokens SET created_at = ? WHERE client_id = ?`, pastCapCreatedAt, clientA.ClientID); err != nil {
		t.Fatalf("backdate created_at past cap: %v", err)
	}
	capRefReq := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader(url.Values{
		"grant_type": {"refresh_token"}, "refresh_token": {tok.RefreshToken},
	}.Encode()))
	capRefReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	capRefReq.Header.Set("Authorization", basicAuth)
	capRefRec := httptest.NewRecorder()
	h.router.ServeHTTP(capRefRec, capRefReq)
	if capRefRec.Code != http.StatusBadRequest || !strings.Contains(capRefRec.Body.String(), "invalid_grant") {
		t.Fatalf("past max lifetime refresh: got %d body=%s", capRefRec.Code, capRefRec.Body.String())
	}

	// Client A revokes its own token via refresh_token -> 200 and grant is revoked.
	revAReq := httptest.NewRequest(http.MethodPost, "/oauth/revoke", strings.NewReader(url.Values{
		"token": {tok.RefreshToken}, "token_type_hint": {"refresh_token"},
	}.Encode()))
	revAReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	revAReq.Header.Set("Authorization", basicAuth)
	revARec := httptest.NewRecorder()
	h.router.ServeHTTP(revARec, revAReq)
	if revARec.Code != http.StatusOK {
		t.Fatalf("client A revoke: got %d, want 200", revARec.Code)
	}
	if _, err := auth.ValidateBearerToken(context.Background(), h.queries, nil, tok.AccessToken, time.Now().UTC()); err == nil {
		t.Fatal("expected client A access token to be revoked")
	}
}

func TestOAuthDCRGrantTypesAndScopeEnforcement(t *testing.T) {
	h := newOAuthTestHarness(t, "production", true, "https://ledger.example.com", nil, auth.OAuthConfig{})
	alexCookie := h.sessionCookie(t, h.alex.ID)

	regRec := h.registerClient(t, map[string]any{
		"client_name":                "ReadOnly CodeOnly",
		"redirect_uris":              []string{"https://oauth-redirect.googleusercontent.com/r/ro-only"},
		"grant_types":                []string{"authorization_code"},
		"scope":                      "ledger:read",
		"token_endpoint_auth_method": "none",
	})
	if regRec.Code != http.StatusCreated {
		t.Fatalf("register: got %d body=%s", regRec.Code, regRec.Body.String())
	}
	var reg oauthRegisterResponse
	_ = json.Unmarshal(regRec.Body.Bytes(), &reg)

	verifier, _ := auth.GenerateOpaqueToken()
	challenge := auth.ComputePKCES256Challenge(verifier)

	// Requesting ledger:write exceeds client's registered ledger:read scope -> local 400.
	escAuthReq := httptest.NewRequest(http.MethodGet, "/oauth/authorize?"+url.Values{
		"client_id": {reg.ClientID}, "redirect_uri": {reg.RedirectURIs[0]},
		"response_type": {"code"}, "code_challenge": {challenge}, "code_challenge_method": {"S256"},
		"scope": {"ledger:read ledger:write"},
	}.Encode(), nil)
	escAuthReq.AddCookie(alexCookie)
	escAuthRec := httptest.NewRecorder()
	h.router.ServeHTTP(escAuthRec, escAuthReq)
	if escAuthRec.Code != http.StatusBadRequest || escAuthRec.Header().Get("Location") != "" {
		t.Fatalf("authorize exceeding client scope: got %d Location=%q", escAuthRec.Code, escAuthRec.Header().Get("Location"))
	}

	// Omitting scope defaults to client's registered ledger:read (no write checkbox).
	authReq := httptest.NewRequest(http.MethodGet, "/oauth/authorize?"+url.Values{
		"client_id": {reg.ClientID}, "redirect_uri": {reg.RedirectURIs[0]},
		"response_type": {"code"}, "code_challenge": {challenge}, "code_challenge_method": {"S256"},
	}.Encode(), nil)
	authReq.AddCookie(alexCookie)
	authRec := httptest.NewRecorder()
	h.router.ServeHTTP(authRec, authReq)
	if authRec.Code != http.StatusOK || strings.Contains(authRec.Body.String(), `name="scope_write"`) {
		t.Fatalf("expected consent page limited to ledger:read, status=%d", authRec.Code)
	}
	pendingID, csrfToken, csrfCookie := extractConsentForm(t, authRec.Body.String(), authRec.Result().Cookies())
	decReq := httptest.NewRequest(http.MethodPost, "/oauth/authorize/decision", strings.NewReader(url.Values{
		"pending_auth_id": {pendingID}, "csrf_token": {csrfToken}, "decision": {"allow"}, "scope_write": {"ledger:write"},
	}.Encode()))
	decReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	decReq.AddCookie(alexCookie)
	decReq.AddCookie(csrfCookie)
	decRec := httptest.NewRecorder()
	h.router.ServeHTTP(decRec, decReq)
	u := extractOAuthRedirectURL(t, decRec)
	code := u.Query().Get("code")

	// Token exchange omits refresh_token because refresh_token is not in grant_types_json.
	tokReq := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader(url.Values{
		"grant_type": {"authorization_code"}, "client_id": {reg.ClientID},
		"code": {code}, "redirect_uri": {reg.RedirectURIs[0]}, "code_verifier": {verifier},
	}.Encode()))
	tokReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	tokRec := httptest.NewRecorder()
	h.router.ServeHTTP(tokRec, tokReq)
	if tokRec.Code != http.StatusOK {
		t.Fatalf("code-only exchange: got %d body=%s", tokRec.Code, tokRec.Body.String())
	}
	if strings.Contains(tokRec.Body.String(), "refresh_token") {
		t.Fatalf("expected refresh_token omitted for authorization_code-only client: %s", tokRec.Body.String())
	}
	var tokResp oauthTokenResponse
	_ = json.Unmarshal(tokRec.Body.Bytes(), &tokResp)
	if tokResp.Scope != "ledger:read" {
		t.Fatalf("expected scope ledger:read, got %q", tokResp.Scope)
	}

	// grant_type=refresh_token rejected with unauthorized_client.
	refReq := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader(url.Values{
		"grant_type": {"refresh_token"}, "client_id": {reg.ClientID}, "refresh_token": {"dummy"},
	}.Encode()))
	refReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	refRec := httptest.NewRecorder()
	h.router.ServeHTTP(refRec, refReq)
	if refRec.Code != http.StatusBadRequest || !strings.Contains(refRec.Body.String(), "unauthorized_client") {
		t.Fatalf("refresh for code-only client: got %d body=%s", refRec.Code, refRec.Body.String())
	}
}

func TestOAuthAppsManagementOwnershipAndRevoke(t *testing.T) {
	h := newOAuthTestHarness(t, "production", true, "https://ledger.example.com", nil, auth.OAuthConfig{})
	alexCookie := h.sessionCookie(t, h.alex.ID)
	samCookie := h.sessionCookie(t, h.sam.ID)

	now := time.Now().UTC()
	nowStr := now.Format(db.FixedWidthRFC3339Layout)
	_, err := h.queries.CreateOAuthClient(context.Background(), sqlc.CreateOAuthClientParams{
		ID: "c1", ClientName: "Gemini", RedirectUrisJson: `["https://oauth-redirect.googleusercontent.com/r/app"]`,
		GrantTypesJson: `["authorization_code","refresh_token"]`, Scope: "",
		TokenEndpointAuthMethod: auth.OAuthAuthMethodNone, CreatedAt: nowStr,
	})
	if err != nil {
		t.Fatalf("create client: %v", err)
	}
	rawAccess, _ := auth.GenerateOpaqueToken()
	rawRefresh, _ := auth.GenerateOpaqueToken()
	_, err = h.queries.CreateOAuthToken(context.Background(), sqlc.CreateOAuthTokenParams{
		ID: "grant-1", ClientID: "c1", UserID: h.alex.ID, Scope: "ledger:read ledger:write",
		AccessTokenHash:  auth.HashTokenSHA256(rawAccess),
		RefreshTokenHash: sql.NullString{String: auth.HashTokenSHA256(rawRefresh), Valid: true},
		AccessExpiresAt:  now.Add(time.Hour).Format(db.FixedWidthRFC3339Layout),
		RefreshExpiresAt: now.Add(90 * 24 * time.Hour).Format(db.FixedWidthRFC3339Layout),
		CreatedAt:        nowStr,
	})
	if err != nil {
		t.Fatalf("create grant: %v", err)
	}

	// Unauthenticated -> 401.
	unauthReq := httptest.NewRequest(http.MethodGet, "/api/auth/oauth-apps", nil)
	unauthRec := httptest.NewRecorder()
	h.router.ServeHTTP(unauthRec, unauthReq)
	if unauthRec.Code != http.StatusUnauthorized {
		t.Fatalf("unauth list oauth-apps: got %d, want 401", unauthRec.Code)
	}

	// Alex sees grant-1 without hashes or secrets.
	listReq := httptest.NewRequest(http.MethodGet, "/api/auth/oauth-apps", nil)
	listReq.AddCookie(alexCookie)
	listRec := httptest.NewRecorder()
	h.router.ServeHTTP(listRec, listReq)
	if listRec.Code != http.StatusOK {
		t.Fatalf("list oauth-apps: got %d body=%s", listRec.Code, listRec.Body.String())
	}
	bodyStr := listRec.Body.String()
	if !strings.Contains(bodyStr, "grant-1") || !strings.Contains(bodyStr, "Gemini") {
		t.Fatalf("expected grant-1 and Gemini in list response: %s", bodyStr)
	}
	if strings.Contains(bodyStr, "hash") || strings.Contains(bodyStr, "secret") || strings.Contains(bodyStr, rawAccess) || strings.Contains(bodyStr, rawRefresh) {
		t.Fatalf("sensitive token fields leaked in list response: %s", bodyStr)
	}

	// Sam cannot revoke Alex's grant.
	samDelReq := httptest.NewRequest(http.MethodDelete, "/api/auth/oauth-apps/grant-1", nil)
	samDelReq.AddCookie(samCookie)
	samDelRec := httptest.NewRecorder()
	h.router.ServeHTTP(samDelRec, samDelReq)
	if samDelRec.Code != http.StatusNotFound {
		t.Fatalf("sam revoke alex grant: got %d, want 404", samDelRec.Code)
	}

	// Alex revokes grant-1 -> access token invalid immediately and refresh fails.
	alexDelReq := httptest.NewRequest(http.MethodDelete, "/api/auth/oauth-apps/grant-1", nil)
	alexDelReq.AddCookie(alexCookie)
	alexDelRec := httptest.NewRecorder()
	h.router.ServeHTTP(alexDelRec, alexDelReq)
	if alexDelRec.Code != http.StatusOK {
		t.Fatalf("alex revoke grant-1: got %d body=%s", alexDelRec.Code, alexDelRec.Body.String())
	}
	if _, err := auth.ValidateBearerToken(context.Background(), h.queries, nil, rawAccess, now); err == nil {
		t.Fatal("expected revoked access token to fail validation")
	}
	refReq := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader(url.Values{
		"grant_type": {"refresh_token"}, "client_id": {"c1"}, "refresh_token": {rawRefresh},
	}.Encode()))
	refReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	refRec := httptest.NewRecorder()
	h.router.ServeHTTP(refRec, refReq)
	if refRec.Code != http.StatusBadRequest || !strings.Contains(refRec.Body.String(), "invalid_grant") {
		t.Fatalf("refresh after revoke: got %d body=%s", refRec.Code, refRec.Body.String())
	}
}

func TestOAuthTrustedProxyRateLimitAndNonProdCORS(t *testing.T) {
	// Trusted proxy IP extraction: loopback trusts CF-Connecting-IP; IPv6 bucketed by /64.
	r1 := httptest.NewRequest(http.MethodPost, "/oauth/register", nil)
	r1.RemoteAddr = "127.0.0.1:45678"
	r1.Header.Set("CF-Connecting-IP", "2001:db8:1234:5678::1")
	r2 := httptest.NewRequest(http.MethodPost, "/oauth/register", nil)
	r2.RemoteAddr = "127.0.0.1:45679"
	r2.Header.Set("CF-Connecting-IP", "2001:db8:1234:5678::99")
	if extractClientIPKey(r1) != "2001:db8:1234:5678::/64" || extractClientIPKey(r1) != extractClientIPKey(r2) {
		t.Fatalf("expected same /64 bucket, got %q and %q", extractClientIPKey(r1), extractClientIPKey(r2))
	}
	// Non-loopback ignores spoofed CF-Connecting-IP.
	r3 := httptest.NewRequest(http.MethodPost, "/oauth/register", nil)
	r3.RemoteAddr = "203.0.113.10:1234"
	r3.Header.Set("CF-Connecting-IP", "198.51.100.7")
	if got := extractClientIPKey(r3); got != "203.0.113.10" {
		t.Fatalf("non-loopback should ignore CF-Connecting-IP, got %q", got)
	}

	// Rate limit 10/hour on /oauth/register per IP behind loopback proxy.
	hDev := newOAuthTestHarness(t, "development", true, "http://localhost:8080", nil, auth.OAuthConfig{})
	for i := 0; i < maxOAuthRegistersPerHour; i++ {
		raw, _ := json.Marshal(map[string]any{"redirect_uris": []string{"http://localhost:6274/oauth/callback"}})
		req := httptest.NewRequest(http.MethodPost, "/oauth/register", bytes.NewReader(raw))
		req.RemoteAddr = "127.0.0.1:12345"
		req.Header.Set("CF-Connecting-IP", "198.51.100.42")
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", "http://localhost:6274")
		rec := httptest.NewRecorder()
		hDev.router.ServeHTTP(rec, req)
		if rec.Code != http.StatusCreated {
			t.Fatalf("register attempt %d: got %d body=%s", i+1, rec.Code, rec.Body.String())
		}
		if gotOrigin := rec.Header().Get("Access-Control-Allow-Origin"); gotOrigin != "http://localhost:6274" {
			t.Fatalf("expected non-prod CORS header for localhost origin, got %q", gotOrigin)
		}
	}
	// 11th request from same IP -> 429.
	raw, _ := json.Marshal(map[string]any{"redirect_uris": []string{"http://localhost:6274/oauth/callback"}})
	limReq := httptest.NewRequest(http.MethodPost, "/oauth/register", bytes.NewReader(raw))
	limReq.RemoteAddr = "127.0.0.1:12345"
	limReq.Header.Set("CF-Connecting-IP", "198.51.100.42")
	limReq.Header.Set("Content-Type", "application/json")
	limRec := httptest.NewRecorder()
	hDev.router.ServeHTTP(limRec, limReq)
	if limRec.Code != http.StatusTooManyRequests || limRec.Header().Get("Retry-After") == "" {
		t.Fatalf("expected 429 with Retry-After, got %d Retry-After=%q", limRec.Code, limRec.Header().Get("Retry-After"))
	}
	// Different client IP still succeeds.
	otherReq := httptest.NewRequest(http.MethodPost, "/oauth/register", bytes.NewReader(raw))
	otherReq.RemoteAddr = "127.0.0.1:12345"
	otherReq.Header.Set("CF-Connecting-IP", "198.51.100.99")
	otherReq.Header.Set("Content-Type", "application/json")
	otherRec := httptest.NewRecorder()
	hDev.router.ServeHTTP(otherRec, otherReq)
	if otherRec.Code != http.StatusCreated {
		t.Fatalf("different IP should not be rate-limited: got %d", otherRec.Code)
	}

	// Rate limit 60/min on GET /oauth/authorize for new pending auth requests.
	for i := 0; i < maxOAuthAuthorizeReqsPerMin; i++ {
		areq := httptest.NewRequest(http.MethodGet, "/oauth/authorize?client_id=missing&redirect_uri=http://localhost:6274/oauth/callback", nil)
		areq.RemoteAddr = "127.0.0.1:12345"
		areq.Header.Set("CF-Connecting-IP", "198.51.100.77")
		arec := httptest.NewRecorder()
		hDev.router.ServeHTTP(arec, areq)
		if arec.Code != http.StatusBadRequest {
			t.Fatalf("authorize attempt %d: got %d, want 400", i+1, arec.Code)
		}
	}
	areqLim := httptest.NewRequest(http.MethodGet, "/oauth/authorize?client_id=missing&redirect_uri=http://localhost:6274/oauth/callback", nil)
	areqLim.RemoteAddr = "127.0.0.1:12345"
	areqLim.Header.Set("CF-Connecting-IP", "198.51.100.77")
	arecLim := httptest.NewRecorder()
	hDev.router.ServeHTTP(arecLim, areqLim)
	if arecLim.Code != http.StatusTooManyRequests || arecLim.Header().Get("Retry-After") == "" {
		t.Fatalf("expected 429 on GET /oauth/authorize, got %d Retry-After=%q", arecLim.Code, arecLim.Header().Get("Retry-After"))
	}

	// Non-prod CORS preflight rejects evil origins, allows localhost, never emits *.
	optBad := httptest.NewRequest(http.MethodOptions, "/oauth/token", nil)
	optBad.Header.Set("Origin", "https://evil.example.com")
	optBadRec := httptest.NewRecorder()
	hDev.router.ServeHTTP(optBadRec, optBad)
	if optBadRec.Code != http.StatusForbidden {
		t.Fatalf("bad CORS preflight: got %d, want 403", optBadRec.Code)
	}
	optGood := httptest.NewRequest(http.MethodOptions, "/oauth/token", nil)
	optGood.Header.Set("Origin", "http://localhost:6274")
	optGoodRec := httptest.NewRecorder()
	hDev.router.ServeHTTP(optGoodRec, optGood)
	if optGoodRec.Code != http.StatusNoContent || optGoodRec.Header().Get("Access-Control-Allow-Origin") != "http://localhost:6274" {
		t.Fatalf("good CORS preflight: got %d ACAO=%q", optGoodRec.Code, optGoodRec.Header().Get("Access-Control-Allow-Origin"))
	}

	// Existing /api/* cookie CSRF protection remains enforced even when MCP_ENABLED=true.
	apiReq := httptest.NewRequest(http.MethodPost, "http://localhost:8080/api/auth/logout", nil)
	apiReq.Host = "localhost:8080"
	apiReq.Header.Set("Origin", "https://evil.example.com")
	apiRec := httptest.NewRecorder()
	hDev.router.ServeHTTP(apiRec, apiReq)
	if apiRec.Code != http.StatusForbidden {
		t.Fatalf("cross-origin /api/auth/logout with MCP_ENABLED=true: got %d, want 403", apiRec.Code)
	}
}

func TestOAuthOpportunisticCleanupAndCheckConstraints(t *testing.T) {
	h := newOAuthTestHarness(t, "production", true, "https://ledger.example.com", nil, auth.OAuthConfig{})
	ctx := context.Background()
	now := time.Now().UTC()
	old25h := now.Add(-25 * time.Hour).Format(db.FixedWidthRFC3339Layout)
	old31d := now.Add(-31 * 24 * time.Hour).Format(db.FixedWidthRFC3339Layout)
	recent := now.Add(-1 * time.Hour).Format(db.FixedWidthRFC3339Layout)
	future := now.Add(1 * time.Hour).Format(db.FixedWidthRFC3339Layout)

	// CHECK constraint forbids public client with secret hash or confidential client without secret hash.
	if _, err := h.srvDB.Exec(
		`INSERT INTO oauth_clients (id, client_name, client_secret_hash, redirect_uris_json, grant_types_json, scope, token_endpoint_auth_method, created_at) VALUES ('bad1','Bad','hash','[]','["authorization_code"]','','none',?)`,
		now.Format(db.FixedWidthRFC3339Layout),
	); err == nil {
		t.Fatal("expected CHECK constraint failure for public client with client_secret_hash")
	}
	if _, err := h.srvDB.Exec(
		`INSERT INTO oauth_clients (id, client_name, client_secret_hash, redirect_uris_json, grant_types_json, scope, token_endpoint_auth_method, created_at) VALUES ('bad2','Bad',NULL,'[]','["authorization_code"]','','client_secret_basic',?)`,
		now.Format(db.FixedWidthRFC3339Layout),
	); err == nil {
		t.Fatal("expected CHECK constraint failure for confidential client with NULL client_secret_hash")
	}

	_, err := h.queries.CreateOAuthClient(ctx, sqlc.CreateOAuthClientParams{
		ID: "unused-old", ClientName: "Old", RedirectUrisJson: `[]`, GrantTypesJson: `["authorization_code"]`, Scope: "", TokenEndpointAuthMethod: "none", CreatedAt: old25h,
	})
	if err != nil {
		t.Fatal(err)
	}
	// Expired pending auth on unused-old must NOT prevent pruning unused-old.
	_, err = h.queries.CreateOAuthPendingAuth(ctx, sqlc.CreateOAuthPendingAuthParams{
		ID: "pend-unused-exp", ClientID: "unused-old", RedirectUri: "https://oauth-redirect.googleusercontent.com/r/a",
		Scope: "ledger:read", CodeChallenge: strings.Repeat("a", 43), ExpiresAt: recent, CreatedAt: old25h,
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = h.queries.CreateOAuthClient(ctx, sqlc.CreateOAuthClientParams{
		ID: "unused-with-live-pending", ClientName: "Pending", RedirectUrisJson: `[]`, GrantTypesJson: `["authorization_code"]`, Scope: "", TokenEndpointAuthMethod: "none", CreatedAt: old25h,
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = h.queries.CreateOAuthPendingAuth(ctx, sqlc.CreateOAuthPendingAuthParams{
		ID: "pend-live", ClientID: "unused-with-live-pending", RedirectUri: "https://oauth-redirect.googleusercontent.com/r/a",
		Scope: "ledger:read", CodeChallenge: strings.Repeat("a", 43), ExpiresAt: future, CreatedAt: old25h,
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = h.queries.CreateOAuthClient(ctx, sqlc.CreateOAuthClientParams{
		ID: "unused-new", ClientName: "New", RedirectUrisJson: `[]`, GrantTypesJson: `["authorization_code"]`, Scope: "", TokenEndpointAuthMethod: "none", CreatedAt: recent,
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = h.queries.CreateOAuthClient(ctx, sqlc.CreateOAuthClientParams{
		ID: "active-client", ClientName: "Active", RedirectUrisJson: `[]`, GrantTypesJson: `["authorization_code"]`, Scope: "", TokenEndpointAuthMethod: "none", CreatedAt: old31d,
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = h.queries.CreateOAuthPendingAuth(ctx, sqlc.CreateOAuthPendingAuthParams{
		ID: "pend-exp", ClientID: "active-client", RedirectUri: "https://oauth-redirect.googleusercontent.com/r/a",
		Scope: "ledger:read", CodeChallenge: strings.Repeat("a", 43), ExpiresAt: recent, CreatedAt: old25h,
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = h.queries.CreateOAuthAuthCode(ctx, sqlc.CreateOAuthAuthCodeParams{
		CodeHash: "code-exp", ClientID: "active-client", UserID: h.alex.ID,
		RedirectUri: "https://oauth-redirect.googleusercontent.com/r/a", Scope: "ledger:read",
		CodeChallenge: strings.Repeat("a", 43), ExpiresAt: recent, CreatedAt: old25h,
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = h.queries.CreateOAuthToken(ctx, sqlc.CreateOAuthTokenParams{
		ID: "tok-rev-old", ClientID: "active-client", UserID: h.alex.ID, Scope: "ledger:read",
		AccessTokenHash: "ah1", RefreshTokenHash: sql.NullString{String: "rh1", Valid: true},
		AccessExpiresAt: old31d, RefreshExpiresAt: future, CreatedAt: old31d,
	})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = h.srvDB.Exec(`UPDATE oauth_tokens SET revoked_at = ? WHERE id = 'tok-rev-old'`, old31d)
	_, err = h.queries.CreateOAuthToken(ctx, sqlc.CreateOAuthTokenParams{
		ID: "tok-keep", ClientID: "active-client", UserID: h.alex.ID, Scope: "ledger:read",
		AccessTokenHash: "ah2", RefreshTokenHash: sql.NullString{String: "rh2", Valid: true},
		AccessExpiresAt: future, RefreshExpiresAt: future, CreatedAt: old31d,
	})
	if err != nil {
		t.Fatal(err)
	}

	s := &server{deps: Deps{Queries: h.queries}}
	if err := s.cleanupExpiredOAuthData(ctx, now); err != nil {
		t.Fatalf("cleanupExpiredOAuthData: %v", err)
	}

	if _, err := h.queries.GetOAuthClient(ctx, "unused-old"); err != sql.ErrNoRows {
		t.Fatalf("expected unused-old client pruned even with expired pending auth, err=%v", err)
	}
	if _, err := h.queries.GetOAuthClient(ctx, "unused-with-live-pending"); err != nil {
		t.Fatalf("expected unused client with live pending auth kept, err=%v", err)
	}
	if _, err := h.queries.GetOAuthClient(ctx, "unused-new"); err != nil {
		t.Fatalf("expected unused-new client kept, err=%v", err)
	}
	if _, err := h.queries.GetOAuthPendingAuth(ctx, "pend-exp"); err != sql.ErrNoRows {
		t.Fatalf("expected expired pending auth pruned, err=%v", err)
	}
	if _, err := h.queries.GetOAuthAuthCode(ctx, "code-exp"); err != sql.ErrNoRows {
		t.Fatalf("expected expired auth code pruned, err=%v", err)
	}
	if _, err := h.queries.GetOAuthTokenByID(ctx, "tok-rev-old"); err != sql.ErrNoRows {
		t.Fatalf("expected old revoked token pruned, err=%v", err)
	}
	if _, err := h.queries.GetOAuthTokenByID(ctx, "tok-keep"); err != nil {
		t.Fatalf("expected active token kept, err=%v", err)
	}
}

func TestAuthSessionMCPFields(t *testing.T) {
	t.Run("disabled omits mcp_url", func(t *testing.T) {
		h := newOAuthTestHarness(t, "production", false, "https://ledger.example.com", nil, auth.OAuthConfig{})
		req := httptest.NewRequest(http.MethodGet, "/api/auth/session", nil)
		rec := httptest.NewRecorder()
		h.router.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("session status = %d, want 200", rec.Code)
		}
		var raw map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &raw); err != nil {
			t.Fatalf("decode session JSON: %v", err)
		}
		if enabled, ok := raw["mcp_enabled"].(bool); !ok || enabled {
			t.Fatalf("mcp_enabled = %#v, want false", raw["mcp_enabled"])
		}
		if _, exists := raw["mcp_url"]; exists {
			t.Fatalf("expected mcp_url omitted when disabled, got %#v", raw["mcp_url"])
		}
	})

	t.Run("enabled returns normalized publicURL plus /mcp", func(t *testing.T) {
		h := newOAuthTestHarness(t, "production", true, "https://ledger.example.com/", nil, auth.OAuthConfig{})
		req := httptest.NewRequest(http.MethodGet, "/api/auth/session", nil)
		rec := httptest.NewRecorder()
		h.router.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("session status = %d, want 200", rec.Code)
		}
		var raw map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &raw); err != nil {
			t.Fatalf("decode session JSON: %v", err)
		}
		if enabled, ok := raw["mcp_enabled"].(bool); !ok || !enabled {
			t.Fatalf("mcp_enabled = %#v, want true", raw["mcp_enabled"])
		}
		if got, _ := raw["mcp_url"].(string); got != "https://ledger.example.com/mcp" {
			t.Fatalf("mcp_url = %#v, want %q", raw["mcp_url"], "https://ledger.example.com/mcp")
		}
	})

	t.Run("enabled with empty publicURL omits mcp_url", func(t *testing.T) {
		h := newOAuthTestHarness(t, "development", true, "", nil, auth.OAuthConfig{})
		req := httptest.NewRequest(http.MethodGet, "/api/auth/session", nil)
		rec := httptest.NewRecorder()
		h.router.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("session status = %d, want 200", rec.Code)
		}
		var raw map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &raw); err != nil {
			t.Fatalf("decode session JSON: %v", err)
		}
		if enabled, ok := raw["mcp_enabled"].(bool); !ok || !enabled {
			t.Fatalf("mcp_enabled = %#v, want true", raw["mcp_enabled"])
		}
		if _, exists := raw["mcp_url"]; exists {
			t.Fatalf("expected mcp_url omitted when publicURL is empty, got %#v", raw["mcp_url"])
		}
	})
}
