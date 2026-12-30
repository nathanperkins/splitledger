package bdd_test

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/cucumber/godog"

	"github.com/nathanperkins/splitledger/internal/auth"
)

func registerMCPOAuthSecuritySteps(ctx *godog.ScenarioContext, sc *scenarioContext) {
	// Discovery / DCR / Authorize / Security
	ctx.Step(`^an unauthenticated client requests "GET ([^"]+)"$`, sc.whenUnauthGET)
	ctx.Step(`^an unauthenticated client requests "POST ([^"]+)"$`, sc.whenUnauthPOST)
	ctx.Step(`^an unauthenticated client fetches OAuth discovery metadata$`, sc.whenFetchBothDiscoveryMetadata)
	ctx.Step(`^both well-known endpoints advertise logo_uri "([^"]*)"$`, sc.thenBothDiscoveryAdvertiseLogoURI)
	ctx.Step(`^the response status is (\d+)$`, sc.thenMCPStatus)
	ctx.Step(`^the response status is (\d+) and no Location header is returned$`, sc.thenMCPStatusNoLocation)
	ctx.Step(`^the response status is (\d+) with an opaque client_id$`, sc.thenMCPStatusOpaqueClientID)
	ctx.Step(`^the response status is (\d+) with error "([^"]*)"$`, sc.thenMCPStatusWithError)
	ctx.Step(`^the response status is (\d+) and "([^"]*)"'s token remains active$`, sc.thenMCPStatusAndClientTokenActive)
	ctx.Step(`^the response status is (\d+) and JSON contains resource "([^"]*)" and authorization_servers "([^"]*)"$`, sc.thenProtectedResourceMeta)
	ctx.Step(`^the response status is (\d+) and JSON advertises response_types_supported "([^"]*)", code_challenge_methods_supported "([^"]*)", registration_endpoint "([^"]*)", and scopes "([^"]*)"$`, sc.thenAuthServerMeta)

	ctx.Step(`^a client posts to "/oauth/register" with redirect_uri "([^"]*)"$`, sc.whenDCRPost)
	ctx.Step(`^"ENV" is "([^"]*)" and a client posts to "/oauth/register" with redirect_uri "([^"]*)"$`, sc.whenEnvDCRPost)
	ctx.Step(`^a dynamically registered client with redirect_uri "([^"]*)"$`, sc.givenDCRPublicClient)
	ctx.Step(`^a dynamically registered public client with redirect_uri "([^"]*)"$`, sc.givenDCRPublicClient)
	ctx.Step(`^a dynamically registered confidential client with redirect_uri "([^"]*)"$`, sc.givenDCRConfidentialClient)
	ctx.Step(`^two dynamically registered confidential clients "([^"]*)" and "([^"]*)"$`, sc.givenTwoConfidentialClients)
	ctx.Step(`^"([^"]*)" holds an active OAuth grant with access_token and refresh_token$`, sc.givenClientHoldsActiveGrant)
	ctx.Step(`^a client requests "GET /oauth/authorize" with an unknown client_id and redirect_uri "([^"]*)"$`, sc.whenAuthorizeUnknownClient)
	ctx.Step(`^a client requests "GET /oauth/authorize" with an unregistered redirect_uri "([^"]*)"$`, sc.whenAuthorizeUnregisteredRedirect)
	ctx.Step(`^a client requests "GET /oauth/authorize" with code_challenge_method "([^"]*)"$`, sc.whenAuthorizeChallengeMethod)
	ctx.Step(`^a client requests "GET /oauth/authorize" with resource "([^"]*)"$`, sc.whenAuthorizeResource)
	ctx.Step(`^an unauthenticated browser hits "GET /oauth/authorize" with valid PKCE parameters$`, sc.whenUnauthBrowserAuthorize)
	ctx.Step(`^SplitLedger stores a server-side pending auth record and redirects to "/api/auth/google/login" without a freeform return_to URL$`, sc.thenPendingAuthAndLoginRedirect)
	ctx.Step(`^submitting "POST /oauth/authorize/decision" with an invalid or missing CSRF token returns 403$`, sc.thenDecisionInvalidCSRFReturns403)

	// Session isolation, origin, maintenance
	ctx.Step(`^"([^"]*)" holds a valid web "splitledger_session" cookie$`, sc.givenUserHoldsWebSession)
	ctx.Step(`^a request is sent to "POST /mcp" with only the "splitledger_session" cookie and no Bearer token$`, sc.whenPostMCPCookieOnly)
	ctx.Step(`^the "WWW-Authenticate" header includes resource_metadata "([^"]*)"$`, sc.thenWWWAuthIncludesResourceMeta)
	ctx.Step(`^"([^"]*)" holds a valid Bearer access token with scope "([^"]*)"$`, sc.givenUserHoldsBearerToken)
	ctx.Step(`^a request is sent to "POST /mcp" with Origin "([^"]*)" and the Bearer token$`, sc.whenPostMCPWithOrigin)
	ctx.Step(`^maintenance mode is enabled$`, sc.givenMaintenanceModeEnabled)
	ctx.Step(`^a request is sent to "POST /mcp" with the Bearer token$`, sc.whenPostMCPWithBearer)
}

