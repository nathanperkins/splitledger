package api

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/nathanperkins/splitledger/internal/auth"
	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
)

const testMCPPublicURL = "https://ledger.example.com"

type mcpTestHarness struct {
	router      *chi.Mux
	srvDB       *sql.DB
	queries     *sqlc.Queries
	sessions    *auth.SessionManager
	alex        sqlc.User
	sam         sqlc.User
	clientID    string
	alexGrantID string
	alexToken   string
	samToken    string
}

func newMCPTestHarness(t *testing.T, allowedEmails []string, adminEmails []string, historyDays int) *mcpTestHarness {
	t.Helper()
	ctx := context.Background()
	sqlDB := openTestDB(t)

	queries := sqlc.New(sqlDB)
	now := db.NowRFC3339()

	alex, err := queries.CreateUser(ctx, sqlc.CreateUserParams{
		ID: "u_alex", Email: "alex@example.com", Name: "Alex", VenmoHandle: "alex-demo", CreatedAt: now,
	})
	if err != nil {
		t.Fatalf("create alex: %v", err)
	}
	sam, err := queries.CreateUser(ctx, sqlc.CreateUserParams{
		ID: "u_sam", Email: "sam@example.com", Name: "Sam", VenmoHandle: "sam-demo", CreatedAt: now,
	})
	if err != nil {
		t.Fatalf("create sam: %v", err)
	}

	sessions, err := auth.NewSessionManager([]byte("0123456789abcdef0123456789abcdef"), false)
	if err != nil {
		t.Fatalf("new session manager: %v", err)
	}

	r, _ := NewRouter(Deps{
		DB:             sqlDB,
		Queries:        queries,
		Sessions:       sessions,
		AllowedEmails:  allowedEmails,
		AdminEmails:    adminEmails,
		Env:            "test",
		MCPEnabled:     true,
		PublicURL:      testMCPPublicURL,
		MCPHistoryDays: historyDays,
	})

	clientID := "cli_test_mcp"
	_, err = queries.CreateOAuthClient(ctx, sqlc.CreateOAuthClientParams{
		ID:                      clientID,
		ClientName:              "Gemini Test",
		RedirectUrisJson:        `["https://oauth-redirect.googleusercontent.com/r/splitledger"]`,
		GrantTypesJson:          `["authorization_code","refresh_token"]`,
		Scope:                   "ledger:read ledger:write",
		TokenEndpointAuthMethod: auth.OAuthAuthMethodNone,
		CreatedAt:               now,
	})
	if err != nil {
		t.Fatalf("create oauth client: %v", err)
	}

	alexGrantID, alexTok := seedOAuthGrant(t, queries, clientID, alex.ID, "ledger:read ledger:write", time.Now().UTC().Add(time.Hour))
	_, samTok := seedOAuthGrant(t, queries, clientID, sam.ID, "ledger:read ledger:write", time.Now().UTC().Add(time.Hour))

	return &mcpTestHarness{
		router:      r,
		srvDB:       sqlDB,
		queries:     queries,
		sessions:    sessions,
		alex:        alex,
		sam:         sam,
		clientID:    clientID,
		alexGrantID: alexGrantID,
		alexToken:   alexTok,
		samToken:    samTok,
	}
}

func seedOAuthGrant(t *testing.T, queries *sqlc.Queries, clientID, userID, scope string, accessExp time.Time) (grantID, accessToken string) {
	t.Helper()
	var err error
	grantID = "gr_" + db.NewID()
	accessToken, err = auth.GenerateOpaqueToken()
	if err != nil {
		t.Fatalf("generate access token: %v", err)
	}
	refreshToken, err := auth.GenerateOpaqueToken()
	if err != nil {
		t.Fatalf("generate refresh token: %v", err)
	}
	now := time.Now().UTC()
	_, err = queries.CreateOAuthToken(context.Background(), sqlc.CreateOAuthTokenParams{
		ID:               grantID,
		ClientID:         clientID,
		UserID:           userID,
		Scope:            scope,
		AccessTokenHash:  auth.HashTokenSHA256(accessToken),
		RefreshTokenHash: sql.NullString{String: auth.HashTokenSHA256(refreshToken), Valid: true},
		AccessExpiresAt:  accessExp.UTC().Format(db.FixedWidthRFC3339Layout),
		RefreshExpiresAt: now.Add(90 * 24 * time.Hour).Format(db.FixedWidthRFC3339Layout),
		CreatedAt:        now.Format(db.FixedWidthRFC3339Layout),
	})
	if err != nil {
		t.Fatalf("create oauth token: %v", err)
	}
	return grantID, accessToken
}

func (h *mcpTestHarness) sessionCookie(t *testing.T, userID string) *http.Cookie {
	t.Helper()
	tok, err := h.sessions.Sign(userID)
	if err != nil {
		t.Fatalf("sign session: %v", err)
	}
	return h.sessions.BuildCookie(tok)
}

type jsonRPCResp struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  json.RawMessage `json:"result"`
	Error   *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

type mcpToolCallResp struct {
	Content []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content"`
	StructuredContent json.RawMessage `json:"structuredContent"`
	IsError           bool            `json:"isError"`
}

func (h *mcpTestHarness) postMCP(t *testing.T, token string, protoVersion string, body map[string]any, headers map[string]string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("marshal mcp request: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewReader(raw))
	req.Host = "ledger.example.com"
	req.RemoteAddr = "127.0.0.1:12345"
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if protoVersion != "" {
		req.Header.Set("Mcp-Protocol-Version", protoVersion)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	for _, c := range cookies {
		req.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	h.router.ServeHTTP(rec, req)
	return rec
}

func (h *mcpTestHarness) callTool(t *testing.T, token, name string, args map[string]any) (mcpToolCallResp, map[string]any) {
	t.Helper()
	rec := h.postMCP(t, token, "2025-11-25", map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      name,
			"arguments": args,
		},
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("tools/call %s: HTTP %d body=%s", name, rec.Code, rec.Body.String())
	}
	var rpc jsonRPCResp
	if err := json.Unmarshal(rec.Body.Bytes(), &rpc); err != nil {
		t.Fatalf("decode rpc for %s: %v body=%s", name, err, rec.Body.String())
	}
	if rpc.Error != nil {
		t.Fatalf("tools/call %s unexpected RPC error: %+v", name, rpc.Error)
	}
	var res mcpToolCallResp
	if err := json.Unmarshal(rpc.Result, &res); err != nil {
		t.Fatalf("decode CallToolResult for %s: %v raw=%s", name, err, string(rpc.Result))
	}
	if len(res.StructuredContent) != 0 && string(res.StructuredContent) != "null" {
		t.Fatalf("tools/call %s must NOT populate structuredContent, got: %s", name, string(res.StructuredContent))
	}
	if len(res.Content) != 1 || res.Content[0].Type != "text" {
		t.Fatalf("tools/call %s expected single TextContent, got: %+v", name, res.Content)
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(res.Content[0].Text), &parsed); err != nil {
		t.Fatalf("tools/call %s TextContent is not valid JSON: %v text=%s", name, err, res.Content[0].Text)
	}
	return res, parsed
}

func (h *mcpTestHarness) apiPost(t *testing.T, userID, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	raw, _ := json.Marshal(body)
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(raw))
	req.Host = "ledger.example.com"
	req.Header.Set("Content-Type", "application/json")
	req.AddCookie(h.sessionCookie(t, userID))
	rec := httptest.NewRecorder()
	h.router.ServeHTTP(rec, req)
	return rec
}

func mustCreateGroup(t *testing.T, h *mcpTestHarness, creatorID, name, currency string, memberIDs []string) string {
	t.Helper()
	rec := h.apiPost(t, creatorID, "/api/groups", map[string]any{
		"name":       name,
		"currency":   currency,
		"member_ids": memberIDs,
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create group %s: HTTP %d body=%s", name, rec.Code, rec.Body.String())
	}
	var resp struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode group: %v", err)
	}
	return resp.ID
}

func mustCreateExpense(t *testing.T, h *mcpTestHarness, actorID, groupID string, body map[string]any) string {
	t.Helper()
	if body["split_mode"] == "equal" {
		if _, ok := body["participants"]; !ok {
			body["participants"] = []string{h.alex.ID, h.sam.ID}
		}
	}
	rec := h.apiPost(t, actorID, "/api/groups/"+groupID+"/expenses", body)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create expense: HTTP %d body=%s", rec.Code, rec.Body.String())
	}
	var resp struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode expense: %v", err)
	}
	return resp.ID
}

