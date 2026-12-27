package bdd_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/cucumber/godog"

	"github.com/nathanperkins/splitledger/internal/api"
	"github.com/nathanperkins/splitledger/internal/auth"
	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
)

type mcpOAuthClientInfo struct {
	id           string
	secret       string
	name         string
	redirectURI  string
	authMethod   string
	grantID      string
	accessToken  string
	refreshToken string
	authCode     string
	codeVerifier string
	challenge    string
}

type mcpToolCallResult struct {
	contentText string
	body        map[string]any
	isError     bool
	httpStatus  int
	rawBody     string
	headers     http.Header
}

type mcpToolListEntry struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Annotations map[string]any `json:"annotations"`
}

type mcpResourceEntry struct {
	URI      string `json:"uri"`
	Name     string `json:"name"`
	MIMEType string `json:"mimeType"`
}

type mcpScenarioState struct {
	clients               map[string]*mcpOAuthClientInfo
	activeClient          *mcpOAuthClientInfo
	tokensByUser          map[string]string
	grantIDByAlias        map[string]string
	tokensByGrant         map[string][2]string // grantID -> [access, refresh]
	startupErr            error
	lastResp              *http.Response
	lastRespBody          []byte
	lastJSON              map[string]any
	lastRedirectLoc       string
	lastAuthCode          string
	lastVerifier          string
	lastAccessToken       string
	lastRefreshToken      string
	priorAccessToken      string
	priorRefreshToken     string
	lastPendingAuthID     string
	lastCSRFToken         string
	lastCSRFCookie        *http.Cookie
	lastSessionCookie     *http.Cookie
	lastTool              mcpToolCallResult
	lastTools             []mcpToolListEntry
	lastResources         []mcpResourceEntry
	lastProtectedMeta     map[string]any
	lastAuthSrvMeta       map[string]any
	lastExpenseID         string
	lastExpenseURL        string
	lastRecurringID       string
	lastItemIDs           map[string]string
	lastExpenseMonth      string
	lastExpenseTitle      string
	toolWindowErrs        map[string]mcpToolCallResult
	oldExpenseID          string
	recentExpenseID       string
	agentExpenseName      string
	agentClientName       string
	agentGrantID          string
	secondExpenseID       string
	pendingSettlementDays int
	lastTargetGroupID     string
}

func (sc *scenarioContext) resetMCPState() {
	sc.mcpEnabled = false
	sc.publicURL = ""
	sc.mcpHistoryDays = 0
	sc.mcpIconURL = ""
	sc.spaDistDir = ""
	sc.allowedEmails = nil
	sc.adminEmails = nil
	sc.mcpState = &mcpScenarioState{
		clients:        make(map[string]*mcpOAuthClientInfo),
		tokensByUser:   make(map[string]string),
		grantIDByAlias: make(map[string]string),
		tokensByGrant:  make(map[string][2]string),
		lastItemIDs:    make(map[string]string),
		toolWindowErrs: make(map[string]mcpToolCallResult),
	}
}

func (sc *scenarioContext) mcp() *mcpScenarioState {
	if sc.mcpState == nil {
		sc.resetMCPState()
	}
	return sc.mcpState
}

var (
	bddHiddenPendingRe = regexp.MustCompile(`name="pending_auth_id"\s+value="([^"]+)"`)
	bddHiddenCSRFRe    = regexp.MustCompile(`name="csrf_token"\s+value="([^"]+)"`)
	bddMetaRefreshRe   = regexp.MustCompile(`<meta\s+http-equiv="refresh"\s+content="0;url=([^"]+)"`)
	bddContinueHrefRe  = regexp.MustCompile(`<a\s+class="btn-continue"\s+href="([^"]+)"`)
)

func sha256Hex(v string) string {
	sum := sha256.Sum256([]byte(v))
	return hex.EncodeToString(sum[:])
}

func pkceChallenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func (sc *scenarioContext) mcpRawRequest(method, path string, body io.Reader, headers map[string]string, cookies ...*http.Cookie) (*http.Response, []byte, error) {
	req, err := http.NewRequest(method, sc.server.URL+path, body)
	if err != nil {
		return nil, nil, err
	}
	req.Host = "ledger.example.com"
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	for _, c := range cookies {
		if c != nil {
			req.AddCookie(c)
		}
	}
	resp, err := sc.client.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, nil, err
	}
	sc.lastStatus = resp.StatusCode
	sc.lastBody = data
	sc.lastResp = resp
	m := sc.mcp()
	m.lastResp = resp
	m.lastRespBody = data
	m.lastRedirectLoc = resp.Header.Get("Location")
	var decoded map[string]any
	if json.Unmarshal(data, &decoded) == nil {
		m.lastJSON = decoded
	} else {
		m.lastJSON = nil
	}
	return resp, data, nil
}

func (sc *scenarioContext) postMCPJSONRPC(token string, body map[string]any, headers map[string]string, cookies ...*http.Cookie) (*http.Response, []byte, error) {
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, nil, err
	}
	h := map[string]string{
		"Content-Type":         "application/json",
		"Accept":               "application/json, text/event-stream",
		"Mcp-Protocol-Version": "2025-11-25",
	}
	if token != "" {
		h["Authorization"] = "Bearer " + token
	}
	for k, v := range headers {
		h[k] = v
	}
	return sc.mcpRawRequest(http.MethodPost, "/mcp", bytes.NewReader(raw), h, cookies...)
}

func (sc *scenarioContext) callMCPTool(token, name string, args map[string]any) (mcpToolCallResult, error) {
	resp, data, err := sc.postMCPJSONRPC(token, map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      name,
			"arguments": args,
		},
	}, nil)
	if err != nil {
		return mcpToolCallResult{}, err
	}
	res := mcpToolCallResult{
		httpStatus: resp.StatusCode,
		rawBody:    string(data),
		headers:    resp.Header.Clone(),
	}
	if resp.StatusCode != http.StatusOK {
		sc.mcp().lastTool = res
		return res, nil
	}
	var rpc struct {
		Result struct {
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
			IsError bool `json:"isError"`
		} `json:"result"`
		Error *struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(data, &rpc); err != nil {
		return res, fmt.Errorf("decode rpc response for %s: %w (body=%s)", name, err, string(data))
	}
	if rpc.Error != nil {
		res.isError = true
		res.contentText = rpc.Error.Message
		sc.mcp().lastTool = res
		return res, nil
	}
	res.isError = rpc.Result.IsError
	if len(rpc.Result.Content) > 0 {
		res.contentText = rpc.Result.Content[0].Text
		var parsed map[string]any
		if json.Unmarshal([]byte(res.contentText), &parsed) == nil {
			res.body = parsed
		}
	}
	sc.mcp().lastTool = res
	return res, nil
}

func (sc *scenarioContext) seedOAuthClient(name, redirectURI, authMethod string) (*mcpOAuthClientInfo, error) {
	ctx := context.Background()
	id := "cli_" + db.NewID()
	secretHash := ""
	rawSecret := ""
	if authMethod != auth.OAuthAuthMethodNone {
		rawSecret = "sec_" + db.NewID()
		secretHash = sha256Hex(rawSecret)
	}
	redirJSON, _ := json.Marshal([]string{redirectURI})
	_, err := sc.queries.CreateOAuthClient(ctx, sqlc.CreateOAuthClientParams{
		ID:                      id,
		ClientName:              name,
		ClientSecretHash:        sql.NullString{String: secretHash, Valid: secretHash != ""},
		RedirectUrisJson:        string(redirJSON),
		GrantTypesJson:          `["authorization_code","refresh_token"]`,
		Scope:                   "ledger:read ledger:write",
		TokenEndpointAuthMethod: authMethod,
		CreatedAt:               db.NowRFC3339(),
	})
	if err != nil {
		return nil, err
	}
	cli := &mcpOAuthClientInfo{
		id:          id,
		secret:      rawSecret,
		name:        name,
		redirectURI: redirectURI,
		authMethod:  authMethod,
	}
	sc.mcp().clients[name] = cli
	sc.mcp().activeClient = cli
	return cli, nil
}

func (sc *scenarioContext) seedMCPGrantForUser(clientID, userID, scope string) (grantID, accessToken, refreshToken string, err error) {
	ctx := context.Background()
	now := time.Now().UTC()
	grantID = "gr_" + db.NewID()
	accessToken = "sl_at_" + db.NewID()
	refreshToken = "sl_rt_" + db.NewID()
	_, err = sc.queries.CreateOAuthToken(ctx, sqlc.CreateOAuthTokenParams{
		ID:               grantID,
		ClientID:         clientID,
		UserID:           userID,
		Scope:            scope,
		AccessTokenHash:  sha256Hex(accessToken),
		RefreshTokenHash: sql.NullString{String: sha256Hex(refreshToken), Valid: true},
		AccessExpiresAt:  now.Add(time.Hour).Format(time.RFC3339),
		RefreshExpiresAt: now.Add(90 * 24 * time.Hour).Format(time.RFC3339),
		CreatedAt:        now.Format(time.RFC3339),
	})
	if err != nil {
		return "", "", "", err
	}
	return grantID, accessToken, refreshToken, nil
}

func (sc *scenarioContext) ensureDefaultMCPClient(userName, scope string) (string, string, error) {
	u, err := sc.userByName(userName)
	if err != nil {
		return "", "", err
	}
	cli, ok := sc.mcp().clients["default"]
	if !ok {
		cli, err = sc.seedOAuthClient("default", "https://oauth-redirect.googleusercontent.com/r/splitledger", auth.OAuthAuthMethodNone)
		if err != nil {
			return "", "", err
		}
	}
	grantID, at, rt, err := sc.seedMCPGrantForUser(cli.id, u.ID, scope)
	if err != nil {
		return "", "", err
	}
	sc.mcp().tokensByUser[userName] = at
	sc.mcp().tokensByGrant[grantID] = [2]string{at, rt}
	sc.mcp().lastAccessToken = at
	sc.mcp().lastRefreshToken = rt
	return grantID, at, nil
}

