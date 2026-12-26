package api

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/nathanperkins/splitledger/internal/auth"
	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
)

func TestActivityLogAgentSourceStampingRevocationAndFilter(t *testing.T) {
	ctx := context.Background()
	h := newMCPTestHarness(t, nil, nil, 0)
	alexCookie := h.sessionCookie(t, h.alex.ID)

	doJSON := func(method, path string, body any, cookie *http.Cookie) *httptest.ResponseRecorder {
		t.Helper()
		var buf bytes.Buffer
		if body != nil {
			if err := json.NewEncoder(&buf).Encode(body); err != nil {
				t.Fatalf("encode body: %v", err)
			}
		}
		req := httptest.NewRequest(method, path, &buf)
		req.Header.Set("Content-Type", "application/json")
		if cookie != nil {
			req.AddCookie(cookie)
		}
		rec := httptest.NewRecorder()
		h.router.ServeHTTP(rec, req)
		return rec
	}

	// Create group via REST (stamps source='web', no oauth_client_name).
	createGroupRec := doJSON(http.MethodPost, "/api/groups", map[string]any{
		"name":       "Agent Marker Test",
		"member_ids": []string{h.sam.ID},
	}, alexCookie)
	if createGroupRec.Code != http.StatusCreated {
		t.Fatalf("create group = %d, want 201 (body=%s)", createGroupRec.Code, createGroupRec.Body.String())
	}
	var group GroupDetailDTO
	if err := json.NewDecoder(createGroupRec.Body).Decode(&group); err != nil {
		t.Fatalf("decode group: %v", err)
	}

	// Seed a legacy pre-025 row with NULL source.
	legacyTS := time.Now().UTC().Add(-2 * time.Minute).Format(db.FixedWidthRFC3339Layout)
	if _, err := h.queries.CreateActivityLog(ctx, sqlc.CreateActivityLogParams{
		ID:          "act_legacy_null",
		GroupID:     group.ID,
		EntityType:  "expense",
		EntityID:    "exp_legacy_null",
		Action:      "created",
		ActorUserID: h.alex.ID,
		Summary:     "Alex added Legacy Coffee",
		CreatedAt:   legacyTS,
	}); err != nil {
		t.Fatalf("seed legacy activity row: %v", err)
	}

	// Create an expense via REST web session.
	webExpRec := doJSON(http.MethodPost, "/api/groups/"+group.ID+"/expenses", map[string]any{
		"payee":           "Corner Bakery",
		"description":     "Web Croissant",
		"category":        "Dining",
		"expense_date":    "2026-12-20",
		"amount_minor":    650,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
		"participants":    []string{h.alex.ID, h.sam.ID},
	}, alexCookie)
	if webExpRec.Code != http.StatusCreated {
		t.Fatalf("create web expense = %d, want 201 (body=%s)", webExpRec.Code, webExpRec.Body.String())
	}

	// Create an expense via MCP (Gemini Test OAuth client).
	addRes, addBody := h.callTool(t, h.alexToken, "add_expenses", map[string]any{
		"group_id": group.ID,
		"expenses": []map[string]any{
			{
				"payee":       "Blue Bottle",
				"description": "MCP Espresso",
				"category":    "Dining",
				"date":        "2026-12-20",
				"amount":      5.5,
				"paid_by":     h.alex.ID,
			},
		},
	})
	if addRes.IsError {
		t.Fatalf("mcp add_expenses failed: %+v", addBody)
	}

	// Create a second OAuth client with a blank name to verify fallback metadata.
	blankClientID := "cli_blank_name"
	if _, err := h.queries.CreateOAuthClient(ctx, sqlc.CreateOAuthClientParams{
		ID:                      blankClientID,
		ClientName:              "   ",
		RedirectUrisJson:        `["https://oauth-redirect.googleusercontent.com/r/splitledger"]`,
		GrantTypesJson:          `["authorization_code","refresh_token"]`,
		Scope:                   "ledger:read ledger:write",
		TokenEndpointAuthMethod: auth.OAuthAuthMethodNone,
		CreatedAt:               db.NowRFC3339(),
	}); err != nil {
		t.Fatalf("create blank oauth client: %v", err)
	}
	_, blankTok := seedOAuthGrant(t, h.queries, blankClientID, h.alex.ID, "ledger:read ledger:write", time.Now().UTC().Add(time.Hour))
	blankRes, blankBody := h.callTool(t, blankTok, "add_expenses", map[string]any{
		"group_id": group.ID,
		"expenses": []map[string]any{
			{
				"payee":       "Tea Shop",
				"description": "MCP Blank Client Tea",
				"category":    "Dining",
				"date":        "2026-12-20",
				"amount":      4.0,
				"paid_by":     h.alex.ID,
			},
		},
	})
	if blankRes.IsError {
		t.Fatalf("mcp blank client add_expenses failed: %+v", blankBody)
	}

	// Revoke the Gemini Test grant AND confirm historical snapshot survives revocation.
	if _, err := h.queries.RevokeOAuthTokenByIDAndUser(ctx, sqlc.RevokeOAuthTokenByIDAndUserParams{
		RevokedAt: sql.NullString{String: db.NowRFC3339(), Valid: true},
		ID:        h.alexGrantID,
		UserID:    h.alex.ID,
	}); err != nil {
		t.Fatalf("revoke alex oauth grant: %v", err)
	}

	// Also delete the oauth_tokens row to prove snapshot does not depend on live grant/client rows.
	if _, err := h.srvDB.ExecContext(ctx, `DELETE FROM oauth_tokens WHERE id = ?`, h.alexGrantID); err != nil {
		t.Fatalf("delete revoked oauth token: %v", err)
	}

	fetch := func(query string) ([]ActivityLogDTO, int) {
		t.Helper()
		rec := doJSON(http.MethodGet, "/api/groups/"+group.ID+"/activity"+query, nil, alexCookie)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /activity%s = %d, want 200 (body=%s)", query, rec.Code, rec.Body.String())
		}
		var out struct {
			Activities []ActivityLogDTO `json:"activities"`
		}
		if err := json.NewDecoder(rec.Body).Decode(&out); err != nil {
			t.Fatalf("decode activity response: %v", err)
		}
		return out.Activities, rec.Code
	}

	allLogs, _ := fetch("")
	var webLog, mcpGeminiLog, mcpBlankLog, legacyLog *ActivityLogDTO
	for i := range allLogs {
		l := &allLogs[i]
		switch {
		case strings.Contains(l.Summary, "Web Croissant"):
			webLog = l
		case strings.Contains(l.Summary, "MCP Espresso"):
			mcpGeminiLog = l
		case strings.Contains(l.Summary, "MCP Blank Client Tea"):
			mcpBlankLog = l
		case l.ID == "act_legacy_null":
			legacyLog = l
		}
	}
	if webLog == nil || mcpGeminiLog == nil || mcpBlankLog == nil || legacyLog == nil {
		t.Fatalf("missing expected logs in %+v", allLogs)
	}

	if webLog.Source != "web" || webLog.OAuthClientName != "" {
		t.Fatalf("web log expected source='web' and empty client name, got %+v", webLog)
	}
	if mcpGeminiLog.Source != "mcp" || mcpGeminiLog.OAuthClientName != "Gemini Test" {
		t.Fatalf("mcp log expected source='mcp' and snapshotted client name 'Gemini Test', got %+v", mcpGeminiLog)
	}
	if mcpGeminiLog.ActorUserID != h.alex.ID {
		t.Fatalf("mcp log actor_user_id = %q, want human user %q", mcpGeminiLog.ActorUserID, h.alex.ID)
	}
	if mcpBlankLog.Source != "mcp" || mcpBlankLog.OAuthClientName != "" {
		t.Fatalf("blank-client mcp log expected source='mcp' and empty client name, got %+v", mcpBlankLog)
	}
	if legacyLog.Source != "" || legacyLog.OAuthClientName != "" {
		t.Fatalf("legacy log expected empty source/client name, got %+v", legacyLog)
	}

	// Filter: source=mcp returns ONLY MCP rows.
	mcpLogs, _ := fetch("?source=mcp")
	if len(mcpLogs) != 2 {
		t.Fatalf("source=mcp expected 2 logs, got %d: %+v", len(mcpLogs), mcpLogs)
	}
	for _, l := range mcpLogs {
		if l.Source != "mcp" {
			t.Fatalf("source=mcp returned non-mcp row: %+v", l)
		}
	}

	// Filter: source=web returns web + legacy NULL rows, excluding MCP.
	webLogs, _ := fetch("?source=web")
	var sawLegacy, sawWeb bool
	for _, l := range webLogs {
		if l.Source == "mcp" {
			t.Fatalf("source=web leaked mcp row: %+v", l)
		}
		if l.ID == "act_legacy_null" {
			sawLegacy = true
		}
		if strings.Contains(l.Summary, "Web Croissant") {
			sawWeb = true
		}
	}
	if !sawLegacy || !sawWeb {
		t.Fatalf("source=web expected both legacy (%v) and web (%v) rows", sawLegacy, sawWeb)
	}

	// Filter: source=all matches unfiltered count.
	allFiltered, _ := fetch("?source=all")
	if len(allFiltered) != len(allLogs) {
		t.Fatalf("source=all count = %d, want %d", len(allFiltered), len(allLogs))
	}

	// Invalid source returns 422.
	badRec := doJSON(http.MethodGet, "/api/groups/"+group.ID+"/activity?source=bot", nil, alexCookie)
	if badRec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("source=bot = %d, want 422", badRec.Code)
	}

	// Search query matches oauth_client_name.
	searchLogs, _ := fetch("?q=gemini")
	if len(searchLogs) != 1 || !strings.Contains(searchLogs[0].Summary, "MCP Espresso") {
		t.Fatalf("q=gemini expected MCP Espresso log, got %+v", searchLogs)
	}

	// MCP list_activity_events exposes source and snapshotted oauth_client_name.
	listRes, listBody := h.callTool(t, h.samToken, "list_activity_events", map[string]any{
		"group_id": group.ID,
		"limit":    50,
	})
	if listRes.IsError {
		t.Fatalf("list_activity_events failed: %+v", listBody)
	}
	eventsRaw, ok := listBody["events"].([]any)
	if !ok {
		t.Fatalf("expected events slice in list_activity_events, got %T", listBody["events"])
	}
	var foundMCPEvent bool
	for _, raw := range eventsRaw {
		ev, _ := raw.(map[string]any)
		if s, _ := ev["summary"].(string); strings.Contains(s, "MCP Espresso") {
			foundMCPEvent = true
			if ev["source"] != "mcp" || ev["oauth_client_name"] != "Gemini Test" {
				t.Fatalf("list_activity_events missing provenance on MCP Espresso: %+v", ev)
			}
		}
	}
	if !foundMCPEvent {
		t.Fatalf("list_activity_events did not return MCP Espresso event: %+v", eventsRaw)
	}
}

