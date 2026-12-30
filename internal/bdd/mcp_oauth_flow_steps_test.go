package bdd_test

import (
	"context"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/cucumber/godog"

	"github.com/nathanperkins/splitledger/internal/auth"
)

func registerMCPOAuthFlowSteps(ctx *godog.ScenarioContext, sc *scenarioContext) {
	// Full OAuth 2.1 PKCE flows & token management
	ctx.Step(`^"([^"]*)" completes Google sign-in and approves scopes "([^"]*)" on the consent page$`, sc.whenUserApprovesConsent)
	ctx.Step(`^the client exchanges the authorization code at "/oauth/token" with an invalid PKCE "code_verifier"$`, sc.whenExchangeCodeInvalidVerifier)
	ctx.Step(`^the client exchanges the authorization code at "/oauth/token" with the matching PKCE "code_verifier"$`, sc.whenExchangeCodeValidVerifier)
	ctx.Step(`^"/oauth/token" rejects it with error "([^"]*)"$`, sc.thenOAuthTokenRejectsError)
	ctx.Step(`^the response returns an access_token expiring in (\d+) seconds and a refresh_token$`, sc.thenTokenResponseExpiresAndRefresh)
	ctx.Step(`^only SHA-256 hashes of the authorization code, access_token, and refresh_token are stored in SQLite$`, sc.thenOnlySHA256HashesInSQLite)
	ctx.Step(`^the client refreshes using the refresh_token$`, sc.whenClientRefreshes)
	ctx.Step(`^"/oauth/token" returns a new access_token \(invalidating the prior access_token\) and the exact same refresh_token with an extended 90-day expiry$`, sc.thenConfidentialNonRotatingRefresh)
	ctx.Step(`^the client replays the original authorization code$`, sc.whenClientReplaysAuthCode)
	ctx.Step(`^"/oauth/token" rejects it with error "([^"]*)" and revokes the previously issued grant$`, sc.thenReplayRejectedAndGrantRevoked)
	ctx.Step(`^the public client exchanges its authorization code and refreshes using its refresh_token$`, sc.whenPublicClientExchangesAndRefreshes)
	ctx.Step(`^the public client receives a new rotated refresh_token and the prior refresh_token is rejected with "([^"]*)"$`, sc.thenPublicClientRotatedRefresh)
	ctx.Step(`^"([^"]*)" calls "POST /oauth/revoke" with "([^"]*)"'s token$`, sc.whenClientRevokesOthersToken)
	ctx.Step(`^"([^"]*)" calls "POST /oauth/token" refresh with the wrong client_secret$`, sc.whenClientRefreshesWrongSecret)
	ctx.Step(`^"([^"]*)" holds an active OAuth grant "([^"]*)" with access_token and refresh_token$`, sc.givenUserHoldsNamedGrant)
	ctx.Step(`^"([^"]*)" calls "DELETE /api/auth/oauth-apps/([^"]*)" with a valid web session$`, sc.whenUserDeletesOAuthAppGrant)
	ctx.Step(`^calling MCP tool "([^"]*)" with the revoked access_token returns (\d+)$`, sc.thenCallingToolRevokedReturns)
	ctx.Step(`^refreshing with the revoked refresh_token at "/oauth/token" fails with "([^"]*)"$`, sc.thenRefreshRevokedFails)
}