func (sc *scenarioContext) registerClientViaDCR(redirectURI, authMethod string) (*mcpOAuthClientInfo, error) {
	payload := map[string]any{
		"client_name":   "DCR Test Client",
		"redirect_uris": []string{redirectURI},
		"grant_types":   []string{"authorization_code", "refresh_token"},
	}
	if authMethod != "" {
		payload["token_endpoint_auth_method"] = authMethod
	}
	raw, _ := json.Marshal(payload)
	_, data, err := sc.mcpRawRequest(http.MethodPost, "/oauth/register", bytes.NewReader(raw), map[string]string{
		"Content-Type": "application/json",
	})
	if err != nil {
		return nil, err
	}
	if sc.lastStatus != http.StatusCreated {
		return nil, nil
	}
	var reg struct {
		ClientID                string `json:"client_id"`
		ClientSecret            string `json:"client_secret"`
		ClientName              string `json:"client_name"`
		TokenEndpointAuthMethod string `json:"token_endpoint_auth_method"`
	}
	if err := json.Unmarshal(data, &reg); err != nil {
		return nil, err
	}
	cli := &mcpOAuthClientInfo{
		id:          reg.ClientID,
		secret:      reg.ClientSecret,
		name:        reg.ClientName,
		redirectURI: redirectURI,
		authMethod:  reg.TokenEndpointAuthMethod,
	}
	sc.mcp().clients[reg.ClientID] = cli
	sc.mcp().activeClient = cli
	return cli, nil
}

func (sc *scenarioContext) seedDatedExpense(groupID, payerID, payee, dateISO string, amountMinor int64, tags []string, settledDateISO string) (string, error) {
	rows, err := sc.queries.ListGroupMembers(context.Background(), groupID)
	if err != nil {
		return "", fmt.Errorf("list group members for seed expense: %w", err)
	}
	participants := make([]string, 0, len(rows))
	for _, m := range rows {
		participants = append(participants, m.ID)
	}
	var created api.ExpenseDetailDTO
	payload := map[string]any{
		"payee":           payee,
		"description":     payee,
		"expense_date":    dateISO,
		"amount_minor":    amountMinor,
		"paid_by_user_id": payerID,
		"split_mode":      "equal",
		"participants":    participants,
	}
	if len(tags) > 0 {
		payload["tags"] = tags
	}
	code, body, err := sc.doJSON(http.MethodPost, "/api/groups/"+groupID+"/expenses", payload, payerID, &created)
	if err != nil {
		return "", err
	}
	if code != http.StatusCreated {
		return "", fmt.Errorf("seed expense %q failed (%d): %s", payee, code, string(body))
	}
	sc.expensesByDesc[payee] = created.ID
	if settledDateISO != "" {
		// Create settlement explicitly if requested by caller.
		_ = settledDateISO
	}
	return created.ID, nil
}

func registerMCPSteps(ctx *godog.ScenarioContext, sc *scenarioContext) {
	// Background / config
	ctx.Step(`^a group "([^"]*)" with primary currency "([^"]*)" and default split "([^"]*)" and members:$`, sc.givenMCPGroupDefaultSplit)
	ctx.Step(`^a group "([^"]*)" with primary currency "([^"]*)" and members "([^"]*)" and "([^"]*)"$`, sc.givenGroupWithCurrencyTwoMembers)
	ctx.Step(`^"MCP_ENABLED" is "([^"]*)" and "PUBLIC_URL" is "([^"]*)"$`, sc.givenMCPEnabledAndPublicURL)
	ctx.Step(`^"MCP_ENABLED" is "([^"]*)" and the SPA fallback is mounted$`, sc.givenMCPDisabledWithSPA)
	ctx.Step(`^"ENV" is "([^"]*)" and "MCP_ENABLED" is "([^"]*)" and "PUBLIC_URL" is "([^"]*)"$`, sc.givenEnvMCPEnabledPublicURL)
	ctx.Step(`^"ALLOWED_EMAILS" is "([^"]*)"$`, sc.givenAllowedEmails)
	ctx.Step(`^"ALLOWED_EMAILS" is updated to "([^"]*)"$`, sc.whenAllowedEmailsUpdated)
	ctx.Step(`^"MCP_HISTORY_DAYS" is "([^"]*)"$`, sc.givenMCPHistoryDays)
	ctx.Step(`^"MCP_ICON_URL" is "([^"]*)"$`, sc.givenMCPIconURL)
	ctx.Step(`^the server validates startup configuration$`, sc.whenValidateStartupConfig)
	ctx.Step(`^startup fails with an error requiring an HTTPS PUBLIC_URL$`, sc.thenStartupFailsHTTPS)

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

	// Read-only scope & group isolation
	ctx.Step(`^"([^"]*)" unchecked "ledger:write" on the OAuth consent page and approved only "([^"]*)"$`, sc.givenUserHoldsBearerToken)
	ctx.Step(`^Gemini calls MCP "tools/list" with ([^']+)'s token$`, sc.whenGeminiListsToolsForUser)
	ctx.Step(`^read tools like "([^"]*)" and "([^"]*)" are listed$`, sc.thenToolsListed)
	ctx.Step(`^write tools like "([^"]*)" and "([^"]*)" are omitted$`, sc.thenToolsOmitted)
	ctx.Step(`^Gemini calls MCP tool "([^"]*)" with ([^']+)'s read-only token$`, sc.whenGeminiCallsAddExpensesReadOnly)
	ctx.Step(`^the call fails with an "([^"]*)" error and no expense is created$`, sc.thenCallFailsWithErrorNoExpense)
	ctx.Step(`^"([^"]*)" invokes MCP tool "([^"]*)"$`, sc.whenUserInvokesTool)
	ctx.Step(`^a group "([^"]*)" containing only "([^"]*)"$`, sc.givenSoloGroup)
	ctx.Step(`^"([^"]*)" calls MCP tool "([^"]*)" for "([^"]*)"$`, sc.whenUserCallsToolForGroup)
	ctx.Step(`^the tool returns a forbidden error$`, sc.thenToolReturnsForbidden)
	ctx.Step(`^no tool exposes statement import drafts, receipt image binaries, avatars, push subscriptions, group invites, admin maintenance, or hard deletes$`, sc.thenNoExcludedSurfacesExposed)

	// Core add_expenses / itemized / JPY / annotations / restore
	ctx.Step(`^"([^"]*)" calls MCP tool "add_expenses" on "([^"]*)" with payee "([^"]*)", amount "([^"]*)", currency "([^"]*)", date "([^"]*)", paid_by "([^"]*)"$`, sc.whenMCPAddExpense)
	ctx.Step(`^an expense is created with amount_minor (\d+), split_mode "([^"]*)", Alex owed (\d+), and Sam owed (\d+)$`, sc.thenMCPExpenseCreatedSplit)
	ctx.Step(`^the tool result includes a deep link "https://ledger\.example\.com/groups/<groupId>/expenses/<expenseId>"$`, sc.thenMCPResultHasDeepLink)
	ctx.Step(`^"([^"]*)" calls MCP tool "add_expenses" again with the same payee, amount, currency, and date without "force: true"$`, sc.whenMCPAddDuplicateNoForce)
	ctx.Step(`^no duplicate expense is created and the result reports status "([^"]*)" with the existing match$`, sc.thenMCPPossibleDuplicate)
	ctx.Step(`^"([^"]*)" retries with "force: true"$`, sc.whenMCPAddDuplicateForce)
	ctx.Step(`^a second expense is created with amount_minor (\d+)$`, sc.thenMCPSecondExpenseCreated)
	ctx.Step(`^"([^"]*)" calls MCP tool "add_expenses" on "([^"]*)" with split_mode "itemized", payee "([^"]*)", amount "([^"]*)", currency "([^"]*)", date "([^"]*)", paid_by "([^"]*)", tax "([^"]*)", tip "([^"]*)", and items:$`, sc.whenMCPAddItemized)
	ctx.Step(`^an itemized expense is created with amount_minor (\d+), Alex owed (\d+), and Sam owed (\d+)$`, sc.thenMCPItemizedCreated)
	ctx.Step(`^the tool returns a validation error and no expense is created$`, sc.thenMCPValidationErrorNoExpense)
	ctx.Step(`^the tool returns a validation error$`, sc.thenMCPValidationError)
	ctx.Step(`^the tool returns an error explaining Venmo links are USD-only$`, sc.thenMCPVenmoUSDOnlyError)
	ctx.Step(`^Gemini inspects MCP tool annotations$`, sc.whenGeminiInspectsToolAnnotations)
	ctx.Step(`^read tools have readOnlyHint true and write tools (.+) have destructiveHint true$`, sc.thenWriteToolDestructiveAnnotations)
	ctx.Step(`^idempotent write tools (.+) have idempotentHint true$`, sc.thenIdempotentWriteTools)
	ctx.Step(`^"restore_expenses" has destructiveHint false and idempotentHint true$`, sc.thenRestoreAnnotations)
	ctx.Step(`^"([^"]*)" creates an expense via "add_expenses", soft-deletes it via "delete_expenses", restores it twice via "restore_expenses"$`, sc.whenMCPCreateDeleteRestoreTwice)
	ctx.Step(`^both restore calls succeed without error, the expense is active, and the actions appear in the group's activity log attributed to "([^"]*)"$`, sc.thenBothRestoresSucceedAndLogged)

	// Windowing (@window)
	ctx.Step(`^"([^"]*)" has a settled expense "([^"]*)" dated (\d+) days ago and a settled expense "([^"]*)" dated (\d+) days ago$`, sc.givenTwoSettledExpensesDaysAgo)
	ctx.Step(`^"([^"]*)" settled up (\d+) days ago$`, sc.givenUserSettledDaysAgo)
	ctx.Step(`^"([^"]*)" has an open-cycle expense "([^"]*)" dated (\d+) days ago and a pre-settlement expense "([^"]*)" dated (\d+) days ago$`, sc.givenOpenAndPreSettlementExpenses)
	ctx.Step(`^"([^"]*)" calls MCP tool "search_expenses" on "([^"]*)"$`, sc.whenMCPSearchExpenses)
	ctx.Step(`^"([^"]*)" is returned with mcp_window metadata including includes_open_cycle true$`, sc.thenSearchReturnedWithWindowMeta)
	ctx.Step(`^"([^"]*)" is omitted$`, sc.thenSearchOmitted)
	ctx.Step(`^"([^"]*)" is returned$`, sc.thenSearchReturned)
	ctx.Step(`^"([^"]*)" is returned \(paginated within per-call limits\)$`, sc.thenSearchReturned)
	ctx.Step(`^"get_group_summary" returns exact net balances summing to zero$`, sc.thenMCPGroupSummaryZeroSum)
	ctx.Step(`^the tool returns an "outside_mcp_window" error containing the PWA deep link$`, sc.thenOutsideWindowWithDeepLink)
	ctx.Step(`^"([^"]*)" calls MCP tool "update_expenses", "delete_expenses", "restore_expenses", "add_refunds", or "add_comments" for "([^"]*)"$`, sc.whenMCPFiveWritesOutOfWindow)
	ctx.Step(`^each tool returns an "outside_mcp_window" error and modifies nothing$`, sc.thenEachToolOutsideWindow)
	ctx.Step(`^a new group "([^"]*)" with members "([^"]*)" and "([^"]*)" and no settlement checkpoints$`, sc.givenTwoPersonGroup)
	ctx.Step(`^"([^"]*)" has an unsettled expense "([^"]*)" dated (\d+) days ago$`, sc.givenUnsettledExpenseDaysAgo)
	ctx.Step(`^"([^"]*)" has a settled expense "([^"]*)" dated (\d+) days ago tagged "([^"]*)"$`, sc.givenSettledExpenseDaysAgoTagged)
	ctx.Step(`^"([^"]*)" calls MCP tool "get_monthly_spending" for the month containing "([^"]*)"$`, sc.whenMCPMonthlySpendingForExpense)
	ctx.Step(`^the aggregated spending totals include "([^"]*)" for that month with no line-item descriptions, payees, or notes$`, sc.thenMonthlySpendingAggregatedNoPII)
	ctx.Step(`^calling MCP tool "search_expenses" for that same month omits "([^"]*)"$`, sc.thenSearchSameMonthOmits)

	// New Milestone 0.8 / 0.9 MCP scenarios
	ctx.Step(`^"([^"]*)" calls MCP tool "add_expenses" with proportional shipping "([^"]*)" and negative coupon "([^"]*)" on "([^"]*)"$`, sc.whenMCPAddProportionalAndNegative)
	ctx.Step(`^the MCP itemized expense total is (\d+) with Alex owed (\d+) and Sam owed (\d+)$`, sc.thenMCPItemizedCreated)
	ctx.Step(`^"([^"]*)" calls MCP tool "update_expenses" preserving item IDs without specifying allocation_mode$`, sc.whenMCPUpdatePreservingItemIDs)
	ctx.Step(`^the proportional and negative items preserve allocation_mode "([^"]*)"$`, sc.thenProportionalModePreserved)
	ctx.Step(`^"([^"]*)" calls MCP tool "add_expenses" with a proportional item carrying assigned_to or a negative item carrying category$`, sc.whenMCPAddBadProportionalOrNegative)
	ctx.Step(`^"([^"]*)" calls MCP tool "add_expenses" with split_mode "personal", amount "([^"]*)", tax "([^"]*)", and unassigned items$`, sc.whenMCPAddPersonalWithItems)
	ctx.Step(`^an expense is created with split_mode "personal" and 100% owed by "([^"]*)"$`, sc.thenMCPExpensePersonal100Pct)
	ctx.Step(`^"([^"]*)" calls MCP tool "add_expenses" with split_mode "personal" and an assigned item$`, sc.whenMCPAddPersonalAssignedItem)
	ctx.Step(`^"([^"]*)" creates an MCP expense "([^"]*)" with tags "([^"]*)" and metadata "([^"]*)"="([^"]*)"$`, sc.whenMCPCreateWithTagsAndMeta)
	ctx.Step(`^"([^"]*)" calls MCP tool "update_expenses" with tags_add "([^"]*)", tags_remove "([^"]*)", metadata_set "([^"]*)"="([^"]*)", and metadata_remove "([^"]*)"$`, sc.whenMCPUpdateCollectionFields)
	ctx.Step(`^"([^"]*)" has tags "([^"]*)" and metadata "([^"]*)"="([^"]*)"$`, sc.thenExpenseHasTagsAndMeta)
	ctx.Step(`^"([^"]*)" calls MCP tool "update_expenses" combining tags and tags_add$`, sc.whenMCPUpdateConflictingTags)
	ctx.Step(`^"([^"]*)" calls MCP tool "update_group_categories" adding "([^"]*)" without category_icons$`, sc.whenMCPUpdateCategoriesNoIcon)
	ctx.Step(`^"([^"]*)" calls MCP tool "update_group_categories" adding "([^"]*)" with category_icons "([^"]*)"$`, sc.whenMCPUpdateCategoriesWithIcon)
	ctx.Step(`^"([^"]*)" categories include "([^"]*)" with icon "([^"]*)"$`, sc.thenGroupCategoriesIncludeIcon)
	ctx.Step(`^"([^"]*)" calls MCP tool "create_recurring_bills" linking "([^"]*)"$`, sc.whenMCPCreateRecurringLinking)
	ctx.Step(`^the new recurring bill reports 1 linked instance for "([^"]*)"$`, sc.thenRecurringReportsOneLinked)
	ctx.Step(`^"([^"]*)" holds an active MCP client named "([^"]*)" with scope "([^"]*)"$`, sc.givenNamedMCPClient)
	ctx.Step(`^"([^"]*)" calls MCP tool "add_expenses" via "([^"]*)" for "([^"]*)"$`, sc.whenMCPAddExpenseViaNamedClient)
	ctx.Step(`^"([^"]*)" revokes the "([^"]*)" OAuth grant$`, sc.whenRevokeNamedGrant)
	ctx.Step(`^the group activity log filtered by source "([^"]*)" still shows "([^"]*)" with oauth_client_name "([^"]*)"$`, sc.thenActivityLogShowsMCPProvenance)
	ctx.Step(`^Gemini calls MCP "resources/list" and reads a card resource$`, sc.whenGeminiListsAndReadsUIResources)
	ctx.Step(`^all 6 ui:// card resources are listed and readable as "([^"]*)"$`, sc.thenAll6UIResourcesReadable)
}