func TestActivityLogClientNameSanitization(t *testing.T) {
	dirty := "  Gemini\r\n\u202eAssistant\u200b\u2028Pro\u0007  "
	want := "Gemini Assistant Pro"
	if got := sanitizeOAuthClientName(dirty); got != want {
		t.Fatalf("sanitizeOAuthClientName(%q) = %q, want %q", dirty, got, want)
	}

	ctx := context.Background()
	h := newMCPTestHarness(t, nil, nil, 0)
	alexCookie := h.sessionCookie(t, h.alex.ID)

	// Register via DCR endpoint with dirty client_name and confirm stored value is sanitized.
	regBody := bytes.NewBufferString(`{
		"client_name": "Gemini\r\n\u202eSpoof\u200bClient",
		"redirect_uris": ["https://oauth-redirect.googleusercontent.com/r/splitledger"],
		"token_endpoint_auth_method": "none"
	}`)
	regReq := httptest.NewRequest(http.MethodPost, "/oauth/register", regBody)
	regReq.Header.Set("Content-Type", "application/json")
	regRec := httptest.NewRecorder()
	h.router.ServeHTTP(regRec, regReq)
	if regRec.Code != http.StatusCreated {
		t.Fatalf("oauth register = %d, want 201 (body=%s)", regRec.Code, regRec.Body.String())
	}
	var regResp struct {
		ClientID   string `json:"client_id"`
		ClientName string `json:"client_name"`
	}
	if err := json.NewDecoder(regRec.Body).Decode(&regResp); err != nil {
		t.Fatalf("decode register resp: %v", err)
	}
	if regResp.ClientName != "Gemini SpoofClient" {
		t.Fatalf("registered client_name = %q, want %q", regResp.ClientName, "Gemini SpoofClient")
	}

	// Confirm recordActivityLog also defensively sanitizes raw DB values on snapshot.
	dirtyClientID := "cli_dirty_db"
	if _, err := h.queries.CreateOAuthClient(ctx, sqlc.CreateOAuthClientParams{
		ID:                      dirtyClientID,
		ClientName:              dirty,
		RedirectUrisJson:        `["https://oauth-redirect.googleusercontent.com/r/splitledger"]`,
		GrantTypesJson:          `["authorization_code","refresh_token"]`,
		Scope:                   "ledger:read ledger:write",
		TokenEndpointAuthMethod: auth.OAuthAuthMethodNone,
		CreatedAt:               db.NowRFC3339(),
	}); err != nil {
		t.Fatalf("create dirty oauth client: %v", err)
	}
	_, dirtyTok := seedOAuthGrant(t, h.queries, dirtyClientID, h.alex.ID, "ledger:read ledger:write", time.Now().UTC().Add(time.Hour))

	groupRec := httptest.NewRequest(http.MethodPost, "/api/groups", bytes.NewBufferString(`{"name":"Sanitize Test"}`))
	groupRec.Header.Set("Content-Type", "application/json")
	groupRec.AddCookie(alexCookie)
	gResp := httptest.NewRecorder()
	h.router.ServeHTTP(gResp, groupRec)
	if gResp.Code != http.StatusCreated {
		t.Fatalf("create group = %d, want 201 (body=%s)", gResp.Code, gResp.Body.String())
	}
	var group GroupDetailDTO
	if err := json.NewDecoder(gResp.Body).Decode(&group); err != nil {
		t.Fatalf("decode group: %v", err)
	}

	addRes, addBody := h.callTool(t, dirtyTok, "add_expenses", map[string]any{
		"group_id": group.ID,
		"expenses": []map[string]any{
			{
				"payee":       "Cafe",
				"description": "Sanitized Latte",
				"category":    "Dining",
				"date":        "2026-12-20",
				"amount":      5.0,
				"paid_by":     h.alex.ID,
			},
		},
	})
	if addRes.IsError {
		t.Fatalf("add_expenses failed: %+v", addBody)
	}

	actReq := httptest.NewRequest(http.MethodGet, "/api/groups/"+group.ID+"/activity", nil)
	actReq.AddCookie(alexCookie)
	actRec := httptest.NewRecorder()
	h.router.ServeHTTP(actRec, actReq)
	if actRec.Code != http.StatusOK {
		t.Fatalf("GET /activity = %d, want 200 (body=%s)", actRec.Code, actRec.Body.String())
	}
	var actOut struct {
		Activities []ActivityLogDTO `json:"activities"`
	}
	if err := json.NewDecoder(actRec.Body).Decode(&actOut); err != nil {
		t.Fatalf("decode activity: %v", err)
	}
	var found bool
	for _, a := range actOut.Activities {
		if strings.Contains(a.Summary, "Sanitized Latte") {
			found = true
			if a.Source != "mcp" || a.OAuthClientName != want {
				t.Fatalf("activity log expected source=mcp and sanitized oauth_client_name=%q, got %+v", want, a)
			}
		}
	}
	if !found {
		t.Fatalf("Sanitized Latte activity not found in %+v", actOut.Activities)
	}
}