func (sc *scenarioContext) whenUnauthGET(path string) error {
	_, _, err := sc.mcpRawRequest(http.MethodGet, path, nil, nil)
	return err
}

func (sc *scenarioContext) whenUnauthPOST(path string) error {
	_, _, err := sc.mcpRawRequest(http.MethodPost, path, bytes.NewReader([]byte(`{}`)), map[string]string{
		"Content-Type": "application/json",
	})
	return err
}

func (sc *scenarioContext) whenFetchBothDiscoveryMetadata() error {
	if _, _, err := sc.mcpRawRequest(http.MethodGet, "/.well-known/oauth-protected-resource", nil, nil); err != nil {
		return err
	}
	if sc.lastStatus != http.StatusOK {
		return fmt.Errorf("protected resource metadata status = %d", sc.lastStatus)
	}
	sc.mcp().lastProtectedMeta = sc.mcp().lastJSON

	if _, _, err := sc.mcpRawRequest(http.MethodGet, "/.well-known/oauth-authorization-server", nil, nil); err != nil {
		return err
	}
	if sc.lastStatus != http.StatusOK {
		return fmt.Errorf("auth server metadata status = %d", sc.lastStatus)
	}
	sc.mcp().lastAuthSrvMeta = sc.mcp().lastJSON
	return nil
}

func (sc *scenarioContext) thenBothDiscoveryAdvertiseLogoURI(want string) error {
	if got := sc.mcp().lastProtectedMeta["logo_uri"]; got != want {
		return fmt.Errorf("protected-resource logo_uri = %v, want %q", got, want)
	}
	if got := sc.mcp().lastAuthSrvMeta["logo_uri"]; got != want {
		return fmt.Errorf("authorization-server logo_uri = %v, want %q", got, want)
	}
	return nil
}

func (sc *scenarioContext) thenMCPStatus(want int) error {
	if sc.lastStatus != want {
		return fmt.Errorf("status = %d, want %d (body=%s)", sc.lastStatus, want, string(sc.lastBody))
	}
	return nil
}

func (sc *scenarioContext) thenMCPStatusNoLocation(want int) error {
	if err := sc.thenMCPStatus(want); err != nil {
		return err
	}
	if loc := sc.mcp().lastRedirectLoc; loc != "" {
		return fmt.Errorf("expected no Location header, got %q", loc)
	}
	return nil
}

func (sc *scenarioContext) thenMCPStatusOpaqueClientID(want int) error {
	if err := sc.thenMCPStatus(want); err != nil {
		return err
	}
	cid, _ := sc.mcp().lastJSON["client_id"].(string)
	if strings.TrimSpace(cid) == "" {
		return fmt.Errorf("missing client_id in %v", sc.mcp().lastJSON)
	}
	return nil
}

func (sc *scenarioContext) thenMCPStatusWithError(want int, wantErr string) error {
	if err := sc.thenMCPStatus(want); err != nil {
		return err
	}
	gotErr, _ := sc.mcp().lastJSON["error"].(string)
	if gotErr != wantErr {
		return fmt.Errorf("error = %q, want %q (body=%s)", gotErr, wantErr, string(sc.lastBody))
	}
	return nil
}