func (sc *scenarioContext) givenMCPGroupDefaultSplit(name, currency, defaultSplit string, tbl *godog.Table) error {
	sc.mcpEnabled = true
	sc.publicURL = "https://ledger.example.com"
	sc.allowedEmails = []string{"alex@example.com", "sam@example.com"}
	if err := sc.restartRouterKeepingState(); err != nil {
		return err
	}
	var memberIDs []string
	for _, row := range tbl.Rows[1:] {
		u, err := sc.ensureUser(row.Cells[0].Value, row.Cells[1].Value, row.Cells[2].Value, row.Cells[3].Value)
		if err != nil {
			return err
		}
		memberIDs = append(memberIDs, u.ID)
	}
	var created api.GroupDetailDTO
	code, body, err := sc.doJSON(http.MethodPost, "/api/groups", map[string]any{
		"name":               name,
		"currency":           currency,
		"default_split_mode": defaultSplit,
		"member_ids":         memberIDs[1:],
	}, memberIDs[0], &created)
	if err != nil {
		return err
	}
	if code != http.StatusCreated {
		return fmt.Errorf("create group %q failed (%d): %s", name, code, string(body))
	}
	sc.groupsByName[name] = created.ID
	sc.activeGroup = created.ID
	sc.activeUserID = memberIDs[0]
	return nil
}

func (sc *scenarioContext) givenMCPEnabledAndPublicURL(rawEnabled, pubURL string) error {
	sc.mcpEnabled = strings.EqualFold(rawEnabled, "true")
	sc.publicURL = pubURL
	return sc.restartRouterKeepingState()
}

func (sc *scenarioContext) givenMCPDisabledWithSPA(rawEnabled string) error {
	sc.mcpEnabled = strings.EqualFold(rawEnabled, "true")
	dir := sc.t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte("<html><body>SPA</body></html>"), 0o600); err != nil {
		return err
	}
	sc.spaDistDir = dir
	return sc.restartRouterKeepingState()
}

func (sc *scenarioContext) givenEnvMCPEnabledPublicURL(env, rawEnabled, pubURL string) error {
	sc.env = env
	sc.mcpEnabled = strings.EqualFold(rawEnabled, "true")
	sc.publicURL = pubURL
	return nil
}

func (sc *scenarioContext) givenAllowedEmails(raw string) error {
	var emails []string
	for _, p := range strings.Split(raw, ",") {
		if t := strings.TrimSpace(p); t != "" {
			emails = append(emails, t)
		}
	}
	sc.allowedEmails = emails
	return sc.restartRouterKeepingState()
}

func (sc *scenarioContext) whenAllowedEmailsUpdated(raw string) error {
	return sc.givenAllowedEmails(raw)
}

func (sc *scenarioContext) givenMCPHistoryDays(raw string) error {
	var days int
	if _, err := fmt.Sscanf(raw, "%d", &days); err != nil {
		return err
	}
	sc.mcpHistoryDays = days
	return sc.restartRouterKeepingState()
}

func (sc *scenarioContext) givenMCPIconURL(raw string) error {
	sc.mcpIconURL = raw
	return sc.restartRouterKeepingState()
}

func (sc *scenarioContext) whenValidateStartupConfig() error {
	rawEnabled := "false"
	if sc.mcpEnabled {
		rawEnabled = "true"
	}
	_, err := api.ResolveMCPConfig(sc.env, rawEnabled, sc.publicURL, "", auth.OAuthConfig{})
	sc.mcp().startupErr = err
	return nil
}