func (sc *scenarioContext) whenUserApprovesConsent(userName, scopes string) error {
	u, err := sc.userByName(userName)
	if err != nil {
		return err
	}
	sessCookie, err := sc.cookieFor(u.ID)
	if err != nil {
		return err
	}
	cli := sc.mcp().activeClient
	verifier := "bdd-pkce-verifier-0123456789-abcdefghijklmnopqrstuvwxyz"
	challenge := pkceChallenge(verifier)
	cli.codeVerifier = verifier
	cli.challenge = challenge
	sc.mcp().lastVerifier = verifier

	resp, data, err := sc.mcpRawRequest(http.MethodGet, sc.authorizeURL(cli.id, cli.redirectURI, challenge, "S256", sc.publicURL+"/mcp", scopes), nil, nil, sessCookie)
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("GET /oauth/authorize consent = %d: %s", resp.StatusCode, string(data))
	}
	pm := bddHiddenPendingRe.FindStringSubmatch(string(data))
	cm := bddHiddenCSRFRe.FindStringSubmatch(string(data))
	if len(pm) != 2 || len(cm) != 2 {
		return fmt.Errorf("missing hidden consent form fields: %s", string(data))
	}
	var csrfCookie *http.Cookie
	for _, c := range resp.Cookies() {
		if c.Name == auth.OAuthConsentCSRFCookieName {
			csrfCookie = c
			break
		}
	}
	if csrfCookie == nil {
		return fmt.Errorf("missing consent CSRF cookie")
	}

	form := url.Values{}
	form.Set("decision", "allow")
	form.Set("pending_auth_id", pm[1])
	form.Set("csrf_token", cm[1])
	if strings.Contains(scopes, "ledger:write") {
		form.Set("scope_write", "ledger:write")
	}
	decResp, decBody, err := sc.mcpRawRequest(http.MethodPost, "/oauth/authorize/decision", strings.NewReader(form.Encode()), map[string]string{
		"Content-Type": "application/x-www-form-urlencoded",
	}, sessCookie, csrfCookie)
	if err != nil {
		return err
	}
	if decResp.StatusCode != http.StatusOK {
		return fmt.Errorf("POST /oauth/authorize/decision = %d: %s", decResp.StatusCode, string(decBody))
	}
	mm := bddMetaRefreshRe.FindStringSubmatch(string(decBody))
	am := bddContinueHrefRe.FindStringSubmatch(string(decBody))
	if len(mm) != 2 || len(am) != 2 || mm[1] != am[1] {
		return fmt.Errorf("unexpected consent redirect HTML: %s", string(decBody))
	}
	ru, err := url.Parse(html.UnescapeString(mm[1]))
	if err != nil {
		return err
	}
	code := ru.Query().Get("code")
	if code == "" {
		return fmt.Errorf("missing code in redirect URL %q", ru.String())
	}
	cli.authCode = code
	sc.mcp().lastAuthCode = code
	return nil
}

func (sc *scenarioContext) postOAuthToken(form url.Values) error {
	_, _, err := sc.mcpRawRequest(http.MethodPost, "/oauth/token", strings.NewReader(form.Encode()), map[string]string{
		"Content-Type": "application/x-www-form-urlencoded",
	})
	return err
}

func (sc *scenarioContext) whenExchangeCodeInvalidVerifier() error {
	cli := sc.mcp().activeClient
	form := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {cli.authCode},
		"redirect_uri":  {cli.redirectURI},
		"client_id":     {cli.id},
		"code_verifier": {"wrong-verifier-0123456789-abcdefghijklmnopqrstuvwxyz"},
	}
	if cli.secret != "" {
		form.Set("client_secret", cli.secret)
	}
	return sc.postOAuthToken(form)
}

func (sc *scenarioContext) whenExchangeCodeValidVerifier() error {
	cli := sc.mcp().activeClient
	form := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {cli.authCode},
		"redirect_uri":  {cli.redirectURI},
		"client_id":     {cli.id},
		"code_verifier": {cli.codeVerifier},
	}
	if cli.secret != "" {
		form.Set("client_secret", cli.secret)
	}
	if err := sc.postOAuthToken(form); err != nil {
		return err
	}
	if sc.lastStatus == http.StatusOK {
		cli.accessToken, _ = sc.mcp().lastJSON["access_token"].(string)
		cli.refreshToken, _ = sc.mcp().lastJSON["refresh_token"].(string)
		sc.mcp().lastAccessToken = cli.accessToken
		sc.mcp().lastRefreshToken = cli.refreshToken
	}
	return nil
}

func (sc *scenarioContext) thenOAuthTokenRejectsError(wantErr string) error {
	if sc.lastStatus != http.StatusBadRequest && sc.lastStatus != http.StatusUnauthorized {
		return fmt.Errorf("/oauth/token status = %d, want 400/401 (body=%s)", sc.lastStatus, string(sc.lastBody))
	}
	if got, _ := sc.mcp().lastJSON["error"].(string); got != wantErr {
		return fmt.Errorf("/oauth/token error = %q, want %q", got, wantErr)
	}
	return nil
}

