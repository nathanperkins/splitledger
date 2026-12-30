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
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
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
	lastSessionCookie     *http.Cookie
	lastTool              mcpToolCallResult
	lastTools             []mcpToolListEntry
	lastResources         []mcpResourceEntry
	lastProtectedMeta     map[string]any
	lastAuthSrvMeta       map[string]any
	lastExpenseID         string
	lastExpenseURL        string
	lastItemIDs           map[string]string
	lastExpenseMonth      string
	lastExpenseTitle      string
	toolWindowErrs        map[string]mcpToolCallResult
	oldExpenseID          string
	recentExpenseID       string
	agentExpenseName      string
	agentClientName       string
	agentGrantID          string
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

	registerMCPOAuthSecuritySteps(ctx, sc)
	registerMCPOAuthFlowSteps(ctx, sc)
	registerMCPToolsSteps(ctx, sc)
	registerMCPWriteSteps(ctx, sc)
	registerMCPWindowSteps(ctx, sc)
	registerMCPReconcileSteps(ctx, sc)
	registerMCPPreviewSteps(ctx, sc)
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

// Compile-time guard against unused sql import if future refactors remove direct queries.
var _ = sql.ErrNoRows