func (sc *scenarioContext) thenStartupFailsHTTPS() error {
	err := sc.mcp().startupErr
	if err == nil {
		return fmt.Errorf("expected startup error requiring https PUBLIC_URL, got nil")
	}
	if !strings.Contains(strings.ToLower(err.Error()), "https") {
		return fmt.Errorf("startup error = %q, expected mention of https", err.Error())
	}
	return nil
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

func (sc *scenarioContext) whenGeminiListsToolsForUser(userName string) error {
	tok := sc.mcp().tokensByUser[userName]
	if tok == "" {
		tok = sc.mcp().lastAccessToken
	}
	resp, data, err := sc.postMCPJSONRPC(tok, map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "tools/list",
	}, nil)
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("tools/list status = %d: %s", resp.StatusCode, string(data))
	}
	var rpc struct {
		Result struct {
			Tools []mcpToolListEntry `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal(data, &rpc); err != nil {
		return err
	}
	sc.mcp().lastTools = rpc.Result.Tools
	return nil
}

func (sc *scenarioContext) toolNames() []string {
	out := make([]string, 0, len(sc.mcp().lastTools))
	for _, t := range sc.mcp().lastTools {
		out = append(out, t.Name)
	}
	return out
}

func (sc *scenarioContext) thenToolsListed(t1, t2 string) error {
	names := sc.toolNames()
	if !slices.Contains(names, t1) || !slices.Contains(names, t2) {
		return fmt.Errorf("tools %v missing %q or %q", names, t1, t2)
	}
	return nil
}

func (sc *scenarioContext) thenToolsOmitted(t1, t2 string) error {
	names := sc.toolNames()
	if slices.Contains(names, t1) || slices.Contains(names, t2) {
		return fmt.Errorf("tools %v should omit %q and %q", names, t1, t2)
	}
	return nil
}

func (sc *scenarioContext) whenGeminiCallsAddExpensesReadOnly(toolName, userName string) error {
	tok := sc.mcp().tokensByUser[userName]
	_, err := sc.callMCPTool(tok, toolName, map[string]any{
		"group_id": sc.activeGroup,
		"expenses": []map[string]any{
			{"payee": "Blocked", "amount": "10.00", "currency": "USD", "date": time.Now().UTC().Format("2006-01-02"), "paid_by": userName},
		},
	})
	return err
}

func (sc *scenarioContext) thenCallFailsWithErrorNoExpense(wantErr string) error {
	res := sc.mcp().lastTool
	if !res.isError && res.httpStatus == http.StatusOK {
		return fmt.Errorf("expected error %q, got success: %s", wantErr, res.contentText)
	}
	if !strings.Contains(res.contentText, wantErr) && !strings.Contains(res.rawBody, wantErr) {
		return fmt.Errorf("expected error %q, got content=%q raw=%q", wantErr, res.contentText, res.rawBody)
	}
	var count int
	if err := sc.sqlDB.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM expenses WHERE group_id = ?`, sc.activeGroup).Scan(&count); err != nil {
		return err
	}
	if count != 0 {
		return fmt.Errorf("expected 0 expenses created, got %d", count)
	}
	return nil
}

func (sc *scenarioContext) whenUserInvokesTool(userName, toolName string) error {
	tok := sc.mcp().tokensByUser[userName]
	res, err := sc.callMCPTool(tok, toolName, map[string]any{})
	if err != nil {
		return err
	}
	sc.lastStatus = res.httpStatus
	return nil
}

func (sc *scenarioContext) givenSoloGroup(groupName, ownerName string) error {
	owner, err := sc.userByName(ownerName)
	if err != nil {
		return err
	}
	var created api.GroupDetailDTO
	code, body, err := sc.doJSON(http.MethodPost, "/api/groups", map[string]any{
		"name":       groupName,
		"currency":   "USD",
		"member_ids": []string{},
	}, owner.ID, &created)
	if err != nil {
		return err
	}
	if code != http.StatusCreated {
		return fmt.Errorf("create solo group failed (%d): %s", code, string(body))
	}
	sc.groupsByName[groupName] = created.ID
	return nil
}

func (sc *scenarioContext) whenUserCallsToolForGroup(userName, toolName, target string) error {
	tok := sc.mcp().tokensByUser[userName]
	if toolName == "get_expense_detail" {
		eid, ok := sc.expensesByDesc[target]
		if !ok {
			return fmt.Errorf("unknown expense %q", target)
		}
		_, err := sc.callMCPTool(tok, toolName, map[string]any{"group_id": sc.activeGroup, "expense_id": eid})
		return err
	}
	gid, ok := sc.groupsByName[target]
	if !ok {
		return fmt.Errorf("unknown group %q", target)
	}
	args := map[string]any{"group_id": gid}
	if toolName == "get_venmo_settle_link" {
		u, err := sc.userByName(userName)
		if err != nil {
			return err
		}
		members, err := sc.queries.ListGroupMembers(context.Background(), gid)
		if err != nil {
			return err
		}
		var recipient string
		for _, m := range members {
			if m.ID != u.ID {
				recipient = m.Name
				break
			}
		}
		if recipient == "" {
			return fmt.Errorf("no counterparty member found in group %q", target)
		}
		args["to_member"] = recipient
	}
	_, err := sc.callMCPTool(tok, toolName, args)
	return err
}

func (sc *scenarioContext) thenToolReturnsForbidden() error {
	res := sc.mcp().lastTool
	if !res.isError {
		return fmt.Errorf("expected forbidden tool error, got success: %s", res.contentText)
	}
	if !strings.Contains(strings.ToLower(res.contentText), "forbidden") {
		return fmt.Errorf("expected forbidden error, got %q", res.contentText)
	}
	return nil
}

func (sc *scenarioContext) thenNoExcludedSurfacesExposed() error {
	banned := []string{"import", "draft", "receipt", "avatar", "push", "invite", "maintenance", "hard_delete", "purge"}
	for _, name := range sc.toolNames() {
		lower := strings.ToLower(name)
		for _, bad := range banned {
			if strings.Contains(lower, bad) {
				return fmt.Errorf("excluded surface exposed via MCP tool %q (matched %q)", name, bad)
			}
		}
	}
	return nil
}

func parseQuotedList(raw string) []string {
	re := regexp.MustCompile(`"([^"]+)"`)
	matches := re.FindAllStringSubmatch(raw, -1)
	out := make([]string, 0, len(matches))
	for _, m := range matches {
		out = append(out, m[1])
	}
	return out
}

func (sc *scenarioContext) whenMCPAddExpense(userName, groupName, payee, amount, currency, dateISO, paidBy string) error {
	tok := sc.mcp().tokensByUser[userName]
	gid, ok := sc.groupsByName[groupName]
	if !ok {
		return fmt.Errorf("unknown group %q", groupName)
	}
	sc.mcp().lastTargetGroupID = gid
	res, err := sc.callMCPTool(tok, "add_expenses", map[string]any{
		"group_id": gid,
		"expenses": []map[string]any{
			{"payee": payee, "amount": amount, "currency": currency, "date": dateISO, "paid_by": paidBy},
		},
	})
	if err != nil {
		return err
	}
	if !res.isError {
		if results, _ := res.body["results"].([]any); len(results) > 0 {
			if first, ok := results[0].(map[string]any); ok {
				if exp, ok := first["expense"].(map[string]any); ok {
					if id, _ := exp["id"].(string); id != "" {
						sc.mcp().lastExpenseID = id
					}
					if u, _ := exp["url"].(string); u != "" {
						sc.mcp().lastExpenseURL = u
					}
				}
				if u, _ := first["url"].(string); u != "" {
					sc.mcp().lastExpenseURL = u
				}
			}
		}
	}
	return nil
}

func (sc *scenarioContext) extractFirstExpenseMap() (map[string]any, error) {
	res := sc.mcp().lastTool
	if res.isError {
		return nil, fmt.Errorf("MCP tool failed: %s", res.contentText)
	}
	results, _ := res.body["results"].([]any)
	if len(results) == 0 {
		return nil, fmt.Errorf("no results in %v", res.body)
	}
	first, _ := results[0].(map[string]any)
	exp, _ := first["expense"].(map[string]any)
	if exp == nil {
		return nil, fmt.Errorf("no expense object in %v", first)
	}
	return exp, nil
}

func (sc *scenarioContext) thenMCPExpenseCreatedSplit(wantMinor int64, wantMode string, alexOwed, samOwed int64) error {
	exp, err := sc.extractFirstExpenseMap()
	if err != nil {
		return err
	}
	if int64(exp["amount_minor"].(float64)) != wantMinor || exp["split_mode"] != wantMode {
		return fmt.Errorf("expense = (%v, %v), want (%d, %s)", exp["amount_minor"], exp["split_mode"], wantMinor, wantMode)
	}
	alex, _ := sc.userByName("Alex")
	sam, _ := sc.userByName("Sam")
	owed := map[string]int64{}
	for _, s := range exp["splits"].([]any) {
		sm := s.(map[string]any)
		owed[sm["user_id"].(string)] = int64(sm["owed_minor"].(float64))
	}
	if owed[alex.ID] != alexOwed || owed[sam.ID] != samOwed {
		return fmt.Errorf("owed = %v, want alex=%d sam=%d", owed, alexOwed, samOwed)
	}
	return nil
}

func (sc *scenarioContext) thenMCPResultHasDeepLink() error {
	want := fmt.Sprintf("https://ledger.example.com/groups/%s/expenses/%s", sc.activeGroup, sc.mcp().lastExpenseID)
	if !strings.Contains(sc.mcp().lastTool.contentText, want) {
		return fmt.Errorf("expected deep link %q in %s", want, sc.mcp().lastTool.contentText)
	}
	return nil
}

func (sc *scenarioContext) whenMCPAddDuplicateNoForce(userName string) error {
	return sc.whenMCPAddExpense(userName, "Household", "Trader Joe's", "42.50", "USD", "2026-12-20", userName)
}

func (sc *scenarioContext) thenMCPPossibleDuplicate(wantStatus string) error {
	results, ok := sc.mcp().lastTool.body["results"].([]any)
	if !ok || len(results) == 0 {
		return fmt.Errorf("expected duplicate result, got %v", sc.mcp().lastTool.body)
	}
	first, ok := results[0].(map[string]any)
	if !ok || first["status"] != wantStatus {
		return fmt.Errorf("status = %v, want %q", first["status"], wantStatus)
	}
	if !strings.Contains(sc.mcp().lastTool.contentText, sc.mcp().lastExpenseID) {
		return fmt.Errorf("expected existing expense match %q in duplicate response: %s", sc.mcp().lastExpenseID, sc.mcp().lastTool.contentText)
	}
	var count int
	if err := sc.sqlDB.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM expenses WHERE group_id = ?`, sc.activeGroup).Scan(&count); err != nil {
		return err
	}
	if count != 1 {
		return fmt.Errorf("expected no duplicate expense created (count=1), got %d", count)
	}
	return nil
}

func (sc *scenarioContext) whenMCPAddDuplicateForce(userName string) error {
	tok := sc.mcp().tokensByUser[userName]
	_, err := sc.callMCPTool(tok, "add_expenses", map[string]any{
		"group_id": sc.activeGroup,
		"expenses": []map[string]any{
			{"payee": "Trader Joe's", "amount": "42.50", "currency": "USD", "date": "2026-12-20", "paid_by": userName, "force": true},
		},
	})
	return err
}

func (sc *scenarioContext) thenMCPSecondExpenseCreated(wantMinor int64) error {
	exp, err := sc.extractFirstExpenseMap()
	if err != nil {
		return err
	}
	if int64(exp["amount_minor"].(float64)) != wantMinor {
		return fmt.Errorf("amount_minor = %v, want %d", exp["amount_minor"], wantMinor)
	}
	var count int
	if err := sc.sqlDB.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM expenses WHERE group_id = ?`, sc.activeGroup).Scan(&count); err != nil {
		return err
	}
	if count != 2 {
		return fmt.Errorf("expected 2 expenses, got %d", count)
	}
	return nil
}

