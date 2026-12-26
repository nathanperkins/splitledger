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
	sqlDB, err := db.Open(ctx, ":memory:")
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })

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
		ID string `json:"id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode settlement: %v", err)
	}
	return resp.ID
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
			Name       string `json:"name"`
			Title      string `json:"title"`
			WebsiteURL string `json:"websiteUrl"`
			Icons      []struct {
				Src string `json:"src"`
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
	if initRes.ServerInfo.WebsiteURL != testMCPPublicURL {
		t.Fatalf("websiteUrl = %q, want %q", initRes.ServerInfo.WebsiteURL, testMCPPublicURL)
	}
	if len(initRes.ServerInfo.Icons) != 3 {
		t.Fatalf("expected 3 server icons, got %+v", initRes.ServerInfo.Icons)
	}
	if !strings.Contains(initRes.Instructions, "mcp_window") {
		t.Fatalf("instructions should mention mcp_window, got: %q", initRes.Instructions)
	}

	// 2. tools/list lists all 8 read tools, readOnlyHint=true, and NO excluded surfaces.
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
		"list_groups":              true,
		"get_group_summary":        true,
		"search_expenses":          true,
		"get_expense_detail":       true,
		"get_monthly_spending":     true,
		"list_recurring_bills":     true,
		"check_duplicate_expenses": true,
		"get_venmo_settle_link":    true,
	}
	if len(listRes.Tools) != len(wantRead) {
		t.Fatalf("got %d tools (%+v), want %d", len(listRes.Tools), listRes.Tools, len(wantRead))
	}
	for _, tool := range listRes.Tools {
		if !wantRead[tool.Name] {
			t.Fatalf("unexpected tool exposed: %q", tool.Name)
		}
		if tool.Title == "" {
			t.Fatalf("tool %q missing human-readable title", tool.Name)
		}
		if !tool.Annotations.ReadOnlyHint || !tool.Annotations.IdempotentHint {
			t.Fatalf("tool %q expected readOnlyHint=true & idempotentHint=true, got %+v", tool.Name, tool.Annotations)
		}
		if tool.Annotations.DestructiveHint == nil || *tool.Annotations.DestructiveHint {
			t.Fatalf("tool %q expected destructiveHint=false", tool.Name)
		}
		if tool.Annotations.OpenWorldHint == nil || *tool.Annotations.OpenWorldHint {
			t.Fatalf("tool %q expected openWorldHint=false", tool.Name)
		}
		for _, forbidden := range []string{"import", "attachment", "avatar", "push", "invite", "admin", "maintenance", "hard_delete"} {
			if strings.Contains(tool.Name, forbidden) {
				t.Fatalf("excluded surface %q leaked in tool %q", forbidden, tool.Name)
			}
		}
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
	res, errBody := h.callTool(t, roTok, "add_expense", map[string]any{"group_id": "g1"})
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
		"date":     d(60),
		"amount":   "1000.00",
		"currency": "USD",
		"payee":    "Old Rent",
	})
	if res.IsError {
		t.Fatalf("check_duplicate_expenses failed: %+v", body)
	}
	matches := body["matches"].([]any)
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
		"date":     d(1),
		"amount":   "1000.5",
		"currency": "JPY",
		"payee":    "Ramen",
	})
	if !res.IsError || body["error"] != "validation_error" {
		t.Fatalf("expected JPY decimal rejection, got isError=%v body=%+v", res.IsError, body)
	}
	res, body = h.callTool(t, h.alexToken, "check_duplicate_expenses", map[string]any{
		"group_id": tokyoID,
		"date":     d(1),
		"amount":   1000.5,
		"currency": "JPY",
		"payee":    "Ramen",
	})
	if !res.IsError || body["error"] != "validation_error" {
		t.Fatalf("expected numeric JPY decimal rejection, got isError=%v body=%+v", res.IsError, body)
	}
	res, body = h.callTool(t, h.alexToken, "check_duplicate_expenses", map[string]any{
		"group_id": householdID,
		"date":     d(1),
		"amount":   "10.123",
		"currency": "USD",
		"payee":    "Coffee",
	})
	if !res.IsError || body["error"] != "validation_error" {
		t.Fatalf("expected USD 3-decimal rejection, got isError=%v body=%+v", res.IsError, body)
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