func mustSettle(t *testing.T, h *mcpTestHarness, actorID, groupID, fromID, toID string, amountMinor int64, settledDate string) string {
	t.Helper()
	rec := h.apiPost(t, actorID, "/api/groups/"+groupID+"/settlements", map[string]any{
		"from_user_id": fromID,
		"to_user_id":   toID,
		"amount_minor": amountMinor,
		"method":       "venmo",
		"settled_date": settledDate,
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create settlement: HTTP %d body=%s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Settlement struct {
			ID string `json:"id"`
		} `json:"settlement"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode settlement: %v", err)
	}
	if resp.Settlement.ID == "" {
		t.Fatalf("expected non-empty settlement.id in %s", rec.Body.String())
	}
	return resp.Settlement.ID
}

func TestMCPDisabledReturns404(t *testing.T) {
	r, _ := NewRouter(Deps{Env: "production", MCPEnabled: false})
	for _, method := range []string{http.MethodGet, http.MethodPost, http.MethodOptions} {
		for _, path := range []string{"/mcp", "/mcp/"} {
			req := httptest.NewRequest(method, path, strings.NewReader(`{}`))
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, req)
			if rec.Code != http.StatusNotFound {
				t.Fatalf("%s %s with MCPEnabled=false: got %d, want 404", method, path, rec.Code)
			}
		}
	}
}

func TestMCPHandshakeBrandingAnd2025Protocol(t *testing.T) {
	h := newMCPTestHarness(t, []string{"alex@example.com", "sam@example.com"}, nil, 40)

	// 1. Initialize with 2025-11-25 (required by Google Connected Apps).
	initRec := h.postMCP(t, h.alexToken, "", map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "initialize",
		"params": map[string]any{
			"protocolVersion": "2025-11-25",
			"capabilities":    map[string]any{},
			"clientInfo":      map[string]any{"name": "gemini-test", "version": "1.0.0"},
		},
	}, nil)
	if initRec.Code != http.StatusOK {
		t.Fatalf("initialize: HTTP %d body=%s", initRec.Code, initRec.Body.String())
	}
	var rpc jsonRPCResp
	if err := json.Unmarshal(initRec.Body.Bytes(), &rpc); err != nil {
		t.Fatalf("decode init rpc: %v", err)
	}
	if rpc.Error != nil {
		t.Fatalf("init rpc error: %+v", rpc.Error)
	}
	var initRes struct {
		ProtocolVersion string `json:"protocolVersion"`
		ServerInfo      struct {
			Name        string `json:"name"`
			Title       string `json:"title"`
			Description string `json:"description"`
			WebsiteURL  string `json:"websiteUrl"`
			Icons       []struct {
				Src      string   `json:"src"`
				MIMEType string   `json:"mimeType"`
				Sizes    []string `json:"sizes"`
			} `json:"icons"`
		} `json:"serverInfo"`
		Instructions string `json:"instructions"`
	}
	if err := json.Unmarshal(rpc.Result, &initRes); err != nil {
		t.Fatalf("decode init result: %v", err)
	}
	if initRes.ProtocolVersion != "2025-11-25" {
		t.Fatalf("protocolVersion = %q, want 2025-11-25", initRes.ProtocolVersion)
	}
	if initRes.ServerInfo.Name != "SplitLedger" || initRes.ServerInfo.Title != "SplitLedger" {
		t.Fatalf("serverInfo name/title = %q/%q, want SplitLedger/SplitLedger", initRes.ServerInfo.Name, initRes.ServerInfo.Title)
	}
	if !strings.Contains(initRes.ServerInfo.Description, "splitting bills") || !strings.Contains(initRes.ServerInfo.Description, "monthly spending") {
		t.Fatalf("serverInfo description should reflect core intents, got: %q", initRes.ServerInfo.Description)
	}
	if initRes.ServerInfo.WebsiteURL != testMCPPublicURL {
		t.Fatalf("websiteUrl = %q, want %q", initRes.ServerInfo.WebsiteURL, testMCPPublicURL)
	}
	if len(initRes.ServerInfo.Icons) != 3 {
		t.Fatalf("expected 3 server icons, got %+v", initRes.ServerInfo.Icons)
	}
	primaryIcon := initRes.ServerInfo.Icons[0]
	if primaryIcon.Src != testMCPPublicURL+"/icon-512.png" || primaryIcon.MIMEType != "image/png" || len(primaryIcon.Sizes) != 1 || primaryIcon.Sizes[0] != "512x512" {
		t.Fatalf("primary server icon = %+v, want src=%q mimeType=image/png sizes=[512x512]", primaryIcon, testMCPPublicURL+"/icon-512.png")
	}
	svgIcon := initRes.ServerInfo.Icons[2]
	if svgIcon.Src != testMCPPublicURL+"/logo.svg" || svgIcon.MIMEType != "image/svg+xml" || len(svgIcon.Sizes) != 1 || svgIcon.Sizes[0] != "any" {
		t.Fatalf("svg fallback icon = %+v, want src=%q mimeType=image/svg+xml sizes=[any]", svgIcon, testMCPPublicURL+"/logo.svg")
	}
	for _, wantHint := range []string{
		"mcp_window",
		"decimal amounts",
		"split_mode",
		"use_default_split",
		"possible_duplicate",
		"isError",
		"partial_failure",
		"human-readable breakdown",
		"Venmo",
	} {
		if !strings.Contains(initRes.Instructions, wantHint) {
			t.Fatalf("instructions should mention %s, got: %q", wantHint, initRes.Instructions)
		}
	}
	if strings.Contains(strings.ToLower(initRes.Instructions), "splitwise") {
		t.Fatalf("instructions must not reference competing apps: %q", initRes.Instructions)
	}
	if len(initRes.Instructions) > 1000 {
		t.Fatalf("instructions should remain concise (got %d chars): %q", len(initRes.Instructions), initRes.Instructions)
	}

	// 2. tools/list lists all 16 read tools + 19 write tools (35 total) for a read+write token, and NO excluded surfaces.
	listRec := h.postMCP(t, h.alexToken, "2025-11-25", map[string]any{
		"jsonrpc": "2.0",
		"id":      2,
		"method":  "tools/list",
	}, nil)
	if listRec.Code != http.StatusOK {
		t.Fatalf("tools/list: HTTP %d body=%s", listRec.Code, listRec.Body.String())
	}
	var listRPC jsonRPCResp
	if err := json.Unmarshal(listRec.Body.Bytes(), &listRPC); err != nil {
		t.Fatalf("decode list rpc: %v", err)
	}
	var listRes struct {
		Tools []struct {
			Name        string `json:"name"`
			Title       string `json:"title"`
			Annotations struct {
				ReadOnlyHint    bool  `json:"readOnlyHint"`
				DestructiveHint *bool `json:"destructiveHint"`
				IdempotentHint  bool  `json:"idempotentHint"`
				OpenWorldHint   *bool `json:"openWorldHint"`
			} `json:"annotations"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(listRPC.Result, &listRes); err != nil {
		t.Fatalf("decode tools list: %v", err)
	}
	wantRead := map[string]bool{
		"list_groups":                      true,
		"get_group_summary":                true,
		"search_expenses":                  true,
		"get_expense_detail":               true,
		"get_monthly_spending":             true,
		"get_spending_summary":             true,
		"get_group_budgets":                true,
		"list_recurring_bills":             true,
		"get_recurring_bill":               true,
		"list_linkable_recurring_expenses": true,
		"check_duplicate_expenses":         true,
		"get_venmo_settle_link":            true,
		"list_activity_events":             true,
		"list_suggestions":                 true,
		"list_settlements":                 true,
		"get_fx_rate":                      true,
	}
	wantWrite := map[string]bool{
		"add_expenses":                        true,
		"update_expenses":                     true,
		"delete_expenses":                     true,
		"restore_expenses":                    true,
		"add_refunds":                         true,
		"update_refunds":                      true,
		"delete_refunds":                      true,
		"record_settlement":                   true,
		"delete_settlement":                   true,
		"confirm_recurring_bill":              true,
		"skip_recurring_bill":                 true,
		"create_recurring_bills":              true,
		"update_recurring_bills":              true,
		"stop_recurring_bills":                true,
		"link_expenses_to_recurring_bill":     true,
		"unlink_expenses_from_recurring_bill": true,
		"update_group_categories":             true,
		"merge_tags":                          true,
		"add_comments":                        true,
	}
	if len(listRes.Tools) != len(wantRead)+len(wantWrite) {
		t.Fatalf("got %d tools (%+v), want %d", len(listRes.Tools), listRes.Tools, len(wantRead)+len(wantWrite))
	}
	for _, tool := range listRes.Tools {
		if !wantRead[tool.Name] && !wantWrite[tool.Name] {
			t.Fatalf("unexpected tool exposed: %q", tool.Name)
		}
		if tool.Title == "" {
			t.Fatalf("tool %q missing human-readable title", tool.Name)
		}
		if tool.Name == "get_fx_rate" {
			if tool.Annotations.OpenWorldHint == nil || !*tool.Annotations.OpenWorldHint {
				t.Fatalf("get_fx_rate expected openWorldHint=true")
			}
		} else if tool.Annotations.OpenWorldHint == nil || *tool.Annotations.OpenWorldHint {
			t.Fatalf("tool %q expected openWorldHint=false", tool.Name)
		}
		if wantRead[tool.Name] {
			if !tool.Annotations.ReadOnlyHint || !tool.Annotations.IdempotentHint {
				t.Fatalf("read tool %q expected readOnlyHint=true & idempotentHint=true, got %+v", tool.Name, tool.Annotations)
			}
			if tool.Annotations.DestructiveHint == nil || *tool.Annotations.DestructiveHint {
				t.Fatalf("read tool %q expected destructiveHint=false", tool.Name)
			}
		} else if tool.Name == "restore_expenses" {
			if tool.Annotations.ReadOnlyHint || !tool.Annotations.IdempotentHint {
				t.Fatalf("restore_expenses expected readOnlyHint=false & idempotentHint=true, got %+v", tool.Annotations)
			}
			if tool.Annotations.DestructiveHint == nil || *tool.Annotations.DestructiveHint {
				t.Fatalf("restore_expenses expected destructiveHint=false")
			}
		} else if tool.Name == "update_group_categories" ||
			tool.Name == "merge_tags" ||
			tool.Name == "update_recurring_bills" ||
			tool.Name == "link_expenses_to_recurring_bill" ||
			tool.Name == "unlink_expenses_from_recurring_bill" {
			if tool.Annotations.ReadOnlyHint || !tool.Annotations.IdempotentHint {
				t.Fatalf("%s expected readOnlyHint=false & idempotentHint=true, got %+v", tool.Name, tool.Annotations)
			}
			if tool.Annotations.DestructiveHint == nil || !*tool.Annotations.DestructiveHint {
				t.Fatalf("%s expected destructiveHint=true", tool.Name)
			}
		} else {
			if tool.Annotations.ReadOnlyHint || tool.Annotations.IdempotentHint {
				t.Fatalf("write tool %q expected readOnlyHint=false & idempotentHint=false, got %+v", tool.Name, tool.Annotations)
			}
			if tool.Annotations.DestructiveHint == nil || !*tool.Annotations.DestructiveHint {
				t.Fatalf("write tool %q expected destructiveHint=true", tool.Name)
			}
		}
		for _, forbidden := range []string{"import", "attachment", "avatar", "push", "invite", "admin", "maintenance", "hard_delete"} {
			if strings.Contains(tool.Name, forbidden) {
				t.Fatalf("excluded surface %q leaked in tool %q", forbidden, tool.Name)
			}
		}
	}

	// 1b. notifications/initialized is accepted (HTTP 202) in stateless mode.
	notifRec := h.postMCP(t, h.alexToken, "2025-11-25", map[string]any{
		"jsonrpc": "2.0",
		"method":  "notifications/initialized",
	}, nil)
	if notifRec.Code != http.StatusAccepted {
		t.Fatalf("notifications/initialized: got %d, want 202 body=%s", notifRec.Code, notifRec.Body.String())
	}

	// 3. GET /mcp returns 405 Method Not Allowed in stateless mode.
	getReq := httptest.NewRequest(http.MethodGet, "/mcp", nil)
	getReq.Host = "ledger.example.com"
	getReq.Header.Set("Authorization", "Bearer "+h.alexToken)
	getRec := httptest.NewRecorder()
	h.router.ServeHTTP(getRec, getReq)
	if getRec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET /mcp: got %d, want 405", getRec.Code)
	}
}

func TestMCPSecurityMiddleware(t *testing.T) {
	h := newMCPTestHarness(t, []string{"alex@example.com", "sam@example.com"}, []string{"alex@example.com"}, 40)

	// 1. Cookie-only request rejected with 401 + WWW-Authenticate resource_metadata.
	rec := h.postMCP(t, "", "2025-11-25", map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/list"}, nil, h.sessionCookie(t, h.alex.ID))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("cookie-only /mcp: got %d, want 401", rec.Code)
	}
	wwwAuth := rec.Header().Get("WWW-Authenticate")
	if !strings.Contains(wwwAuth, `resource_metadata="`+testMCPPublicURL+`/.well-known/oauth-protected-resource"`) {
		t.Fatalf("missing resource_metadata in WWW-Authenticate: %q", wwwAuth)
	}

	// 2. Invalid token -> 401.
	rec = h.postMCP(t, "not-a-real-token", "2025-11-25", map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/list"}, nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("invalid token /mcp: got %d, want 401", rec.Code)
	}

	// 3. Expired token -> 401.
	_, expiredTok := seedOAuthGrant(t, h.queries, h.clientID, h.alex.ID, "ledger:read", time.Now().UTC().Add(-time.Minute))
	rec = h.postMCP(t, expiredTok, "2025-11-25", map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/list"}, nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expired token /mcp: got %d, want 401", rec.Code)
	}

	// 4. Revoked token -> 401.
	revokedGrant, revokedTok := seedOAuthGrant(t, h.queries, h.clientID, h.alex.ID, "ledger:read", time.Now().UTC().Add(time.Hour))
	_, _ = h.queries.RevokeOAuthTokenByIDAndUser(context.Background(), sqlc.RevokeOAuthTokenByIDAndUserParams{
		RevokedAt: sql.NullString{String: db.NowRFC3339(), Valid: true},
		ID:        revokedGrant,
		UserID:    h.alex.ID,
	})
	rec = h.postMCP(t, revokedTok, "2025-11-25", map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/list"}, nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("revoked token /mcp: got %d, want 401", rec.Code)
	}

	// 5. Cross-origin Origin -> 403; exact PUBLIC_URL Origin -> 200; absent Origin -> 200.
	rec = h.postMCP(t, h.alexToken, "2025-11-25", map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/list"}, map[string]string{
		"Origin": "https://evil.example.com",
	})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("cross-origin /mcp: got %d, want 403", rec.Code)
	}
	rec = h.postMCP(t, h.alexToken, "2025-11-25", map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/list"}, map[string]string{
		"Origin": testMCPPublicURL,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("same-origin /mcp: got %d, want 200 body=%s", rec.Code, rec.Body.String())
	}

	// 6. Read-only token calling a write tool name directly gets insufficient_scope.
	_, roTok := seedOAuthGrant(t, h.queries, h.clientID, h.alex.ID, "ledger:read", time.Now().UTC().Add(time.Hour))
	res, errBody := h.callTool(t, roTok, "add_expenses", map[string]any{"group_id": "g1"})
	if !res.IsError || errBody["error"] != "insufficient_scope" {
		t.Fatalf("expected insufficient_scope error, got isError=%v body=%+v", res.IsError, errBody)
	}

	// 7. Throttled last_used_at is populated on first request.
	grant, err := h.queries.GetOAuthTokenByID(context.Background(), h.alexGrantID)
	if err != nil || !grant.LastUsedAt.Valid || grant.LastUsedAt.String == "" {
		t.Fatalf("expected last_used_at to be updated on MCP request, got %+v err=%v", grant.LastUsedAt, err)
	}
	firstUsed := grant.LastUsedAt.String
	_ = h.postMCP(t, h.alexToken, "2025-11-25", map[string]any{"jsonrpc": "2.0", "id": 2, "method": "tools/list"}, nil)
	grant2, _ := h.queries.GetOAuthTokenByID(context.Background(), h.alexGrantID)
	if grant2.LastUsedAt.String != firstUsed {
		t.Fatalf("last_used_at should be throttled within 1 min: got %q then %q", firstUsed, grant2.LastUsedAt.String)
	}

	// 8. Maintenance mode -> 503 even for admin user (Alex).
	_, err = h.queries.UpsertMaintenanceMode(context.Background(), sqlc.UpsertMaintenanceModeParams{
		Enabled:                 1,
		Message:                 "Upgrading database",
		StartedAt:               sql.NullString{String: db.NowRFC3339(), Valid: true},
		ExpectedDurationMinutes: sql.NullInt64{Int64: 15, Valid: true},
		UpdatedAt:               db.NowRFC3339(),
		UpdatedByUserID:         sql.NullString{String: h.alex.ID, Valid: true},
	})
	if err != nil {
		t.Fatalf("enable maintenance: %v", err)
	}
	rec = h.postMCP(t, h.alexToken, "2025-11-25", map[string]any{"jsonrpc": "2.0", "id": 3, "method": "tools/list"}, nil)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("maintenance mode /mcp: got %d, want 503 body=%s", rec.Code, rec.Body.String())
	}

	// 9. User removed from ALLOWED_EMAILS -> 401.
	h2 := newMCPTestHarness(t, []string{"sam@example.com"}, nil, 40)
	_, removedTok := seedOAuthGrant(t, h2.queries, h2.clientID, h2.alex.ID, "ledger:read", time.Now().UTC().Add(time.Hour))
	rec = h2.postMCP(t, removedTok, "2025-11-25", map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/list"}, nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("removed ALLOWED_EMAILS user /mcp: got %d, want 401", rec.Code)
	}
}