func (sc *scenarioContext) thenMCPStatusAndClientTokenActive(want int, clientName string) error {
	if err := sc.thenMCPStatus(want); err != nil {
		return err
	}
	cli := sc.mcp().clients[clientName]
	if cli == nil {
		return fmt.Errorf("unknown client %q", clientName)
	}
	res, err := sc.callMCPTool(cli.accessToken, "list_groups", map[string]any{})
	if err != nil {
		return err
	}
	if res.httpStatus != http.StatusOK || res.isError {
		return fmt.Errorf("expected %q token still active, got status=%d isError=%v body=%s", clientName, res.httpStatus, res.isError, res.rawBody)
	}
	return nil
}

func (sc *scenarioContext) thenProtectedResourceMeta(want int, resource, authSrv string) error {
	if err := sc.thenMCPStatus(want); err != nil {
		return err
	}
	if got := sc.mcp().lastJSON["resource"]; got != resource {
		return fmt.Errorf("resource = %v, want %q", got, resource)
	}
	asList, _ := sc.mcp().lastJSON["authorization_servers"].([]any)
	if len(asList) == 0 || asList[0] != authSrv {
		return fmt.Errorf("authorization_servers = %v, want [%q]", asList, authSrv)
	}
	return nil
}

func (sc *scenarioContext) thenAuthServerMeta(want int, respType, challengeMethod, regEndpoint, scopesCSV string) error {
	if err := sc.thenMCPStatus(want); err != nil {
		return err
	}
	j := sc.mcp().lastJSON
	if j["registration_endpoint"] != regEndpoint {
		return fmt.Errorf("registration_endpoint = %v, want %q", j["registration_endpoint"], regEndpoint)
	}
	checkContains := func(key, wantVal string) error {
		arr, _ := j[key].([]any)
		for _, item := range arr {
			if item == wantVal {
				return nil
			}
		}
		return fmt.Errorf("%s = %v, missing %q", key, arr, wantVal)
	}
	if err := checkContains("response_types_supported", respType); err != nil {
		return err
	}
	if err := checkContains("code_challenge_methods_supported", challengeMethod); err != nil {
		return err
	}
	for _, s := range strings.Split(scopesCSV, ",") {
		if err := checkContains("scopes_supported", strings.TrimSpace(s)); err != nil {
			return err
		}
	}
	return nil
}

func (sc *scenarioContext) whenDCRPost(redirectURI string) error {
	_, err := sc.registerClientViaDCR(redirectURI, auth.OAuthAuthMethodNone)
	return err
}

func (sc *scenarioContext) whenEnvDCRPost(env, redirectURI string) error {
	sc.env = env
	if err := sc.restartRouterKeepingState(); err != nil {
		return err
	}
	_, err := sc.registerClientViaDCR(redirectURI, auth.OAuthAuthMethodNone)
	return err
}

func (sc *scenarioContext) givenDCRPublicClient(redirectURI string) error {
	cli, err := sc.registerClientViaDCR(redirectURI, auth.OAuthAuthMethodNone)
	if err != nil {
		return err
	}
	if cli == nil {
		return fmt.Errorf("DCR public client failed (%d): %s", sc.lastStatus, string(sc.lastBody))
	}
	return nil
}

func (sc *scenarioContext) givenDCRConfidentialClient(redirectURI string) error {
	cli, err := sc.registerClientViaDCR(redirectURI, auth.OAuthAuthMethodPost)
	if err != nil {
		return err
	}
	if cli == nil {
		return fmt.Errorf("DCR confidential client failed (%d): %s", sc.lastStatus, string(sc.lastBody))
	}
	return nil
}

func (sc *scenarioContext) givenTwoConfidentialClients(nameA, nameB string) error {
	a, err := sc.registerClientViaDCR("https://oauth-redirect.googleusercontent.com/r/splitledger", auth.OAuthAuthMethodPost)
	if err != nil || a == nil {
		return fmt.Errorf("register %s failed: %v (%d %s)", nameA, err, sc.lastStatus, string(sc.lastBody))
	}
	b, err := sc.registerClientViaDCR("https://oauth-redirect.googleusercontent.com/r/splitledger", auth.OAuthAuthMethodPost)
	if err != nil || b == nil {
		return fmt.Errorf("register %s failed: %v (%d %s)", nameB, err, sc.lastStatus, string(sc.lastBody))
	}
	sc.mcp().clients[nameA] = a
	sc.mcp().clients[nameB] = b
	return nil
}