func (sc *scenarioContext) whenMCPAddItemized(userName, groupName, payee, amount, currency, dateISO, paidBy, tax, tip string, tbl *godog.Table) error {
	var items []map[string]any
	for _, row := range tbl.Rows[1:] {
		items = append(items, map[string]any{
			"name":        row.Cells[0].Value,
			"amount":      row.Cells[1].Value,
			"assigned_to": parseCSVNames(row.Cells[2].Value),
		})
	}
	tok := sc.mcp().tokensByUser[userName]
	gid := sc.groupsByName[groupName]
	_, err := sc.callMCPTool(tok, "add_expenses", map[string]any{
		"group_id": gid,
		"expenses": []map[string]any{
			{
				"payee":      payee,
				"amount":     amount,
				"currency":   currency,
				"date":       dateISO,
				"paid_by":    paidBy,
				"split_mode": "itemized",
				"tax":        tax,
				"tip":        tip,
				"items":      items,
			},
		},
	})
	return err
}

func (sc *scenarioContext) thenMCPItemizedCreated(wantTotal, alexOwed, samOwed int64) error {
	exp, err := sc.extractFirstExpenseMap()
	if err != nil {
		return err
	}
	if int64(exp["amount_minor"].(float64)) != wantTotal {
		return fmt.Errorf("amount_minor = %v, want %d", exp["amount_minor"], wantTotal)
	}
	alex, _ := sc.userByName("Alex")
	sam, _ := sc.userByName("Sam")
	owed := map[string]int64{}
	for _, s := range exp["splits"].([]any) {
		sm := s.(map[string]any)
		owed[sm["user_id"].(string)] = int64(sm["owed_minor"].(float64))
	}
	if owed[alex.ID] != alexOwed || owed[sam.ID] != samOwed {
		return fmt.Errorf("owed = %v, want alex=%d sam=%d", owed, alexOwed, samOwed)
	}
	return nil
}

func (sc *scenarioContext) thenMCPValidationError() error {
	res := sc.mcp().lastTool
	if res.body != nil {
		if res.body["error"] == "validation_error" {
			return nil
		}
		if results, ok := res.body["results"].([]any); ok && len(results) > 0 {
			if first, ok := results[0].(map[string]any); ok {
				if first["error"] == "validation_error" {
					return nil
				}
			}
		}
	}
	lower := strings.ToLower(res.contentText)
	if res.isError && (strings.Contains(lower, "validation_error") || strings.Contains(lower, "validating \"arguments\"")) {
		return nil
	}
	return fmt.Errorf("expected structured validation_error, got isError=%v body=%s", res.isError, res.contentText)
}