func (sc *scenarioContext) thenTokenResponseExpiresAndRefresh(wantExp int) error {
	if sc.lastStatus != http.StatusOK {
		return fmt.Errorf("/oauth/token status = %d: %s", sc.lastStatus, string(sc.lastBody))
	}
	if got, _ := sc.mcp().lastJSON["expires_in"].(float64); int(got) != wantExp {
		return fmt.Errorf("expires_in = %v, want %d", got, wantExp)
	}
	if sc.mcp().lastAccessToken == "" || sc.mcp().lastRefreshToken == "" {
		return fmt.Errorf("expected access_token and refresh_token in %v", sc.mcp().lastJSON)
	}
	return nil
}

func (sc *scenarioContext) thenOnlySHA256HashesInSQLite() error {
	cli := sc.mcp().activeClient
	ctx := context.Background()
	for _, check := range []struct {
		query string
		raw   string
		label string
	}{
		{`SELECT COUNT(*) FROM oauth_auth_codes WHERE code_hash = ?`, cli.authCode, "auth_code"},
		{`SELECT COUNT(*) FROM oauth_tokens WHERE access_token_hash = ?`, cli.accessToken, "access_token"},
		{`SELECT COUNT(*) FROM oauth_tokens WHERE refresh_token_hash = ?`, cli.refreshToken, "refresh_token"},
	} {
		var hashedCount, rawCount int
		if err := sc.sqlDB.QueryRowContext(ctx, check.query, sha256Hex(check.raw)).Scan(&hashedCount); err != nil {
			return err
		}
		if err := sc.sqlDB.QueryRowContext(ctx, check.query, check.raw).Scan(&rawCount); err != nil {
			return err
		}
		if hashedCount != 1 || rawCount != 0 {
			return fmt.Errorf("%s hash check failed: hashed=%d raw=%d", check.label, hashedCount, rawCount)
		}
	}
	return nil
}

func (sc *scenarioContext) whenClientRefreshes() error {
	cli := sc.mcp().activeClient
	sc.mcp().priorAccessToken = cli.accessToken
	sc.mcp().priorRefreshToken = cli.refreshToken
	form := url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {cli.refreshToken},
		"client_id":     {cli.id},
	}
	if cli.secret != "" {
		form.Set("client_secret", cli.secret)
	}
	if err := sc.postOAuthToken(form); err != nil {
		return err
	}
	if sc.lastStatus == http.StatusOK {
		cli.accessToken, _ = sc.mcp().lastJSON["access_token"].(string)
		cli.refreshToken, _ = sc.mcp().lastJSON["refresh_token"].(string)
		sc.mcp().lastAccessToken = cli.accessToken
		sc.mcp().lastRefreshToken = cli.refreshToken
	}
	return nil
}

func (sc *scenarioContext) thenConfidentialNonRotatingRefresh() error {
	if sc.lastStatus != http.StatusOK {
		return fmt.Errorf("refresh failed (%d): %s", sc.lastStatus, string(sc.lastBody))
	}
	m := sc.mcp()
	if m.lastAccessToken == m.priorAccessToken {
		return fmt.Errorf("expected new access_token on refresh")
	}
	if m.lastRefreshToken != m.priorRefreshToken {
		return fmt.Errorf("expected confidential client refresh_token to remain unchanged")
	}
	// Prior access token must now return 401.
	res, err := sc.callMCPTool(m.priorAccessToken, "list_groups", map[string]any{})
	if err != nil {
		return err
	}
	if res.httpStatus != http.StatusUnauthorized {
		return fmt.Errorf("prior access_token status = %d, want 401", res.httpStatus)
	}
	// Refresh token expiry extended to ~90 days.
	var expStr string
	if err := sc.sqlDB.QueryRowContext(context.Background(), `SELECT refresh_expires_at FROM oauth_tokens WHERE refresh_token_hash = ?`, sha256Hex(m.lastRefreshToken)).Scan(&expStr); err != nil {
		return err
	}
	exp, err := time.Parse(time.RFC3339, expStr)
	if err != nil {
		return err
	}
	if days := time.Until(exp).Hours() / 24; days < 88 || days > 91 {
		return fmt.Errorf("refresh_token expires in %.1f days, want ~90", days)
	}
	return nil
}

func (sc *scenarioContext) whenClientReplaysAuthCode() error {
	return sc.whenExchangeCodeValidVerifier()
}