func (sc *scenarioContext) givenClientHoldsActiveGrant(clientName string) error {
	cli := sc.mcp().clients[clientName]
	if cli == nil {
		return fmt.Errorf("unknown client %q", clientName)
	}
	alex, err := sc.userByName("Alex")
	if err != nil {
		return err
	}
	gid, at, rt, err := sc.seedMCPGrantForUser(cli.id, alex.ID, "ledger:read ledger:write")
	if err != nil {
		return err
	}
	cli.grantID = gid
	cli.accessToken = at
	cli.refreshToken = rt
	return nil
}

func (sc *scenarioContext) authorizeURL(clientID, redirectURI, challenge, method, resource, scope string) string {
	q := url.Values{}
	q.Set("response_type", "code")
	q.Set("client_id", clientID)
	q.Set("redirect_uri", redirectURI)
	q.Set("code_challenge", challenge)
	q.Set("code_challenge_method", method)
	q.Set("state", "st_bdd_123")
	q.Set("scope", scope)
	if resource != "" {
		q.Set("resource", resource)
	}
	return "/oauth/authorize?" + q.Encode()
}

func (sc *scenarioContext) whenAuthorizeUnknownClient(redirectURI string) error {
	ch := pkceChallenge("verifier-abcdefghijklmnopqrstuvwxyz-0123456789")
	_, _, err := sc.mcpRawRequest(http.MethodGet, sc.authorizeURL("unknown_client", redirectURI, ch, "S256", sc.publicURL+"/mcp", "ledger:read"), nil, nil)
	return err
}

func (sc *scenarioContext) whenAuthorizeUnregisteredRedirect(redirectURI string) error {
	cli := sc.mcp().activeClient
	ch := pkceChallenge("verifier-abcdefghijklmnopqrstuvwxyz-0123456789")
	_, _, err := sc.mcpRawRequest(http.MethodGet, sc.authorizeURL(cli.id, redirectURI, ch, "S256", sc.publicURL+"/mcp", "ledger:read"), nil, nil)
	return err
}

func (sc *scenarioContext) whenAuthorizeChallengeMethod(method string) error {
	cli := sc.mcp().activeClient
	_, _, err := sc.mcpRawRequest(http.MethodGet, sc.authorizeURL(cli.id, cli.redirectURI, "plainchallenge", method, sc.publicURL+"/mcp", "ledger:read"), nil, nil)
	return err
}

func (sc *scenarioContext) whenAuthorizeResource(resource string) error {
	cli := sc.mcp().activeClient
	ch := pkceChallenge("verifier-abcdefghijklmnopqrstuvwxyz-0123456789")
	_, _, err := sc.mcpRawRequest(http.MethodGet, sc.authorizeURL(cli.id, cli.redirectURI, ch, "S256", resource, "ledger:read"), nil, nil)
	return err
}

func (sc *scenarioContext) whenUnauthBrowserAuthorize() error {
	cli := sc.mcp().activeClient
	ch := pkceChallenge("verifier-abcdefghijklmnopqrstuvwxyz-0123456789")
	_, _, err := sc.mcpRawRequest(http.MethodGet, sc.authorizeURL(cli.id, cli.redirectURI, ch, "S256", sc.publicURL+"/mcp", "ledger:read ledger:write"), nil, nil)
	return err
}