func TestMCPReadToolsAndVisibilityWindow(t *testing.T) {
	h := newMCPTestHarness(t, []string{"alex@example.com", "sam@example.com"}, nil, 40)
	today := time.Now().UTC()
	d := func(daysAgo int) string {
		return today.AddDate(0, 0, -daysAgo).Format("2006-01-02")
	}

	// Groups: Household (USD), Private Trip (Sam only), Tokyo Trip (JPY), Legacy Import (never settled).
	householdID := mustCreateGroup(t, h, h.alex.ID, "Household", "USD", []string{h.sam.ID})
	privateID := mustCreateGroup(t, h, h.sam.ID, "Private Trip", "USD", nil)
	tokyoID := mustCreateGroup(t, h, h.alex.ID, "Tokyo Trip", "JPY", []string{h.sam.ID})
	legacyID := mustCreateGroup(t, h, h.alex.ID, "Legacy Import", "USD", []string{h.sam.ID})

	// Household Scenario 1: 40-day floor after recent settlement (5 days ago).
	// Old Rent (60d ago) settled, Recent Groceries (20d ago) settled, Old Sushi (180d ago) settled tagged "dining".
	oldRentID := mustCreateExpense(t, h, h.alex.ID, householdID, map[string]any{
		"payee":           "Old Rent",
		"description":     "September lease",
		"category":        "Housing",
		"tags":            []string{"housing"},
		"expense_date":    d(60),
		"amount_minor":    100000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
	})
	oldSushiDate := d(180)
	oldSushiMonth := oldSushiDate[:7]
	oldSushiID := mustCreateExpense(t, h, h.alex.ID, householdID, map[string]any{
		"payee":           "Old Sushi Secret",
		"description":     "Omakase night",
		"category":        "Dining",
		"tags":            []string{"dining"},
		"expense_date":    oldSushiDate,
		"amount_minor":    12000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
	})
	recentGroceriesID := mustCreateExpense(t, h, h.alex.ID, householdID, map[string]any{
		"payee":           "Recent Groceries",
		"description":     "Whole Foods run",
		"category":        "Groceries",
		"tags":            []string{"food"},
		"expense_date":    d(20),
		"amount_minor":    8000,
		"paid_by_user_id": h.sam.ID,
		"split_mode":      "equal",
	})
	// Alex & Sam settle up 5 days ago (net Sam owes Alex (100000+12000-8000)/2 = 52000).
	mustSettle(t, h, h.sam.ID, householdID, h.sam.ID, h.alex.ID, 52000, d(5))

	// Add a recent receipt_uri directly in SQLite to verify get_expense_detail never exposes receipt_uri.
	_, err := h.srvDB.Exec(`UPDATE expenses SET receipt_uri = 'private/receipt-123.jpg' WHERE id = ?`, recentGroceriesID)
	if err != nil {
		t.Fatalf("set receipt_uri: %v", err)
	}

	// Add an active recurring bill linked to Old Rent (outside window) and Recent Groceries (inside window).
	_, err = h.queries.CreateRecurringRule(context.Background(), sqlc.CreateRecurringRuleParams{
		ID:              "rec_rent",
		GroupID:         householdID,
		Payee:           "Monthly Rent",
		Description:     "Apartment rent",
		Icon:            "🏠",
		Category:        "Housing",
		TagsJson:        `["housing"]`,
		AmountMinor:     100000,
		Currency:        "USD",
		PaidByUserID:    h.alex.ID,
		SplitMode:       "equal",
		SplitConfigJson: `{}`,
		Frequency:       "monthly",
		DayOfMonth:      1,
		NextRunDate:     d(1), // due
		Active:          1,
		CreatedBy:       h.alex.ID,
		CreatedAt:       db.NowRFC3339(),
		UpdatedAt:       db.NowRFC3339(),
	})
	if err != nil {
		t.Fatalf("create recurring rule: %v", err)
	}
	_, _ = h.srvDB.Exec(`UPDATE expenses SET recurring_rule_id = 'rec_rent' WHERE id IN (?, ?)`, oldRentID, recentGroceriesID)

	// 1. list_groups returns Alex's 3 groups (NOT Private Trip).
	res, body := h.callTool(t, h.alexToken, "list_groups", map[string]any{})
	if res.IsError {
		t.Fatalf("list_groups error: %+v", body)
	}
	groups := body["groups"].([]any)
	if len(groups) != 3 {
		t.Fatalf("list_groups returned %d groups, want 3: %+v", len(groups), groups)
	}

	// 2. Non-member group access -> forbidden error.
	res, body = h.callTool(t, h.alexToken, "get_group_summary", map[string]any{"group_id": privateID})
	if !res.IsError || body["error"] != "forbidden" {
		t.Fatalf("expected forbidden for non-member, got isError=%v body=%+v", res.IsError, body)
	}

	// 3. search_expenses respects 40-day floor after recent settlement.
	res, body = h.callTool(t, h.alexToken, "search_expenses", map[string]any{"group_id": householdID})
	if res.IsError {
		t.Fatalf("search_expenses error: %+v", body)
	}
	rawJSON := res.Content[0].Text
	if !strings.Contains(rawJSON, "Recent Groceries") {
		t.Fatalf("expected Recent Groceries in search_expenses, got: %s", rawJSON)
	}
	if strings.Contains(rawJSON, "Old Rent") || strings.Contains(rawJSON, "Old Sushi Secret") {
		t.Fatalf("out-of-window settled items leaked in search_expenses: %s", rawJSON)
	}
	win := body["mcp_window"].(map[string]any)
	if win["includes_open_cycle"] != true || win["has_settlement_line"] != true || int(win["history_days"].(float64)) != 40 {
		t.Fatalf("unexpected mcp_window: %+v", win)
	}

	// Filtering by payer name ("Sam") + tag + pagination.
	res, body = h.callTool(t, h.alexToken, "search_expenses", map[string]any{
		"group_id": householdID,
		"payer":    "sam",
		"category": "Groceries",
		"limit":    1,
	})
	if res.IsError || int(body["total_count"].(float64)) != 1 {
		t.Fatalf("filtered search_expenses failed: %+v", body)
	}

	// 4. get_expense_detail on Old Rent -> outside_mcp_window + PWA deep link, zero item leaks.
	res, body = h.callTool(t, h.alexToken, "get_expense_detail", map[string]any{
		"group_id":   householdID,
		"expense_id": oldRentID,
	})
	if !res.IsError || body["error"] != "outside_mcp_window" {
		t.Fatalf("expected outside_mcp_window for Old Rent, got isError=%v body=%+v", res.IsError, body)
	}
	wantURL := fmt.Sprintf("%s/groups/%s/expenses/%s", testMCPPublicURL, householdID, oldRentID)
	if body["url"] != wantURL {
		t.Fatalf("outside_mcp_window url = %v, want %q", body["url"], wantURL)
	}
	if strings.Contains(res.Content[0].Text, "September lease") || strings.Contains(res.Content[0].Text, "100000") {
		t.Fatalf("outside_mcp_window leaked expense details: %s", res.Content[0].Text)
	}

	// get_expense_detail on Recent Groceries succeeds, sets has_receipt=true, omits receipt_uri.
	res, body = h.callTool(t, h.alexToken, "get_expense_detail", map[string]any{
		"group_id":   householdID,
		"expense_id": recentGroceriesID,
	})
	if res.IsError {
		t.Fatalf("get_expense_detail Recent Groceries failed: %+v", body)
	}
	if body["has_receipt"] != true || strings.Contains(res.Content[0].Text, "private/receipt-123.jpg") {
		t.Fatalf("expected has_receipt=true without exposing receipt_uri: %s", res.Content[0].Text)
	}
	if body["amount_formatted"] != "$80.00" {
		t.Fatalf("amount_formatted = %v, want $80.00", body["amount_formatted"])
	}

	// 5. get_monthly_spending has NO history limit and exposes zero line-item names.
	res, body = h.callTool(t, h.alexToken, "get_monthly_spending", map[string]any{
		"group_id": householdID,
		"month":    oldSushiMonth,
	})
	if res.IsError {
		t.Fatalf("get_monthly_spending failed: %+v", body)
	}
	if int64(body["gross_spend_minor"].(float64)) != 12000 {
		t.Fatalf("expected 12000 gross_spend_minor for 180-day-old month, got: %+v", body)
	}
	if strings.Contains(res.Content[0].Text, "Old Sushi Secret") || strings.Contains(res.Content[0].Text, "Omakase") {
		t.Fatalf("get_monthly_spending leaked line-item details: %s", res.Content[0].Text)
	}
	// Verify search_expenses for that same month omits Old Sushi.
	res, body = h.callTool(t, h.alexToken, "search_expenses", map[string]any{
		"group_id":  householdID,
		"date_from": oldSushiMonth + "-01",
		"date_to":   oldSushiMonth + "-28",
	})
	if res.IsError || int(body["total_count"].(float64)) != 0 {
		t.Fatalf("search_expenses for 180d old month should be empty, got: %+v", body)
	}
	_ = oldSushiID

	// 6. list_recurring_bills exposes active rule + hides Old Rent while counting it.
	res, body = h.callTool(t, h.alexToken, "list_recurring_bills", map[string]any{"group_id": householdID})
	if res.IsError {
		t.Fatalf("list_recurring_bills failed: %+v", body)
	}
	rules := body["rules"].([]any)
	if len(rules) != 1 {
		t.Fatalf("expected 1 active recurring rule, got %+v", rules)
	}
	rule0 := rules[0].(map[string]any)
	if rule0["status"] != "due" || int(rule0["older_hidden_match_count"].(float64)) != 1 {
		t.Fatalf("unexpected recurring rule payload: %+v", rule0)
	}
	if strings.Contains(res.Content[0].Text, "Old Rent") {
		t.Fatalf("list_recurring_bills leaked out-of-window Old Rent: %s", res.Content[0].Text)
	}

	// 7. check_duplicate_expenses redacts out-of-window match to { outside_mcp_window: true }.
	res, body = h.callTool(t, h.alexToken, "check_duplicate_expenses", map[string]any{
		"group_id": householdID,
		"candidates": []map[string]any{{
			"date":     d(60),
			"amount":   "1000.00",
			"currency": "USD",
			"payee":    "Old Rent",
		}},
	})
	if res.IsError {
		t.Fatalf("check_duplicate_expenses failed: %+v", body)
	}
	dupRes0 := body["results"].([]any)[0].(map[string]any)
	matches := dupRes0["matches"].([]any)
	if len(matches) != 1 {
		t.Fatalf("expected 1 redacted match, got %+v", body)
	}
	m0 := matches[0].(map[string]any)
	if len(m0) != 1 || m0["outside_mcp_window"] != true {
		t.Fatalf("expected redacted {outside_mcp_window: true}, got: %+v", m0)
	}
	if strings.Contains(res.Content[0].Text, "September lease") {
		t.Fatalf("duplicate check leaked out-of-window description: %s", res.Content[0].Text)
	}

	// 8. Long open cycle (>40d back to settlement line).
	longCycleID := mustCreateGroup(t, h, h.alex.ID, "Long Cycle", "USD", []string{h.sam.ID})
	mustCreateExpense(t, h, h.alex.ID, longCycleID, map[string]any{
		"payee":           "Old Dinner",
		"expense_date":    d(90),
		"amount_minor":    4000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
	})
	mustSettle(t, h, h.sam.ID, longCycleID, h.sam.ID, h.alex.ID, 2000, d(80))
	mustCreateExpense(t, h, h.alex.ID, longCycleID, map[string]any{
		"payee":           "Flight",
		"expense_date":    d(70),
		"amount_minor":    50000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
	})
	res, body = h.callTool(t, h.alexToken, "search_expenses", map[string]any{"group_id": longCycleID})
	if res.IsError {
		t.Fatalf("long cycle search_expenses error: %+v", body)
	}
	if !strings.Contains(res.Content[0].Text, "Flight") {
		t.Fatalf("expected open-cycle Flight (70d ago) visible, got: %s", res.Content[0].Text)
	}
	if strings.Contains(res.Content[0].Text, "Old Dinner") {
		t.Fatalf("expected settled Old Dinner (90d ago) hidden, got: %s", res.Content[0].Text)
	}
	res, body = h.callTool(t, h.alexToken, "get_group_summary", map[string]any{"group_id": longCycleID})
	if res.IsError {
		t.Fatalf("long cycle get_group_summary error: %+v", body)
	}
	var balSum int64
	for _, b := range body["balances"].([]any) {
		balSum += int64(b.(map[string]any)["balance_minor"].(float64))
	}
	if balSum != 0 {
		t.Fatalf("expected net balances summing to 0, got %d", balSum)
	}

	// 9. Never-settled group sees older unsettled items (paginated).
	mustCreateExpense(t, h, h.alex.ID, legacyID, map[string]any{
		"payee":           "Sofa",
		"expense_date":    d(120),
		"amount_minor":    60000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
	})
	mustCreateExpense(t, h, h.alex.ID, legacyID, map[string]any{
		"payee":           "Lamp",
		"expense_date":    d(110),
		"amount_minor":    10000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
	})
	res, body = h.callTool(t, h.alexToken, "search_expenses", map[string]any{"group_id": legacyID, "limit": 1})
	if res.IsError || body["has_more"] != true || body["next_cursor"] == "" {
		t.Fatalf("expected paginated results on never-settled group: %+v", body)
	}
	win = body["mcp_window"].(map[string]any)
	if win["has_settlement_line"] != false {
		t.Fatalf("expected has_settlement_line=false, got %+v", win)
	}
	res2, body2 := h.callTool(t, h.alexToken, "search_expenses", map[string]any{
		"group_id": legacyID,
		"limit":    1,
		"cursor":   body["next_cursor"],
	})
	if res2.IsError || !strings.Contains(res2.Content[0].Text, "Sofa") {
		t.Fatalf("expected page 2 to return Sofa, got: %+v", body2)
	}

	// 10. Household get_group_summary hides Old Rent/Old Sushi while keeping exact net balances.
	res, body = h.callTool(t, h.alexToken, "get_group_summary", map[string]any{"group_id": householdID})
	if res.IsError {
		t.Fatalf("household get_group_summary failed: %+v", body)
	}
	if int64(body["your_balance_minor"].(float64)) != 0 {
		t.Fatalf("expected settled Household balance 0, got: %+v", body)
	}
	if strings.Contains(res.Content[0].Text, "Old Rent") || strings.Contains(res.Content[0].Text, "Old Sushi Secret") {
		t.Fatalf("household get_group_summary leaked out-of-window items: %s", res.Content[0].Text)
	}

	// 11. Ambiguous member resolution lists both matching members.
	_, err = h.queries.CreateUser(context.Background(), sqlc.CreateUserParams{
		ID: "u_sam2", Email: "sam2@example.com", Name: "Sam", VenmoHandle: "sam-other", CreatedAt: db.NowRFC3339(),
	})
	if err != nil {
		t.Fatalf("create second sam: %v", err)
	}
	ambigGroupID := mustCreateGroup(t, h, h.alex.ID, "Ambiguous Group", "USD", []string{h.sam.ID, "u_sam2"})
	res, body = h.callTool(t, h.alexToken, "get_venmo_settle_link", map[string]any{
		"group_id":  ambigGroupID,
		"to_member": "Sam",
		"amount":    "10.00",
	})
	if !res.IsError || !strings.Contains(fmt.Sprint(body["message"]), "ambiguous member") ||
		!strings.Contains(fmt.Sprint(body["message"]), "u_sam") ||
		!strings.Contains(fmt.Sprint(body["message"]), "u_sam2") {
		t.Fatalf("expected ambiguous member error listing both IDs, got: %+v", body)
	}

	// 12. JPY decimal precision rejection & Venmo USD-only guard.
	res, body = h.callTool(t, h.alexToken, "check_duplicate_expenses", map[string]any{
		"group_id": tokyoID,
		"candidates": []map[string]any{
			{"date": d(1), "amount": "1000.5", "currency": "JPY", "payee": "Ramen"},
			{"date": d(1), "amount": 1000.5, "currency": "JPY", "payee": "Ramen"},
		},
	})
	if res.IsError {
		t.Fatalf("expected batch response with per-item validation failures for JPY decimals, got isError=true body=%+v", body)
	}
	jpyRes := body["results"].([]any)
	if len(jpyRes) != 2 || jpyRes[0].(map[string]any)["error"] != "validation_error" || jpyRes[1].(map[string]any)["error"] != "validation_error" {
		t.Fatalf("expected JPY decimal rejections in results, got body=%+v", body)
	}
	res, body = h.callTool(t, h.alexToken, "check_duplicate_expenses", map[string]any{
		"group_id": householdID,
		"candidates": []map[string]any{{
			"date":     d(1),
			"amount":   "10.123",
			"currency": "USD",
			"payee":    "Coffee",
		}},
	})
	if res.IsError {
		t.Fatalf("expected batch response with per-item validation failure for USD 3-decimal, got isError=true body=%+v", body)
	}
	if body["results"].([]any)[0].(map[string]any)["error"] != "validation_error" {
		t.Fatalf("expected USD 3-decimal rejection, got body=%+v", body)
	}
	res, body = h.callTool(t, h.alexToken, "get_venmo_settle_link", map[string]any{
		"group_id":  tokyoID,
		"to_member": "Sam",
	})
	if !res.IsError || !strings.Contains(fmt.Sprint(body["message"]), "USD") {
		t.Fatalf("expected Venmo USD-only error for JPY group, got isError=%v body=%+v", res.IsError, body)
	}

	// Valid Venmo link on USD group with explicit decimal amount.
	res, body = h.callTool(t, h.alexToken, "get_venmo_settle_link", map[string]any{
		"group_id":  householdID,
		"to_member": "Sam",
		"amount":    "25.50",
		"note":      "Groceries split",
	})
	if res.IsError || int64(body["amount_minor"].(float64)) != 2550 || body["amount_formatted"] != "$25.50" {
		t.Fatalf("unexpected venmo link result: isError=%v body=%+v", res.IsError, body)
	}
}

