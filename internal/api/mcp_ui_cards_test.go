package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
)

func TestMCPUICardsToolMetaAndResources(t *testing.T) {
	h := newMCPTestHarness(t, nil, []string{"alex@example.com"}, 40)

	// 1. initialize on 2025-11-25 advertises resources capability.
	initRec := h.postMCP(t, h.alexToken, "2025-11-25", map[string]any{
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
	var initRPC jsonRPCResp
	if err := json.Unmarshal(initRec.Body.Bytes(), &initRPC); err != nil {
		t.Fatalf("decode init rpc: %v", err)
	}
	var initRes struct {
		Capabilities struct {
			Resources *struct {
				ListChanged bool `json:"listChanged"`
			} `json:"resources"`
		} `json:"capabilities"`
	}
	if err := json.Unmarshal(initRPC.Result, &initRes); err != nil {
		t.Fatalf("decode init result: %v", err)
	}
	if initRes.Capabilities.Resources == nil {
		t.Fatalf("expected capabilities.resources to be advertised for ledger:read caller, got: %s", string(initRPC.Result))
	}
	if initRes.Capabilities.Resources.ListChanged {
		t.Fatalf("expected capabilities.resources.listChanged=false")
	}

	// 2. tools/list exposes _meta.ui.resourceUri on exactly the 8 bound tools.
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
		t.Fatalf("decode tools/list rpc: %v", err)
	}
	var toolsRes struct {
		Tools []struct {
			Name string         `json:"name"`
			Meta map[string]any `json:"_meta"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(listRPC.Result, &toolsRes); err != nil {
		t.Fatalf("decode tools/list result: %v", err)
	}

	wantBindings := map[string]string{
		"get_group_summary":        "ui://splitledger/balance-summary.html",
		"get_monthly_spending":     "ui://splitledger/monthly-spending.html",
		"add_expenses":             "ui://splitledger/expense-confirmation.html",
		"update_expenses":          "ui://splitledger/expense-confirmation.html",
		"add_refunds":              "ui://splitledger/expense-confirmation.html",
		"search_expenses":          "ui://splitledger/search-expenses.html",
		"list_recurring_bills":     "ui://splitledger/recurring-bills.html",
		"check_duplicate_expenses": "ui://splitledger/duplicate-check.html",
	}
	seenBound := map[string]bool{}
	for _, tool := range toolsRes.Tools {
		wantURI, isBound := wantBindings[tool.Name]
		if !isBound {
			if tool.Meta != nil {
				if _, hasUI := tool.Meta["ui"]; hasUI {
					t.Errorf("tool %q should not bind UI metadata, got %+v", tool.Name, tool.Meta)
				}
			}
			continue
		}
		seenBound[tool.Name] = true
		uiObj, ok := tool.Meta["ui"].(map[string]any)
		if !ok {
			t.Fatalf("tool %q missing _meta.ui object, got meta=%+v", tool.Name, tool.Meta)
		}
		gotURI, _ := uiObj["resourceUri"].(string)
		if gotURI != wantURI {
			t.Fatalf("tool %q _meta.ui.resourceUri = %q, want %q", tool.Name, gotURI, wantURI)
		}
	}
	for name := range wantBindings {
		if !seenBound[name] {
			t.Fatalf("expected bound tool %q in tools/list", name)
		}
	}

	// 3. resources/list returns all 6 ui://splitledger/*.html resources with MCP Apps MIME type.
	resListRec := h.postMCP(t, h.alexToken, "2025-11-25", map[string]any{
		"jsonrpc": "2.0",
		"id":      3,
		"method":  "resources/list",
	}, nil)
	if resListRec.Code != http.StatusOK {
		t.Fatalf("resources/list: HTTP %d body=%s", resListRec.Code, resListRec.Body.String())
	}
	var resListRPC jsonRPCResp
	if err := json.Unmarshal(resListRec.Body.Bytes(), &resListRPC); err != nil {
		t.Fatalf("decode resources/list rpc: %v", err)
	}
	if resListRPC.Error != nil {
		t.Fatalf("resources/list error: %+v", resListRPC.Error)
	}
	var resList struct {
		Resources []struct {
			URI         string `json:"uri"`
			Name        string `json:"name"`
			Title       string `json:"title"`
			Description string `json:"description"`
			MIMEType    string `json:"mimeType"`
			Size        int64  `json:"size"`
		} `json:"resources"`
	}
	if err := json.Unmarshal(resListRPC.Result, &resList); err != nil {
		t.Fatalf("decode resources/list result: %v", err)
	}

	wantURIs := map[string]bool{
		"ui://splitledger/balance-summary.html":      true,
		"ui://splitledger/expense-confirmation.html": true,
		"ui://splitledger/monthly-spending.html":     true,
		"ui://splitledger/search-expenses.html":      true,
		"ui://splitledger/recurring-bills.html":      true,
		"ui://splitledger/duplicate-check.html":      true,
	}
	if len(resList.Resources) != len(wantURIs) {
		t.Fatalf("expected %d resources, got %d: %+v", len(wantURIs), len(resList.Resources), resList.Resources)
	}
	seenURIs := map[string]bool{}
	for _, r := range resList.Resources {
		if !wantURIs[r.URI] {
			t.Fatalf("unexpected resource URI: %q", r.URI)
		}
		if r.MIMEType != "text/html;profile=mcp-app" {
			t.Fatalf("resource %q mimeType = %q, want text/html;profile=mcp-app", r.URI, r.MIMEType)
		}
		if r.Size <= 0 || r.Size >= 50*1024 {
			t.Fatalf("resource %q size = %d, want (0, 51200)", r.URI, r.Size)
		}
		if r.Description == "" || r.Title == "" {
			t.Fatalf("resource %q missing title/description: %+v", r.URI, r)
		}
		seenURIs[r.URI] = true
	}
	if len(seenURIs) != len(wantURIs) {
		t.Fatalf("did not see all expected URIs: %+v", seenURIs)
	}

	// 4. resources/read returns valid self-contained HTML (<50 KB) with strict XSS/CSP hygiene.
	forbidden := []string{
		"<script src=",
		"<link href=",
		"innerHTML",
		"outerHTML",
		"insertAdjacentHTML",
		"document.write",
		"eval(",
		"new Function(",
	}
	required := []string{
		"<!doctype html>",
		"viewBox=\"0 0 512 512\"",
		"prefers-color-scheme: dark",
		"light-dark(",
		"ui/notifications/tool-result",
		"ui/initialize",
		"ui/notifications/size-changed",
		"document.createElement",
		"textContent",
	}
	newCardURIs := map[string]bool{
		"ui://splitledger/search-expenses.html": true,
		"ui://splitledger/recurring-bills.html": true,
		"ui://splitledger/duplicate-check.html": true,
	}
	newCardRequired := []string{
		"var hostOrigin = null",
		"expectedOrigin",
		"document.referrer",
		"if (hostOrigin === null) return;",
		"event.origin !== hostOrigin",
		"u.protocol !== 'https:' && u.protocol !== 'http:'",
		"data-theme",
	}
	for uri := range wantURIs {
		readRec := h.postMCP(t, h.alexToken, "2025-11-25", map[string]any{
			"jsonrpc": "2.0",
			"id":      4,
			"method":  "resources/read",
			"params":  map[string]any{"uri": uri},
		}, nil)
		if readRec.Code != http.StatusOK {
			t.Fatalf("resources/read %s: HTTP %d body=%s", uri, readRec.Code, readRec.Body.String())
		}
		var readRPC jsonRPCResp
		if err := json.Unmarshal(readRec.Body.Bytes(), &readRPC); err != nil {
			t.Fatalf("decode resources/read rpc for %s: %v", uri, err)
		}
		if readRPC.Error != nil {
			t.Fatalf("resources/read %s rpc error: %+v", uri, readRPC.Error)
		}
		var readRes struct {
			Contents []struct {
				URI      string `json:"uri"`
				MIMEType string `json:"mimeType"`
				Text     string `json:"text"`
			} `json:"contents"`
		}
		if err := json.Unmarshal(readRPC.Result, &readRes); err != nil {
			t.Fatalf("decode resources/read result for %s: %v", uri, err)
		}
		if len(readRes.Contents) != 1 {
			t.Fatalf("resources/read %s expected 1 content item, got %d", uri, len(readRes.Contents))
		}
		c := readRes.Contents[0]
		if c.URI != uri {
			t.Fatalf("resources/read content uri = %q, want %q", c.URI, uri)
		}
		if c.MIMEType != "text/html;profile=mcp-app" {
			t.Fatalf("resources/read %s mimeType = %q, want text/html;profile=mcp-app", uri, c.MIMEType)
		}
		if len(c.Text) == 0 || len(c.Text) >= 50*1024 {
			t.Fatalf("resources/read %s html len = %d, want (0, 51200)", uri, len(c.Text))
		}
		lower := strings.ToLower(c.Text)
		for _, bad := range forbidden {
			if strings.Contains(lower, strings.ToLower(bad)) {
				t.Errorf("resource %s contains forbidden pattern %q", uri, bad)
			}
		}
		for _, req := range required {
			if !strings.Contains(lower, strings.ToLower(req)) {
				t.Errorf("resource %s missing expected pattern %q", uri, req)
			}
		}
		if newCardURIs[uri] {
			if strings.Contains(c.Text, "postMessage(msg, '*')") || strings.Contains(c.Text, "postMessage(msg, \"*\")") {
				t.Errorf("resource %s must not call postMessage with literal wildcard origin '*'", uri)
			}
			// Reject external http(s) URLs other than the inline SVG XML namespace.
			sanitized := strings.ReplaceAll(c.Text, "http://www.w3.org/2000/svg", "")
			if strings.Contains(sanitized, "http://") || strings.Contains(sanitized, "https://") {
				t.Errorf("resource %s contains unexpected external URL literal", uri)
			}
			for _, req := range newCardRequired {
				if !strings.Contains(c.Text, req) {
					t.Errorf("resource %s missing expected security/theme pattern %q", uri, req)
				}
			}
		}
	}

	// 5. Unknown URI returns clean MCP resource-not-found error (-32602).
	nopeRec := h.postMCP(t, h.alexToken, "2025-11-25", map[string]any{
		"jsonrpc": "2.0",
		"id":      5,
		"method":  "resources/read",
		"params":  map[string]any{"uri": "ui://splitledger/nope.html"},
	}, nil)
	if nopeRec.Code != http.StatusOK {
		t.Fatalf("resources/read nope: HTTP %d body=%s", nopeRec.Code, nopeRec.Body.String())
	}
	var nopeRPC jsonRPCResp
	if err := json.Unmarshal(nopeRec.Body.Bytes(), &nopeRPC); err != nil {
		t.Fatalf("decode nope rpc: %v", err)
	}
	if nopeRPC.Error == nil {
		t.Fatalf("expected MCP error for unknown resource URI, got result=%s", string(nopeRPC.Result))
	}
	if nopeRPC.Error.Code != -32602 {
		t.Fatalf("expected error code -32602 for unknown resource URI, got %+v", nopeRPC.Error)
	}
}

func TestMCPUICardsAuthMaintenanceAndScope(t *testing.T) {
	h := newMCPTestHarness(t, nil, []string{"alex@example.com"}, 40)

	// Without Bearer token -> 401 on resources/read and resources/list.
	for _, method := range []string{"resources/list", "resources/read"} {
		rec := h.postMCP(t, "", "2025-11-25", map[string]any{
			"jsonrpc": "2.0",
			"id":      1,
			"method":  method,
			"params":  map[string]any{"uri": "ui://splitledger/balance-summary.html"},
		}, nil)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s without token: HTTP %d, want 401", method, rec.Code)
		}
	}

	// Write-only token (without ledger:read) does not receive UI resources.
	_, writeOnlyTok := seedOAuthGrant(t, h.queries, h.clientID, h.alex.ID, "ledger:write", time.Now().UTC().Add(time.Hour))
	woRec := h.postMCP(t, writeOnlyTok, "2025-11-25", map[string]any{
		"jsonrpc": "2.0",
		"id":      2,
		"method":  "resources/list",
	}, nil)
	if woRec.Code != http.StatusOK {
		t.Fatalf("write-only resources/list: HTTP %d body=%s", woRec.Code, woRec.Body.String())
	}
	var woRPC jsonRPCResp
	if err := json.Unmarshal(woRec.Body.Bytes(), &woRPC); err != nil {
		t.Fatalf("decode write-only rpc: %v", err)
	}
	if woRPC.Error == nil {
		var res struct {
			Resources []any `json:"resources"`
		}
		_ = json.Unmarshal(woRPC.Result, &res)
		if len(res.Resources) != 0 {
			t.Fatalf("write-only caller should see 0 resources, got %d", len(res.Resources))
		}
	}
	for _, uri := range []string{
		"ui://splitledger/search-expenses.html",
		"ui://splitledger/recurring-bills.html",
		"ui://splitledger/duplicate-check.html",
	} {
		woReadRec := h.postMCP(t, writeOnlyTok, "2025-11-25", map[string]any{
			"jsonrpc": "2.0",
			"id":      20,
			"method":  "resources/read",
			"params":  map[string]any{"uri": uri},
		}, nil)
		if woReadRec.Code != http.StatusOK {
			t.Fatalf("write-only resources/read %s: HTTP %d body=%s", uri, woReadRec.Code, woReadRec.Body.String())
		}
		var woReadRPC jsonRPCResp
		if err := json.Unmarshal(woReadRec.Body.Bytes(), &woReadRPC); err != nil {
			t.Fatalf("decode write-only resources/read rpc for %s: %v", uri, err)
		}
		if woReadRPC.Error == nil {
			t.Fatalf("write-only caller must not read %s, got result=%s", uri, string(woReadRPC.Result))
		}
	}
	woToolsRec := h.postMCP(t, writeOnlyTok, "2025-11-25", map[string]any{
		"jsonrpc": "2.0",
		"id":      21,
		"method":  "tools/list",
	}, nil)
	if woToolsRec.Code != http.StatusOK {
		t.Fatalf("write-only tools/list: HTTP %d body=%s", woToolsRec.Code, woToolsRec.Body.String())
	}
	var woToolsRPC jsonRPCResp
	if err := json.Unmarshal(woToolsRec.Body.Bytes(), &woToolsRPC); err != nil {
		t.Fatalf("decode write-only tools/list rpc: %v", err)
	}
	var woToolsRes struct {
		Tools []struct {
			Name string         `json:"name"`
			Meta map[string]any `json:"_meta"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(woToolsRPC.Result, &woToolsRes); err != nil {
		t.Fatalf("decode write-only tools/list result: %v", err)
	}
	for _, tool := range woToolsRes.Tools {
		if tool.Meta != nil {
			if _, hasUI := tool.Meta["ui"]; hasUI {
				t.Fatalf("write-only caller tool %q must not expose _meta.ui, got %+v", tool.Name, tool.Meta)
			}
		}
	}

	// Maintenance mode -> 503 on resources/read even for admin user.
	_, err := h.queries.UpsertMaintenanceMode(context.Background(), sqlc.UpsertMaintenanceModeParams{
		Enabled:                 1,
		Message:                 "Upgrading database",
		StartedAt:               sql.NullString{String: db.NowRFC3339(), Valid: true},
		ExpectedDurationMinutes: sql.NullInt64{Int64: 10, Valid: true},
		UpdatedAt:               db.NowRFC3339(),
	})
	if err != nil {
		t.Fatalf("enable maintenance: %v", err)
	}
	maintRec := h.postMCP(t, h.alexToken, "2025-11-25", map[string]any{
		"jsonrpc": "2.0",
		"id":      3,
		"method":  "resources/read",
		"params":  map[string]any{"uri": "ui://splitledger/balance-summary.html"},
	}, nil)
	if maintRec.Code != http.StatusServiceUnavailable {
		t.Fatalf("resources/read during maintenance: HTTP %d, want 503", maintRec.Code)
	}
}

func TestMCPUIBoundToolsPreserveJSONTextContent(t *testing.T) {
	h := newMCPTestHarness(t, nil, []string{"alex@example.com"}, 40)

	// Create a group with Alex and Sam via the REST API.
	groupRec := h.apiPost(t, h.alex.ID, "/api/groups", map[string]any{
		"name":     "UI Card House",
		"currency": "USD",
	})
	if groupRec.Code != http.StatusOK && groupRec.Code != http.StatusCreated {
		t.Fatalf("create group: HTTP %d body=%s", groupRec.Code, groupRec.Body.String())
	}
	var groupResp struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(groupRec.Body.Bytes(), &groupResp); err != nil {
		t.Fatalf("decode group: %v", err)
	}
	if addMem := h.apiPost(t, h.alex.ID, "/api/groups/"+groupResp.ID+"/members", map[string]any{
		"email": h.sam.Email,
	}); addMem.Code != http.StatusOK && addMem.Code != http.StatusCreated {
		t.Fatalf("add sam: HTTP %d body=%s", addMem.Code, addMem.Body.String())
	}

	today := time.Now().UTC().Format("2006-01-02")
	month := today[:7]

	// 1. add_expenses (callTool asserts structuredContent is nil/empty and Content[0] is valid JSON TextContent).
	_, added := h.callTool(t, h.alexToken, "add_expenses", map[string]any{
		"group_id": groupResp.ID,
		"expenses": []map[string]any{{
			"payee":    "Corner Bakery",
			"amount":   "24.00",
			"paid_by":  "Alex",
			"date":     today,
			"category": "Dining",
			"tags":     []string{"breakfast"},
		}},
	})
	addResults, _ := added["results"].([]any)
	if len(addResults) != 1 {
		t.Fatalf("add_expenses unexpected payload: %+v", added)
	}
	addItem := addResults[0].(map[string]any)
	expID, _ := addItem["expense_id"].(string)
	if addItem["status"] != "created" || expID == "" {
		t.Fatalf("add_expenses unexpected result item: %+v", addItem)
	}

	// 2. update_expenses
	_, updated := h.callTool(t, h.alexToken, "update_expenses", map[string]any{
		"group_id": groupResp.ID,
		"updates": []map[string]any{{
			"expense_id":  expID,
			"description": "Pastries and coffee",
		}},
	})
	updResults, _ := updated["results"].([]any)
	if len(updResults) != 1 || updResults[0].(map[string]any)["status"] != "updated" || updResults[0].(map[string]any)["expense_id"] != expID {
		t.Fatalf("update_expenses unexpected payload: %+v", updated)
	}

	// 3. add_refunds
	_, refunded := h.callTool(t, h.alexToken, "add_refunds", map[string]any{
		"group_id": groupResp.ID,
		"refunds": []map[string]any{{
			"expense_id": expID,
			"mode":       "proportional",
			"amount":     "6.00",
			"date":       today,
		}},
	})
	refResults, _ := refunded["results"].([]any)
	if len(refResults) != 1 || refResults[0].(map[string]any)["status"] != "created" || refResults[0].(map[string]any)["expense_id"] != expID {
		t.Fatalf("add_refunds unexpected payload: %+v", refunded)
	}

	// 4. get_group_summary
	_, summary := h.callTool(t, h.alexToken, "get_group_summary", map[string]any{
		"group_id": groupResp.ID,
	})
	if summary["group_name"] != "UI Card House" {
		t.Fatalf("get_group_summary unexpected payload: %+v", summary)
	}

	// 5. get_monthly_spending
	_, spending := h.callTool(t, h.alexToken, "get_monthly_spending", map[string]any{
		"group_id": groupResp.ID,
		"month":    month,
	})
	if spending["month"] != month || spending["net_spend_formatted"] != "$18.00" {
		t.Fatalf("get_monthly_spending unexpected payload: %+v", spending)
	}

	// 6. search_expenses
	_, searched := h.callTool(t, h.alexToken, "search_expenses", map[string]any{
		"group_id": groupResp.ID,
	})
	searchItems, _ := searched["items"].([]any)
	if len(searchItems) != 2 || searched["summary"] == nil {
		t.Fatalf("search_expenses unexpected payload: %+v", searched)
	}

	// 7. list_recurring_bills
	_, recurring := h.callTool(t, h.alexToken, "list_recurring_bills", map[string]any{
		"group_id": groupResp.ID,
	})
	if _, ok := recurring["rules"].([]any); !ok {
		t.Fatalf("list_recurring_bills unexpected payload: %+v", recurring)
	}

	// 8. check_duplicate_expenses
	_, dupCheck := h.callTool(t, h.alexToken, "check_duplicate_expenses", map[string]any{
		"group_id": groupResp.ID,
		"candidates": []map[string]any{{
			"date":   today,
			"amount": "24.00",
			"payee":  "Corner Bakery",
		}},
	})
	dupResults, _ := dupCheck["results"].([]any)
	if len(dupResults) != 1 || dupResults[0].(map[string]any)["has_matches"] != true {
		t.Fatalf("check_duplicate_expenses unexpected payload: %+v", dupCheck)
	}
	if u, _ := dupCheck["url"].(string); !strings.Contains(u, groupResp.ID) {
		t.Fatalf("check_duplicate_expenses missing group ledger url, got %+v", dupCheck["url"])
	}
}