func (sc *scenarioContext) thenPendingAuthAndLoginRedirect() error {
	if sc.lastStatus != http.StatusFound && sc.lastStatus != http.StatusTemporaryRedirect && sc.lastStatus != http.StatusSeeOther {
		return fmt.Errorf("expected redirect, got %d (body=%s)", sc.lastStatus, string(sc.lastBody))
	}
	loc := sc.mcp().lastRedirectLoc
	if !strings.HasPrefix(loc, "/api/auth/google/login") {
		return fmt.Errorf("redirect Location = %q, want prefix /api/auth/google/login", loc)
	}
	if strings.Contains(loc, "return_to") {
		return fmt.Errorf("redirect Location must not contain return_to: %q", loc)
	}
	var count int
	if err := sc.sqlDB.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM oauth_pending_auths`).Scan(&count); err != nil {
		return err
	}
	if count == 0 {
		return fmt.Errorf("expected server-side oauth_pending_auths row")
	}
	return nil
}

func (sc *scenarioContext) thenDecisionInvalidCSRFReturns403() error {
	alex, err := sc.userByName("Alex")
	if err != nil {
		return err
	}
	sessCookie, err := sc.cookieFor(alex.ID)
	if err != nil {
		return err
	}
	cli := sc.mcp().activeClient
	ch := pkceChallenge("verifier-abcdefghijklmnopqrstuvwxyz-0123456789")
	authResp, authBody, err := sc.mcpRawRequest(http.MethodGet, sc.authorizeURL(cli.id, cli.redirectURI, ch, "S256", sc.publicURL+"/mcp", "ledger:read ledger:write"), nil, nil, sessCookie)
	if err != nil {
		return err
	}
	if authResp.StatusCode != http.StatusOK {
		return fmt.Errorf("GET /oauth/authorize consent page = %d: %s", authResp.StatusCode, string(authBody))
	}
	pm := bddHiddenPendingRe.FindStringSubmatch(string(authBody))
	if len(pm) != 2 {
		return fmt.Errorf("missing pending_auth_id in consent page: %s", string(authBody))
	}
	var csrfCookie *http.Cookie
	for _, c := range authResp.Cookies() {
		if c.Name == auth.OAuthConsentCSRFCookieName {
			csrfCookie = c
			break
		}
	}
	if csrfCookie == nil {
		return fmt.Errorf("missing consent CSRF cookie")
	}

	for _, tc := range []struct {
		label string
		csrf  string
	}{
		{"wrong csrf_token", "invalid_csrf"},
		{"missing csrf_token", ""},
	} {
		form := url.Values{}
		form.Set("decision", "allow")
		form.Set("pending_auth_id", pm[1])
		if tc.csrf != "" {
			form.Set("csrf_token", tc.csrf)
		}
		_, _, err = sc.mcpRawRequest(http.MethodPost, "/oauth/authorize/decision", strings.NewReader(form.Encode()), map[string]string{
			"Content-Type": "application/x-www-form-urlencoded",
		}, sessCookie, csrfCookie)
		if err != nil {
			return err
		}
		if sc.lastStatus != http.StatusForbidden {
			return fmt.Errorf("%s status = %d, want 403 (body=%s)", tc.label, sc.lastStatus, string(sc.lastBody))
		}
	}
	return nil
}

func (sc *scenarioContext) givenUserHoldsWebSession(userName string) error {
	u, err := sc.userByName(userName)
	if err != nil {
		return err
	}
	c, err := sc.cookieFor(u.ID)
	if err != nil {
		return err
	}
	sc.mcp().lastSessionCookie = c
	return nil
}

func (sc *scenarioContext) whenPostMCPCookieOnly() error {
	_, _, err := sc.postMCPJSONRPC("", map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "tools/list",
	}, nil, sc.mcp().lastSessionCookie)
	return err
}

func (sc *scenarioContext) thenWWWAuthIncludesResourceMeta(wantURL string) error {
	hdr := sc.lastResp.Header.Get("WWW-Authenticate")
	if !strings.Contains(hdr, wantURL) {
		return fmt.Errorf("WWW-Authenticate = %q, missing %q", hdr, wantURL)
	}
	return nil
}

func (sc *scenarioContext) givenUserHoldsBearerToken(userName, scope string) error {
	_, _, err := sc.ensureDefaultMCPClient(userName, scope)
	return err
}

func (sc *scenarioContext) whenPostMCPWithOrigin(origin string) error {
	_, _, err := sc.postMCPJSONRPC(sc.mcp().lastAccessToken, map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "tools/list",
	}, map[string]string{"Origin": origin})
	return err
}

func (sc *scenarioContext) givenMaintenanceModeEnabled() error {
	sc.adminEmails = []string{"alex@example.com"}
	if err := sc.restartRouterKeepingState(); err != nil {
		return err
	}
	alex, err := sc.userByName("Alex")
	if err != nil {
		return err
	}
	code, body, _, err := sc.do(http.MethodPut, "/api/admin/maintenance", map[string]any{
		"enabled":                   true,
		"message":                   "Scheduled maintenance",
		"expected_duration_minutes": 15,
	}, alex.ID)
	if err != nil {
		return err
	}
	if code != http.StatusOK {
		return fmt.Errorf("enable maintenance mode failed (%d): %s", code, string(body))
	}
	return nil
}

func (sc *scenarioContext) whenPostMCPWithBearer() error {
	_, _, err := sc.postMCPJSONRPC(sc.mcp().lastAccessToken, map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "tools/list",
	}, nil)
	return err
}