func TestMCPReviewHardeningAndEdgeCases(t *testing.T) {
	h := newMCPTestHarness(t, []string{"alex@example.com", "sam@example.com"}, nil, 40)
	today := time.Now().UTC()
	d := func(daysAgo int) string {
		return today.AddDate(0, 0, -daysAgo).Format("2006-01-02")
	}

	// 1. Sec-Fetch-Site: cross-site and multi-value Origin rejected with 403.
	rec := h.postMCP(t, h.alexToken, "2025-11-25", map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/list"}, map[string]string{
		"Sec-Fetch-Site": "cross-site",
	})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("Sec-Fetch-Site cross-site: got %d, want 403", rec.Code)
	}
	multiReq := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	multiReq.Host = "ledger.example.com"
	multiReq.Header.Set("Content-Type", "application/json")
	multiReq.Header.Set("Accept", "application/json, text/event-stream")
	multiReq.Header.Set("Mcp-Protocol-Version", "2025-11-25")
	multiReq.Header.Set("Authorization", "Bearer "+h.alexToken)
	multiReq.Header.Add("Origin", testMCPPublicURL)
	multiReq.Header.Add("Origin", "https://evil.example.com")
	multiRec := httptest.NewRecorder()
	h.router.ServeHTTP(multiRec, multiReq)
	if multiRec.Code != http.StatusForbidden {
		t.Fatalf("multi-value Origin: got %d, want 403", multiRec.Code)
	}

	// 2. JSON-RPC array batch rejected with 400.
	batchReq := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`[{"jsonrpc":"2.0","id":1,"method":"tools/list"}]`))
	batchReq.Host = "ledger.example.com"
	batchReq.Header.Set("Content-Type", "application/json")
	batchReq.Header.Set("Accept", "application/json, text/event-stream")
	batchReq.Header.Set("Mcp-Protocol-Version", "2025-11-25")
	batchReq.Header.Set("Authorization", "Bearer "+h.alexToken)
	batchRec := httptest.NewRecorder()
	h.router.ServeHTTP(batchRec, batchReq)
	if batchRec.Code != http.StatusBadRequest {
		t.Fatalf("JSON-RPC batch: got %d, want 400 body=%s", batchRec.Code, batchRec.Body.String())
	}

	// 3. parseMCPAmountRaw rejects huge digit strings cleanly.
	if _, _, err := parseMCPAmountRaw(strings.Repeat("9", 100), "USD", false); err == nil {
		t.Fatal("expected parseMCPAmountRaw to reject 100-digit string")
	}
	if _, _, err := parseMCPAmountRaw(strings.Repeat("9", 20), "USD", false); err == nil {
		t.Fatal("expected parseMCPAmountRaw to reject 20-digit integer")
	}
	if _, _, err := parseMCPAmountRaw(json.RawMessage(`"`+strings.Repeat("9", 200)+`"`), "USD", false); err == nil {
		t.Fatal("expected parseMCPAmountRaw to reject oversized json.RawMessage")
	}

	// 4. Write-only token calling a read tool gets insufficient_scope.
	_, woTok := seedOAuthGrant(t, h.queries, h.clientID, h.alex.ID, "ledger:write", time.Now().UTC().Add(time.Hour))
	res, body := h.callTool(t, woTok, "list_groups", map[string]any{})
	if !res.IsError || body["error"] != "insufficient_scope" {
		t.Fatalf("write-only calling list_groups: expected insufficient_scope, got isError=%v body=%+v", res.IsError, body)
	}

	// 5. last_used_at is NOT updated by GET 405, and IS updated again after >= 1 minute.
	freshGrantID, freshTok := seedOAuthGrant(t, h.queries, h.clientID, h.alex.ID, "ledger:read", time.Now().UTC().Add(time.Hour))
	getReq := httptest.NewRequest(http.MethodGet, "/mcp", nil)
	getReq.Host = "ledger.example.com"
	getReq.Header.Set("Authorization", "Bearer "+freshTok)
	getRec := httptest.NewRecorder()
	h.router.ServeHTTP(getRec, getReq)
	if getRec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET /mcp: got %d, want 405", getRec.Code)
	}
	grAfterGet, err := h.queries.GetOAuthTokenByID(context.Background(), freshGrantID)
	if err != nil {
		t.Fatalf("get grant after GET: %v", err)
	}
	if grAfterGet.LastUsedAt.Valid && grAfterGet.LastUsedAt.String != "" {
		t.Fatalf("GET 405 should not touch last_used_at, got %q", grAfterGet.LastUsedAt.String)
	}
	// First POST populates last_used_at; backdating both DB and debounce map by 2m lets next POST refresh it.
	_, _ = h.callTool(t, freshTok, "list_groups", map[string]any{})
	twoMinAgo := time.Now().UTC().Add(-2 * time.Minute).Format(db.FixedWidthRFC3339Layout)
	_, err = h.srvDB.Exec(`UPDATE oauth_tokens SET last_used_at = ? WHERE id = ?`, twoMinAgo, freshGrantID)
	if err != nil {
		t.Fatalf("backdate last_used_at: %v", err)
	}
	// Trigger via a second harness router sharing the same DB (simulates elapsed 1m without sharing in-memory debounce map).
	r2, _ := NewRouter(Deps{
		DB:             h.srvDB,
		Queries:        h.queries,
		Sessions:       h.sessions,
		AllowedEmails:  []string{"alex@example.com", "sam@example.com"},
		Env:            "test",
		MCPEnabled:     true,
		PublicURL:      testMCPPublicURL,
		MCPHistoryDays: 40,
	})
	post2 := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	post2.Host = "ledger.example.com"
	post2.Header.Set("Content-Type", "application/json")
	post2.Header.Set("Accept", "application/json, text/event-stream")
	post2.Header.Set("Mcp-Protocol-Version", "2025-11-25")
	post2.Header.Set("Authorization", "Bearer "+freshTok)
	post2Rec := httptest.NewRecorder()
	r2.ServeHTTP(post2Rec, post2)
	if post2Rec.Code != http.StatusOK {
		t.Fatalf("post2 tools/list: got %d body=%s", post2Rec.Code, post2Rec.Body.String())
	}
	grRefreshed, _ := h.queries.GetOAuthTokenByID(context.Background(), freshGrantID)
	if grRefreshed.LastUsedAt.String == twoMinAgo || grRefreshed.LastUsedAt.String == "" {
		t.Fatalf("expected last_used_at to refresh after >= 1m, got %q", grRefreshed.LastUsedAt.String)
	}

	// Setup group for data/security/cursor tests.
	groupID := mustCreateGroup(t, h, h.alex.ID, "Hardening Group", "USD", []string{h.sam.ID})

	// 6. get_monthly_spending rejects invalid YYYY-MM.
	res, body = h.callTool(t, h.alexToken, "get_monthly_spending", map[string]any{
		"group_id": groupID,
		"month":    "2026-13",
	})
	if !res.IsError || body["error"] != "validation_error" {
		t.Fatalf("invalid YYYY-MM: expected validation_error, got isError=%v body=%+v", res.IsError, body)
	}

	// 7. receipt_uri scrubbed from get_expense_detail history[] (captured by the real PATCH audit log path).
	secretReceiptURI := "local://receipt-secret-audit-123.jpg"
	receiptExpID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Receipt Store",
		"expense_date":    d(2),
		"amount_minor":    2500,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
	})
	if _, err := h.srvDB.Exec(`UPDATE expenses SET receipt_uri = ? WHERE id = ?`, secretReceiptURI, receiptExpID); err != nil {
		t.Fatalf("set receipt_uri on expense: %v", err)
	}
	// Patch description so the real audit log path captures before_json/after_json containing receipt_uri.
	patchBody, _ := json.Marshal(map[string]any{"description": "Updated receipt note"})
	patchReq := httptest.NewRequest(http.MethodPatch, "/api/groups/"+groupID+"/expenses/"+receiptExpID, bytes.NewReader(patchBody))
	patchReq.Host = "ledger.example.com"
	patchReq.Header.Set("Content-Type", "application/json")
	patchReq.AddCookie(h.sessionCookie(t, h.alex.ID))
	patchRec := httptest.NewRecorder()
	h.router.ServeHTTP(patchRec, patchReq)
	if patchRec.Code != http.StatusOK {
		t.Fatalf("patch receipt expense: HTTP %d body=%s", patchRec.Code, patchRec.Body.String())
	}
	// Confirm activity_logs actually recorded receipt_uri before verifying MCP scrubs it.
	var auditContains int
	if err := h.srvDB.QueryRow(`SELECT COUNT(*) FROM activity_logs WHERE entity_id = ? AND (before_json LIKE ? OR after_json LIKE ?)`, receiptExpID, "%"+secretReceiptURI+"%", "%"+secretReceiptURI+"%").Scan(&auditContains); err != nil {
		t.Fatalf("check activity_logs for receipt_uri: %v", err)
	}
	if auditContains == 0 {
		t.Fatal("expected PATCH audit log to contain receipt_uri before MCP scrubbing")
	}
	res, body = h.callTool(t, h.alexToken, "get_expense_detail", map[string]any{
		"group_id":   groupID,
		"expense_id": receiptExpID,
	})
	if res.IsError {
		t.Fatalf("get_expense_detail receipt expense failed: %+v", body)
	}
	if body["has_receipt"] != true {
		t.Fatalf("expected has_receipt=true, got %+v", body["has_receipt"])
	}
	if strings.Contains(res.Content[0].Text, secretReceiptURI) || strings.Contains(res.Content[0].Text, `"receipt_uri"`) {
		t.Fatalf("receipt_uri leaked in get_expense_detail output: %s", res.Content[0].Text)
	}

	// 8. Out-of-window parent expense leak via visible refund + query probe blocked.
	oldParentID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "SecretMerchantXYZ",
		"description":     "HiddenOldPurchase",
		"category":        "Travel",
		"tags":            []string{"secret-tag"},
		"expense_date":    d(60),
		"amount_minor":    10000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
	})
	mustSettle(t, h, h.sam.ID, groupID, h.sam.ID, h.alex.ID, 6250, d(50)) // settles oldParent (5000) + receiptExp (1250)
	// Create a recent refund linked to the settled 60d-old parent expense.
	refRec := h.apiPost(t, h.alex.ID, "/api/groups/"+groupID+"/expenses/"+oldParentID+"/refunds", map[string]any{
		"description":         "Recent refund",
		"refund_date":         d(3),
		"amount_minor":        1000,
		"received_by_user_id": h.alex.ID,
		"mode":                "proportional",
		"status":              "confirmed",
	})
	if refRec.Code != http.StatusCreated {
		t.Fatalf("create refund: HTTP %d body=%s", refRec.Code, refRec.Body.String())
	}
	// search_expenses must show the refund WITHOUT leaking SecretMerchantXYZ, HiddenOldPurchase, Travel, or secret-tag.
	res, body = h.callTool(t, h.alexToken, "search_expenses", map[string]any{"group_id": groupID})
	if res.IsError {
		t.Fatalf("search_expenses with refund failed: %+v", body)
	}
	if !strings.Contains(res.Content[0].Text, "Recent refund") {
		t.Fatalf("expected Recent refund to be visible, got: %s", res.Content[0].Text)
	}
	for _, secret := range []string{"SecretMerchantXYZ", "HiddenOldPurchase", "secret-tag"} {
		if strings.Contains(res.Content[0].Text, secret) {
			t.Fatalf("out-of-window parent field %q leaked via refund in search_expenses: %s", secret, res.Content[0].Text)
		}
	}
	// Query/category/tag probing must NOT match the hidden parent expense.
	res, body = h.callTool(t, h.alexToken, "search_expenses", map[string]any{"group_id": groupID, "query": "SecretMerchantXYZ"})
	if res.IsError || int(body["total_count"].(float64)) != 0 {
		t.Fatalf("query probe matched hidden parent expense via refund: %+v", body)
	}
	res, body = h.callTool(t, h.alexToken, "search_expenses", map[string]any{"group_id": groupID, "tag": "secret-tag"})
	if res.IsError || int(body["total_count"].(float64)) != 0 {
		t.Fatalf("tag probe matched hidden parent expense via refund: %+v", body)
	}
	res, body = h.callTool(t, h.alexToken, "search_expenses", map[string]any{"group_id": groupID, "category": "Travel"})
	if res.IsError || int(body["total_count"].(float64)) != 0 {
		t.Fatalf("category probe matched hidden parent expense via refund: %+v", body)
	}
	// get_group_summary must also not leak parent payee/category/tags via refund.
	res, body = h.callTool(t, h.alexToken, "get_group_summary", map[string]any{"group_id": groupID})
	if res.IsError {
		t.Fatalf("get_group_summary with refund failed: %+v", body)
	}
	if strings.Contains(res.Content[0].Text, "SecretMerchantXYZ") || strings.Contains(res.Content[0].Text, "secret-tag") {
		t.Fatalf("out-of-window parent leaked via refund in get_group_summary: %s", res.Content[0].Text)
	}

	// 9. check_duplicate_expenses exclude_expense_id must NOT suppress redacted out-of-window match.
	res, body = h.callTool(t, h.alexToken, "check_duplicate_expenses", map[string]any{
		"group_id": groupID,
		"candidates": []map[string]any{{
			"date":               d(60),
			"amount":             "100.00",
			"currency":           "USD",
			"payee":              "SecretMerchantXYZ",
			"exclude_expense_id": oldParentID,
		}},
	})
	if res.IsError {
		t.Fatalf("check_duplicate_expenses with exclude_expense_id failed: %+v", body)
	}
	dupMatches := body["results"].([]any)[0].(map[string]any)["matches"].([]any)
	if len(dupMatches) != 1 || dupMatches[0].(map[string]any)["outside_mcp_window"] != true {
		t.Fatalf("expected exclude_expense_id not to suppress redacted out-of-window match, got: %+v", body)
	}

	// 10. Post-settlement adjustment card stays above settlement line & exposes has_open_adjustment + delta.
	adjPatch, _ := json.Marshal(map[string]any{"amount_minor": 14000})
	adjReq := httptest.NewRequest(http.MethodPatch, "/api/groups/"+groupID+"/expenses/"+oldParentID, bytes.NewReader(adjPatch))
	adjReq.Host = "ledger.example.com"
	adjReq.Header.Set("Content-Type", "application/json")
	adjReq.AddCookie(h.sessionCookie(t, h.alex.ID))
	adjRec := httptest.NewRecorder()
	h.router.ServeHTTP(adjRec, adjReq)
	if adjRec.Code != http.StatusOK {
		t.Fatalf("post-settlement edit: HTTP %d body=%s", adjRec.Code, adjRec.Body.String())
	}
	res, body = h.callTool(t, h.alexToken, "search_expenses", map[string]any{"group_id": groupID, "include_refunds": false})
	if res.IsError {
		t.Fatalf("search_expenses after adjustment failed: %+v", body)
	}
	var foundAdjItem bool
	for _, rawIt := range body["items"].([]any) {
		it := rawIt.(map[string]any)
		if it["id"] == oldParentID {
			foundAdjItem = true
			if it["has_open_adjustment"] != true || int64(it["open_adjustment_delta_minor"].(float64)) == 0 {
				t.Fatalf("expected has_open_adjustment=true and non-zero delta, got: %+v", it)
			}
		}
	}
	if !foundAdjItem {
		t.Fatalf("expected adjusted 60d-old expense to remain visible above settlement line, got: %s", res.Content[0].Text)
	}

	// 11. Open/unsettled partial settlement older than 40d remains visible in get_group_summary.
	partialGroupID := mustCreateGroup(t, h, h.alex.ID, "Partial Settlement Group", "USD", []string{h.sam.ID})
	mustCreateExpense(t, h, h.alex.ID, partialGroupID, map[string]any{
		"payee":           "Big Trip",
		"expense_date":    d(90),
		"amount_minor":    10000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
	})
	// Partial settlement 60 days ago (does NOT close balance / create checkpoint).
	mustSettle(t, h, h.sam.ID, partialGroupID, h.sam.ID, h.alex.ID, 1000, d(60))
	res, body = h.callTool(t, h.alexToken, "get_group_summary", map[string]any{"group_id": partialGroupID})
	if res.IsError {
		t.Fatalf("partial settlement get_group_summary failed: %+v", body)
	}
	var foundPartialSt bool
	for _, rawIt := range body["recent_items"].([]any) {
		it := rawIt.(map[string]any)
		if it["item_type"] == "settlement" {
			foundPartialSt = true
			if it["settled"] != false {
				t.Fatalf("expected open partial settlement settled=false, got: %+v", it)
			}
		}
	}
	if !foundPartialSt {
		t.Fatalf("expected open partial settlement older than 40d to remain visible, got: %s", res.Content[0].Text)
	}

	// 12. Multi-page keyset cursor: has_more=false / next_cursor="" on last page + malformed cursor rejected.
	pageGroupID := mustCreateGroup(t, h, h.alex.ID, "Cursor Group", "USD", []string{h.sam.ID})
	for i := 1; i <= 3; i++ {
		mustCreateExpense(t, h, h.alex.ID, pageGroupID, map[string]any{
			"payee":           fmt.Sprintf("Item %d", i),
			"expense_date":    d(i),
			"amount_minor":    int64(1000 * i),
			"paid_by_user_id": h.alex.ID,
			"split_mode":      "equal",
		})
	}
	res1, p1 := h.callTool(t, h.alexToken, "search_expenses", map[string]any{"group_id": pageGroupID, "limit": 2})
	if res1.IsError || p1["has_more"] != true || p1["next_cursor"] == "" {
		t.Fatalf("expected page 1 has_more=true with cursor, got: %+v", p1)
	}
	res2, p2 := h.callTool(t, h.alexToken, "search_expenses", map[string]any{"group_id": pageGroupID, "limit": 2, "cursor": p1["next_cursor"]})
	if res2.IsError || p2["has_more"] != false || p2["next_cursor"] != "" {
		t.Fatalf("expected final page has_more=false & empty next_cursor, got: %+v", p2)
	}
	if len(p2["items"].([]any)) != 1 {
		t.Fatalf("expected 1 item on page 2, got: %+v", p2["items"])
	}
	resBad, badBody := h.callTool(t, h.alexToken, "search_expenses", map[string]any{"group_id": pageGroupID, "cursor": "not-valid-base64!!!"})
	if !resBad.IsError || badBody["error"] != "validation_error" {
		t.Fatalf("expected validation_error for malformed cursor, got isError=%v body=%+v", resBad.IsError, badBody)
	}
}