func TestActivityLogAgentSourceHTTPMutations(t *testing.T) {
	h := newMCPTestHarness(t, []string{"alex@example.com", "sam@example.com"}, nil, 0)
	alexCookie := h.sessionCookie(t, h.alex.ID)
	groupID := mustCreateGroup(t, h, h.alex.ID, "MCP Recurring HTTP", "USD", []string{h.sam.ID})

	now := time.Now().UTC()
	recentDate := now.AddDate(0, 0, -5).Format("2006-01-02")
	nextDue := now.AddDate(0, 0, 14).Format("2006-01-02")

	exp1 := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Streaming Service",
		"expense_date":    recentDate,
		"amount_minor":    1599,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
	})
	exp2 := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Cloud Backup",
		"expense_date":    recentDate,
		"amount_minor":    999,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
	})
	exp3 := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Cloud Backup",
		"expense_date":    now.AddDate(0, 0, -3).Format("2006-01-02"),
		"amount_minor":    999,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
	})

	// 1. update_expenses via MCP
	updRes, updBody := h.callTool(t, h.alexToken, "update_expenses", map[string]any{
		"group_id": groupID,
		"updates": []map[string]any{
			{"expense_id": exp1, "category": "Dining"},
		},
	})
	if updRes.IsError {
		t.Fatalf("update_expenses failed: %+v", updBody)
	}
	if updItem := firstBatchResult(t, updBody); updItem["status"] != "updated" {
		t.Fatalf("update_expenses item status = %+v, want updated", updItem)
	}

	// 2. create_recurring_bills with link_expense_ids via MCP (emits recurring_created + single recurring_linked:expense)
	createRes, createBody := h.callTool(t, h.alexToken, "create_recurring_bills", map[string]any{
		"group_id": groupID,
		"bills": []map[string]any{
			{
				"payee":            "Streaming Service",
				"amount":           "15.99",
				"paid_by":          "Alex",
				"next_run_date":    nextDue,
				"link_expense_ids": []string{exp1},
			},
			{
				"payee":         "Cloud Backup",
				"amount":        "9.99",
				"paid_by":       "Alex",
				"next_run_date": nextDue,
			},
		},
	})
	if createRes.IsError {
		t.Fatalf("create_recurring_bills failed: %+v", createBody)
	}
	results := createBody["results"].([]any)
	cloudRuleID := results[1].(map[string]any)["rule_id"].(string)

	// 3. link_expenses_to_recurring_bill with 2 expenses via MCP (emits batch recurring_linked:recurring)
	linkRes, linkBody := h.callTool(t, h.alexToken, "link_expenses_to_recurring_bill", map[string]any{
		"group_id":    groupID,
		"rule_id":     cloudRuleID,
		"expense_ids": []string{exp2, exp3},
	})
	if linkRes.IsError {
		t.Fatalf("link_expenses_to_recurring_bill failed: %+v", linkBody)
	}

	// Fetch via HTTP GET /api/groups/{id}/activity (not raw DB).
	req := httptest.NewRequest(http.MethodGet, "/api/groups/"+groupID+"/activity", nil)
	req.AddCookie(alexCookie)
	rec := httptest.NewRecorder()
	h.router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/groups/%s/activity = %d, want 200 (body=%s)", groupID, rec.Code, rec.Body.String())
	}
	var out struct {
		Activities []ActivityLogDTO `json:"activities"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&out); err != nil {
		t.Fatalf("decode activity response: %v", err)
	}

	wantKeys := map[string]int{
		"edited:expense":              0, // update_expenses
		"recurring_created:recurring": 0, // create_recurring_bills
		"recurring_linked:expense":    0, // create_recurring_bills link_expense_ids (1)
		"recurring_linked:recurring":  0, // link_expenses_to_recurring_bill (2)
	}
	for _, a := range out.Activities {
		key := a.Action + ":" + a.EntityType
		if _, tracked := wantKeys[key]; !tracked {
			continue
		}
		if a.Source != "mcp" || a.OAuthClientName != "Gemini Test" {
			t.Fatalf("activity %s (%s) got source=%q oauth_client_name=%q, want mcp / %q", key, a.Summary, a.Source, a.OAuthClientName, "Gemini Test")
		}
		wantKeys[key]++
	}
	if wantKeys["edited:expense"] != 1 {
		t.Fatalf("expected 1 edited:expense MCP row via HTTP, got %d", wantKeys["edited:expense"])
	}
	if wantKeys["recurring_created:recurring"] != 2 {
		t.Fatalf("expected 2 recurring_created:recurring MCP rows via HTTP, got %d", wantKeys["recurring_created:recurring"])
	}
	if wantKeys["recurring_linked:expense"] != 1 {
		t.Fatalf("expected 1 recurring_linked:expense MCP row via HTTP, got %d", wantKeys["recurring_linked:expense"])
	}
	if wantKeys["recurring_linked:recurring"] != 1 {
		t.Fatalf("expected 1 recurring_linked:recurring MCP row via HTTP, got %d", wantKeys["recurring_linked:recurring"])
	}
}