func (sc *scenarioContext) thenMCPValidationErrorNoExpense() error {
	if err := sc.thenMCPValidationError(); err != nil {
		return err
	}
	gid := sc.mcp().lastTargetGroupID
	if gid == "" {
		gid = sc.activeGroup
	}
	var count int
	if err := sc.sqlDB.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM expenses WHERE group_id = ?`, gid).Scan(&count); err != nil {
		return err
	}
	if count != 0 {
		return fmt.Errorf("expected 0 expenses in group %q, got %d", gid, count)
	}
	return nil
}

func (sc *scenarioContext) thenMCPVenmoUSDOnlyError() error {
	res := sc.mcp().lastTool
	if !res.isError {
		return fmt.Errorf("expected error for JPY Venmo link, got success: %s", res.contentText)
	}
	if !strings.Contains(strings.ToUpper(res.contentText), "USD") {
		return fmt.Errorf("expected USD-only Venmo error, got %q", res.contentText)
	}
	return nil
}

func (sc *scenarioContext) whenGeminiInspectsToolAnnotations() error {
	return sc.whenGeminiListsToolsForUser("Alex")
}

func (sc *scenarioContext) findTool(name string) (*mcpToolListEntry, bool) {
	for i := range sc.mcp().lastTools {
		if sc.mcp().lastTools[i].Name == name {
			return &sc.mcp().lastTools[i], true
		}
	}
	return nil, false
}

func (sc *scenarioContext) thenWriteToolDestructiveAnnotations(rawList string) error {
	destructiveList := parseQuotedList(rawList)
	destructiveSet := map[string]bool{}
	for _, n := range destructiveList {
		destructiveSet[n] = true
		t, ok := sc.findTool(n)
		if !ok {
			return fmt.Errorf("missing tool %q in tools/list", n)
		}
		if d, _ := t.Annotations["destructiveHint"].(bool); !d {
			return fmt.Errorf("tool %q destructiveHint = %v, want true", n, t.Annotations["destructiveHint"])
		}
	}
	for _, t := range sc.mcp().lastTools {
		if t.Name == "restore_expenses" || destructiveSet[t.Name] {
			continue
		}
		ro, _ := t.Annotations["readOnlyHint"].(bool)
		if !ro {
			return fmt.Errorf("unexpected non-readOnly tool %q not in destructive list (annotations=%v)", t.Name, t.Annotations)
		}
	}
	return nil
}

func (sc *scenarioContext) thenIdempotentWriteTools(rawList string) error {
	for _, n := range parseQuotedList(rawList) {
		t, ok := sc.findTool(n)
		if !ok {
			return fmt.Errorf("missing tool %q", n)
		}
		if idemp, _ := t.Annotations["idempotentHint"].(bool); !idemp {
			return fmt.Errorf("tool %q idempotentHint = %v, want true", n, t.Annotations["idempotentHint"])
		}
	}
	return nil
}

func (sc *scenarioContext) thenRestoreAnnotations() error {
	t, ok := sc.findTool("restore_expenses")
	if !ok {
		return fmt.Errorf("missing restore_expenses")
	}
	if d, _ := t.Annotations["destructiveHint"].(bool); d {
		return fmt.Errorf("restore_expenses destructiveHint = true, want false")
	}
	if idemp, _ := t.Annotations["idempotentHint"].(bool); !idemp {
		return fmt.Errorf("restore_expenses idempotentHint = %v, want true", t.Annotations["idempotentHint"])
	}
	return nil
}

func (sc *scenarioContext) whenMCPCreateDeleteRestoreTwice(userName string) error {
	if err := sc.whenMCPAddExpense(userName, "Household", "Audit Item", "15.00", "USD", time.Now().UTC().Format("2006-01-02"), userName); err != nil {
		return err
	}
	eid := sc.mcp().lastExpenseID
	tok := sc.mcp().tokensByUser[userName]
	if res, err := sc.callMCPTool(tok, "delete_expenses", map[string]any{"group_id": sc.activeGroup, "expense_ids": []string{eid}}); err != nil || res.isError {
		return fmt.Errorf("delete_expenses failed: %v %s", err, res.contentText)
	}
	for i := 0; i < 2; i++ {
		if res, err := sc.callMCPTool(tok, "restore_expenses", map[string]any{"group_id": sc.activeGroup, "expense_ids": []string{eid}}); err != nil || res.isError {
			return fmt.Errorf("restore_expenses #%d failed: %v %s", i+1, err, res.contentText)
		}
	}
	return nil
}

func (sc *scenarioContext) thenBothRestoresSucceedAndLogged(userName string) error {
	u, err := sc.userByName(userName)
	if err != nil {
		return err
	}
	exp, err := sc.getExpense(sc.activeGroup, sc.mcp().lastExpenseID, u.ID)
	if err != nil {
		return err
	}
	if exp.DeletedAt != "" {
		return fmt.Errorf("expected restored expense to be active (deleted_at=%q)", exp.DeletedAt)
	}
	var res struct {
		Activities []api.ActivityLogDTO `json:"activities"`
	}
	code, body, err := sc.doJSON(http.MethodGet, fmt.Sprintf("/api/groups/%s/activity", sc.activeGroup), nil, u.ID, &res)
	if err != nil || code != http.StatusOK {
		return fmt.Errorf("GET activity failed (%d): %v %s", code, err, string(body))
	}
	if len(res.Activities) == 0 {
		return fmt.Errorf("expected activity rows")
	}
	for _, a := range res.Activities {
		if a.ActorUserID == u.ID && strings.Contains(a.Action, "restored") {
			return nil
		}
	}
	return fmt.Errorf("expected restored activity attributed to %s in %+v", userName, res.Activities)
}

// --- Windowing helpers ---

func daysAgoISO(days int) string {
	return time.Now().UTC().AddDate(0, 0, -days).Format("2006-01-02")
}

func (sc *scenarioContext) givenTwoSettledExpensesDaysAgo(groupName, desc1 string, days1 int, desc2 string, days2 int) error {
	gid := sc.groupsByName[groupName]
	alex, _ := sc.userByName("Alex")
	id1, err := sc.seedDatedExpense(gid, alex.ID, desc1, daysAgoISO(days1), 2000, nil, "")
	if err != nil {
		return err
	}
	id2, err := sc.seedDatedExpense(gid, alex.ID, desc2, daysAgoISO(days2), 1800, nil, "")
	if err != nil {
		return err
	}
	sc.mcp().oldExpenseID = id1
	sc.mcp().recentExpenseID = id2
	return nil
}

func (sc *scenarioContext) givenUserSettledDaysAgo(userName string, days int) error {
	u, err := sc.userByName(userName)
	if err != nil {
		return err
	}
	members, err := sc.queries.ListGroupMembers(context.Background(), sc.activeGroup)
	if err != nil {
		return err
	}
	var otherID string
	for _, m := range members {
		if m.ID != u.ID {
			otherID = m.ID
			break
		}
	}
	if otherID == "" {
		return fmt.Errorf("no counterparty found in group %q", sc.activeGroup)
	}
	l, err := sc.getLedger(sc.activeGroup, u.ID, true, "", "")
	if err != nil {
		return err
	}
	var otherBal int64
	for _, b := range l.Balances {
		if b.UserID == otherID {
			otherBal = b.BalanceMinor
		}
	}
	fromID, toID, amt := otherID, u.ID, -otherBal
	if otherBal > 0 {
		fromID, toID, amt = u.ID, otherID, otherBal
	}
	if amt <= 0 {
		// Step appears before expense seeding (e.g., Long open cycle scenario): defer until pre-settlement expense is seeded.
		sc.mcp().pendingSettlementDays = days
		return nil
	}
	if err := sc.recordSettlementAPI(fromID, toID, amt, "cash", daysAgoISO(days), "mcp_settle"); err != nil {
		return err
	}
	if sc.cpLabels["mcp_settle"][u.ID] == "" {
		return fmt.Errorf("expected settlement checkpoint for %s after settling %d", userName, amt)
	}
	return nil
}

func (sc *scenarioContext) givenOpenAndPreSettlementExpenses(groupName, openDesc string, openDays int, oldDesc string, oldDays int) error {
	gid := sc.groupsByName[groupName]
	alex, err := sc.userByName("Alex")
	if err != nil {
		return err
	}
	settleDays := sc.mcp().pendingSettlementDays
	if settleDays <= 0 {
		return fmt.Errorf("expected pendingSettlementDays > 0 before seeding pre-settlement/open-cycle expenses")
	}
	if !(oldDays > settleDays && settleDays > openDays) {
		return fmt.Errorf("expected oldDays (%d) > settleDays (%d) > openDays (%d)", oldDays, settleDays, openDays)
	}
	if _, err := sc.seedDatedExpense(gid, alex.ID, oldDesc, daysAgoISO(oldDays), 2500, nil, ""); err != nil {
		return err
	}
	sc.mcp().pendingSettlementDays = 0
	if err := sc.givenUserSettledDaysAgo("Alex", settleDays); err != nil {
		return err
	}
	if _, err := sc.seedDatedExpense(gid, alex.ID, openDesc, daysAgoISO(openDays), 3000, nil, ""); err != nil {
		return err
	}
	return nil
}

func (sc *scenarioContext) whenMCPSearchExpenses(userName, groupName string) error {
	tok := sc.mcp().tokensByUser[userName]
	gid := sc.groupsByName[groupName]
	_, err := sc.callMCPTool(tok, "search_expenses", map[string]any{"group_id": gid})
	return err
}

func (sc *scenarioContext) thenSearchReturnedWithWindowMeta(title string) error {
	res := sc.mcp().lastTool
	if res.isError {
		return fmt.Errorf("search_expenses failed: %s", res.contentText)
	}
	if !strings.Contains(res.contentText, title) {
		return fmt.Errorf("search_expenses missing %q: %s", title, res.contentText)
	}
	win, _ := res.body["mcp_window"].(map[string]any)
	if inc, _ := win["includes_open_cycle"].(bool); !inc {
		return fmt.Errorf("expected mcp_window.includes_open_cycle=true, got %v", win)
	}
	return nil
}

func (sc *scenarioContext) thenSearchOmitted(title string) error {
	if strings.Contains(sc.mcp().lastTool.contentText, title) {
		return fmt.Errorf("expected %q to be omitted from search_expenses: %s", title, sc.mcp().lastTool.contentText)
	}
	return nil
}

func (sc *scenarioContext) thenSearchReturned(title string) error {
	if sc.mcp().lastTool.isError || !strings.Contains(sc.mcp().lastTool.contentText, title) {
		return fmt.Errorf("expected %q in search_expenses, got %s", title, sc.mcp().lastTool.contentText)
	}
	return nil
}

func (sc *scenarioContext) thenMCPGroupSummaryZeroSum() error {
	res, err := sc.callMCPTool(sc.mcp().lastAccessToken, "get_group_summary", map[string]any{"group_id": sc.activeGroup})
	if err != nil || res.isError {
		return fmt.Errorf("get_group_summary failed: %v %s", err, res.contentText)
	}
	bals, ok := res.body["balances"].([]any)
	if !ok || len(bals) == 0 {
		return fmt.Errorf("expected non-empty balances array in get_group_summary, got %v", res.body)
	}
	var sum int64
	for _, b := range bals {
		bm, ok := b.(map[string]any)
		if !ok {
			return fmt.Errorf("unexpected balance entry %v", b)
		}
		if v, ok := bm["balance_minor"].(float64); ok {
			sum += int64(v)
		} else if v, ok := bm["net_minor"].(float64); ok {
			sum += int64(v)
		} else {
			return fmt.Errorf("balance entry missing numeric balance_minor/net_minor: %v", bm)
		}
	}
	if sum != 0 {
		return fmt.Errorf("group summary balances sum = %d, want 0 (balances=%v)", sum, bals)
	}
	return nil
}

func (sc *scenarioContext) thenOutsideWindowWithDeepLink() error {
	res := sc.mcp().lastTool
	if !res.isError || !strings.Contains(res.contentText, "outside_mcp_window") {
		return fmt.Errorf("expected outside_mcp_window error, got %s", res.contentText)
	}
	if !strings.Contains(res.contentText, "https://ledger.example.com/groups/") {
		return fmt.Errorf("expected PWA deep link in error, got %s", res.contentText)
	}
	return nil
}

func (sc *scenarioContext) whenMCPFiveWritesOutOfWindow(userName, desc string) error {
	tok := sc.mcp().tokensByUser[userName]
	eid := sc.expensesByDesc[desc]
	m := sc.mcp()
	m.toolWindowErrs = make(map[string]mcpToolCallResult)
	calls := []struct {
		name string
		args map[string]any
	}{
		{"update_expenses", map[string]any{"group_id": sc.activeGroup, "updates": []map[string]any{{"expense_id": eid, "payee": "Edited"}}}},
		{"delete_expenses", map[string]any{"group_id": sc.activeGroup, "expense_ids": []string{eid}}},
		{"restore_expenses", map[string]any{"group_id": sc.activeGroup, "expense_ids": []string{eid}}},
		{"add_refunds", map[string]any{"group_id": sc.activeGroup, "refunds": []map[string]any{{"expense_id": eid, "mode": "full", "amount": "20.00", "received_by": userName}}}},
		{"add_comments", map[string]any{"group_id": sc.activeGroup, "comments": []map[string]any{{"expense_id": eid, "body": "too old"}}}},
	}
	for _, c := range calls {
		res, err := sc.callMCPTool(tok, c.name, c.args)
		if err != nil {
			return err
		}
		m.toolWindowErrs[c.name] = res
	}
	return nil
}

func (sc *scenarioContext) thenEachToolOutsideWindow() error {
	wantTools := []string{"update_expenses", "delete_expenses", "restore_expenses", "add_refunds", "add_comments"}
	if len(sc.mcp().toolWindowErrs) != len(wantTools) {
		return fmt.Errorf("expected %d tool results, got %d (%v)", len(wantTools), len(sc.mcp().toolWindowErrs), sc.mcp().toolWindowErrs)
	}
	for _, name := range wantTools {
		res, ok := sc.mcp().toolWindowErrs[name]
		if !ok {
			return fmt.Errorf("missing tool result for %s", name)
		}
		matched := res.body["error"] == "outside_mcp_window"
		if !matched {
			if results, ok := res.body["results"].([]any); ok && len(results) > 0 {
				if first, ok := results[0].(map[string]any); ok {
					matched = first["status"] == "outside_mcp_window" || first["error"] == "outside_mcp_window"
				}
			}
		}
		if !matched {
			return fmt.Errorf("tool %s did not return structured outside_mcp_window: %s", name, res.contentText)
		}
	}
	// Verify DB state was completely untouched.
	eid := sc.mcp().oldExpenseID
	var payee string
	var deletedAt sql.NullString
	if err := sc.sqlDB.QueryRowContext(context.Background(), `SELECT payee, deleted_at FROM expenses WHERE id = ?`, eid).Scan(&payee, &deletedAt); err != nil {
		return err
	}
	if payee != "Old Rent" || (deletedAt.Valid && deletedAt.String != "") {
		return fmt.Errorf("out-of-window expense mutated: payee=%q deleted_at=%v", payee, deletedAt)
	}
	var refundCount, commentCount int
	if err := sc.sqlDB.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM refunds WHERE expense_id = ?`, eid).Scan(&refundCount); err != nil {
		return err
	}
	if err := sc.sqlDB.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM expense_comments WHERE expense_id = ?`, eid).Scan(&commentCount); err != nil {
		return err
	}
	if refundCount != 0 || commentCount != 0 {
		return fmt.Errorf("out-of-window writes leaked: refunds=%d comments=%d", refundCount, commentCount)
	}
	return nil
}

func (sc *scenarioContext) givenUnsettledExpenseDaysAgo(groupName, desc string, days int) error {
	gid := sc.groupsByName[groupName]
	alex, _ := sc.userByName("Alex")
	_, err := sc.seedDatedExpense(gid, alex.ID, desc, daysAgoISO(days), 50000, nil, "")
	return err
}

func (sc *scenarioContext) givenSettledExpenseDaysAgoTagged(groupName, desc string, days int, tag string) error {
	gid := sc.groupsByName[groupName]
	alex, _ := sc.userByName("Alex")
	dateISO := daysAgoISO(days)
	sc.mcp().lastExpenseMonth = dateISO[:7]
	sc.mcp().lastExpenseTitle = desc
	_, err := sc.seedDatedExpense(gid, alex.ID, desc, dateISO, 4000, []string{tag}, "")
	return err
}

func (sc *scenarioContext) whenMCPMonthlySpendingForExpense(userName, _ string) error {
	tok := sc.mcp().tokensByUser[userName]
	_, err := sc.callMCPTool(tok, "get_monthly_spending", map[string]any{
		"group_id": sc.activeGroup,
		"month":    sc.mcp().lastExpenseMonth,
	})
	return err
}

func (sc *scenarioContext) thenMonthlySpendingAggregatedNoPII(tag string) error {
	res := sc.mcp().lastTool
	if res.isError {
		return fmt.Errorf("get_monthly_spending failed: %s", res.contentText)
	}
	if !strings.Contains(res.contentText, tag) {
		return fmt.Errorf("expected tag %q in monthly spending: %s", tag, res.contentText)
	}
	if strings.Contains(res.contentText, sc.mcp().lastExpenseTitle) {
		return fmt.Errorf("monthly spending leaked expense title %q", sc.mcp().lastExpenseTitle)
	}
	return nil
}

func (sc *scenarioContext) thenSearchSameMonthOmits(title string) error {
	ym := sc.mcp().lastExpenseMonth
	monthStart, err := time.Parse("2006-01", ym)
	if err != nil {
		return fmt.Errorf("parse month %q: %w", ym, err)
	}
	lastDay := monthStart.AddDate(0, 1, -1).Format("2006-01-02")
	_, err = sc.callMCPTool(sc.mcp().lastAccessToken, "search_expenses", map[string]any{
		"group_id":  sc.activeGroup,
		"date_from": ym + "-01",
		"date_to":   lastDay,
	})
	if err != nil {
		return err
	}
	return sc.thenSearchOmitted(title)
}

// --- New Milestone 0.8 / 0.9 MCP scenarios ---

func (sc *scenarioContext) whenMCPAddProportionalAndNegative(userName, shipping, coupon, payee string) error {
	tok := sc.mcp().tokensByUser[userName]
	res, err := sc.callMCPTool(tok, "add_expenses", map[string]any{
		"group_id": sc.activeGroup,
		"expenses": []map[string]any{
			{
				"payee":      payee,
				"date":       time.Now().UTC().Format("2006-01-02"),
				"paid_by":    userName,
				"split_mode": "itemized",
				"tax":        "5.00",
				"items": []map[string]any{
					{"name": "Jacket", "amount": "60.00", "assigned_to": []string{"Alex"}},
					{"name": "Gloves", "amount": "40.00", "assigned_to": []string{"Sam"}},
					{"name": "Shipping", "amount": shipping, "allocation_mode": "proportional"},
					{"name": "Coupon", "amount": coupon, "allocation_mode": "proportional"},
				},
			},
		},
	})
	if err != nil {
		return err
	}
	if exp, eerr := sc.extractFirstExpenseMap(); eerr == nil {
		sc.mcp().lastExpenseID = exp["id"].(string)
		sc.mcp().lastItemIDs = make(map[string]string)
		for _, it := range exp["items"].([]any) {
			im := it.(map[string]any)
			sc.mcp().lastItemIDs[im["name"].(string)] = im["id"].(string)
		}
	}
	_ = res
	return nil
}

func (sc *scenarioContext) whenMCPUpdatePreservingItemIDs(userName string) error {
	tok := sc.mcp().tokensByUser[userName]
	ids := sc.mcp().lastItemIDs
	_, err := sc.callMCPTool(tok, "update_expenses", map[string]any{
		"group_id": sc.activeGroup,
		"updates": []map[string]any{
			{
				"expense_id": sc.mcp().lastExpenseID,
				"tax":        "5.00",
				"items": []map[string]any{
					{"id": ids["Jacket"], "name": "Jacket", "amount": "60.00", "assigned_to": []string{"Alex"}},
					{"id": ids["Gloves"], "name": "Gloves", "amount": "40.00", "assigned_to": []string{"Sam"}},
					{"id": ids["Shipping"], "name": "Shipping", "amount": "5.00"},
					{"id": ids["Coupon"], "name": "Coupon", "amount": "-15.00"},
				},
			},
		},
	})
	return err
}

func (sc *scenarioContext) thenProportionalModePreserved(wantMode string) error {
	exp, err := sc.extractFirstExpenseMap()
	if err != nil {
		return err
	}
	items, ok := exp["items"].([]any)
	if !ok {
		return fmt.Errorf("missing items array in %v", exp)
	}
	seen := map[string]bool{}
	for _, it := range items {
		im := it.(map[string]any)
		name, _ := im["name"].(string)
		if name == "Shipping" || name == "Coupon" {
			seen[name] = true
			if im["allocation_mode"] != wantMode {
				return fmt.Errorf("item %s allocation_mode = %v, want %q", name, im["allocation_mode"], wantMode)
			}
		}
	}
	if !seen["Shipping"] || !seen["Coupon"] {
		return fmt.Errorf("expected both Shipping and Coupon items, saw %v", seen)
	}
	return nil
}

func (sc *scenarioContext) whenMCPAddBadProportionalOrNegative(userName string) error {
	tok := sc.mcp().tokensByUser[userName]
	_, err := sc.callMCPTool(tok, "add_expenses", map[string]any{
		"group_id": sc.activeGroup,
		"expenses": []map[string]any{
			{
				"payee":      "Bad Prop",
				"date":       time.Now().UTC().Format("2006-01-02"),
				"paid_by":    userName,
				"split_mode": "itemized",
				"items": []map[string]any{
					{"name": "Book", "amount": "20.00", "assigned_to": []string{"Alex"}},
					{"name": "Ship", "amount": "5.00", "allocation_mode": "proportional", "assigned_to": []string{"Alex"}},
				},
			},
		},
	})
	if err != nil {
		return err
	}
	if verr := sc.thenMCPValidationError(); verr != nil {
		return verr
	}
	if !strings.Contains(strings.ToLower(sc.mcp().lastTool.contentText), "assigned_to") {
		return fmt.Errorf("expected proportional assigned_to validation error, got %s", sc.mcp().lastTool.contentText)
	}
	_, err = sc.callMCPTool(tok, "add_expenses", map[string]any{
		"group_id": sc.activeGroup,
		"expenses": []map[string]any{
			{
				"payee":      "Bad Neg",
				"date":       time.Now().UTC().Format("2006-01-02"),
				"paid_by":    userName,
				"split_mode": "itemized",
				"items": []map[string]any{
					{"name": "Book", "amount": "20.00", "assigned_to": []string{"Alex"}},
					{"name": "Promo", "amount": "-5.00", "allocation_mode": "proportional", "category": "Shopping"},
				},
			},
		},
	})
	if err != nil {
		return err
	}
	if !strings.Contains(strings.ToLower(sc.mcp().lastTool.contentText), "category") {
		return fmt.Errorf("expected negative item category validation error, got %s", sc.mcp().lastTool.contentText)
	}
	return nil
}

func (sc *scenarioContext) whenMCPAddPersonalWithItems(userName, amount, tax string) error {
	tok := sc.mcp().tokensByUser[userName]
	_, err := sc.callMCPTool(tok, "add_expenses", map[string]any{
		"group_id": sc.activeGroup,
		"expenses": []map[string]any{
			{
				"payee":      "Solo Receipt",
				"amount":     amount,
				"currency":   "USD",
				"date":       time.Now().UTC().Format("2006-01-02"),
				"paid_by":    userName,
				"split_mode": "personal",
				"tax":        tax,
				"items": []map[string]any{
					{"name": "Ticket", "amount": "30.00"},
					{"name": "Fee", "amount": "3.00"},
				},
			},
		},
	})
	return err
}

func (sc *scenarioContext) thenMCPExpensePersonal100Pct(ownerName string) error {
	exp, err := sc.extractFirstExpenseMap()
	if err != nil {
		return err
	}
	if exp["split_mode"] != "personal" {
		return fmt.Errorf("split_mode = %v, want personal", exp["split_mode"])
	}
	owner, _ := sc.userByName(ownerName)
	splits, ok := exp["splits"].([]any)
	if !ok || len(splits) != 1 {
		return fmt.Errorf("expected 1 personal split for %s, got %v", ownerName, exp["splits"])
	}
	sm, ok := splits[0].(map[string]any)
	if !ok || sm["user_id"] != owner.ID {
		return fmt.Errorf("expected 100%% personal split for %s, got %v", ownerName, splits)
	}
	amtMinor, ok1 := exp["amount_minor"].(float64)
	owedMinor, ok2 := sm["owed_minor"].(float64)
	if !ok1 || !ok2 || int64(owedMinor) != int64(amtMinor) {
		return fmt.Errorf("personal split owed_minor = %v, want amount_minor = %v", sm["owed_minor"], exp["amount_minor"])
	}
	return nil
}

func (sc *scenarioContext) whenMCPAddPersonalAssignedItem(userName string) error {
	tok := sc.mcp().tokensByUser[userName]
	_, err := sc.callMCPTool(tok, "add_expenses", map[string]any{
		"group_id": sc.activeGroup,
		"expenses": []map[string]any{
			{
				"payee":      "Bad Personal",
				"amount":     "20.00",
				"currency":   "USD",
				"date":       time.Now().UTC().Format("2006-01-02"),
				"paid_by":    userName,
				"split_mode": "personal",
				"items": []map[string]any{
					{"name": "Item", "amount": "20.00", "assigned_to": []string{"Alex"}},
				},
			},
		},
	})
	return err
}

func (sc *scenarioContext) whenMCPCreateWithTagsAndMeta(userName, payee, tagsCSV, metaKey, metaVal string) error {
	tok := sc.mcp().tokensByUser[userName]
	tags := strings.Split(tagsCSV, ",")
	_, err := sc.callMCPTool(tok, "add_expenses", map[string]any{
		"group_id": sc.activeGroup,
		"expenses": []map[string]any{
			{
				"payee":    payee,
				"amount":   "12.00",
				"currency": "USD",
				"date":     time.Now().UTC().Format("2006-01-02"),
				"paid_by":  userName,
				"tags":     tags,
				"metadata": map[string]string{metaKey: metaVal},
			},
		},
	})
	if err != nil {
		return err
	}
	exp, err := sc.extractFirstExpenseMap()
	if err != nil {
		return err
	}
	sc.mcp().lastExpenseID = exp["id"].(string)
	sc.expensesByDesc[payee] = sc.mcp().lastExpenseID
	return nil
}

func (sc *scenarioContext) whenMCPUpdateCollectionFields(userName, tagAdd, tagRem, metaKey, metaVal, metaRem string) error {
	tok := sc.mcp().tokensByUser[userName]
	_, err := sc.callMCPTool(tok, "update_expenses", map[string]any{
		"group_id": sc.activeGroup,
		"updates": []map[string]any{
			{
				"expense_id":      sc.mcp().lastExpenseID,
				"tags_add":        []string{tagAdd},
				"tags_remove":     []string{tagRem},
				"metadata_set":    map[string]string{metaKey: metaVal},
				"metadata_remove": []string{metaRem},
			},
		},
	})
	return err
}

func (sc *scenarioContext) thenExpenseHasTagsAndMeta(payee, wantTagsCSV, metaKey, metaVal string) error {
	alex, _ := sc.userByName("Alex")
	exp, err := sc.getExpense(sc.activeGroup, sc.expensesByDesc[payee], alex.ID)
	if err != nil {
		return err
	}
	wantTags := strings.Split(wantTagsCSV, ",")
	if len(exp.Tags) != len(wantTags) {
		return fmt.Errorf("tags = %v (len %d), want %v (len %d)", exp.Tags, len(exp.Tags), wantTags, len(wantTags))
	}
	for _, wt := range wantTags {
		if !slices.Contains(exp.Tags, wt) {
			return fmt.Errorf("tags = %v, missing %q", exp.Tags, wt)
		}
	}
	if slices.Contains(exp.Tags, "morning") {
		return fmt.Errorf("tags = %v, expected removed tag \"morning\" to be absent", exp.Tags)
	}
	if got := exp.Metadata[metaKey]; got != metaVal {
		return fmt.Errorf("metadata[%q] = %q, want %q", metaKey, got, metaVal)
	}
	if _, exists := exp.Metadata["order_id"]; exists {
		return fmt.Errorf("metadata = %v, expected removed key \"order_id\" to be absent", exp.Metadata)
	}
	return nil
}

func (sc *scenarioContext) whenMCPUpdateConflictingTags(userName string) error {
	tok := sc.mcp().tokensByUser[userName]
	_, err := sc.callMCPTool(tok, "update_expenses", map[string]any{
		"group_id": sc.activeGroup,
		"updates": []map[string]any{
			{
				"expense_id": sc.mcp().lastExpenseID,
				"tags":       []string{"x"},
				"tags_add":   []string{"y"},
			},
		},
	})
	return err
}

func (sc *scenarioContext) whenMCPUpdateCategoriesNoIcon(userName, catName string) error {
	tok := sc.mcp().tokensByUser[userName]
	_, err := sc.callMCPTool(tok, "update_group_categories", map[string]any{
		"group_id": sc.activeGroup,
		"add":      []string{catName},
	})
	return err
}

func (sc *scenarioContext) whenMCPUpdateCategoriesWithIcon(userName, catName, icon string) error {
	tok := sc.mcp().tokensByUser[userName]
	_, err := sc.callMCPTool(tok, "update_group_categories", map[string]any{
		"group_id":       sc.activeGroup,
		"add":            []string{catName},
		"category_icons": map[string]string{catName: icon},
	})
	return err
}

func (sc *scenarioContext) thenGroupCategoriesIncludeIcon(groupName, catName, icon string) error {
	gid := sc.groupsByName[groupName]
	res, err := sc.callMCPTool(sc.mcp().lastAccessToken, "get_group_summary", map[string]any{"group_id": gid})
	if err != nil || res.isError {
		return fmt.Errorf("get_group_summary failed: %v %s", err, res.contentText)
	}
	icons, _ := res.body["category_icons"].(map[string]any)
	if icons[catName] != icon {
		return fmt.Errorf("category_icons[%q] = %v, want %q", catName, icons[catName], icon)
	}
	return nil
}

func (sc *scenarioContext) whenMCPCreateRecurringLinking(userName, payee string) error {
	tok := sc.mcp().tokensByUser[userName]
	expID := sc.expensesByDesc[payee]
	nextRun := time.Now().UTC().AddDate(0, 1, 0).Format("2006-01-02")
	_, err := sc.callMCPTool(tok, "create_recurring_bills", map[string]any{
		"group_id": sc.activeGroup,
		"bills": []map[string]any{
			{
				"payee":            payee,
				"amount":           "12.00",
				"paid_by":          userName,
				"frequency":        "monthly",
				"next_run_date":    nextRun,
				"link_expense_ids": []string{expID},
			},
		},
	})
	return err
}

func (sc *scenarioContext) thenRecurringReportsOneLinked(payee string) error {
	res := sc.mcp().lastTool
	if res.isError {
		return fmt.Errorf("create_recurring_bills failed: %s", res.contentText)
	}
	results, ok := res.body["results"].([]any)
	if !ok || len(results) == 0 {
		return fmt.Errorf("expected results array in %s", res.contentText)
	}
	first, ok := results[0].(map[string]any)
	if !ok {
		return fmt.Errorf("unexpected first result in %s", res.contentText)
	}
	linked, ok := first["linked_count"].(float64)
	if !ok || int(linked) != 1 {
		return fmt.Errorf("expected linked_count == 1 for %q, got %v (body=%s)", payee, first["linked_count"], res.contentText)
	}
	if !strings.Contains(res.contentText, payee) {
		return fmt.Errorf("expected payee %q in %s", payee, res.contentText)
	}
	return nil
}

func (sc *scenarioContext) givenNamedMCPClient(userName, clientName, scope string) error {
	u, err := sc.userByName(userName)
	if err != nil {
		return err
	}
	cli, err := sc.seedOAuthClient(clientName, "https://oauth-redirect.googleusercontent.com/r/splitledger", auth.OAuthAuthMethodNone)
	if err != nil {
		return err
	}
	gid, at, rt, err := sc.seedMCPGrantForUser(cli.id, u.ID, scope)
	if err != nil {
		return err
	}
	cli.grantID = gid
	cli.accessToken = at
	cli.refreshToken = rt
	sc.mcp().agentClientName = clientName
	sc.mcp().agentGrantID = gid
	return nil
}

func (sc *scenarioContext) whenMCPAddExpenseViaNamedClient(userName, clientName, payee string) error {
	cli := sc.mcp().clients[clientName]
	res, err := sc.callMCPTool(cli.accessToken, "add_expenses", map[string]any{
		"group_id": sc.activeGroup,
		"expenses": []map[string]any{
			{"payee": payee, "amount": "6.50", "currency": "USD", "date": time.Now().UTC().Format("2006-01-02"), "paid_by": userName},
		},
	})
	if err != nil || res.isError {
		return fmt.Errorf("add_expenses via %q failed: %v %s", clientName, err, res.contentText)
	}
	sc.mcp().agentExpenseName = payee
	return nil
}

func (sc *scenarioContext) whenRevokeNamedGrant(userName, clientName string) error {
	u, err := sc.userByName(userName)
	if err != nil {
		return err
	}
	cli := sc.mcp().clients[clientName]
	code, body, _, err := sc.do(http.MethodDelete, "/api/auth/oauth-apps/"+cli.grantID, nil, u.ID)
	if err != nil {
		return err
	}
	if code != http.StatusOK && code != http.StatusNoContent {
		return fmt.Errorf("revoke grant failed (%d): %s", code, string(body))
	}
	return nil
}

func (sc *scenarioContext) thenActivityLogShowsMCPProvenance(wantSource, payee, wantClientName string) error {
	alex, _ := sc.userByName("Alex")
	var res struct {
		Activities []api.ActivityLogDTO `json:"activities"`
	}
	code, body, err := sc.doJSON(http.MethodGet, fmt.Sprintf("/api/groups/%s/activity?source=%s", sc.activeGroup, url.QueryEscape(wantSource)), nil, alex.ID, &res)
	if err != nil || code != http.StatusOK {
		return fmt.Errorf("GET activity?source=%s failed (%d): %v %s", wantSource, code, err, string(body))
	}
	found := false
	for _, a := range res.Activities {
		if a.Source != wantSource {
			return fmt.Errorf("activity filter ?source=%s leaked row with source=%q (%+v)", wantSource, a.Source, a)
		}
		if strings.Contains(a.Summary, payee) || strings.Contains(a.AfterJSON, payee) {
			if a.OAuthClientName != wantClientName {
				return fmt.Errorf("activity provenance = (%q, %q), want (%q, %q)", a.Source, a.OAuthClientName, wantSource, wantClientName)
			}
			found = true
		}
	}
	if !found {
		return fmt.Errorf("no activity row for %q with source=%q client=%q in %+v", payee, wantSource, wantClientName, res.Activities)
	}
	return nil
}

func (sc *scenarioContext) whenGeminiListsAndReadsUIResources() error {
	tok := sc.mcp().lastAccessToken
	resp, data, err := sc.postMCPJSONRPC(tok, map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "resources/list",
	}, nil)
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("resources/list status = %d: %s", resp.StatusCode, string(data))
	}
	var rpc struct {
		Result struct {
			Resources []mcpResourceEntry `json:"resources"`
		} `json:"result"`
	}
	if err := json.Unmarshal(data, &rpc); err != nil {
		return err
	}
	sc.mcp().lastResources = rpc.Result.Resources
	return nil
}

func (sc *scenarioContext) thenAll6UIResourcesReadable(wantMIME string) error {
	resources := sc.mcp().lastResources
	if len(resources) != 6 {
		return fmt.Errorf("expected 6 ui:// resources, got %d (%+v)", len(resources), resources)
	}
	tok := sc.mcp().lastAccessToken
	for _, r := range resources {
		if !strings.HasPrefix(r.URI, "ui://") || r.MIMEType != wantMIME {
			return fmt.Errorf("unexpected resource %+v (want ui:// and mime %q)", r, wantMIME)
		}
		resp, data, err := sc.postMCPJSONRPC(tok, map[string]any{
			"jsonrpc": "2.0",
			"id":      2,
			"method":  "resources/read",
			"params":  map[string]any{"uri": r.URI},
		}, nil)
		if err != nil {
			return err
		}
		if resp.StatusCode != http.StatusOK {
			return fmt.Errorf("resources/read %s status = %d: %s", r.URI, resp.StatusCode, string(data))
		}
		var rr struct {
			Result struct {
				Contents []struct {
					URI      string `json:"uri"`
					MIMEType string `json:"mimeType"`
					Text     string `json:"text"`
				} `json:"contents"`
			} `json:"result"`
		}
		if err := json.Unmarshal(data, &rr); err != nil {
			return err
		}
		if len(rr.Result.Contents) != 1 || rr.Result.Contents[0].MIMEType != wantMIME || len(rr.Result.Contents[0].Text) == 0 {
			return fmt.Errorf("invalid resources/read payload for %s: %s", r.URI, string(data))
		}
	}
	return nil
}

// Compile-time guard against unused sql import if future refactors remove direct queries.
var _ = sql.ErrNoRows