func TestMCPIconURLAndOAuthLogoURI(t *testing.T) {
	if got := inferMCPIconMIMEType("https://lh3.googleusercontent.com/d/abc123"); got != "image/png" {
		t.Fatalf("drive URL mime = %q, want image/png", got)
	}
	if got := inferMCPIconMIMEType("https://example.com/logo.svg?v=2"); got != "image/svg+xml" {
		t.Fatalf("svg URL mime = %q, want image/svg+xml", got)
	}
	if got := inferMCPIconMIMEType("https://example.com/logo.jpg"); got != "image/jpeg" {
		t.Fatalf("jpg URL mime = %q, want image/jpeg", got)
	}
	if got := inferMCPIconMIMEType("https://example.com/logo.webp"); got != "image/webp" {
		t.Fatalf("webp URL mime = %q, want image/webp", got)
	}

	const customIconURL = "https://lh3.googleusercontent.com/d/test-file-id"
	h := newMCPTestHarness(t, []string{"alex@example.com", "sam@example.com"}, nil, 40)
	router, _ := NewRouter(Deps{
		DB:             h.srvDB,
		Queries:        h.queries,
		Sessions:       h.sessions,
		AllowedEmails:  []string{"alex@example.com", "sam@example.com"},
		Env:            "test",
		MCPEnabled:     true,
		PublicURL:      testMCPPublicURL,
		MCPHistoryDays: 40,
		MCPIconURL:     customIconURL,
	})

	// Both well-known metadata endpoints advertise logo_uri pointing to MCP_ICON_URL.
	for _, path := range []string{"/.well-known/oauth-protected-resource", "/.well-known/oauth-authorization-server"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Host = "ledger.example.com"
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s: got %d body=%s", path, rec.Code, rec.Body.String())
		}
		var meta map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &meta); err != nil {
			t.Fatalf("decode %s: %v", path, err)
		}
		if meta["logo_uri"] != customIconURL {
			t.Fatalf("%s logo_uri = %v, want %q", path, meta["logo_uri"], customIconURL)
		}
	}

	// MCP initialize puts customIconURL at serverInfo.icons[0] ahead of local PNG/SVG fallbacks.
	initReq := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{
		"jsonrpc":"2.0",
		"id":1,
		"method":"initialize",
		"params":{
			"protocolVersion":"2025-11-25",
			"capabilities":{},
			"clientInfo":{"name":"test-client","version":"1.0"}
		}
	}`))
	initReq.Host = "ledger.example.com"
	initReq.Header.Set("Content-Type", "application/json")
	initReq.Header.Set("Accept", "application/json, text/event-stream")
	initReq.Header.Set("Authorization", "Bearer "+h.alexToken)
	initRec := httptest.NewRecorder()
	router.ServeHTTP(initRec, initReq)
	if initRec.Code != http.StatusOK {
		t.Fatalf("initialize: got %d body=%s", initRec.Code, initRec.Body.String())
	}
	var rpc struct {
		Result struct {
			ServerInfo struct {
				Icons []struct {
					Src      string   `json:"src"`
					MIMEType string   `json:"mimeType"`
					Sizes    []string `json:"sizes"`
				} `json:"icons"`
			} `json:"serverInfo"`
		} `json:"result"`
	}
	if err := json.Unmarshal(initRec.Body.Bytes(), &rpc); err != nil {
		t.Fatalf("decode initialize response: %v", err)
	}
	icons := rpc.Result.ServerInfo.Icons
	if len(icons) != 4 {
		t.Fatalf("expected 4 icons with custom MCP_ICON_URL, got %+v", icons)
	}
	if icons[0].Src != customIconURL || icons[0].MIMEType != "image/png" || len(icons[0].Sizes) != 1 || icons[0].Sizes[0] != "512x512" {
		t.Fatalf("icons[0] = %+v, want %q image/png [512x512]", icons[0], customIconURL)
	}
	if icons[1].Src != testMCPPublicURL+"/icon-512.png" || icons[2].Src != testMCPPublicURL+"/icon-192.png" || icons[3].Src != testMCPPublicURL+"/logo.svg" {
		t.Fatalf("unexpected fallback icon order: %+v", icons)
	}
}

func TestMCPConnectedAppsPolish(t *testing.T) {
	h := newMCPTestHarness(t, []string{"alex@example.com", "sam@example.com"}, []string{"alex@example.com"}, 40)

	// 1. Inspect tools/list input schemas for enums, bounds, and key descriptions.
	listRec := h.postMCP(t, h.alexToken, "2025-11-25", map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "tools/list",
	}, nil)
	if listRec.Code != http.StatusOK {
		t.Fatalf("tools/list: HTTP %d body=%s", listRec.Code, listRec.Body.String())
	}
	var listRPC jsonRPCResp
	if err := json.Unmarshal(listRec.Body.Bytes(), &listRPC); err != nil {
		t.Fatalf("decode tools/list rpc: %v", err)
	}
	var listRes struct {
		Tools []struct {
			Name        string         `json:"name"`
			Description string         `json:"description"`
			InputSchema map[string]any `json:"inputSchema"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(listRPC.Result, &listRes); err != nil {
		t.Fatalf("decode tools/list result: %v", err)
	}
	byName := make(map[string]struct {
		Description string
		Schema      map[string]any
	}, len(listRes.Tools))
	for _, tool := range listRes.Tools {
		byName[tool.Name] = struct {
			Description string
			Schema      map[string]any
		}{Description: tool.Description, Schema: tool.InputSchema}
	}

	assertEnum := func(prop map[string]any, label string, want []string) {
		t.Helper()
		raw, ok := prop["enum"].([]any)
		if !ok || len(raw) != len(want) {
			t.Fatalf("%s enum = %#v, want %v", label, prop["enum"], want)
		}
		for i, w := range want {
			if raw[i] != w {
				t.Fatalf("%s enum[%d] = %v, want %q", label, i, raw[i], w)
			}
		}
	}
	propOf := func(obj map[string]any, key string) map[string]any {
		t.Helper()
		props, _ := obj["properties"].(map[string]any)
		p, ok := props[key].(map[string]any)
		if !ok {
			t.Fatalf("missing property %q in %#v", key, props)
		}
		return p
	}
	itemPropsOf := func(toolName, arrKey string) map[string]any {
		t.Helper()
		arr := propOf(byName[toolName].Schema, arrKey)
		items, _ := arr["items"].(map[string]any)
		return items
	}
	assertLimitBounds := func(toolName string) {
		t.Helper()
		lim := propOf(byName[toolName].Schema, "limit")
		if lim["minimum"] != float64(1) || lim["maximum"] != float64(100) {
			t.Fatalf("%s.limit bounds = min:%v max:%v, want 1..100", toolName, lim["minimum"], lim["maximum"])
		}
	}

	wantCurr := []string{"USD", "JPY"}
	assertEnum(propOf(itemPropsOf("check_duplicate_expenses", "candidates"), "currency"), "check_duplicate_expenses.candidates[].currency", wantCurr)
	assertEnum(propOf(byName["get_fx_rate"].Schema, "from"), "get_fx_rate.from", wantCurr)
	assertEnum(propOf(byName["get_fx_rate"].Schema, "to"), "get_fx_rate.to", wantCurr)
	assertEnum(propOf(itemPropsOf("add_expenses", "expenses"), "currency"), "add_expenses.expenses[].currency", wantCurr)
	assertEnum(propOf(itemPropsOf("update_expenses", "updates"), "currency"), "update_expenses.updates[].currency", wantCurr)
	assertEnum(propOf(itemPropsOf("add_refunds", "refunds"), "currency"), "add_refunds.refunds[].currency", wantCurr)
	assertEnum(propOf(byName["record_settlement"].Schema, "currency"), "record_settlement.currency", wantCurr)

	assertEnum(propOf(byName["search_expenses"].Schema, "sort_by"), "search_expenses.sort_by", []string{"date", "amount"})
	assertEnum(propOf(byName["search_expenses"].Schema, "refund_status"), "search_expenses.refund_status", []string{"pending", "confirmed"})
	assertEnum(propOf(byName["search_expenses"].Schema, "split_mode"), "search_expenses.split_mode", []string{"shared", "personal", "equal", "exact", "percent", "shares", "itemized"})
	assertEnum(propOf(byName["list_activity_events"].Schema, "category"), "list_activity_events.category", []string{"expenses", "refunds", "settlements", "comments", "recurring", "group", "other"})
	assertEnum(propOf(byName["get_spending_summary"].Schema, "period"), "get_spending_summary.period", []string{"month", "quarter", "year", "all_time"})
	assertEnum(propOf(byName["get_spending_summary"].Schema, "scope"), "get_spending_summary.scope", []string{"group", "my_share"})
	quarterProp := propOf(byName["get_spending_summary"].Schema, "quarter")
	if quarterProp["minimum"] != float64(1) || quarterProp["maximum"] != float64(4) {
		t.Fatalf("get_spending_summary.quarter bounds = min:%v max:%v, want 1..4", quarterProp["minimum"], quarterProp["maximum"])
	}
	yearProp := propOf(byName["get_spending_summary"].Schema, "year")
	if yearProp["minimum"] != float64(1) || yearProp["maximum"] != float64(9999) {
		t.Fatalf("get_spending_summary.year bounds = min:%v max:%v, want 1..9999", yearProp["minimum"], yearProp["maximum"])
	}
	gssSchema := byName["get_spending_summary"].Schema
	if addl, ok := gssSchema["additionalProperties"].(bool); !ok || addl {
		t.Fatalf("get_spending_summary.additionalProperties = %v, want false", gssSchema["additionalProperties"])
	}
	if reqRaw, ok := gssSchema["required"].([]any); !ok || len(reqRaw) != 1 || reqRaw[0] != "group_id" {
		t.Fatalf("get_spending_summary.required = %#v, want [\"group_id\"]", gssSchema["required"])
	}
	wantRecSplitModes := []string{"default", "equal", "exact", "percent", "shares", "personal"}
	wantRecFreqs := []string{"weekly", "biweekly", "monthly", "quarterly", "yearly"}
	assertEnum(propOf(itemPropsOf("create_recurring_bills", "bills"), "currency"), "create_recurring_bills.bills[].currency", wantCurr)
	assertEnum(propOf(itemPropsOf("update_recurring_bills", "updates"), "currency"), "update_recurring_bills.updates[].currency", wantCurr)
	assertEnum(propOf(itemPropsOf("create_recurring_bills", "bills"), "split_mode"), "create_recurring_bills.bills[].split_mode", wantRecSplitModes)
	assertEnum(propOf(itemPropsOf("update_recurring_bills", "updates"), "split_mode"), "update_recurring_bills.updates[].split_mode", wantRecSplitModes)
	assertEnum(propOf(itemPropsOf("create_recurring_bills", "bills"), "frequency"), "create_recurring_bills.bills[].frequency", wantRecFreqs)
	assertEnum(propOf(itemPropsOf("update_recurring_bills", "updates"), "frequency"), "update_recurring_bills.updates[].frequency", wantRecFreqs)
	assertLimitBounds("get_group_summary")
	assertLimitBounds("search_expenses")
	assertLimitBounds("list_settlements")
	assertLimitBounds("list_activity_events")
	linkableLim := propOf(byName["list_linkable_recurring_expenses"].Schema, "limit")
	if linkableLim["minimum"] != float64(1) || linkableLim["maximum"] != float64(maxLinkableExpenses) {
		t.Fatalf("list_linkable_recurring_expenses.limit bounds = min:%v max:%v, want 1..%d", linkableLim["minimum"], linkableLim["maximum"], maxLinkableExpenses)
	}

	// 2. Terminal JSON-RPC error mapping leaves domain errors as nil (CallToolResult IsError).
	if err := mcpTerminalJSONRPCError("rate_limited", "slow down"); err == nil || err.Code != -32029 {
		t.Fatalf("rate_limited error = %+v, want code -32029", err)
	}
	if err := mcpTerminalJSONRPCError("service_unavailable", "down"); err == nil || err.Code != -32003 {
		t.Fatalf("service_unavailable error = %+v, want code -32003", err)
	}
	if err := mcpTerminalJSONRPCError("internal_error", "boom"); err == nil || err.Code != -32603 {
		t.Fatalf("internal_error error = %+v, want code -32603", err)
	}
	for _, domainCode := range []string{"validation_error", "not_found", "conflict", "forbidden", "outside_mcp_window"} {
		if err := mcpTerminalJSONRPCError(domainCode, "msg"); err != nil {
			t.Fatalf("domain error %q should stay CallToolResult IsError, got %+v", domainCode, err)
		}
	}

	// Real HTTP POST /mcp tools/call wire test verifying terminal JSON-RPC error (-32029 rate_limited).
	limiter := newReceiptRateLimiter(1, time.Minute)
	limiter.allow(h.alex.ID) // exhaust the single allowed call
	rlSrv := &server{
		deps:       Deps{MCPEnabled: true, Queries: h.queries},
		publicURL:  testMCPPublicURL,
		mcpLimiter: limiter,
	}
	rlHandler := mcp.NewStreamableHTTPHandler(rlSrv.newMCPServerForRequest, &mcp.StreamableHTTPOptions{
		Stateless:                  true,
		JSONResponse:               true,
		DisableLocalhostProtection: true,
	})
	rlReq := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{
		"jsonrpc":"2.0",
		"id":99,
		"method":"tools/call",
		"params":{"name":"list_groups","arguments":{}}
	}`))
	rlReq.Host = "ledger.example.com"
	rlReq.Header.Set("Content-Type", "application/json")
	rlReq.Header.Set("Accept", "application/json, text/event-stream")
	rlReq.Header.Set("Mcp-Protocol-Version", "2025-11-25")
	rlCtx := auth.WithUser(rlReq.Context(), &h.alex)
	rlCtx = auth.WithOAuthScopes(rlCtx, []string{auth.OAuthScopeRead})
	rlRec := httptest.NewRecorder()
	rlHandler.ServeHTTP(rlRec, rlReq.WithContext(rlCtx))
	if rlRec.Code != http.StatusOK {
		t.Fatalf("wire rate_limited tools/call HTTP %d body=%s", rlRec.Code, rlRec.Body.String())
	}
	var rlWire struct {
		Result json.RawMessage `json:"result"`
		Error  *struct {
			Code    int64           `json:"code"`
			Message string          `json:"message"`
			Data    json.RawMessage `json:"data"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rlRec.Body.Bytes(), &rlWire); err != nil {
		t.Fatalf("decode wire rate_limited response: %v body=%s", err, rlRec.Body.String())
	}
	if len(rlWire.Result) != 0 {
		t.Fatalf("wire rate_limited response must not include result, got %s", string(rlWire.Result))
	}
	if rlWire.Error == nil || rlWire.Error.Code != -32029 || rlWire.Error.Message != "rate limit exceeded" {
		t.Fatalf("wire rate_limited error = %+v, want code=-32029 message=%q", rlWire.Error, "rate limit exceeded")
	}
	var rlData map[string]any
	if err := json.Unmarshal(rlWire.Error.Data, &rlData); err != nil {
		t.Fatalf("decode wire rate_limited error.data: %v raw=%s", err, string(rlWire.Error.Data))
	}
	if rlData["error"] != "rate_limited" || rlData["message"] != "rate limit exceeded" {
		t.Fatalf("wire rate_limited error.data = %#v, want error=rate_limited message=%q", rlData, "rate limit exceeded")
	}

	// 3. Anti-hallucination enrichment on add_expenses, get_expense_detail, and get_monthly_spending range mode.
	groupID := mustCreateGroup(t, h, h.alex.ID, "Polish House", "USD", []string{h.sam.ID})
	today := time.Now().UTC().Format("2006-01-02")
	month := today[:7]

	addRes, addBody := h.callTool(t, h.alexToken, "add_expenses", map[string]any{
		"group_id": groupID,
		"expenses": []map[string]any{{
			"payee":      "Market",
			"paid_by":    "Alex",
			"date":       today,
			"split_mode": "itemized",
			"items": []map[string]any{{
				"name":        "Milk",
				"amount":      "10.00",
				"assigned_to": []string{"Alex", "Sam"},
			}},
		}},
	})
	if addRes.IsError {
		t.Fatalf("add_expenses failed: %+v", addBody)
	}
	addR0 := addBody["results"].([]any)[0].(map[string]any)
	expID := addR0["expense_id"].(string)
	addItems := addR0["expense"].(map[string]any)["items"].([]any)
	addItem0 := addItems[0].(map[string]any)
	if names, _ := addItem0["assigned_to_names"].([]any); len(names) != 2 || names[0] != "Alex" || names[1] != "Sam" {
		t.Fatalf("add_expenses items[0].assigned_to_names = %#v, want [Alex Sam]", addItem0["assigned_to_names"])
	}
	if ids, _ := addItem0["assigned_to"].([]any); len(ids) != 2 {
		t.Fatalf("add_expenses items[0].assigned_to should be preserved, got %#v", addItem0["assigned_to"])
	}

	refRes, refBody := h.callTool(t, h.alexToken, "add_refunds", map[string]any{
		"group_id": groupID,
		"refunds": []map[string]any{{
			"expense_id": expID,
			"mode":       "proportional",
			"amount":     "4.00",
			"date":       today,
		}},
	})
	if refRes.IsError {
		t.Fatalf("add_refunds failed: %+v", refBody)
	}

	detRes, detBody := h.callTool(t, h.alexToken, "get_expense_detail", map[string]any{
		"group_id":   groupID,
		"expense_id": expID,
	})
	if detRes.IsError {
		t.Fatalf("get_expense_detail failed: %+v", detBody)
	}
	detItem0 := detBody["items"].([]any)[0].(map[string]any)
	if names, _ := detItem0["assigned_to_names"].([]any); len(names) != 2 || names[0] != "Alex" || names[1] != "Sam" {
		t.Fatalf("get_expense_detail items[0].assigned_to_names = %#v, want [Alex Sam]", detItem0["assigned_to_names"])
	}
	detRef0 := detBody["refunds"].([]any)[0].(map[string]any)
	if _, ok := detRef0["credited_by_user"].(map[string]any); !ok {
		t.Fatalf("get_expense_detail refunds[0].credited_by_user should be preserved, got %#v", detRef0)
	}
	credits, ok := detRef0["credits"].([]any)
	if !ok || len(credits) != 2 {
		t.Fatalf("get_expense_detail refunds[0].credits = %#v, want 2 entries", detRef0["credits"])
	}
	c0 := credits[0].(map[string]any)
	if c0["user_name"] == "" || c0["credited_formatted"] == "" {
		t.Fatalf("get_expense_detail refunds[0].credits[0] missing display fields: %#v", c0)
	}

	spRes, spBody := h.callTool(t, h.alexToken, "get_monthly_spending", map[string]any{
		"group_id":   groupID,
		"from_month": month,
		"to_month":   month,
	})
	if spRes.IsError {
		t.Fatalf("get_monthly_spending range failed: %+v", spBody)
	}
	totals := spBody["totals"].(map[string]any)
	if totals["net_spend_formatted"] != totals["net_total"] || totals["gross_spend_formatted"] != totals["gross_total"] {
		t.Fatalf("range totals formatted keys mismatch: %#v", totals)
	}
	m0 := spBody["months"].([]any)[0].(map[string]any)
	if m0["net_spend_formatted"] != m0["net_total"] || m0["gross_spend_formatted"] != m0["gross_total"] {
		t.Fatalf("range months[0] formatted keys mismatch: %#v", m0)
	}

	// 4. All embedded UI cards pin hostOrigin and stay self-contained; balance-summary enforces fail-closed expectedOrigin.
	for _, card := range mcpUICardSpecs() {
		if !strings.Contains(card.HTML, "var hostOrigin = null;") {
			t.Fatalf("UI card %s missing hostOrigin pinning", card.Name)
		}
		if strings.Contains(card.HTML, "postMessage(msg, '*')") {
			t.Fatalf("UI card %s must not postMessage with wildcard '*'", card.Name)
		}
		if strings.Contains(card.HTML, "innerHTML") || strings.Contains(strings.ToLower(card.HTML), "<script src=") {
			t.Fatalf("UI card %s violates self-contained safety check", card.Name)
		}
		if card.Name == "balance-summary" {
			if !strings.Contains(card.HTML, "var expectedOrigin = null;") ||
				!strings.Contains(card.HTML, "if (hostOrigin === null || event.origin !== hostOrigin) return;") {
				t.Fatalf("balance-summary missing fail-closed expectedOrigin / pre-init notification guard")
			}
		}
	}
}