func (sc *scenarioContext) thenReplayRejectedAndGrantRevoked(wantErr string) error {
	if err := sc.thenOAuthTokenRejectsError(wantErr); err != nil {
		return err
	}
	res, err := sc.callMCPTool(sc.mcp().lastAccessToken, "list_groups", map[string]any{})
	if err != nil {
		return err
	}
	if res.httpStatus != http.StatusUnauthorized {
		return fmt.Errorf("expected grant revoked after code replay, got HTTP %d", res.httpStatus)
	}
	return nil
}

func (sc *scenarioContext) whenPublicClientExchangesAndRefreshes() error {
	if err := sc.whenExchangeCodeValidVerifier(); err != nil {
		return err
	}
	if sc.lastStatus != http.StatusOK {
		return fmt.Errorf("public client code exchange failed (%d): %s", sc.lastStatus, string(sc.lastBody))
	}
	return sc.whenClientRefreshes()
}

func (sc *scenarioContext) thenPublicClientRotatedRefresh(wantErr string) error {
	if sc.lastStatus != http.StatusOK {
		return fmt.Errorf("public client refresh failed (%d): %s", sc.lastStatus, string(sc.lastBody))
	}
	m := sc.mcp()
	cli := m.activeClient
	if m.lastRefreshToken == m.priorRefreshToken {
		return fmt.Errorf("expected public client refresh_token to rotate")
	}
	form := url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {m.priorRefreshToken},
		"client_id":     {cli.id},
	}
	if err := sc.postOAuthToken(form); err != nil {
		return err
	}
	return sc.thenOAuthTokenRejectsError(wantErr)
}

func (sc *scenarioContext) whenClientRevokesOthersToken(callerName, targetName string) error {
	caller := sc.mcp().clients[callerName]
	target := sc.mcp().clients[targetName]
	form := url.Values{
		"token":         {target.accessToken},
		"client_id":     {caller.id},
		"client_secret": {caller.secret},
	}
	_, _, err := sc.mcpRawRequest(http.MethodPost, "/oauth/revoke", strings.NewReader(form.Encode()), map[string]string{
		"Content-Type": "application/x-www-form-urlencoded",
	})
	return err
}

func (sc *scenarioContext) whenClientRefreshesWrongSecret(clientName string) error {
	cli := sc.mcp().clients[clientName]
	form := url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {cli.refreshToken},
		"client_id":     {cli.id},
		"client_secret": {"wrong-secret"},
	}
	return sc.postOAuthToken(form)
}

func (sc *scenarioContext) givenUserHoldsNamedGrant(userName, alias string) error {
	gid, _, err := sc.ensureDefaultMCPClient(userName, "ledger:read ledger:write")
	if err != nil {
		return err
	}
	sc.mcp().grantIDByAlias[alias] = gid
	return nil
}

func (sc *scenarioContext) whenUserDeletesOAuthAppGrant(userName, alias string) error {
	u, err := sc.userByName(userName)
	if err != nil {
		return err
	}
	gid := sc.mcp().grantIDByAlias[alias]
	if gid == "" {
		return fmt.Errorf("unknown grant alias %q", alias)
	}
	code, body, _, err := sc.do(http.MethodDelete, "/api/auth/oauth-apps/"+gid, nil, u.ID)
	if err != nil {
		return err
	}
	if code != http.StatusOK && code != http.StatusNoContent {
		return fmt.Errorf("DELETE oauth-apps failed (%d): %s", code, string(body))
	}
	return nil
}

func (sc *scenarioContext) thenCallingToolRevokedReturns(toolName string, wantStatus int) error {
	res, err := sc.callMCPTool(sc.mcp().lastAccessToken, toolName, map[string]any{})
	if err != nil {
		return err
	}
	if res.httpStatus != wantStatus {
		return fmt.Errorf("%s status = %d, want %d", toolName, res.httpStatus, wantStatus)
	}
	return nil
}

func (sc *scenarioContext) thenRefreshRevokedFails(wantErr string) error {
	cli := sc.mcp().clients["default"]
	form := url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {sc.mcp().lastRefreshToken},
		"client_id":     {cli.id},
	}
	if err := sc.postOAuthToken(form); err != nil {
		return err
	}
	return sc.thenOAuthTokenRejectsError(wantErr)
}