func TestMCP2026StatelessHeadersAndCacheScope(t *testing.T) {
	h := newMCPTestHarness(t, []string{"alex@example.com", "sam@example.com"}, []string{"alex@example.com"}, 100)
	_, readOnlyTok := seedOAuthGrant(t, h.queries, h.clientID, h.alex.ID, auth.OAuthScopeRead, time.Now().UTC().Add(time.Hour))

	post2026 := func(token, method, name string, extraHeaders map[string]string, params map[string]any) (*httptest.ResponseRecorder, jsonRPCResp) {
		t.Helper()
		headers := map[string]string{
			"Mcp-Method": method,
		}
		if name != "" {
			headers["Mcp-Name"] = name
		}
		for k, v := range extraHeaders {
			if v == "" {
				delete(headers, k)
			} else {
				headers[k] = v
			}
		}
		mergedParams := map[string]any{
			"_meta": map[string]any{
				"io.modelcontextprotocol/protocolVersion":    "2026-07-28",
				"io.modelcontextprotocol/clientInfo":         map[string]any{"name": "TestClient", "version": "1.0.0"},
				"io.modelcontextprotocol/clientCapabilities": map[string]any{},
			},
		}
		for k, v := range params {
			mergedParams[k] = v
		}
		body := map[string]any{
			"jsonrpc": "2.0",
			"id":      1,
			"method":  method,
			"params":  mergedParams,
		}
		rec := h.postMCP(t, token, "2026-07-28", body, headers)
		var rpc jsonRPCResp
		if rec.Body.Len() > 0 {
			if err := json.Unmarshal(rec.Body.Bytes(), &rpc); err != nil {
				t.Fatalf("%s decode rpc (HTTP %d): %v body=%s", method, rec.Code, err, rec.Body.String())
			}
		}
		return rec, rpc
	}

	assertPrivateNoCache := func(label string, raw json.RawMessage) map[string]any {
		t.Helper()
		var parsed map[string]any
		if err := json.Unmarshal(raw, &parsed); err != nil {
			t.Fatalf("%s decode result: %v raw=%s", label, err, string(raw))
		}
		if got := parsed["cacheScope"]; got != "private" {
			t.Fatalf("%s cacheScope = %#v, want \"private\"", label, got)
		}
		if got := parsed["ttlMs"]; got != float64(0) {
			t.Fatalf("%s ttlMs = %#v, want 0", label, got)
		}
		return parsed
	}

	// 1. server/discover ignores incoming Mcp-Session-Id, never emits one, and marks cacheScope private.
	rec, rpc := post2026(h.alexToken, "server/discover", "", map[string]string{
		"Mcp-Session-Id": "should-be-ignored",
	}, nil)
	if rec.Code != http.StatusOK || rpc.Error != nil {
		t.Fatalf("server/discover failed: HTTP %d rpcErr=%+v body=%s", rec.Code, rpc.Error, rec.Body.String())
	}
	if sid := rec.Header().Get("Mcp-Session-Id"); sid != "" {
		t.Fatalf("server/discover must not emit Mcp-Session-Id, got %q", sid)
	}
	assertPrivateNoCache("server/discover", rpc.Result)

	// 2. tools/list returns cacheScope: private for both read+write and read-only callers, varying by scope.
	rec, rwToolsRPC := post2026(h.alexToken, "tools/list", "", nil, nil)
	if rec.Code != http.StatusOK || rwToolsRPC.Error != nil {
		t.Fatalf("tools/list (rw) failed: HTTP %d rpcErr=%+v", rec.Code, rwToolsRPC.Error)
	}
	rwTools := assertPrivateNoCache("tools/list (rw)", rwToolsRPC.Result)["tools"].([]any)

	rec, roToolsRPC := post2026(readOnlyTok, "tools/list", "", nil, nil)
	if rec.Code != http.StatusOK || roToolsRPC.Error != nil {
		t.Fatalf("tools/list (ro) failed: HTTP %d rpcErr=%+v", rec.Code, roToolsRPC.Error)
	}
	roTools := assertPrivateNoCache("tools/list (ro)", roToolsRPC.Result)["tools"].([]any)
	if len(rwTools) <= len(roTools) {
		t.Fatalf("expected rw tools (%d) > ro tools (%d)", len(rwTools), len(roTools))
	}

	// 3. resources/list returns cacheScope: private.
	rec, resRPC := post2026(h.alexToken, "resources/list", "", nil, nil)
	if rec.Code != http.StatusOK || resRPC.Error != nil {
		t.Fatalf("resources/list failed: HTTP %d rpcErr=%+v", rec.Code, resRPC.Error)
	}
	assertPrivateNoCache("resources/list", resRPC.Result)

	// 4. Mismatched Mcp-Method header is rejected with CodeHeaderMismatch (-32020).
	_, badMethodRPC := post2026(h.alexToken, "server/discover", "", map[string]string{
		"Mcp-Method": "tools/list",
	}, nil)
	if badMethodRPC.Error == nil || badMethodRPC.Error.Code != mcp.CodeHeaderMismatch {
		t.Fatalf("mismatched Mcp-Method rpcErr = %+v, want code %d", badMethodRPC.Error, mcp.CodeHeaderMismatch)
	}

	// 5. Mismatched or missing Mcp-Name header on tools/call is rejected with CodeHeaderMismatch (-32020).
	_, badNameRPC := post2026(h.alexToken, "tools/call", "wrong_tool", nil, map[string]any{
		"name":      "list_groups",
		"arguments": map[string]any{},
	})
	if badNameRPC.Error == nil || badNameRPC.Error.Code != mcp.CodeHeaderMismatch {
		t.Fatalf("mismatched Mcp-Name rpcErr = %+v, want code %d", badNameRPC.Error, mcp.CodeHeaderMismatch)
	}

	_, missingNameRPC := post2026(h.alexToken, "tools/call", "", nil, map[string]any{
		"name":      "list_groups",
		"arguments": map[string]any{},
	})
	if missingNameRPC.Error == nil || missingNameRPC.Error.Code != mcp.CodeHeaderMismatch {
		t.Fatalf("missing Mcp-Name rpcErr = %+v, want code %d", missingNameRPC.Error, mcp.CodeHeaderMismatch)
	}

	// 6. GET and DELETE /mcp return 405 Method Not Allowed in stateless mode.
	for _, method := range []string{http.MethodGet, http.MethodDelete} {
		req := httptest.NewRequest(method, "/mcp", nil)
		req.Host = "ledger.example.com"
		req.RemoteAddr = "127.0.0.1:12345"
		req.Header.Set("Authorization", "Bearer "+h.alexToken)
		req.Header.Set("Accept", "text/event-stream")
		rec := httptest.NewRecorder()
		h.router.ServeHTTP(rec, req)
		if rec.Code != http.StatusMethodNotAllowed {
			t.Fatalf("%s /mcp = %d, want 405 body=%s", method, rec.Code, rec.Body.String())
		}
	}
}
