package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/nathanperkins/splitledger/internal/auth"
	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/fx"
)

func TestMCPWriteToolsAnnotationsAndScopeGating(t *testing.T) {
	h := newMCPTestHarness(t, []string{"alex@example.com", "sam@example.com"}, nil, 40)

	allWriteTools := []string{
		"add_expenses",
		"update_expenses",
		"delete_expenses",
		"restore_expenses",
		"add_refunds",
		"update_refunds",
		"delete_refunds",
		"record_settlement",
		"delete_settlement",
		"confirm_recurring_bill",
		"skip_recurring_bill",
		"create_recurring_bills",
		"update_recurring_bills",
		"stop_recurring_bills",
		"link_expenses_to_recurring_bill",
		"unlink_expenses_from_recurring_bill",
		"update_group_categories",
		"merge_tags",
		"add_comments",
	}

	// 1. Read-write token exposes all 19 write tools with expected annotations.
	listRec := h.postMCP(t, h.alexToken, "2025-11-25", map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "tools/list",
	}, nil)
	if listRec.Code != http.StatusOK {
		t.Fatalf("tools/list rw: HTTP %d body=%s", listRec.Code, listRec.Body.String())
	}
	var rwRPC jsonRPCResp
	if err := json.Unmarshal(listRec.Body.Bytes(), &rwRPC); err != nil {
		t.Fatalf("decode rw rpc: %v", err)
	}
	var rwRes struct {
		Tools []struct {
			Name        string `json:"name"`
			Title       string `json:"title"`
			InputSchema struct {
				Properties map[string]json.RawMessage `json:"properties"`
			} `json:"inputSchema"`
			Annotations struct {
				ReadOnlyHint    bool  `json:"readOnlyHint"`
				DestructiveHint *bool `json:"destructiveHint"`
				IdempotentHint  bool  `json:"idempotentHint"`
				OpenWorldHint   *bool `json:"openWorldHint"`
			} `json:"annotations"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(rwRPC.Result, &rwRes); err != nil {
		t.Fatalf("decode rw tools: %v", err)
	}
	foundWrite := make(map[string]bool)
	for _, tool := range rwRes.Tools {
		if _, isWrite := mcpWriteToolNames[tool.Name]; !isWrite {
			continue
		}
		foundWrite[tool.Name] = true
		if tool.Title == "" {
			t.Fatalf("write tool %q missing title", tool.Name)
		}
		if _, exposesReceipt := tool.InputSchema.Properties["receipt_uri"]; exposesReceipt {
			t.Fatalf("write tool %q must never expose receipt_uri", tool.Name)
		}
		if tool.Annotations.ReadOnlyHint {
			t.Fatalf("write tool %q expected readOnlyHint=false", tool.Name)
		}
		if tool.Annotations.OpenWorldHint == nil || *tool.Annotations.OpenWorldHint {
			t.Fatalf("write tool %q expected openWorldHint=false", tool.Name)
		}
		if tool.Name == "restore_expenses" {
			if tool.Annotations.DestructiveHint == nil || *tool.Annotations.DestructiveHint {
				t.Fatalf("restore_expenses expected destructiveHint=false")
			}
			if !tool.Annotations.IdempotentHint {
				t.Fatalf("restore_expenses expected idempotentHint=true")
			}
		} else if tool.Name == "update_group_categories" ||
			tool.Name == "merge_tags" ||
			tool.Name == "update_recurring_bills" ||
			tool.Name == "link_expenses_to_recurring_bill" ||
			tool.Name == "unlink_expenses_from_recurring_bill" {
			if tool.Annotations.DestructiveHint == nil || !*tool.Annotations.DestructiveHint {
				t.Fatalf("%s expected destructiveHint=true", tool.Name)
			}
			if !tool.Annotations.IdempotentHint {
				t.Fatalf("%s expected idempotentHint=true", tool.Name)
			}
		} else {
			if tool.Annotations.DestructiveHint == nil || !*tool.Annotations.DestructiveHint {
				t.Fatalf("write tool %q expected destructiveHint=true", tool.Name)
			}
			if tool.Annotations.IdempotentHint {
				t.Fatalf("write tool %q expected idempotentHint=false", tool.Name)
			}
		}
	}
	if len(foundWrite) != len(allWriteTools) {
		t.Fatalf("found %d write tools (%v), want %d", len(foundWrite), foundWrite, len(allWriteTools))
	}

	// 2. Read-only token omits ALL 19 write tools from tools/list (returns 15 read tools).
	_, roTok := seedOAuthGrant(t, h.queries, h.clientID, h.alex.ID, "ledger:read", time.Now().UTC().Add(time.Hour))
	roRec := h.postMCP(t, roTok, "2025-11-25", map[string]any{
		"jsonrpc": "2.0",
		"id":      2,
		"method":  "tools/list",
	}, nil)
	if roRec.Code != http.StatusOK {
		t.Fatalf("tools/list ro: HTTP %d body=%s", roRec.Code, roRec.Body.String())
	}
	var roRPC jsonRPCResp
	if err := json.Unmarshal(roRec.Body.Bytes(), &roRPC); err != nil {
		t.Fatalf("decode ro rpc: %v", err)
	}
	var roRes struct {
		Tools []struct {
			Name string `json:"name"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(roRPC.Result, &roRes); err != nil {
		t.Fatalf("decode ro tools: %v", err)
	}
	if len(roRes.Tools) != 15 {
		t.Fatalf("read-only tools/list returned %d tools (%+v), want 15 read tools", len(roRes.Tools), roRes.Tools)
	}
	for _, tool := range roRes.Tools {
		if _, isWrite := mcpWriteToolNames[tool.Name]; isWrite {
			t.Fatalf("read-only token leaked write tool %q", tool.Name)
		}
	}

	// 3. Direct call to every write tool with read-only token returns insufficient_scope.
	for _, name := range allWriteTools {
		res, body := h.callTool(t, roTok, name, map[string]any{"group_id": "g1"})
		if !res.IsError || body["error"] != "insufficient_scope" {
			t.Fatalf("read-only calling %s: expected insufficient_scope, got isError=%v body=%+v", name, res.IsError, body)
		}
		if len(res.StructuredContent) != 0 {
			t.Fatalf("structuredContent must be nil for Gemini compatibility, got %s", string(res.StructuredContent))
		}
	}
}

func TestMCPAddExpenseDefaultSplitDuplicatesItemizedAndPrecision(t *testing.T) {
	ctx := context.Background()
	h := newMCPTestHarness(t, []string{"alex@example.com", "sam@example.com"}, nil, 40)
	groupID := mustCreateGroup(t, h, h.alex.ID, "Household", "USD", []string{h.sam.ID})
	today := time.Now().UTC().Format("2006-01-02")

	// 1. Default equal split, decimal string conversion, deep link, nil structuredContent.
	res, body := h.callTool(t, h.alexToken, "add_expenses", map[string]any{
		"group_id": groupID,
		"expenses": []map[string]any{{
			"payee":    "Trader Joe's",
			"amount":   "42.50",
			"currency": "USD",
			"date":     today,
			"paid_by":  "Alex",
		}},
	})
	if res.IsError {
		t.Fatalf("add_expenses failed: %+v", body)
	}
	if len(res.StructuredContent) != 0 {
		t.Fatalf("structuredContent must be nil, got %s", string(res.StructuredContent))
	}
	r0 := body["results"].([]any)[0].(map[string]any)
	expBody := r0["expense"].(map[string]any)
	if r0["status"] != "created" || int64(expBody["amount_minor"].(float64)) != 4250 || expBody["amount_formatted"] != "$42.50" {
		t.Fatalf("unexpected add_expenses result: %+v", r0)
	}
	if expBody["split_mode"] != "equal" {
		t.Fatalf("expected equal split_mode, got %v", expBody["split_mode"])
	}
	expID := expBody["id"].(string)
	wantURL := fmt.Sprintf("%s/groups/%s/expenses/%s", testMCPPublicURL, groupID, expID)
	if expBody["url"] != wantURL || r0["web_url"] != wantURL {
		t.Fatalf("url = %v / %v, want %s", expBody["url"], r0["web_url"], wantURL)
	}
	splits := expBody["splits"].([]any)
	owedByName := make(map[string]int64)
	for _, raw := range splits {
		sp := raw.(map[string]any)
		owedByName[sp["user_name"].(string)] = int64(sp["owed_minor"].(float64))
	}
	if owedByName["Alex"] != 2125 || owedByName["Sam"] != 2125 {
		t.Fatalf("expected Alex=2125, Sam=2125, got %+v", owedByName)
	}

	// 2. Duplicate guard blocks duplicate without force: true.
	dupRes, dupBody := h.callTool(t, h.alexToken, "add_expenses", map[string]any{
		"group_id": groupID,
		"expenses": []map[string]any{{
			"payee":    "Trader Joe's",
			"amount":   42.5,
			"currency": "USD",
			"date":     today,
			"paid_by":  "Alex",
		}},
	})
	if !dupRes.IsError || dupBody["status"] != "possible_duplicate" {
		t.Fatalf("duplicate guard expected isError=true status=possible_duplicate, got isError=%v body=%+v", dupRes.IsError, dupBody)
	}
	dupItem := dupBody["results"].([]any)[0].(map[string]any)
	if dupItem["status"] != "possible_duplicate" {
		t.Fatalf("expected status=possible_duplicate, got %+v", dupItem)
	}
	matches := dupItem["matches"].([]any)
	if len(matches) != 1 || matches[0].(map[string]any)["expense_id"] != expID {
		t.Fatalf("expected match for %s, got %+v", expID, matches)
	}
	exps, err := h.queries.ListGroupActiveExpenses(ctx, groupID)
	if err != nil || len(exps) != 1 {
		t.Fatalf("expected exactly 1 expense after duplicate guard, got %d (err=%v)", len(exps), err)
	}

	// 3. force: true overrides duplicate guard and inserts second expense.
	forceRes, forceBody := h.callTool(t, h.alexToken, "add_expenses", map[string]any{
		"group_id": groupID,
		"expenses": []map[string]any{{
			"payee":    "Trader Joe's",
			"amount":   "42.50",
			"currency": "USD",
			"date":     today,
			"paid_by":  "Alex",
			"force":    true,
		}},
	})
	forceItem := forceBody["results"].([]any)[0].(map[string]any)
	if forceRes.IsError || forceItem["status"] != "created" || forceItem["expense_id"] == expID {
		t.Fatalf("expected forced creation of second expense, got isError=%v body=%+v", forceRes.IsError, forceBody)
	}

	// 4. Out-of-window duplicate match is redacted to { outside_mcp_window: true }.
	oldDate := time.Now().UTC().AddDate(0, 0, -60).Format("2006-01-02")
	mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Secret Vintage Shop",
		"expense_date":    oldDate,
		"amount_minor":    7700,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
	})
	recentSettleDate := time.Now().UTC().AddDate(0, 0, -5).Format("2006-01-02")
	// Sam owes 2125 (TJ #1) + 2125 (TJ #2) + 3850 (Secret Vintage Shop) = 8100.
	mustSettle(t, h, h.alex.ID, groupID, h.sam.ID, h.alex.ID, 8100, recentSettleDate)

	owDupRes, owDupBody := h.callTool(t, h.alexToken, "add_expenses", map[string]any{
		"group_id": groupID,
		"expenses": []map[string]any{{
			"payee":    "Secret Vintage Shop",
			"amount":   "77.00",
			"currency": "USD",
			"date":     oldDate,
			"paid_by":  "Alex",
		}},
	})
	owItem := owDupBody["results"].([]any)[0].(map[string]any)
	if !owDupRes.IsError || owDupBody["status"] != "possible_duplicate" || owItem["status"] != "possible_duplicate" {
		t.Fatalf("expected isError=true possible_duplicate for out-of-window match, got isError=%v body=%+v", owDupRes.IsError, owDupBody)
	}
	owMatches := owItem["matches"].([]any)
	if len(owMatches) != 1 {
		t.Fatalf("expected 1 redacted match, got %+v", owMatches)
	}
	owMatch := owMatches[0].(map[string]any)
	if owMatch["outside_mcp_window"] != true {
		t.Fatalf("expected outside_mcp_window=true, got %+v", owMatch)
	}
	if _, leaked := owMatch["payee"]; leaked {
		t.Fatalf("out-of-window duplicate leaked payee: %+v", owMatch)
	}
	if _, leaked := owMatch["expense_id"]; leaked {
		t.Fatalf("out-of-window duplicate leaked expense_id: %+v", owMatch)
	}

	// 5. Itemized Target example from specs/09_mcp_integration.feature:
	// Dish Soap 10.00 (Alex, Sam) + Running Hat 30.00 (Sam) + tax 4.00 + tip 0.00 = 44.00
	// => Alex owed 550, Sam owed 3850.
	itemRes, itemResp := h.callTool(t, h.alexToken, "add_expenses", map[string]any{
		"group_id": groupID,
		"expenses": []map[string]any{{
			"payee":      "Target",
			"amount":     "44.00",
			"currency":   "USD",
			"date":       today,
			"paid_by":    "Alex",
			"split_mode": "itemized",
			"tax":        "4.00",
			"tip":        "0.00",
			"items": []map[string]any{
				{"name": "Dish Soap", "amount": "10.00", "assigned_to": []string{"Alex", "Sam"}},
				{"name": "Running Hat", "amount": "30.00", "assigned_to": []string{"Sam"}},
			},
		}},
	})
	if itemRes.IsError {
		t.Fatalf("itemized add_expenses failed: %+v", itemResp)
	}
	itemBody := itemResp["results"].([]any)[0].(map[string]any)["expense"].(map[string]any)
	if int64(itemBody["amount_minor"].(float64)) != 4400 {
		t.Fatalf("itemized amount_minor = %v, want 4400", itemBody["amount_minor"])
	}
	itemOwed := make(map[string]int64)
	for _, raw := range itemBody["splits"].([]any) {
		sp := raw.(map[string]any)
		itemOwed[sp["user_name"].(string)] = int64(sp["owed_minor"].(float64))
	}
	if itemOwed["Alex"] != 550 || itemOwed["Sam"] != 3850 {
		t.Fatalf("itemized splits: got Alex=%d Sam=%d, want Alex=550 Sam=3850", itemOwed["Alex"], itemOwed["Sam"])
	}

	// 6. JPY precision rejection ("1000.5" rejected and nothing inserted).
	jpyGroup := mustCreateGroup(t, h, h.alex.ID, "Tokyo Trip", "JPY", []string{h.sam.ID})
	badRes, badBody := h.callTool(t, h.alexToken, "add_expenses", map[string]any{
		"group_id": jpyGroup,
		"expenses": []map[string]any{{
			"payee":    "Ramen",
			"amount":   "1000.5",
			"currency": "JPY",
			"date":     today,
			"paid_by":  "Alex",
		}},
	})
	badItem := badBody["results"].([]any)[0].(map[string]any)
	if !badRes.IsError || badBody["status"] != "failed" || badItem["status"] != "failed" || badItem["error"] != "validation_error" {
		t.Fatalf("expected isError=true JPY decimal validation_error in result[0], got isError=%v body=%+v", badRes.IsError, badBody)
	}
	jpyExps, err := h.queries.ListGroupActiveExpenses(ctx, jpyGroup)
	if err != nil || len(jpyExps) != 0 {
		t.Fatalf("expected 0 JPY expenses after precision rejection, got %d (err=%v)", len(jpyExps), err)
	}
	goodJPY, goodJPYResp := h.callTool(t, h.alexToken, "add_expenses", map[string]any{
		"group_id": jpyGroup,
		"expenses": []map[string]any{{
			"payee":    "Ramen",
			"amount":   "1500",
			"currency": "JPY",
			"date":     today,
			"paid_by":  "Alex",
		}},
	})
	goodJPYBody := goodJPYResp["results"].([]any)[0].(map[string]any)["expense"].(map[string]any)
	if goodJPY.IsError || int64(goodJPYBody["amount_minor"].(float64)) != 1500 {
		t.Fatalf("expected valid JPY expense 1500, got isError=%v body=%+v", goodJPY.IsError, goodJPYResp)
	}
}

func TestMCPUpdateDeleteRestoreAndWindowEnforcement(t *testing.T) {
	ctx := context.Background()
	h := newMCPTestHarness(t, []string{"alex@example.com", "sam@example.com"}, nil, 40)
	groupID := mustCreateGroup(t, h, h.alex.ID, "Household", "USD", []string{h.sam.ID})
	oldDate := time.Now().UTC().AddDate(0, 0, -60).Format("2006-01-02")
	recentDate := time.Now().UTC().AddDate(0, 0, -10).Format("2006-01-02")
	settleDate := time.Now().UTC().AddDate(0, 0, -5).Format("2006-01-02")

	// Seed old expense (will fall outside 40-day window after settlement) and recent expense (inside window).
	oldExpID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Old Rent",
		"expense_date":    oldDate,
		"amount_minor":    10000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
	})
	recentExpID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Recent Groceries",
		"expense_date":    recentDate,
		"amount_minor":    4000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
	})
	// Settle both (Sam owes 5000 + 2000 = 7000).
	mustSettle(t, h, h.alex.ID, groupID, h.sam.ID, h.alex.ID, 7000, settleDate)

	// 1. Out-of-window expense rejects update_expenses, delete_expenses, restore_expenses, and add_refunds with zero leakage.
	wantLink := fmt.Sprintf("%s/groups/%s/expenses/%s", testMCPPublicURL, groupID, oldExpID)
	for _, tc := range []struct {
		tool   string
		args   map[string]any
		urlKey string
	}{
		{"update_expenses", map[string]any{"group_id": groupID, "updates": []map[string]any{{"expense_id": oldExpID, "payee": "Hacked"}}}, "web_url"},
		{"add_refunds", map[string]any{"group_id": groupID, "refunds": []map[string]any{{"expense_id": oldExpID, "mode": "full"}}}, "url"},
		{"delete_expenses", map[string]any{"group_id": groupID, "expense_ids": []string{oldExpID}}, "web_url"},
		{"restore_expenses", map[string]any{"group_id": groupID, "expense_ids": []string{oldExpID}}, "web_url"},
	} {
		res, body := h.callTool(t, h.alexToken, tc.tool, tc.args)
		if !res.IsError || body["status"] != "outside_mcp_window" {
			t.Fatalf("%s on old expense: expected isError=true status=outside_mcp_window, got isError=%v body=%+v", tc.tool, res.IsError, body)
		}
		results := body["results"].([]any)
		if len(results) != 1 {
			t.Fatalf("%s expected 1 result, got %+v", tc.tool, results)
		}
		r0 := results[0].(map[string]any)
		if r0["status"] != "outside_mcp_window" || r0[tc.urlKey] != wantLink {
			t.Fatalf("%s on old expense: got %+v, want status=outside_mcp_window %s=%s", tc.tool, r0, tc.urlKey, wantLink)
		}
		summary := body["summary"].(map[string]any)
		if int(summary["outside_mcp_window"].(float64)) != 1 || int(summary["total"].(float64)) != 1 {
			t.Fatalf("%s unexpected summary: %+v", tc.tool, summary)
		}
		if strings.Contains(res.Content[0].Text, "Old Rent") {
			t.Fatalf("%s leaked payee for out-of-window expense: %s", tc.tool, res.Content[0].Text)
		}
	}

	// Verify old expense was untouched.
	oldRow, err := h.queries.GetExpenseInGroup(ctx, sqlc.GetExpenseInGroupParams{ID: oldExpID, GroupID: groupID})
	if err != nil || oldRow.Payee != "Old Rent" || oldRow.DeletedAt.Valid {
		t.Fatalf("out-of-window expense was unexpectedly modified: row=%+v err=%v", oldRow, err)
	}

	// 2. Post-settlement update on in-window settled expense generates an adjustment card.
	updRes, updResp := h.callTool(t, h.alexToken, "update_expenses", map[string]any{
		"group_id": groupID,
		"updates": []map[string]any{{
			"expense_id": recentExpID,
			"payee":      "Recent Groceries Updated",
			"amount":     "60.00",
		}},
	})
	if updRes.IsError {
		t.Fatalf("update_expenses failed: %+v", updResp)
	}
	updItem := updResp["results"].([]any)[0].(map[string]any)
	updBody := updItem["expense"].(map[string]any)
	if updItem["status"] != "updated" || int64(updBody["amount_minor"].(float64)) != 6000 || updBody["payee"] != "Recent Groceries Updated" {
		t.Fatalf("unexpected update_expenses response: %+v", updResp)
	}
	adjs, err := h.queries.ListGroupAdjustments(ctx, groupID)
	if err != nil || len(adjs) == 0 {
		t.Fatalf("expected post-settlement adjustment cards after updating settled expense, got %d (err=%v)", len(adjs), err)
	}

	// 3. Soft-delete + double-restore idempotency + activity log attribution to Alex.
	addRes, addResp := h.callTool(t, h.alexToken, "add_expenses", map[string]any{
		"group_id": groupID,
		"expenses": []map[string]any{{
			"payee":   "Coffee Shop",
			"amount":  "12.00",
			"date":    recentDate,
			"paid_by": "Alex",
		}},
	})
	if addRes.IsError {
		t.Fatalf("add_expenses coffee failed: %+v", addResp)
	}
	coffeeID := addResp["results"].([]any)[0].(map[string]any)["expense_id"].(string)

	delRes, delBody := h.callTool(t, h.alexToken, "delete_expenses", map[string]any{
		"group_id":    groupID,
		"expense_ids": []string{coffeeID},
	})
	if delRes.IsError {
		t.Fatalf("delete_expenses failed: isError=%v body=%+v", delRes.IsError, delBody)
	}
	delResults := delBody["results"].([]any)
	if len(delResults) != 1 || delResults[0].(map[string]any)["status"] != "deleted" {
		t.Fatalf("delete_expenses expected 1 deleted result, got %+v", delBody)
	}
	// Must be soft-deleted, never hard-deleted.
	row, err := h.queries.GetExpenseInGroup(ctx, sqlc.GetExpenseInGroupParams{ID: coffeeID, GroupID: groupID})
	if err != nil || !row.DeletedAt.Valid {
		t.Fatalf("expected soft-deleted row in DB, got row=%+v err=%v", row, err)
	}

	r1, r1Body := h.callTool(t, h.alexToken, "restore_expenses", map[string]any{
		"group_id":    groupID,
		"expense_ids": []string{coffeeID},
	})
	if r1.IsError || r1Body["results"].([]any)[0].(map[string]any)["status"] != "restored" {
		t.Fatalf("first restore_expenses failed: isError=%v body=%+v", r1.IsError, r1Body)
	}
	r2, r2Body := h.callTool(t, h.alexToken, "restore_expenses", map[string]any{
		"group_id":    groupID,
		"expense_ids": []string{coffeeID},
	})
	if r2.IsError || r2Body["results"].([]any)[0].(map[string]any)["status"] != "already_active" {
		t.Fatalf("second restore_expenses should be idempotent already_active, got isError=%v body=%+v", r2.IsError, r2Body)
	}

	// Verify activity_logs are attributed to Alex.
	logs, err := h.queries.ListGroupActivityLogs(ctx, groupID)
	if err != nil {
		t.Fatalf("list activity logs: %v", err)
	}
	seenActions := make(map[string]bool)
	for _, entry := range logs {
		if entry.EntityID == coffeeID {
			if entry.ActorUserID != h.alex.ID {
				t.Fatalf("activity log action %q attributed to %s, want %s", entry.Action, entry.ActorUserID, h.alex.ID)
			}
			seenActions[entry.Action] = true
		}
	}
	for _, act := range []string{"created", "deleted", "restored"} {
		if !seenActions[act] {
			t.Fatalf("missing expected activity log action %q for %s (saw %+v)", act, coffeeID, seenActions)
		}
	}
}

func TestMCPAddRefundModes(t *testing.T) {
	h := newMCPTestHarness(t, []string{"alex@example.com", "sam@example.com"}, nil, 40)
	groupID := mustCreateGroup(t, h, h.alex.ID, "Household", "USD", []string{h.sam.ID})
	today := time.Now().UTC().Format("2006-01-02")

	// Expense A: full refund.
	expA := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "REI",
		"expense_date":    today,
		"amount_minor":    10000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
	})
	fullRes, fullResp := h.callTool(t, h.alexToken, "add_refunds", map[string]any{
		"group_id": groupID,
		"refunds": []map[string]any{{
			"expense_id": expA,
			"mode":       "full",
			"date":       today,
		}},
	})
	fullBody := fullResp["results"].([]any)[0].(map[string]any)["refund"].(map[string]any)
	if fullRes.IsError || int64(fullBody["amount_minor"].(float64)) != 10000 || fullBody["mode"] != "full" || fullBody["refund_status"] != "confirmed" {
		t.Fatalf("full refund failed: isError=%v body=%+v", fullRes.IsError, fullResp)
	}

	// Expense B: proportional + custom/non-payer/pending refunds in a single batch call.
	expB := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Amazon",
		"expense_date":    today,
		"amount_minor":    8000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
	})
	batchRes, batchResp := h.callTool(t, h.alexToken, "add_refunds", map[string]any{
		"group_id": groupID,
		"refunds": []map[string]any{
			{
				"expense_id": expB,
				"mode":       "proportional",
				"amount":     "20.00",
				"date":       today,
			},
			{
				"expense_id":  expB,
				"mode":        "custom",
				"amount":      "15.00",
				"received_by": "Sam",
				"status":      "pending",
				"date":        today,
				"custom_credits": []map[string]any{
					{"member": "Alex", "amount": "5.00"},
					{"member": "Sam", "amount": "10.00"},
				},
			},
		},
	})
	if batchRes.IsError {
		t.Fatalf("proportional + custom refunds failed: %+v", batchResp)
	}
	resList := batchResp["results"].([]any)
	propBody := resList[0].(map[string]any)["refund"].(map[string]any)
	if int64(propBody["amount_minor"].(float64)) != 2000 || propBody["mode"] != "proportional" {
		t.Fatalf("proportional refund unexpected: %+v", propBody)
	}
	customBody := resList[1].(map[string]any)["refund"].(map[string]any)
	if customBody["received_by_user_id"] != h.sam.ID || customBody["refund_status"] != "pending" || int64(customBody["amount_minor"].(float64)) != 1500 {
		t.Fatalf("unexpected custom refund body: %+v", customBody)
	}
}

func TestMCPRecordSettlementAndCheckpoints(t *testing.T) {
	h := newMCPTestHarness(t, []string{"alex@example.com", "sam@example.com"}, nil, 40)
	groupID := mustCreateGroup(t, h, h.alex.ID, "Household", "USD", []string{h.sam.ID})
	today := time.Now().UTC().Format("2006-01-02")

	// Alex paid $100 equal -> Sam owes Alex $50.
	mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Dinner",
		"expense_date":    today,
		"amount_minor":    10000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
	})

	// 1. Partial settlement of $20.00.
	pRes, pBody := h.callTool(t, h.alexToken, "record_settlement", map[string]any{
		"group_id":    groupID,
		"from_member": "Sam",
		"to_member":   "Alex",
		"amount":      "20.00",
		"method":      "venmo",
		"date":        today,
		"note":        "partial payment",
	})
	if pRes.IsError || pBody["status"] != "recorded" || int64(pBody["amount_minor"].(float64)) != 2000 {
		t.Fatalf("partial settlement failed: isError=%v body=%+v", pRes.IsError, pBody)
	}
	var sum int64
	balByName := make(map[string]int64)
	for _, raw := range pBody["balances"].([]any) {
		b := raw.(map[string]any)
		v := int64(b["balance_minor"].(float64))
		sum += v
		balByName[b["name"].(string)] = v
	}
	if sum != 0 || balByName["Alex"] != 3000 || balByName["Sam"] != -3000 {
		t.Fatalf("after partial settlement: sum=%d balances=%+v, want Alex=3000 Sam=-3000", sum, balByName)
	}
	if cps := pBody["new_checkpoints"].([]any); len(cps) != 0 {
		t.Fatalf("expected 0 checkpoints after partial settlement, got %+v", cps)
	}

	// 2. Full remaining settlement of $30.00 advances checkpoints and zeros balances.
	fRes, fBody := h.callTool(t, h.alexToken, "record_settlement", map[string]any{
		"group_id":    groupID,
		"from_member": "Sam",
		"to_member":   "Alex",
		"amount":      "30.00",
		"date":        today,
	})
	if fRes.IsError || fBody["status"] != "recorded" {
		t.Fatalf("full settlement failed: isError=%v body=%+v", fRes.IsError, fBody)
	}
	sum = 0
	for _, raw := range fBody["balances"].([]any) {
		b := raw.(map[string]any)
		v := int64(b["balance_minor"].(float64))
		sum += v
		if v != 0 {
			t.Fatalf("expected zero balance for %s after full settlement, got %d", b["name"], v)
		}
	}
	if sum != 0 {
		t.Fatalf("expected zero-sum balances, got %d", sum)
	}
	if cps := fBody["new_checkpoints"].([]any); len(cps) == 0 {
		t.Fatalf("expected new_checkpoints after full settlement")
	}
}

func TestMCPConfirmRecurringBill(t *testing.T) {
	ctx := context.Background()
	h := newMCPTestHarness(t, []string{"alex@example.com", "sam@example.com"}, nil, 40)
	groupID := mustCreateGroup(t, h, h.alex.ID, "Household", "USD", []string{h.sam.ID})
	now := db.NowRFC3339()

	rule, err := h.queries.CreateRecurringRule(ctx, sqlc.CreateRecurringRuleParams{
		ID:              "rec_internet",
		GroupID:         groupID,
		Payee:           "Comcast",
		Description:     "Monthly Internet",
		Icon:            "wifi",
		Category:        "Utilities",
		TagsJson:        `["internet"]`,
		AmountMinor:     8000,
		Currency:        "USD",
		PaidByUserID:    h.alex.ID,
		SplitMode:       "default",
		SplitConfigJson: "{}",
		Frequency:       "monthly",
		DayOfMonth:      15,
		NextRunDate:     "2026-12-15",
		Active:          1,
		CreatedBy:       h.alex.ID,
		CreatedAt:       now,
		UpdatedAt:       now,
	})
	if err != nil {
		t.Fatalf("create recurring rule: %v", err)
	}

	// 1a. Missing expected_run_date rejected by MCP schema validator.
	missRec := h.postMCP(t, h.alexToken, "2025-11-25", map[string]any{
		"jsonrpc": "2.0",
		"id":      10,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "confirm_recurring_bill",
			"arguments": map[string]any{
				"group_id": groupID,
				"rule_id":  rule.ID,
			},
		},
	}, nil)
	if missRec.Code != http.StatusOK {
		t.Fatalf("missing expected_run_date HTTP %d body=%s", missRec.Code, missRec.Body.String())
	}
	var missRPC jsonRPCResp
	if err := json.Unmarshal(missRec.Body.Bytes(), &missRPC); err != nil {
		t.Fatalf("decode miss rpc: %v", err)
	}
	var missCall mcpToolCallResp
	if err := json.Unmarshal(missRPC.Result, &missCall); err != nil {
		t.Fatalf("decode miss call: %v", err)
	}
	if !missCall.IsError || len(missCall.Content) == 0 || !strings.Contains(missCall.Content[0].Text, "expected_run_date") {
		t.Fatalf("expected schema error mentioning expected_run_date, got %+v", missCall)
	}

	// 1b. Empty expected_run_date rejected by handler with validation_error.
	emptyRes, emptyBody := h.callTool(t, h.alexToken, "confirm_recurring_bill", map[string]any{
		"group_id":          groupID,
		"rule_id":           rule.ID,
		"expected_run_date": "",
	})
	if !emptyRes.IsError || emptyBody["error"] != "validation_error" {
		t.Fatalf("expected validation_error for empty expected_run_date, got isError=%v body=%+v", emptyRes.IsError, emptyBody)
	}

	// 2. Valid confirmation with overrides creates linked expense and advances next_run_date.
	okRes, okBody := h.callTool(t, h.alexToken, "confirm_recurring_bill", map[string]any{
		"group_id":          groupID,
		"rule_id":           rule.ID,
		"expected_run_date": "2026-12-15",
		"amount":            "85.00",
		"date":              "2026-12-16",
		"paid_by":           "Sam",
		"note":              "price increase",
	})
	if okRes.IsError || okBody["status"] != "confirmed" {
		t.Fatalf("confirm_recurring_bill failed: isError=%v body=%+v", okRes.IsError, okBody)
	}
	exp := okBody["expense"].(map[string]any)
	if int64(exp["amount_minor"].(float64)) != 8500 || exp["paid_by_user_id"] != h.sam.ID || exp["expense_date"] != "2026-12-16" || exp["recurring_rule_id"] != rule.ID {
		t.Fatalf("unexpected confirmed expense: %+v", exp)
	}
	updatedRule := okBody["rule"].(map[string]any)
	if updatedRule["next_run_date"] != "2027-01-15" {
		t.Fatalf("expected next_run_date=2027-01-15, got %v", updatedRule["next_run_date"])
	}

	// 3. Re-confirming stale expected_run_date returns conflict.
	staleRes, staleBody := h.callTool(t, h.alexToken, "confirm_recurring_bill", map[string]any{
		"group_id":          groupID,
		"rule_id":           rule.ID,
		"expected_run_date": "2026-12-15",
	})
	if !staleRes.IsError || staleBody["error"] != "conflict" {
		t.Fatalf("expected conflict on double confirm, got isError=%v body=%+v", staleRes.IsError, staleBody)
	}
}

func TestMCPWriteToolsRejectNonMemberGroup(t *testing.T) {
	ctx := context.Background()
	h := newMCPTestHarness(t, []string{"alex@example.com", "sam@example.com"}, nil, 40)
	privateGroup := mustCreateGroup(t, h, h.sam.ID, "Sam Private", "USD", nil)
	expID := mustCreateExpense(t, h, h.sam.ID, privateGroup, map[string]any{
		"payee":           "Private Lunch",
		"expense_date":    time.Now().UTC().Format("2006-01-02"),
		"amount_minor":    2000,
		"paid_by_user_id": h.sam.ID,
		"split_mode":      "equal",
		"participants":    []string{h.sam.ID},
	})

	cases := []struct {
		name string
		args map[string]any
	}{
		{"add_expenses", map[string]any{"group_id": privateGroup, "expenses": []map[string]any{{"payee": "X", "amount": "10.00", "paid_by": "Sam"}}}},
		{"update_expenses", map[string]any{"group_id": privateGroup, "updates": []map[string]any{{"expense_id": expID, "payee": "Y"}}}},
		{"delete_expenses", map[string]any{"group_id": privateGroup, "expense_ids": []string{expID}}},
		{"restore_expenses", map[string]any{"group_id": privateGroup, "expense_ids": []string{expID}}},
		{"add_refunds", map[string]any{"group_id": privateGroup, "refunds": []map[string]any{{"expense_id": expID, "mode": "full"}}}},
		{"update_refunds", map[string]any{"group_id": privateGroup, "updates": []map[string]any{{"refund_id": "rf_1", "note": "x"}}}},
		{"delete_refunds", map[string]any{"group_id": privateGroup, "refund_ids": []string{"rf_1"}}},
		{"record_settlement", map[string]any{"group_id": privateGroup, "from_member": "Sam", "to_member": "Alex", "amount": "10.00"}},
		{"delete_settlement", map[string]any{"group_id": privateGroup, "settlement_id": "st_1"}},
		{"confirm_recurring_bill", map[string]any{"group_id": privateGroup, "rule_id": "r1", "expected_run_date": "2026-12-15"}},
		{"skip_recurring_bill", map[string]any{"group_id": privateGroup, "rule_id": "r1"}},
		{"update_group_categories", map[string]any{"group_id": privateGroup, "add": []string{"Pets"}}},
		{"add_comments", map[string]any{"group_id": privateGroup, "comments": []map[string]any{{"expense_id": expID, "body": "Hi"}}}},
	}

	for _, tc := range cases {
		res, body := h.callTool(t, h.alexToken, tc.name, tc.args)
		if !res.IsError || body["error"] != "forbidden" {
			t.Fatalf("non-member %s: expected forbidden, got isError=%v body=%+v", tc.name, res.IsError, body)
		}
	}

	// Ensure Sam's private expense is untouched.
	row, err := h.queries.GetExpenseInGroup(ctx, sqlc.GetExpenseInGroupParams{ID: expID, GroupID: privateGroup})
	if err != nil || row.Payee != "Private Lunch" || row.DeletedAt.Valid {
		t.Fatalf("private expense modified by non-member: row=%+v err=%v", row, err)
	}
}

func TestMCPWriteToolsReviewRegressions(t *testing.T) {
	ctx := context.Background()
	today := time.Now().UTC().Format("2006-01-02")

	// 1. Itemized add_expenses with omitted amount + quantity > 1 (line-total sum, NOT unit price)
	// and duplicate check against the exact line-total sum (1000 + 500 + 150 = 1650).
	h := newMCPTestHarness(t, []string{"alex@example.com", "sam@example.com"}, nil, 40)
	groupID := mustCreateGroup(t, h, h.alex.ID, "Household", "USD", []string{h.sam.ID})

	qty2 := 2
	itemRes, itemBody := h.callTool(t, h.alexToken, "add_expenses", map[string]any{
		"group_id": groupID,
		"expenses": []map[string]any{{
			"payee":      "Costco",
			"date":       today,
			"paid_by":    "Alex",
			"split_mode": "itemized",
			"tax":        "1.50",
			"items": []map[string]any{
				{"name": "Sparkling Water Pack", "amount": "10.00", "quantity": qty2, "assigned_to": []string{"Alex", "Sam"}},
				{"name": "Avocados", "amount": "5.00", "quantity": 1, "assigned_to": []string{"Sam"}},
			},
		}},
	})
	if itemRes.IsError {
		t.Fatalf("itemized add_expenses (omitted amount, qty=2) failed: %+v", itemBody)
	}
	itemR0 := itemBody["results"].([]any)[0].(map[string]any)
	itemExp := itemR0["expense"].(map[string]any)
	if int64(itemExp["amount_minor"].(float64)) != 1650 {
		t.Fatalf("expected line-total sum 1650 (NOT 2650), got %v", itemExp["amount_minor"])
	}
	costcoID := itemExp["id"].(string)
	costcoItems := itemExp["items"].([]any)
	waterItemID := costcoItems[0].(map[string]any)["id"].(string)
	avocadoItemID := costcoItems[1].(map[string]any)["id"].(string)

	// Re-submitting identical omitted-amount itemized expense triggers duplicate guard atomically.
	dupItemRes, dupItemBody := h.callTool(t, h.alexToken, "add_expenses", map[string]any{
		"group_id": groupID,
		"expenses": []map[string]any{{
			"payee":      "Costco",
			"date":       today,
			"paid_by":    "Alex",
			"split_mode": "itemized",
			"tax":        "1.50",
			"items": []map[string]any{
				{"name": "Sparkling Water Pack", "amount": "10.00", "quantity": qty2, "assigned_to": []string{"Alex", "Sam"}},
				{"name": "Avocados", "amount": "5.00", "quantity": 1, "assigned_to": []string{"Sam"}},
			},
		}},
	})
	if !dupItemRes.IsError || dupItemBody["status"] != "possible_duplicate" || dupItemBody["results"].([]any)[0].(map[string]any)["status"] != "possible_duplicate" {
		t.Fatalf("expected isError=true possible_duplicate for omitted-amount itemized expense, got isError=%v body=%+v", dupItemRes.IsError, dupItemBody)
	}

	// 2. parseMCPItems upfront caps: > maxExpenseItems, oversized quantity, and control chars.
	members, err := loadGroupMembersData(ctx, h.queries, groupID)
	if err != nil {
		t.Fatalf("load members: %v", err)
	}
	tooMany := make([]mcpExpenseItemEntry, maxExpenseItems+1)
	for i := range tooMany {
		tooMany[i] = mcpExpenseItemEntry{Name: "x", Amount: json.RawMessage(`"1.00"`)}
	}
	if _, err := parseMCPItems(tooMany, members, "USD", nil, ""); err == nil {
		t.Fatalf("expected error for > maxExpenseItems items")
	}
	bigQty := maxExpenseItemQty + 1
	if _, err := parseMCPItems([]mcpExpenseItemEntry{{Name: "x", Amount: json.RawMessage(`"1.00"`), Quantity: &bigQty}}, members, "USD", nil, ""); err == nil {
		t.Fatalf("expected error for quantity > maxExpenseItemQty")
	}
	if _, err := parseMCPItems([]mcpExpenseItemEntry{{Name: "bad\x00name", Amount: json.RawMessage(`"1.00"`)}}, members, "USD", nil, ""); err == nil {
		t.Fatalf("expected error for control char in item name")
	}

	// 3. add_refunds with mode: "items" asserting exact per-member net/credit math.
	// Refunding Avocados ($5.00, assigned solely to Sam) plus proportional tax:
	// tax = 150 * 500 / 1500 = 50 -> total refund 550, credited 100% to Sam (550).
	// Alex paid parent & received refund (default), so Alex's balance drops by 550 (Sam owes Alex 550 less).
	rfRes, rfBody := h.callTool(t, h.alexToken, "add_refunds", map[string]any{
		"group_id": groupID,
		"refunds": []map[string]any{{
			"expense_id": costcoID,
			"mode":       "items",
			"date":       today,
			"items": []map[string]any{
				{"expense_item_id": avocadoItemID, "quantity": 1},
			},
		}},
	})
	if rfRes.IsError {
		t.Fatalf("items-mode add_refunds failed: %+v", rfBody)
	}
	rfR0 := rfBody["results"].([]any)[0].(map[string]any)
	rfData := rfR0["refund"].(map[string]any)
	if int64(rfData["amount_minor"].(float64)) != 550 {
		t.Fatalf("expected items refund amount_minor=550, got %v", rfData["amount_minor"])
	}
	creditByName := make(map[string]int64)
	for _, raw := range rfData["credits"].([]any) {
		c := raw.(map[string]any)
		creditByName[c["user_name"].(string)] = int64(c["credited_minor"].(float64))
	}
	if creditByName["Sam"] != 550 || creditByName["Alex"] != 0 {
		t.Fatalf("expected Sam=550 Alex=0 credits, got %+v", creditByName)
	}
	if int64(rfData["user_net_minor"].(float64)) != -550 {
		t.Fatalf("expected caller (Alex) user_net_minor=-550, got %v", rfData["user_net_minor"])
	}

	// 4. update_expenses preserving existing item IDs when an active items-mode refund exists,
	// AND clearing optional items with items: [] on a non-itemized expense.
	updItemRes, updItemBody := h.callTool(t, h.alexToken, "update_expenses", map[string]any{
		"group_id": groupID,
		"updates": []map[string]any{{
			"expense_id": costcoID,
			"items": []map[string]any{
				{"id": waterItemID, "name": "Sparkling Water Case", "amount": "10.00", "quantity": 2, "assigned_to": []string{"Alex", "Sam"}},
				{"id": avocadoItemID, "name": "Organic Avocados", "amount": "5.00", "quantity": 1, "assigned_to": []string{"Sam"}},
			},
		}},
	})
	if updItemRes.IsError {
		t.Fatalf("update_expenses preserving item IDs failed: %+v", updItemBody)
	}
	updItemExp := updItemBody["results"].([]any)[0].(map[string]any)["expense"].(map[string]any)
	gotIDs := make(map[string]bool)
	for _, raw := range updItemExp["items"].([]any) {
		gotIDs[raw.(map[string]any)["id"].(string)] = true
	}
	if !gotIDs[waterItemID] || !gotIDs[avocadoItemID] {
		t.Fatalf("expected preserved item IDs (%s, %s), got %+v", waterItemID, avocadoItemID, gotIDs)
	}

	optExpRes, optExpBody := h.callTool(t, h.alexToken, "add_expenses", map[string]any{
		"group_id": groupID,
		"expenses": []map[string]any{{
			"payee":      "Cafe",
			"amount":     "20.00",
			"date":       today,
			"paid_by":    "Alex",
			"split_mode": "equal",
			"splits": []map[string]any{
				{"member": "Alex"},
				{"member": "Sam"},
			},
			"items": []map[string]any{
				{"name": "Latte", "amount": "10.00", "assigned_to": []string{"Alex"}},
				{"name": "Tea", "amount": "10.00", "assigned_to": []string{"Sam"}},
			},
		}},
	})
	if optExpRes.IsError {
		t.Fatalf("expected optional items on equal expense, got isError=%v body=%+v", optExpRes.IsError, optExpBody)
	}
	optExp := optExpBody["results"].([]any)[0].(map[string]any)["expense"].(map[string]any)
	if len(optExp["items"].([]any)) != 2 {
		t.Fatalf("expected 2 optional items on equal expense, got %+v", optExp)
	}
	clearRes, clearBody := h.callTool(t, h.alexToken, "update_expenses", map[string]any{
		"group_id": groupID,
		"updates": []map[string]any{{
			"expense_id": optExp["id"].(string),
			"items":      []map[string]any{},
		}},
	})
	if clearRes.IsError {
		t.Fatalf("expected items: [] to clear optional items, got isError=%v body=%+v", clearRes.IsError, clearBody)
	}
	clearExp := clearBody["results"].([]any)[0].(map[string]any)["expense"].(map[string]any)
	if len(clearExp["items"].([]any)) != 0 {
		t.Fatalf("expected items: [] to clear optional items, got %+v", clearExp)
	}

	// 5. Foreign-currency add_expenses rejects itemized/tax/tip/items BEFORE FX lookup,
	// and uses a SINGLE outbound FX lookup + FX duplicate guard on valid foreign-currency expense.
	var fxHits atomic.Int32
	sqlDB := openTestDB(t)
	fxQueries := sqlc.New(sqlDB)
	now := db.NowRFC3339()
	alex, err := fxQueries.CreateUser(ctx, sqlc.CreateUserParams{ID: "u_alex", Email: "alex@example.com", Name: "Alex", CreatedAt: now})
	if err != nil {
		t.Fatalf("create alex: %v", err)
	}
	sam, err := fxQueries.CreateUser(ctx, sqlc.CreateUserParams{ID: "u_sam", Email: "sam@example.com", Name: "Sam", CreatedAt: now})
	if err != nil {
		t.Fatalf("create sam: %v", err)
	}
	fxServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fxHits.Add(1)
		// Ensure outbound FX HTTP never runs inside SQLite's write lock.
		pingCtx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
		defer cancel()
		var one int
		if err := sqlDB.QueryRowContext(pingCtx, "SELECT 1").Scan(&one); err != nil {
			t.Errorf("SQLite lock contention during FX HTTP call: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"base":"JPY","quote":"USD","date":%q,"rate":0.01}`, today)
	}))
	t.Cleanup(fxServer.Close)
	fxSvc := fx.NewService(fxQueries, fx.WithBaseURL(fxServer.URL))
	sessions, err := auth.NewSessionManager([]byte("0123456789abcdef0123456789abcdef"), false)
	if err != nil {
		t.Fatalf("new session manager: %v", err)
	}
	fxRouter, _ := NewRouter(Deps{
		DB:             sqlDB,
		Queries:        fxQueries,
		Sessions:       sessions,
		FXService:      fxSvc,
		AllowedEmails:  []string{"alex@example.com", "sam@example.com"},
		Env:            "test",
		MCPEnabled:     true,
		PublicURL:      testMCPPublicURL,
		MCPHistoryDays: 40,
	})
	_, err = fxQueries.CreateOAuthClient(ctx, sqlc.CreateOAuthClientParams{
		ID:                      "cli_fx",
		ClientName:              "Gemini FX",
		RedirectUrisJson:        `["https://oauth-redirect.googleusercontent.com/r/splitledger"]`,
		GrantTypesJson:          `["authorization_code","refresh_token"]`,
		Scope:                   "ledger:read ledger:write",
		TokenEndpointAuthMethod: auth.OAuthAuthMethodNone,
		CreatedAt:               now,
	})
	if err != nil {
		t.Fatalf("create fx client: %v", err)
	}
	_, fxTok := seedOAuthGrant(t, fxQueries, "cli_fx", alex.ID, "ledger:read ledger:write", time.Now().UTC().Add(time.Hour))
	fxHarness := &mcpTestHarness{
		router:    fxRouter,
		srvDB:     sqlDB,
		queries:   fxQueries,
		sessions:  sessions,
		alex:      alex,
		sam:       sam,
		clientID:  "cli_fx",
		alexToken: fxTok,
	}
	usdGroup := mustCreateGroup(t, fxHarness, alex.ID, "US Home", "USD", []string{sam.ID})

	for _, badItem := range []map[string]any{
		{"payee": "Sushi", "currency": "JPY", "amount": "1000", "date": today, "paid_by": "Alex", "tax": "100"},
		{"payee": "Sushi", "currency": "JPY", "amount": "1000", "date": today, "paid_by": "Alex", "tip": "100"},
		{"payee": "Sushi", "currency": "JPY", "amount": "1000", "date": today, "paid_by": "Alex", "items": []map[string]any{{"name": "Roll", "amount": "1000", "assigned_to": []string{"Alex"}}}},
		{"payee": "Sushi", "currency": "JPY", "amount": "1000", "date": today, "paid_by": "Alex", "split_mode": "itemized"},
	} {
		r, b := fxHarness.callTool(t, fxTok, "add_expenses", map[string]any{
			"group_id": usdGroup,
			"expenses": []map[string]any{badItem},
		})
		if !r.IsError || b["status"] != "failed" {
			t.Fatalf("expected per-item failed validation_error, got isError=true body=%+v", b)
		}
		r0 := b["results"].([]any)[0].(map[string]any)
		if r0["status"] != "failed" || r0["error"] != "validation_error" {
			t.Fatalf("expected validation_error for foreign currency itemized/tax/tip/items, got %+v", r0)
		}
	}
	if fxHits.Load() != 0 {
		t.Fatalf("expected 0 FX HTTP calls for rejected foreign-currency inputs, got %d", fxHits.Load())
	}

	fxAddRes, fxAddBody := fxHarness.callTool(t, fxTok, "add_expenses", map[string]any{
		"group_id": usdGroup,
		"expenses": []map[string]any{{
			"payee":    "Tokyo Ramen",
			"currency": "JPY",
			"amount":   "2000",
			"date":     today,
			"paid_by":  "Alex",
		}},
	})
	if fxAddRes.IsError {
		t.Fatalf("FX add_expenses failed: %+v", fxAddBody)
	}
	fxAddExp := fxAddBody["results"].([]any)[0].(map[string]any)["expense"].(map[string]any)
	if int64(fxAddExp["amount_minor"].(float64)) != 2000 {
		t.Fatalf("expected JPY 2000 * 0.01 = USD 2000 cents, got %+v", fxAddExp)
	}
	if fxHits.Load() != 1 {
		t.Fatalf("expected exactly 1 outbound FX HTTP call, got %d", fxHits.Load())
	}
	// Repeat hits FX cache (still 1 hit) and duplicate guard catches converted USD 2000 cents.
	fxDupRes, fxDupBody := fxHarness.callTool(t, fxTok, "add_expenses", map[string]any{
		"group_id": usdGroup,
		"expenses": []map[string]any{{
			"payee":    "Tokyo Ramen",
			"currency": "JPY",
			"amount":   "2000",
			"date":     today,
			"paid_by":  "Alex",
		}},
	})
	if !fxDupRes.IsError || fxDupBody["status"] != "possible_duplicate" || fxDupBody["results"].([]any)[0].(map[string]any)["status"] != "possible_duplicate" {
		t.Fatalf("expected isError=true possible_duplicate for FX expense, got isError=%v body=%+v", fxDupRes.IsError, fxDupBody)
	}

	// 6. record_settlement default method ("venmo" USD / "bank" JPY) and from_member == to_member rejection.
	usdStRes, usdStBody := h.callTool(t, h.alexToken, "record_settlement", map[string]any{
		"group_id":    groupID,
		"from_member": "Sam",
		"to_member":   "Alex",
		"amount":      "1.00",
		"date":        today,
	})
	if usdStRes.IsError || usdStBody["method"] != "venmo" {
		t.Fatalf("expected default method venmo for USD settlement, got isError=%v body=%+v", usdStRes.IsError, usdStBody)
	}
	jpyGroup := mustCreateGroup(t, h, h.alex.ID, "Tokyo", "JPY", []string{h.sam.ID})
	jpyStRes, jpyStBody := h.callTool(t, h.alexToken, "record_settlement", map[string]any{
		"group_id":    jpyGroup,
		"from_member": "Sam",
		"to_member":   "Alex",
		"amount":      "500",
		"date":        today,
	})
	if jpyStRes.IsError || jpyStBody["method"] != "bank" {
		t.Fatalf("expected default method bank for JPY settlement, got isError=%v body=%+v", jpyStRes.IsError, jpyStBody)
	}
	selfStRes, selfStBody := h.callTool(t, h.alexToken, "record_settlement", map[string]any{
		"group_id":    groupID,
		"from_member": "Alex",
		"to_member":   "Alex",
		"amount":      "5.00",
		"date":        today,
	})
	if !selfStRes.IsError || selfStBody["error"] != "validation_error" {
		t.Fatalf("expected validation_error for from_member == to_member, got isError=%v body=%+v", selfStRes.IsError, selfStBody)
	}

	// 7. confirm_recurring_bill on a stopped rule returns conflict.
	stoppedRule, err := h.queries.CreateRecurringRule(ctx, sqlc.CreateRecurringRuleParams{
		ID:              "rec_stopped",
		GroupID:         groupID,
		Payee:           "Old Gym",
		Description:     "Cancelled",
		Icon:            "gym",
		Category:        "Health",
		TagsJson:        "[]",
		AmountMinor:     5000,
		Currency:        "USD",
		PaidByUserID:    h.alex.ID,
		SplitMode:       "default",
		SplitConfigJson: "{}",
		Frequency:       "monthly",
		DayOfMonth:      1,
		NextRunDate:     "2026-12-01",
		Active:          0,
		CreatedBy:       h.alex.ID,
		CreatedAt:       db.NowRFC3339(),
		UpdatedAt:       db.NowRFC3339(),
	})
	if err != nil {
		t.Fatalf("create stopped rule: %v", err)
	}
	stopRes, stopBody := h.callTool(t, h.alexToken, "confirm_recurring_bill", map[string]any{
		"group_id":          groupID,
		"rule_id":           stoppedRule.ID,
		"expected_run_date": "2026-12-01",
	})
	if !stopRes.IsError || stopBody["error"] != "conflict" {
		t.Fatalf("expected conflict on stopped recurring rule, got isError=%v body=%+v", stopRes.IsError, stopBody)
	}

	// 8. Oversized / control-char note (and refund description) rejected on write tools.
	longNote := strings.Repeat("a", maxMCPNoteRunes+1)
	ctrlNote := "hello\x00world"
	for _, badRefund := range []map[string]any{
		{"expense_id": costcoID, "mode": "proportional", "amount": "1.00", "note": longNote},
		{"expense_id": costcoID, "mode": "proportional", "amount": "1.00", "note": ctrlNote},
		{"expense_id": costcoID, "mode": "proportional", "amount": "1.00", "description": "bad\ndesc"},
	} {
		r, b := h.callTool(t, h.alexToken, "add_refunds", map[string]any{
			"group_id": groupID,
			"refunds":  []map[string]any{badRefund},
		})
		if !r.IsError || b["status"] != "failed" {
			t.Fatalf("add_refunds bad note/desc expected per-item failure, got isError=true body=%+v", b)
		}
		r0 := b["results"].([]any)[0].(map[string]any)
		if r0["status"] != "failed" || r0["error"] != "validation_error" {
			t.Fatalf("add_refunds expected per-item validation_error for bad note/desc, got %+v", r0)
		}
	}
	for _, tc := range []struct {
		tool string
		args map[string]any
	}{
		{"record_settlement", map[string]any{"group_id": groupID, "from_member": "Sam", "to_member": "Alex", "amount": "1.00", "note": longNote}},
		{"record_settlement", map[string]any{"group_id": groupID, "from_member": "Sam", "to_member": "Alex", "amount": "1.00", "note": ctrlNote}},
		{"confirm_recurring_bill", map[string]any{"group_id": groupID, "rule_id": stoppedRule.ID, "expected_run_date": "2026-12-01", "note": longNote}},
		{"confirm_recurring_bill", map[string]any{"group_id": groupID, "rule_id": stoppedRule.ID, "expected_run_date": "2026-12-01", "note": ctrlNote}},
	} {
		r, b := h.callTool(t, h.alexToken, tc.tool, tc.args)
		if !r.IsError || b["error"] != "validation_error" {
			t.Fatalf("%s expected validation_error for bad note/desc, got isError=%v body=%+v", tc.tool, r.IsError, b)
		}
	}
}

func (h *mcpTestHarness) callToolExpectRejected(t *testing.T, token, name string, args map[string]any, wantTextSubstr string) {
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
	if !res.IsError {
		t.Fatalf("tools/call %s expected IsError=true, got body=%+v", name, res.Content)
	}
	if len(res.StructuredContent) != 0 && string(res.StructuredContent) != "null" {
		t.Fatalf("tools/call %s must NOT populate structuredContent, got: %s", name, string(res.StructuredContent))
	}
	if len(res.Content) != 1 || res.Content[0].Type != "text" {
		t.Fatalf("tools/call %s expected single TextContent, got: %+v", name, res.Content)
	}
	if wantTextSubstr != "" && !strings.Contains(res.Content[0].Text, wantTextSubstr) {
		t.Fatalf("tools/call %s expected error containing %q, got %q", name, wantTextSubstr, res.Content[0].Text)
	}
}

func TestMCPBatchDeleteAndRestoreExpenses(t *testing.T) {
	ctx := context.Background()
	h := newMCPTestHarness(t, []string{"alex@example.com", "sam@example.com"}, nil, 40)
	groupID := mustCreateGroup(t, h, h.alex.ID, "Household", "USD", []string{h.sam.ID})
	oldDate := time.Now().UTC().AddDate(0, 0, -60).Format("2006-01-02")
	recentDate := time.Now().UTC().AddDate(0, 0, -5).Format("2006-01-02")
	settleDate := time.Now().UTC().AddDate(0, 0, -2).Format("2006-01-02")

	oldID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Secret Old Bill",
		"expense_date":    oldDate,
		"amount_minor":    10000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
	})
	mustSettle(t, h, h.alex.ID, groupID, h.sam.ID, h.alex.ID, 5000, settleDate)

	exp1 := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Coffee",
		"expense_date":    recentDate,
		"amount_minor":    800,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
	})
	exp2 := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Bakery",
		"expense_date":    recentDate,
		"amount_minor":    1200,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
	})
	expActive := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Still Active",
		"expense_date":    recentDate,
		"amount_minor":    1500,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
	})

	// 1. Validation failures: empty & >25 (rejected by SDK schema validator; also verify Go defense-in-depth), plus blank IDs.
	tooMany := make([]string, maxMCPBatchSize+1)
	for i := range tooMany {
		tooMany[i] = exp1
	}
	if _, err := normalizeMCPBatchExpenseIDs(nil); err == nil {
		t.Fatalf("normalizeMCPBatchExpenseIDs(nil) expected error")
	}
	if _, err := normalizeMCPBatchExpenseIDs(tooMany); err == nil {
		t.Fatalf("normalizeMCPBatchExpenseIDs(>25) expected error")
	}
	if _, err := normalizeMCPBatchExpenseIDs([]string{"ok", "bad\x00id"}); err == nil {
		t.Fatalf("normalizeMCPBatchExpenseIDs(control char) expected error")
	}
	for _, toolName := range []string{"delete_expenses", "restore_expenses"} {
		h.callToolExpectRejected(t, h.alexToken, toolName, map[string]any{"group_id": groupID, "expense_ids": []string{}}, "minItems")
		h.callToolExpectRejected(t, h.alexToken, toolName, map[string]any{"group_id": groupID, "expense_ids": tooMany}, "maxItems")
		for _, badIDs := range [][]string{{""}, {exp1, "  "}} {
			r, b := h.callTool(t, h.alexToken, toolName, map[string]any{
				"group_id":    groupID,
				"expense_ids": badIDs,
			})
			if !r.IsError || b["error"] != "validation_error" {
				t.Fatalf("%s bad expense_ids (%v): expected validation_error, got isError=%v body=%+v", toolName, badIDs, r.IsError, b)
			}
		}
	}

	// 2. Mixed batch delete with duplicate ID dedup preserving order, out-of-window, and missing ID.
	delRes, delBody := h.callTool(t, h.alexToken, "delete_expenses", map[string]any{
		"group_id":    groupID,
		"expense_ids": []string{exp1, oldID, exp1, " " + exp2 + " ", "missing_id"},
	})
	if delRes.IsError {
		t.Fatalf("batch delete_expenses failed: %+v", delBody)
	}
	if strings.Contains(delRes.Content[0].Text, "Secret Old Bill") {
		t.Fatalf("batch delete_expenses leaked out-of-window payee: %s", delRes.Content[0].Text)
	}
	delResults := delBody["results"].([]any)
	if len(delResults) != 4 {
		t.Fatalf("expected 4 deduplicated results (exp1, oldID, exp2, missing_id), got %d: %+v", len(delResults), delResults)
	}
	wantDel := []struct {
		id     string
		status string
	}{
		{exp1, "deleted"},
		{oldID, "outside_mcp_window"},
		{exp2, "deleted"},
		{"missing_id", "failed"},
	}
	for i, w := range wantDel {
		got := delResults[i].(map[string]any)
		if got["expense_id"] != w.id || got["status"] != w.status {
			t.Fatalf("delete result[%d] = %+v, want expense_id=%s status=%s", i, got, w.id, w.status)
		}
		if w.status == "outside_mcp_window" {
			wantURL := fmt.Sprintf("%s/groups/%s/expenses/%s", testMCPPublicURL, groupID, oldID)
			if got["web_url"] != wantURL {
				t.Fatalf("outside_mcp_window web_url = %v, want %s", got["web_url"], wantURL)
			}
		}
	}
	delSum := delBody["summary"].(map[string]any)
	if int(delSum["total"].(float64)) != 4 || int(delSum["deleted"].(float64)) != 2 || int(delSum["outside_mcp_window"].(float64)) != 1 || int(delSum["failed"].(float64)) != 1 {
		t.Fatalf("unexpected delete summary: %+v", delSum)
	}

	// Confirm DB state: exp1 & exp2 soft-deleted, oldID & expActive untouched.
	for _, id := range []string{exp1, exp2} {
		row, err := h.queries.GetExpenseInGroup(ctx, sqlc.GetExpenseInGroupParams{ID: id, GroupID: groupID})
		if err != nil || !row.DeletedAt.Valid {
			t.Fatalf("expected %s to be soft-deleted, got row=%+v err=%v", id, row, err)
		}
	}
	oldRow, err := h.queries.GetExpenseInGroup(ctx, sqlc.GetExpenseInGroupParams{ID: oldID, GroupID: groupID})
	if err != nil || oldRow.DeletedAt.Valid {
		t.Fatalf("expected oldID untouched, got row=%+v err=%v", oldRow, err)
	}

	// 3. Mixed batch restore: deleted + already_active + outside_mcp_window + dedup + missing.
	resRes, resBody := h.callTool(t, h.alexToken, "restore_expenses", map[string]any{
		"group_id":    groupID,
		"expense_ids": []string{exp1, expActive, oldID, exp2, exp1, "missing_id"},
	})
	if resRes.IsError {
		t.Fatalf("batch restore_expenses failed: %+v", resBody)
	}
	if strings.Contains(resRes.Content[0].Text, "Secret Old Bill") {
		t.Fatalf("batch restore_expenses leaked out-of-window payee: %s", resRes.Content[0].Text)
	}
	resResults := resBody["results"].([]any)
	if len(resResults) != 5 {
		t.Fatalf("expected 5 deduplicated restore results, got %d: %+v", len(resResults), resResults)
	}
	wantRes := []struct {
		id     string
		status string
	}{
		{exp1, "restored"},
		{expActive, "already_active"},
		{oldID, "outside_mcp_window"},
		{exp2, "restored"},
		{"missing_id", "failed"},
	}
	for i, w := range wantRes {
		got := resResults[i].(map[string]any)
		if got["expense_id"] != w.id || got["status"] != w.status {
			t.Fatalf("restore result[%d] = %+v, want expense_id=%s status=%s", i, got, w.id, w.status)
		}
	}
	resSum := resBody["summary"].(map[string]any)
	if int(resSum["total"].(float64)) != 5 || int(resSum["restored"].(float64)) != 2 || int(resSum["already_active"].(float64)) != 1 || int(resSum["outside_mcp_window"].(float64)) != 1 || int(resSum["failed"].(float64)) != 1 {
		t.Fatalf("unexpected restore summary: %+v", resSum)
	}
}

func TestMCPBatchAddExpenses(t *testing.T) {
	ctx := context.Background()
	today := time.Now().UTC().Format("2006-01-02")

	var fxHits atomic.Int32
	sqlDB := openTestDB(t)
	queries := sqlc.New(sqlDB)
	now := db.NowRFC3339()
	alex, err := queries.CreateUser(ctx, sqlc.CreateUserParams{ID: "u_alex", Email: "alex@example.com", Name: "Alex", CreatedAt: now})
	if err != nil {
		t.Fatalf("create alex: %v", err)
	}
	sam, err := queries.CreateUser(ctx, sqlc.CreateUserParams{ID: "u_sam", Email: "sam@example.com", Name: "Sam", CreatedAt: now})
	if err != nil {
		t.Fatalf("create sam: %v", err)
	}
	fxServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fxHits.Add(1)
		// Verify FX HTTP call never runs inside SQLite write lock.
		pingCtx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
		defer cancel()
		var one int
		if err := sqlDB.QueryRowContext(pingCtx, "SELECT 1").Scan(&one); err != nil {
			t.Errorf("SQLite lock contention during batch FX HTTP call: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"base":"JPY","quote":"USD","date":%q,"rate":0.01}`, today)
	}))
	t.Cleanup(fxServer.Close)
	fxSvc := fx.NewService(queries, fx.WithBaseURL(fxServer.URL))
	sessions, err := auth.NewSessionManager([]byte("0123456789abcdef0123456789abcdef"), false)
	if err != nil {
		t.Fatalf("new session manager: %v", err)
	}
	router, _ := NewRouter(Deps{
		DB:             sqlDB,
		Queries:        queries,
		Sessions:       sessions,
		FXService:      fxSvc,
		AllowedEmails:  []string{"alex@example.com", "sam@example.com"},
		Env:            "test",
		MCPEnabled:     true,
		PublicURL:      testMCPPublicURL,
		MCPHistoryDays: 40,
	})
	_, err = queries.CreateOAuthClient(ctx, sqlc.CreateOAuthClientParams{
		ID:                      "cli_batch_add",
		ClientName:              "Batch Add Test",
		RedirectUrisJson:        `["https://oauth-redirect.googleusercontent.com/r/splitledger"]`,
		GrantTypesJson:          `["authorization_code","refresh_token"]`,
		Scope:                   "ledger:read ledger:write",
		TokenEndpointAuthMethod: auth.OAuthAuthMethodNone,
		CreatedAt:               now,
	})
	if err != nil {
		t.Fatalf("create oauth client: %v", err)
	}
	_, rwTok := seedOAuthGrant(t, queries, "cli_batch_add", alex.ID, "ledger:read ledger:write", time.Now().UTC().Add(time.Hour))
	_, roTok := seedOAuthGrant(t, queries, "cli_batch_add", alex.ID, "ledger:read", time.Now().UTC().Add(time.Hour))
	h := &mcpTestHarness{
		router:    router,
		srvDB:     sqlDB,
		queries:   queries,
		sessions:  sessions,
		alex:      alex,
		sam:       sam,
		clientID:  "cli_batch_add",
		alexToken: rwTok,
	}
	groupID := mustCreateGroup(t, h, alex.ID, "Household", "USD", []string{sam.ID})

	// Seed an existing expense to trigger possible_duplicate.
	mustCreateExpense(t, h, alex.ID, groupID, map[string]any{
		"payee":           "Trader Joe's",
		"expense_date":    today,
		"amount_minor":    4250,
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
	})

	// 1. Read-only token rejected with insufficient_scope.
	roRes, roBody := h.callTool(t, roTok, "add_expenses", map[string]any{
		"group_id": groupID,
		"expenses": []map[string]any{{"payee": "Coffee", "amount": "5.00", "paid_by": "Alex"}},
	})
	if !roRes.IsError || roBody["error"] != "insufficient_scope" {
		t.Fatalf("read-only add_expenses expected insufficient_scope, got isError=%v body=%+v", roRes.IsError, roBody)
	}

	// 2. Empty and >25 rejected (by SDK schema validator).
	tooMany := make([]map[string]any, maxMCPBatchSize+1)
	for i := range tooMany {
		tooMany[i] = map[string]any{"payee": fmt.Sprintf("Store %d", i), "amount": "1.00", "paid_by": "Alex"}
	}
	h.callToolExpectRejected(t, rwTok, "add_expenses", map[string]any{"group_id": groupID, "expenses": []map[string]any{}}, "minItems")
	h.callToolExpectRejected(t, rwTok, "add_expenses", map[string]any{"group_id": groupID, "expenses": tooMany}, "maxItems")

	// 3. Mixed valid USD + FX JPY + possible_duplicate + invalid item.
	res, body := h.callTool(t, rwTok, "add_expenses", map[string]any{
		"group_id": groupID,
		"expenses": []map[string]any{
			{"payee": "Blue Bottle", "amount": "9.50", "date": today, "paid_by": "Alex"},
			{"payee": "Tokyo Ramen", "currency": "JPY", "amount": "2500", "date": today, "paid_by": "Alex"},
			{"payee": "Trader Joe's", "amount": "42.50", "date": today, "paid_by": "Alex"},
			{"payee": "Broken Item", "amount": "-5.00", "date": today, "paid_by": "Alex"},
		},
	})
	if res.IsError {
		t.Fatalf("mixed add_expenses failed: %+v", body)
	}
	if fxHits.Load() != 1 {
		t.Fatalf("expected exactly 1 outbound FX HTTP call, got %d", fxHits.Load())
	}
	results := body["results"].([]any)
	if len(results) != 4 {
		t.Fatalf("expected 4 results, got %d", len(results))
	}
	r0 := results[0].(map[string]any)
	r1 := results[1].(map[string]any)
	r2 := results[2].(map[string]any)
	r3 := results[3].(map[string]any)
	if r0["status"] != "created" || r0["expense_id"] == "" || r0["web_url"] == "" {
		t.Fatalf("result[0] expected created with expense_id & web_url, got %+v", r0)
	}
	if r1["status"] != "created" || int64(r1["expense"].(map[string]any)["amount_minor"].(float64)) != 2500 {
		t.Fatalf("result[1] expected JPY 2500 -> USD 2500 cents created, got %+v", r1)
	}
	if r2["status"] != "possible_duplicate" || len(r2["matches"].([]any)) == 0 {
		t.Fatalf("result[2] expected possible_duplicate with matches, got %+v", r2)
	}
	if r3["status"] != "failed" || r3["error"] != "validation_error" {
		t.Fatalf("result[3] expected failed validation_error, got %+v", r3)
	}
	sum := body["summary"].(map[string]any)
	if int(sum["total"].(float64)) != 4 || int(sum["created"].(float64)) != 2 || int(sum["possible_duplicate"].(float64)) != 1 || int(sum["failed"].(float64)) != 1 {
		t.Fatalf("unexpected add_expenses summary: %+v", sum)
	}

	// 4. Top-level force: true applies to items without force, while per-item force: false overrides it.
	forceRes, forceBody := h.callTool(t, rwTok, "add_expenses", map[string]any{
		"group_id": groupID,
		"force":    true,
		"expenses": []map[string]any{
			{"payee": "Trader Joe's", "amount": "42.50", "date": today, "paid_by": "Alex"},
			{"payee": "Trader Joe's", "amount": "42.50", "date": today, "paid_by": "Alex", "force": false},
		},
	})
	if forceRes.IsError {
		t.Fatalf("force add_expenses failed: %+v", forceBody)
	}
	forceResults := forceBody["results"].([]any)
	if forceResults[0].(map[string]any)["status"] != "created" {
		t.Fatalf("expected item 0 to inherit top-level force=true and create, got %+v", forceResults[0])
	}
	if forceResults[1].(map[string]any)["status"] != "possible_duplicate" {
		t.Fatalf("expected item 1 force=false to override top-level force=true, got %+v", forceResults[1])
	}
}

func TestMCPBatchUpdateExpenses(t *testing.T) {
	ctx := context.Background()
	h := newMCPTestHarness(t, []string{"alex@example.com", "sam@example.com"}, nil, 40)
	groupID := mustCreateGroup(t, h, h.alex.ID, "Household", "USD", []string{h.sam.ID})
	oldDate := time.Now().UTC().AddDate(0, 0, -60).Format("2006-01-02")
	recentDate := time.Now().UTC().AddDate(0, 0, -5).Format("2006-01-02")
	settleDate := time.Now().UTC().AddDate(0, 0, -2).Format("2006-01-02")

	oldID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Old Secret Expense",
		"expense_date":    oldDate,
		"amount_minor":    10000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
	})
	settledID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Settled Dinner",
		"expense_date":    recentDate,
		"amount_minor":    4000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
	})
	// Settle both (Sam owes 5000 + 2000 = 7000).
	mustSettle(t, h, h.alex.ID, groupID, h.sam.ID, h.alex.ID, 7000, settleDate)

	// Add an itemized expense to verify item.id round-tripping in update_expenses.
	addItemRes, addItemBody := h.callTool(t, h.alexToken, "add_expenses", map[string]any{
		"group_id": groupID,
		"expenses": []map[string]any{{
			"payee":      "Market",
			"date":       recentDate,
			"paid_by":    "Alex",
			"split_mode": "itemized",
			"items": []map[string]any{
				{"name": "Apples", "amount": "6.00", "quantity": 1, "assigned_to": []string{"Alex", "Sam"}},
			},
		}},
	})
	if addItemRes.IsError {
		t.Fatalf("add itemized expense failed: %+v", addItemBody)
	}
	addItemExp := addItemBody["results"].([]any)[0].(map[string]any)["expense"].(map[string]any)
	itemExpID := addItemExp["id"].(string)
	itemID := addItemExp["items"].([]any)[0].(map[string]any)["id"].(string)

	// 1. Read-only token rejected.
	_, roTok := seedOAuthGrant(t, h.queries, h.clientID, h.alex.ID, "ledger:read", time.Now().UTC().Add(time.Hour))
	roRes, roBody := h.callTool(t, roTok, "update_expenses", map[string]any{
		"group_id": groupID,
		"updates":  []map[string]any{{"expense_id": settledID, "payee": "Nope"}},
	})
	if !roRes.IsError || roBody["error"] != "insufficient_scope" {
		t.Fatalf("read-only update_expenses expected insufficient_scope, got isError=%v body=%+v", roRes.IsError, roBody)
	}

	// 2. Empty and >25 rejected (by SDK schema validator); duplicate expense_id rejected with validation_error.
	tooMany := make([]map[string]any, maxMCPBatchSize+1)
	for i := range tooMany {
		tooMany[i] = map[string]any{"expense_id": fmt.Sprintf("exp_%d", i), "payee": "X"}
	}
	h.callToolExpectRejected(t, h.alexToken, "update_expenses", map[string]any{"group_id": groupID, "updates": []map[string]any{}}, "minItems")
	h.callToolExpectRejected(t, h.alexToken, "update_expenses", map[string]any{"group_id": groupID, "updates": tooMany}, "maxItems")
	dupRes, dupBody := h.callTool(t, h.alexToken, "update_expenses", map[string]any{
		"group_id": groupID,
		"updates": []map[string]any{
			{"expense_id": settledID, "payee": "A"},
			{"expense_id": " " + settledID + " ", "payee": "B"},
		},
	})
	if !dupRes.IsError || dupBody["error"] != "validation_error" {
		t.Fatalf("update_expenses duplicate_id: expected validation_error, got isError=%v body=%+v", dupRes.IsError, dupBody)
	}

	// 3. Mixed batch update: settled post-settlement adjustment, itemized item.id preservation, out-of-window, and missing ID.
	res, body := h.callTool(t, h.alexToken, "update_expenses", map[string]any{
		"group_id": groupID,
		"updates": []map[string]any{
			{"expense_id": settledID, "payee": "Settled Dinner Revised", "amount": "50.00"},
			{"expense_id": itemExpID, "items": []map[string]any{
				{"id": itemID, "name": "Honeycrisp Apples", "amount": "8.00", "quantity": 1, "assigned_to": []string{"Alex", "Sam"}},
			}},
			{"expense_id": oldID, "payee": "Hacked"},
			{"expense_id": "missing_exp", "payee": "Ghost"},
		},
	})
	if res.IsError {
		t.Fatalf("update_expenses failed: %+v", body)
	}
	if strings.Contains(res.Content[0].Text, "Old Secret Expense") {
		t.Fatalf("update_expenses leaked out-of-window payee: %s", res.Content[0].Text)
	}
	results := body["results"].([]any)
	if len(results) != 4 {
		t.Fatalf("expected 4 results, got %d", len(results))
	}
	r0 := results[0].(map[string]any)
	r1 := results[1].(map[string]any)
	r2 := results[2].(map[string]any)
	r3 := results[3].(map[string]any)
	if r0["status"] != "updated" || int64(r0["expense"].(map[string]any)["amount_minor"].(float64)) != 5000 {
		t.Fatalf("result[0] unexpected: %+v", r0)
	}
	if r1["status"] != "updated" {
		t.Fatalf("result[1] unexpected: %+v", r1)
	}
	gotItems := r1["expense"].(map[string]any)["items"].([]any)
	if len(gotItems) != 1 || gotItems[0].(map[string]any)["id"] != itemID {
		t.Fatalf("expected preserved item.id %s, got %+v", itemID, gotItems)
	}
	wantOldURL := fmt.Sprintf("%s/groups/%s/expenses/%s", testMCPPublicURL, groupID, oldID)
	if r2["status"] != "outside_mcp_window" || r2["web_url"] != wantOldURL {
		t.Fatalf("result[2] expected outside_mcp_window with web_url=%s, got %+v", wantOldURL, r2)
	}
	if r3["status"] != "failed" || r3["error"] != "not_found" {
		t.Fatalf("result[3] expected failed not_found, got %+v", r3)
	}
	sum := body["summary"].(map[string]any)
	if int(sum["total"].(float64)) != 4 || int(sum["updated"].(float64)) != 2 || int(sum["outside_mcp_window"].(float64)) != 1 || int(sum["failed"].(float64)) != 1 {
		t.Fatalf("unexpected update_expenses summary: %+v", sum)
	}

	adjs, err := h.queries.ListGroupAdjustments(ctx, groupID)
	if err != nil || len(adjs) == 0 {
		t.Fatalf("expected post-settlement adjustment card from update_expenses, got %d (err=%v)", len(adjs), err)
	}
}

func TestMCPBatchReviewFixesEdgeCases(t *testing.T) {
	ctx := context.Background()
	today := time.Now().UTC().Format("2006-01-02")

	var fxHits atomic.Int32
	sqlDB := openTestDB(t)
	queries := sqlc.New(sqlDB)
	now := db.NowRFC3339()
	alex, err := queries.CreateUser(ctx, sqlc.CreateUserParams{ID: "u_alex", Email: "alex@example.com", Name: "Alex", CreatedAt: now})
	if err != nil {
		t.Fatalf("create alex: %v", err)
	}
	sam, err := queries.CreateUser(ctx, sqlc.CreateUserParams{ID: "u_sam", Email: "sam@example.com", Name: "Sam", CreatedAt: now})
	if err != nil {
		t.Fatalf("create sam: %v", err)
	}
	fxServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fxHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"base":"JPY","quote":"USD","date":%q,"rate":0.01}`, today)
	}))
	t.Cleanup(fxServer.Close)
	fxSvc := fx.NewService(queries, fx.WithBaseURL(fxServer.URL))
	sessions, err := auth.NewSessionManager([]byte("0123456789abcdef0123456789abcdef"), false)
	if err != nil {
		t.Fatalf("new session manager: %v", err)
	}
	router, _ := NewRouter(Deps{
		DB:             sqlDB,
		Queries:        queries,
		Sessions:       sessions,
		FXService:      fxSvc,
		AllowedEmails:  []string{"alex@example.com", "sam@example.com"},
		Env:            "test",
		MCPEnabled:     true,
		PublicURL:      testMCPPublicURL,
		MCPHistoryDays: 40,
	})
	_, err = queries.CreateOAuthClient(ctx, sqlc.CreateOAuthClientParams{
		ID:                      "cli_review",
		ClientName:              "Review Test",
		RedirectUrisJson:        `["https://oauth-redirect.googleusercontent.com/r/splitledger"]`,
		GrantTypesJson:          `["authorization_code","refresh_token"]`,
		Scope:                   "ledger:read ledger:write",
		TokenEndpointAuthMethod: auth.OAuthAuthMethodNone,
		CreatedAt:               now,
	})
	if err != nil {
		t.Fatalf("create oauth client: %v", err)
	}
	_, rwTok := seedOAuthGrant(t, queries, "cli_review", alex.ID, "ledger:read ledger:write", time.Now().UTC().Add(time.Hour))
	h := &mcpTestHarness{
		router:    router,
		srvDB:     sqlDB,
		queries:   queries,
		sessions:  sessions,
		alex:      alex,
		sam:       sam,
		clientID:  "cli_review",
		alexToken: rwTok,
	}

	groupID := mustCreateGroup(t, h, alex.ID, "Household", "USD", []string{sam.ID})
	privateGroup := mustCreateGroup(t, h, sam.ID, "Sam Private", "USD", nil)
	privateExpID := mustCreateExpense(t, h, sam.ID, privateGroup, map[string]any{
		"payee":           "Sam Secret Dinner",
		"expense_date":    today,
		"amount_minor":    3000,
		"paid_by_user_id": sam.ID,
		"split_mode":      "equal",
		"participants":    []string{sam.ID},
	})

	// 1. Cross-group IDOR inside a valid group_id returns failed/not_found with zero leakage.
	for _, tc := range []struct {
		tool string
		args map[string]any
	}{
		{"update_expenses", map[string]any{"group_id": groupID, "updates": []map[string]any{{"expense_id": privateExpID, "payee": "Hacked"}}}},
		{"delete_expenses", map[string]any{"group_id": groupID, "expense_ids": []string{privateExpID}}},
		{"restore_expenses", map[string]any{"group_id": groupID, "expense_ids": []string{privateExpID}}},
		{"add_refunds", map[string]any{"group_id": groupID, "refunds": []map[string]any{{"expense_id": privateExpID, "mode": "full"}}}},
		{"add_comments", map[string]any{"group_id": groupID, "comments": []map[string]any{{"expense_id": privateExpID, "body": "Hi"}}}},
	} {
		res, body := h.callTool(t, rwTok, tc.tool, tc.args)
		if !res.IsError || body["status"] != "failed" {
			t.Fatalf("cross-group %s expected isError=true status=failed, got isError=%v body=%+v", tc.tool, res.IsError, body)
		}
		if strings.Contains(res.Content[0].Text, "Sam Secret Dinner") {
			t.Fatalf("cross-group %s leaked private payee: %s", tc.tool, res.Content[0].Text)
		}
		r0 := body["results"].([]any)[0].(map[string]any)
		if r0["status"] != "failed" || r0["error"] != "not_found" {
			t.Fatalf("cross-group %s result[0]=%+v, want status=failed error=not_found", tc.tool, r0)
		}
	}
	privRow, err := queries.GetExpenseInGroup(ctx, sqlc.GetExpenseInGroupParams{ID: privateExpID, GroupID: privateGroup})
	if err != nil || privRow.Payee != "Sam Secret Dinner" || privRow.DeletedAt.Valid {
		t.Fatalf("private expense modified via cross-group batch call: row=%+v err=%v", privRow, err)
	}

	// 2. Intra-batch duplicate detection + raw unvalidated payee not echoed + foreign-currency items/tax/tip rejected before FX.
	rawBadPayee := "Bad\x00Payee"
	batchAddRes, batchAddBody := h.callTool(t, rwTok, "add_expenses", map[string]any{
		"group_id": groupID,
		"expenses": []map[string]any{
			{"payee": "Matcha Bar", "amount": "14.00", "date": today, "paid_by": "Alex"},
			{"payee": "Matcha Bar", "amount": "14.00", "date": today, "paid_by": "Alex"},
			{"payee": rawBadPayee, "amount": "5.00", "date": today, "paid_by": "Alex"},
			{"payee": "Tokyo Tax", "currency": "JPY", "amount": "1000", "date": today, "paid_by": "Alex", "tax": "100"},
			{"payee": "Tokyo Tip", "currency": "JPY", "amount": "1000", "date": today, "paid_by": "Alex", "tip": "100"},
			{"payee": "Tokyo Items", "currency": "JPY", "amount": "1000", "date": today, "paid_by": "Alex", "items": []map[string]any{{"name": "Roll", "amount": "1000", "assigned_to": []string{"Alex"}}}},
		},
	})
	if batchAddRes.IsError {
		t.Fatalf("add_expenses failed: %+v", batchAddBody)
	}
	if fxHits.Load() != 0 {
		t.Fatalf("expected 0 FX HTTP hits for rejected foreign-currency tax/tip/items in add_expenses, got %d", fxHits.Load())
	}
	addResults := batchAddBody["results"].([]any)
	if addResults[0].(map[string]any)["status"] != "created" {
		t.Fatalf("expected item 0 created, got %+v", addResults[0])
	}
	if addResults[1].(map[string]any)["status"] != "possible_duplicate" {
		t.Fatalf("expected intra-batch duplicate on item 1, got %+v", addResults[1])
	}
	if addResults[2].(map[string]any)["payee"] != "" || addResults[2].(map[string]any)["status"] != "failed" {
		t.Fatalf("expected invalid payee not echoed on item 2, got %+v", addResults[2])
	}
	for i := 3; i <= 5; i++ {
		r := addResults[i].(map[string]any)
		if r["status"] != "failed" || r["error"] != "validation_error" {
			t.Fatalf("expected validation_error for foreign-currency item %d, got %+v", i, r)
		}
	}

	// 3. update_expenses: items: [] clears optional items, and foreign-currency tax/tip/items rejected before FX.
	optRes, optBody := h.callTool(t, rwTok, "add_expenses", map[string]any{
		"group_id": groupID,
		"expenses": []map[string]any{{
			"payee":      "Cafe Optional",
			"amount":     "20.00",
			"date":       today,
			"paid_by":    "Alex",
			"split_mode": "equal",
			"splits": []map[string]any{
				{"member": "Alex"},
				{"member": "Sam"},
			},
			"items": []map[string]any{
				{"name": "Latte", "amount": "10.00", "assigned_to": []string{"Alex"}},
				{"name": "Tea", "amount": "10.00", "assigned_to": []string{"Sam"}},
			},
		}},
	})
	if optRes.IsError {
		t.Fatalf("seed optional items expense failed: %+v", optBody)
	}
	optID := optBody["results"].([]any)[0].(map[string]any)["expense"].(map[string]any)["id"].(string)

	// Also seed a second USD expense to test switching to JPY with tax/tip/items.
	plainID := mustCreateExpense(t, h, alex.ID, groupID, map[string]any{
		"payee":           "Plain Expense",
		"expense_date":    today,
		"amount_minor":    1500,
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
	})
	plainID2 := mustCreateExpense(t, h, alex.ID, groupID, map[string]any{
		"payee":           "Plain Expense 2",
		"expense_date":    today,
		"amount_minor":    1500,
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
	})
	plainID3 := mustCreateExpense(t, h, alex.ID, groupID, map[string]any{
		"payee":           "Plain Expense 3",
		"expense_date":    today,
		"amount_minor":    1500,
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
	})

	updRes, updBody := h.callTool(t, rwTok, "update_expenses", map[string]any{
		"group_id": groupID,
		"updates": []map[string]any{
			{"expense_id": optID, "items": []map[string]any{}},
			{"expense_id": plainID, "currency": "JPY", "amount": "1000", "tax": "100"},
			{"expense_id": plainID2, "currency": "JPY", "amount": "1000", "tip": "100"},
			{"expense_id": plainID3, "currency": "JPY", "amount": "1000", "items": []map[string]any{{"name": "Roll", "amount": "1000", "assigned_to": []string{"Alex"}}}},
		},
	})
	if updRes.IsError {
		t.Fatalf("update_expenses failed: %+v", updBody)
	}
	if fxHits.Load() != 0 {
		t.Fatalf("expected 0 FX HTTP hits for rejected foreign-currency tax/tip/items in update_expenses, got %d", fxHits.Load())
	}
	updResults := updBody["results"].([]any)
	clearedItems := updResults[0].(map[string]any)["expense"].(map[string]any)["items"].([]any)
	if updResults[0].(map[string]any)["status"] != "updated" || len(clearedItems) != 0 {
		t.Fatalf("expected items: [] to clear optional items, got %+v", updResults[0])
	}
	for i := 1; i <= 3; i++ {
		r := updResults[i].(map[string]any)
		if r["status"] != "failed" || r["error"] != "validation_error" {
			t.Fatalf("expected validation_error for foreign-currency update %d, got %+v", i, r)
		}
	}

	// Also verify update_expenses rejects control characters in expense_id.
	ctrlRes, ctrlBody := h.callTool(t, rwTok, "update_expenses", map[string]any{
		"group_id": groupID,
		"updates":  []map[string]any{{"expense_id": "bad\x00id", "payee": "Nope"}},
	})
	if !ctrlRes.IsError || ctrlBody["error"] != "validation_error" {
		t.Fatalf("update_expenses control char expense_id expected validation_error, got isError=%v body=%+v", ctrlRes.IsError, ctrlBody)
	}

	// 4. Direct Go-level validation checks for len == 0 and len > maxMCPBatchSize on batch handlers.
	srv := &server{deps: Deps{DB: sqlDB, Queries: queries}}
	tooManyAdd := make([]mcpAddExpenseItemInput, maxMCPBatchSize+1)
	tooManyUpd := make([]mcpUpdateExpenseItemInput, maxMCPBatchSize+1)
	assertHandlerValidationErr := func(label string, res *mcp.CallToolResult, err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("%s returned unexpected Go error: %v", label, err)
		}
		if res == nil || !res.IsError || len(res.Content) == 0 {
			t.Fatalf("%s expected IsError CallToolResult, got %+v", label, res)
		}
		tc, ok := res.Content[0].(*mcp.TextContent)
		if !ok {
			t.Fatalf("%s expected TextContent, got %T", label, res.Content[0])
		}
		var parsed map[string]any
		if uErr := json.Unmarshal([]byte(tc.Text), &parsed); uErr != nil || parsed["error"] != "validation_error" {
			t.Fatalf("%s expected validation_error JSON, got %q (err=%v)", label, tc.Text, uErr)
		}
	}
	res1, _, err1 := srv.mcpAddExpenses(ctx, nil, mcpAddExpensesInput{GroupID: groupID, Expenses: nil})
	assertHandlerValidationErr("mcpAddExpenses(empty)", res1, err1)
	res2, _, err2 := srv.mcpAddExpenses(ctx, nil, mcpAddExpensesInput{GroupID: groupID, Expenses: tooManyAdd})
	assertHandlerValidationErr("mcpAddExpenses(>25)", res2, err2)
	res3, _, err3 := srv.mcpUpdateExpenses(ctx, nil, mcpUpdateExpensesInput{GroupID: groupID, Updates: nil})
	assertHandlerValidationErr("mcpUpdateExpenses(empty)", res3, err3)
	res4, _, err4 := srv.mcpUpdateExpenses(ctx, nil, mcpUpdateExpensesInput{GroupID: groupID, Updates: tooManyUpd})
	assertHandlerValidationErr("mcpUpdateExpenses(>25)", res4, err4)
}

func TestMCPExpenseMetadataReadWriteSearchAndSuggestions(t *testing.T) {
	ctx := context.Background()
	h := newMCPTestHarness(t, []string{"alex@example.com", "sam@example.com"}, nil, 40)
	rwTok := h.alexToken
	groupID := mustCreateGroup(t, h, h.alex.ID, "Household", "USD", []string{h.sam.ID})

	oldDate := time.Now().UTC().AddDate(0, 0, -60).Format("2006-01-02")
	settleDate := time.Now().UTC().AddDate(0, 0, -5).Format("2006-01-02")
	recentDate := time.Now().UTC().AddDate(0, 0, -2).Format("2006-01-02")

	// Seed an out-of-window settled expense with secret metadata.
	oldExpID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Old Secret Vendor",
		"description":     "Settled long ago",
		"category":        "Shopping",
		"metadata":        map[string]string{"secret_old_key": "secret-val-999", "order_id": "OLD-ORDER-999"},
		"expense_date":    oldDate,
		"amount_minor":    6000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
	})
	mustSettle(t, h, h.alex.ID, groupID, h.sam.ID, h.alex.ID, 3000, settleDate)

	// 1. add_expenses validates metadata limits and control characters cleanly.
	tooManyMeta := make(map[string]string, maxMetadataEntries+1)
	for i := range maxMetadataEntries + 1 {
		tooManyMeta[fmt.Sprintf("k%02d", i)] = "v"
	}
	// Verify MCP JSON schema rejects >30 properties.
	schemaRec := h.postMCP(t, rwTok, "2025-11-25", map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "add_expenses",
			"arguments": map[string]any{
				"group_id": groupID,
				"expenses": []map[string]any{{
					"payee":    "Invalid Meta Store",
					"amount":   "10.00",
					"date":     recentDate,
					"paid_by":  "Alex",
					"metadata": tooManyMeta,
				}},
			},
		},
	}, nil)
	if !strings.Contains(schemaRec.Body.String(), "maxProperties") {
		t.Fatalf("expected MCP schema maxProperties rejection for 31 metadata keys, got: %s", schemaRec.Body.String())
	}
	// Verify Go-level validateMetadata rejects >30 entries even if schema validation is bypassed.
	directSrv := &server{deps: Deps{DB: h.srvDB, Queries: h.queries}}
	directOutcome := directSrv.addMCPExpenseItem(ctx, mcpGroupCtx{}, mcpAddExpenseItemInput{
		Payee:    "Invalid Meta Store",
		Amount:   json.RawMessage(`"10.00"`),
		Date:     recentDate,
		PaidBy:   "Alex",
		Metadata: tooManyMeta,
	}, false, time.Now().UTC())
	if directOutcome.status != "failed" || directOutcome.errCode != "validation_error" {
		t.Fatalf("expected Go-level validation_error for 31 metadata entries, got %+v", directOutcome)
	}

	badCases := []struct {
		name string
		meta map[string]string
	}{
		{"oversized_key", map[string]string{strings.Repeat("k", maxMetadataKeyLength+1): "v"}},
		{"oversized_value", map[string]string{"k": strings.Repeat("v", maxMetadataValueLength+1)}},
		{"control_char_key", map[string]string{"bad\x00key": "v"}},
		{"control_char_value", map[string]string{"k": "bad\nval"}},
		{"empty_key", map[string]string{"   ": "v"}},
	}
	for _, tc := range badCases {
		res, body := h.callTool(t, rwTok, "add_expenses", map[string]any{
			"group_id": groupID,
			"expenses": []map[string]any{{
				"payee":    "Invalid Meta Store",
				"amount":   "10.00",
				"date":     recentDate,
				"paid_by":  "Alex",
				"metadata": tc.meta,
			}},
		})
		if !res.IsError || body["status"] != "failed" {
			t.Fatalf("%s: expected isError=true status=failed, got isError=%v body=%+v", tc.name, res.IsError, body)
		}
		r0 := body["results"].([]any)[0].(map[string]any)
		if r0["status"] != "failed" || r0["error"] != "validation_error" {
			t.Fatalf("%s: expected validation_error, got %+v", tc.name, r0)
		}
	}

	// 2. add_expenses sets metadata and returns it in the write response.
	addRes, addBody := h.callTool(t, rwTok, "add_expenses", map[string]any{
		"group_id": groupID,
		"expenses": []map[string]any{{
			"payee":   "Amazon",
			"amount":  "42.50",
			"date":    recentDate,
			"paid_by": "Alex",
			"metadata": map[string]string{
				"imported_at": "2026-12-20T00:00:00Z",
				"source":      "chase-csv",
				" order_id ":  "114-1234567-8901234",
			},
		}},
	})
	if addRes.IsError {
		t.Fatalf("add_expenses failed: %+v", addBody)
	}
	r0 := addBody["results"].([]any)[0].(map[string]any)
	if r0["status"] != "created" {
		t.Fatalf("expected created, got %+v", r0)
	}
	expID := r0["expense_id"].(string)
	createdMeta := r0["expense"].(map[string]any)["metadata"].(map[string]any)
	if createdMeta["imported_at"] != "2026-12-20T00:00:00Z" ||
		createdMeta["source"] != "chase-csv" ||
		createdMeta["order_id"] != "114-1234567-8901234" ||
		len(createdMeta) != 3 {
		t.Fatalf("unexpected created metadata: %+v", createdMeta)
	}

	// 3. Duplicate guard on add_expenses includes metadata on visible in-window match,
	//    and redacts out-of-window match without leaking secret metadata.
	dupRes, dupBody := h.callTool(t, rwTok, "add_expenses", map[string]any{
		"group_id": groupID,
		"expenses": []map[string]any{
			{
				"payee":   "Amazon",
				"amount":  "42.50",
				"date":    recentDate,
				"paid_by": "Alex",
			},
			{
				"payee":   "Old Secret Vendor",
				"amount":  "60.00",
				"date":    oldDate,
				"paid_by": "Alex",
			},
		},
	})
	if !dupRes.IsError || dupBody["status"] != "possible_duplicate" {
		t.Fatalf("add_expenses dup check failed: %+v", dupBody)
	}
	dupResults := dupBody["results"].([]any)
	inWinDup := dupResults[0].(map[string]any)
	if inWinDup["status"] != "possible_duplicate" {
		t.Fatalf("expected possible_duplicate for in-window item, got %+v", inWinDup)
	}
	inWinMatch := inWinDup["matches"].([]any)[0].(map[string]any)
	inWinMatchMeta := inWinMatch["metadata"].(map[string]any)
	if inWinMatchMeta["order_id"] != "114-1234567-8901234" {
		t.Fatalf("expected order_id on in-window duplicate guard match, got %+v", inWinMatchMeta)
	}
	outWinDup := dupResults[1].(map[string]any)
	if outWinDup["status"] != "possible_duplicate" {
		t.Fatalf("expected possible_duplicate for out-of-window item, got %+v", outWinDup)
	}
	outWinMatchText := dupRes.Content[0].Text
	if strings.Contains(outWinMatchText, "secret_old_key") || strings.Contains(outWinMatchText, "OLD-ORDER-999") {
		t.Fatalf("add_expenses duplicate guard leaked out-of-window metadata: %s", outWinMatchText)
	}
	outWinMatch := outWinDup["matches"].([]any)[0].(map[string]any)
	if outWinMatch["outside_mcp_window"] != true || len(outWinMatch) != 1 {
		t.Fatalf("expected redacted out-of-window match, got %+v", outWinMatch)
	}

	// 4. check_duplicate_expenses returns metadata on visible match and redacts out-of-window match.
	chkRes, chkBody := h.callTool(t, rwTok, "check_duplicate_expenses", map[string]any{
		"group_id": groupID,
		"candidates": []map[string]any{
			{"payee": "Amazon", "amount": "42.50", "date": recentDate},
			{"payee": "Old Secret Vendor", "amount": "60.00", "date": oldDate},
		},
	})
	if chkRes.IsError {
		t.Fatalf("check_duplicate_expenses failed: %+v", chkBody)
	}
	if strings.Contains(chkRes.Content[0].Text, "secret_old_key") || strings.Contains(chkRes.Content[0].Text, "OLD-ORDER-999") {
		t.Fatalf("check_duplicate_expenses leaked out-of-window metadata: %s", chkRes.Content[0].Text)
	}
	chkMatches := chkBody["results"].([]any)[0].(map[string]any)["matches"].([]any)
	if chkMatches[0].(map[string]any)["metadata"].(map[string]any)["order_id"] != "114-1234567-8901234" {
		t.Fatalf("expected metadata on check_duplicate_expenses match, got %+v", chkMatches[0])
	}
	chkOutMatches := chkBody["results"].([]any)[1].(map[string]any)["matches"].([]any)
	if chkOutMatches[0].(map[string]any)["outside_mcp_window"] != true || len(chkOutMatches[0].(map[string]any)) != 1 {
		t.Fatalf("expected redacted out-of-window candidate match, got %+v", chkOutMatches[0])
	}

	// 5. update_expenses merges metadata_set (preserving imported_at) and deletes only metadata_remove keys.
	updRes, updBody := h.callTool(t, rwTok, "update_expenses", map[string]any{
		"group_id": groupID,
		"updates": []map[string]any{{
			"expense_id":      expID,
			"metadata_set":    map[string]string{"tracking_no": "1Z999AA1", "order_id": "114-UPDATED"},
			"metadata_remove": []string{"source"},
		}},
	})
	if updRes.IsError {
		t.Fatalf("update_expenses failed: %+v", updBody)
	}
	updItem := updBody["results"].([]any)[0].(map[string]any)
	if updItem["status"] != "updated" {
		t.Fatalf("expected updated, got %+v", updItem)
	}
	updMeta := updItem["expense"].(map[string]any)["metadata"].(map[string]any)
	if updMeta["imported_at"] != "2026-12-20T00:00:00Z" ||
		updMeta["order_id"] != "114-UPDATED" ||
		updMeta["tracking_no"] != "1Z999AA1" ||
		len(updMeta) != 3 {
		t.Fatalf("unexpected merged metadata: %+v", updMeta)
	}
	if _, stillThere := updMeta["source"]; stillThere {
		t.Fatalf("expected source key to be removed, got %+v", updMeta)
	}

	// Verify activity_logs audit diff recorded before/after metadata.
	logs, err := h.queries.ListGroupActivityLogsByCreatedDescIDDesc(ctx, groupID)
	if err != nil {
		t.Fatalf("list activity logs: %v", err)
	}
	var editLogCount int
	var latestEdit sqlc.ActivityLog
	for _, l := range logs {
		if l.EntityType == "expense" && l.EntityID == expID && l.Action == "edited" {
			if editLogCount == 0 {
				latestEdit = l
			}
			editLogCount++
		}
	}
	if editLogCount != 1 {
		t.Fatalf("expected 1 edited activity log, got %d", editLogCount)
	}
	var beforeState, afterState expenseAuditState
	if err := json.Unmarshal([]byte(latestEdit.BeforeJson.String), &beforeState); err != nil {
		t.Fatalf("unmarshal before_json: %v", err)
	}
	if err := json.Unmarshal([]byte(latestEdit.AfterJson.String), &afterState); err != nil {
		t.Fatalf("unmarshal after_json: %v", err)
	}
	if beforeState.Metadata["source"] != "chase-csv" || afterState.Metadata["source"] != "" {
		t.Fatalf("unexpected audit diff metadata: before=%+v after=%+v", beforeState.Metadata, afterState.Metadata)
	}
	if afterState.Metadata["tracking_no"] != "1Z999AA1" || afterState.Metadata["imported_at"] != "2026-12-20T00:00:00Z" {
		t.Fatalf("expected tracking_no and imported_at in after_json, got %+v", afterState.Metadata)
	}

	// 6. No-op metadata update does NOT emit a bogus activity log entry.
	noopRes, noopBody := h.callTool(t, rwTok, "update_expenses", map[string]any{
		"group_id": groupID,
		"updates": []map[string]any{{
			"expense_id":      expID,
			"metadata_set":    map[string]string{"tracking_no": "1Z999AA1"},
			"metadata_remove": []string{"nonexistent_key"},
		}},
	})
	if noopRes.IsError {
		t.Fatalf("noop update_expenses failed: %+v", noopBody)
	}
	logsAfterNoop, err := h.queries.ListGroupActivityLogsByCreatedDescIDDesc(ctx, groupID)
	if err != nil {
		t.Fatalf("list activity logs after noop: %v", err)
	}
	var editLogCountAfterNoop int
	for _, l := range logsAfterNoop {
		if l.EntityType == "expense" && l.EntityID == expID && l.Action == "edited" {
			editLogCountAfterNoop++
		}
	}
	if editLogCountAfterNoop != 1 {
		t.Fatalf("expected no-op metadata update not to add activity log, got %d edits", editLogCountAfterNoop)
	}

	// 7. Validation errors on update_expenses: overlap (after trim), control chars, oversized key/value.
	for _, tc := range []struct {
		name   string
		set    map[string]string
		remove []string
	}{
		{"overlap_exact", map[string]string{"order_id": "x"}, []string{"order_id"}},
		{"overlap_trimmed", map[string]string{" order_id ": "x"}, []string{"order_id"}},
		{"control_char_remove", nil, []string{"bad\x00key"}},
		{"control_char_set_val", map[string]string{"k": "bad\x1fval"}, nil},
		{"oversized_remove_key", nil, []string{strings.Repeat("x", maxMetadataKeyLength+1)}},
	} {
		updArgs := map[string]any{"expense_id": expID}
		if tc.set != nil {
			updArgs["metadata_set"] = tc.set
		}
		if tc.remove != nil {
			updArgs["metadata_remove"] = tc.remove
		}
		res, body := h.callTool(t, rwTok, "update_expenses", map[string]any{
			"group_id": groupID,
			"updates":  []map[string]any{updArgs},
		})
		if !res.IsError || body["status"] != "failed" {
			t.Fatalf("%s: expected per-item failure, got isError=true body=%+v", tc.name, body)
		}
		ur := body["results"].([]any)[0].(map[string]any)
		if ur["status"] != "failed" || ur["error"] != "validation_error" {
			t.Fatalf("%s: expected validation_error, got %+v", tc.name, ur)
		}
	}

	// 8. Out-of-window expense update is rejected with outside_mcp_window without leaking metadata.
	owRes, owBody := h.callTool(t, rwTok, "update_expenses", map[string]any{
		"group_id": groupID,
		"updates": []map[string]any{{
			"expense_id":   oldExpID,
			"metadata_set": map[string]string{"hijacked": "true"},
		}},
	})
	if !owRes.IsError || owBody["status"] != "outside_mcp_window" {
		t.Fatalf("out-of-window update_expenses expected isError=true status=outside_mcp_window, got isError=%v body=%+v", owRes.IsError, owBody)
	}
	if strings.Contains(owRes.Content[0].Text, "secret_old_key") || strings.Contains(owRes.Content[0].Text, "OLD-ORDER-999") {
		t.Fatalf("out-of-window update_expenses leaked metadata: %s", owRes.Content[0].Text)
	}
	owItem := owBody["results"].([]any)[0].(map[string]any)
	if owItem["status"] != "outside_mcp_window" {
		t.Fatalf("expected outside_mcp_window, got %+v", owItem)
	}
	oldRow, err := h.queries.GetExpenseInGroup(ctx, sqlc.GetExpenseInGroupParams{ID: oldExpID, GroupID: groupID})
	if err != nil {
		t.Fatalf("get old expense: %v", err)
	}
	if _, mutated := parseMetadataJSON(oldRow.MetadataJson)["hijacked"]; mutated {
		t.Fatalf("out-of-window expense metadata was mutated: %s", oldRow.MetadataJson)
	}

	// 9. Boundary test at 30 metadata entries: adding 31st fails cleanly; removing 1 + adding 1 succeeds atomically.
	fullMeta := make(map[string]string, maxMetadataEntries)
	for i := range maxMetadataEntries {
		fullMeta[fmt.Sprintf("k%02d", i)] = fmt.Sprintf("v%02d", i)
	}
	fullExpID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Full Meta Store",
		"category":        "Shopping",
		"metadata":        fullMeta,
		"expense_date":    recentDate,
		"amount_minor":    2000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
	})
	exceedRes, exceedBody := h.callTool(t, rwTok, "update_expenses", map[string]any{
		"group_id": groupID,
		"updates": []map[string]any{{
			"expense_id":   fullExpID,
			"metadata_set": map[string]string{"k30": "overflow"},
		}},
	})
	if !exceedRes.IsError || exceedBody["status"] != "failed" {
		t.Fatalf("exceed update_expenses expected isError=true status=failed, got isError=%v body=%+v", exceedRes.IsError, exceedBody)
	}
	exItem := exceedBody["results"].([]any)[0].(map[string]any)
	if exItem["status"] != "failed" || exItem["error"] != "validation_error" {
		t.Fatalf("expected validation_error when exceeding 30 metadata entries, got %+v", exItem)
	}
	swapRes, swapBody := h.callTool(t, rwTok, "update_expenses", map[string]any{
		"group_id": groupID,
		"updates": []map[string]any{{
			"expense_id":      fullExpID,
			"metadata_remove": []string{"k00"},
			"metadata_set":    map[string]string{"k30": "fits"},
		}},
	})
	if swapRes.IsError {
		t.Fatalf("swap update_expenses failed: %+v", swapBody)
	}
	swItem := swapBody["results"].([]any)[0].(map[string]any)
	if swItem["status"] != "updated" {
		t.Fatalf("expected updated when removing 1 and adding 1 at 30 entries, got %+v", swItem)
	}
	swMeta := swItem["expense"].(map[string]any)["metadata"].(map[string]any)
	if len(swMeta) != maxMetadataEntries || swMeta["k30"] != "fits" {
		t.Fatalf("unexpected swapped metadata (len=%d): k30=%v", len(swMeta), swMeta["k30"])
	}
	if _, exists := swMeta["k00"]; exists {
		t.Fatalf("expected k00 to be removed during swap")
	}

	// 10. get_expense_detail returns metadata.
	detRes, detBody := h.callTool(t, rwTok, "get_expense_detail", map[string]any{
		"group_id":   groupID,
		"expense_id": expID,
	})
	if detRes.IsError {
		t.Fatalf("get_expense_detail failed: %+v", detBody)
	}
	detMeta := detBody["metadata"].(map[string]any)
	if detMeta["order_id"] != "114-UPDATED" || detMeta["imported_at"] != "2026-12-20T00:00:00Z" || detMeta["tracking_no"] != "1Z999AA1" {
		t.Fatalf("unexpected get_expense_detail metadata: %+v", detMeta)
	}

	// 11. search_expenses returns metadata and matches query against metadata values/keys ONLY in-window.
	srchRes, srchBody := h.callTool(t, rwTok, "search_expenses", map[string]any{
		"group_id": groupID,
		"query":    "114-UPDATED",
	})
	if srchRes.IsError {
		t.Fatalf("search_expenses failed: %+v", srchBody)
	}
	srchItems := srchBody["items"].([]any)
	if len(srchItems) != 1 || srchItems[0].(map[string]any)["id"] != expID {
		t.Fatalf("expected 1 match for metadata value query, got %+v", srchItems)
	}
	if srchItems[0].(map[string]any)["metadata"].(map[string]any)["tracking_no"] != "1Z999AA1" {
		t.Fatalf("expected metadata on search_expenses item, got %+v", srchItems[0])
	}
	srchKeyRes, srchKeyBody := h.callTool(t, rwTok, "search_expenses", map[string]any{
		"group_id": groupID,
		"query":    "tracking_no",
	})
	if srchKeyRes.IsError || len(srchKeyBody["items"].([]any)) != 1 {
		t.Fatalf("expected 1 match for metadata key query, got isError=%v body=%+v", srchKeyRes.IsError, srchKeyBody)
	}
	srchOldRes, srchOldBody := h.callTool(t, rwTok, "search_expenses", map[string]any{
		"group_id": groupID,
		"query":    "OLD-ORDER-999",
	})
	if srchOldRes.IsError || len(srchOldBody["items"].([]any)) != 0 {
		t.Fatalf("expected 0 matches for out-of-window metadata query, got isError=%v body=%+v", srchOldRes.IsError, srchOldBody)
	}

	// 12. delete_expenses and restore_expenses preserve and return metadata.
	delRes, delBody := h.callTool(t, rwTok, "delete_expenses", map[string]any{
		"group_id":    groupID,
		"expense_ids": []string{expID},
	})
	if delRes.IsError {
		t.Fatalf("delete_expenses failed: %+v", delBody)
	}
	delMeta := delBody["results"].([]any)[0].(map[string]any)["expense"].(map[string]any)["metadata"].(map[string]any)
	if delMeta["order_id"] != "114-UPDATED" {
		t.Fatalf("expected metadata on delete_expenses response, got %+v", delMeta)
	}
	rstRes, rstBody := h.callTool(t, rwTok, "restore_expenses", map[string]any{
		"group_id":    groupID,
		"expense_ids": []string{expID},
	})
	if rstRes.IsError {
		t.Fatalf("restore_expenses failed: %+v", rstBody)
	}
	rstMeta := rstBody["results"].([]any)[0].(map[string]any)["expense"].(map[string]any)["metadata"].(map[string]any)
	if rstMeta["order_id"] != "114-UPDATED" {
		t.Fatalf("expected metadata on restore_expenses response, got %+v", rstMeta)
	}

	// 13. list_suggestions returns metadata_keys strictly scoped to in-window expenses.
	sugRes, sugBody := h.callTool(t, rwTok, "list_suggestions", map[string]any{
		"group_id": groupID,
	})
	if sugRes.IsError {
		t.Fatalf("list_suggestions failed: %+v", sugBody)
	}
	if strings.Contains(sugRes.Content[0].Text, "secret_old_key") {
		t.Fatalf("list_suggestions leaked out-of-window metadata key: %s", sugRes.Content[0].Text)
	}
	metaKeysAny, ok := sugBody["metadata_keys"].([]any)
	if !ok {
		t.Fatalf("expected metadata_keys array in list_suggestions, got %+v", sugBody)
	}
	metaKeySet := make(map[string]bool, len(metaKeysAny))
	for _, k := range metaKeysAny {
		metaKeySet[k.(string)] = true
	}
	if !metaKeySet["order_id"] || !metaKeySet["imported_at"] || !metaKeySet["tracking_no"] {
		t.Fatalf("expected in-window metadata keys in list_suggestions, got %+v", metaKeysAny)
	}
}

func TestMCPPersonalExpenseItemsTaxTip(t *testing.T) {
	h := newMCPTestHarness(t, []string{"alex@example.com", "sam@example.com"}, nil, 40)
	rwTok := h.alexToken
	groupID := mustCreateGroup(t, h, h.alex.ID, "Little Family", "USD", []string{h.sam.ID})
	today := time.Now().UTC().Format("2006-01-02")

	// 1. Create all 3 repro cases from #304, an expense with tax + tip, and a qty>1 line-total case.
	addRes, addBody := h.callTool(t, rwTok, "add_expenses", map[string]any{
		"group_id": groupID,
		"expenses": []map[string]any{
			{
				"payee":      "iRacing.com",
				"amount":     "40.00",
				"date":       today,
				"paid_by":    "Alex",
				"split_mode": "personal",
				"items": []map[string]any{
					{"name": "Account Recharge Gift", "amount": "10.00", "quantity": 1},
					{"name": "Account Recharge Gift", "amount": "10.00", "quantity": 1},
					{"name": "Account Recharge Gift", "amount": "10.00", "quantity": 1},
					{"name": "Account Recharge Gift", "amount": "10.00", "quantity": 1},
				},
			},
			{
				"payee":      "24 Hours of Lemons",
				"amount":     "43.05",
				"date":       today,
				"paid_by":    "Alex",
				"split_mode": "personal",
				"items": []map[string]any{
					{"name": "Spectator Ticket", "amount": "40.00", "quantity": 1},
					{"name": "Fees", "amount": "3.05", "quantity": 1},
				},
			},
			{
				"payee":      "True Performance Motorsport",
				"amount":     "2575.00",
				"date":       today,
				"paid_by":    "Alex",
				"split_mode": "personal",
				"items": []map[string]any{
					{"name": "24H Lemons Race Seat", "amount": "2500.00", "quantity": 1},
					{"name": "Processing fee (3%)", "amount": "75.00", "quantity": 1},
				},
			},
			{
				"payee":      "Track Cafe",
				"amount":     "25.00",
				"date":       today,
				"paid_by":    "Alex",
				"split_mode": "personal",
				"items": []map[string]any{
					{"name": "Sandwich", "amount": "20.00", "quantity": 1},
				},
				"tax": "2.00",
				"tip": "3.00",
			},
			{
				"payee":      "Multi-Qty Shop",
				"amount":     "20.00",
				"date":       today,
				"paid_by":    "Alex",
				"split_mode": "personal",
				"items": []map[string]any{
					{"name": "Spark Plugs", "amount": "20.00", "quantity": 2},
				},
			},
			{
				"payee":      "Should Fail Assigned",
				"amount":     "10.00",
				"date":       today,
				"paid_by":    "Alex",
				"split_mode": "personal",
				"items": []map[string]any{
					{"name": "Item", "amount": "10.00", "assigned_to": []string{"Alex"}},
				},
			},
			{
				"payee":      "Should Fail Blank Assigned",
				"amount":     "10.00",
				"date":       today,
				"paid_by":    "Alex",
				"split_mode": "personal",
				"items": []map[string]any{
					{"name": "Item", "amount": "10.00", "assigned_to": []string{""}},
				},
			},
			{
				"payee":      "Should Fail Mismatch",
				"amount":     "15.00",
				"date":       today,
				"paid_by":    "Alex",
				"split_mode": "personal",
				"items": []map[string]any{
					{"name": "Item", "amount": "10.00"},
				},
				"tax": "1.00",
			},
			{
				"payee":      "Should Fail Foreign",
				"currency":   "JPY",
				"amount":     "1000",
				"date":       today,
				"paid_by":    "Alex",
				"split_mode": "personal",
				"items": []map[string]any{
					{"name": "Item", "amount": "1000"},
				},
			},
		},
	})
	if addRes.IsError {
		t.Fatalf("add_expenses failed: %+v", addBody)
	}
	summary := addBody["summary"].(map[string]any)
	if int(summary["created"].(float64)) != 5 || int(summary["failed"].(float64)) != 4 {
		t.Fatalf("unexpected summary: %+v results=%+v", summary, addBody["results"])
	}
	results := addBody["results"].([]any)
	type wantItem struct {
		name  string
		minor int64
		qty   int
	}
	wantCreated := []struct {
		amountMinor int64
		taxMinor    int64
		tipMinor    int64
		items       []wantItem
	}{
		{4000, 0, 0, []wantItem{
			{"Account Recharge Gift", 1000, 1},
			{"Account Recharge Gift", 1000, 1},
			{"Account Recharge Gift", 1000, 1},
			{"Account Recharge Gift", 1000, 1},
		}},
		{4305, 0, 0, []wantItem{
			{"Spectator Ticket", 4000, 1},
			{"Fees", 305, 1},
		}},
		{257500, 0, 0, []wantItem{
			{"24H Lemons Race Seat", 250000, 1},
			{"Processing fee (3%)", 7500, 1},
		}},
		{2500, 200, 300, []wantItem{
			{"Sandwich", 2000, 1},
		}},
		{2000, 0, 0, []wantItem{
			{"Spark Plugs", 2000, 2},
		}},
	}
	for i, want := range wantCreated {
		r := results[i].(map[string]any)
		exp := r["expense"].(map[string]any)
		if exp["split_mode"] != "personal" {
			t.Fatalf("result[%d] split_mode = %v, want personal", i, exp["split_mode"])
		}
		if int64(exp["user_net_minor"].(float64)) != 0 {
			t.Fatalf("result[%d] user_net_minor = %v, want 0", i, exp["user_net_minor"])
		}
		if int64(exp["tax_minor"].(float64)) != want.taxMinor || int64(exp["tip_minor"].(float64)) != want.tipMinor {
			t.Fatalf("result[%d] tax/tip = %v/%v, want %d/%d", i, exp["tax_minor"], exp["tip_minor"], want.taxMinor, want.tipMinor)
		}
		splits := exp["splits"].([]any)
		if len(splits) != 1 {
			t.Fatalf("result[%d] splits len = %d, want 1 (%+v)", i, len(splits), splits)
		}
		sp := splits[0].(map[string]any)
		if sp["user_id"] != h.alex.ID || int64(sp["owed_minor"].(float64)) != want.amountMinor {
			t.Fatalf("result[%d] split = %+v, want user=%s owed=%d", i, sp, h.alex.ID, want.amountMinor)
		}
		gotItems := exp["items"].([]any)
		if len(gotItems) != len(want.items) {
			t.Fatalf("result[%d] items len = %d, want %d", i, len(gotItems), len(want.items))
		}
		for j, wi := range want.items {
			gi := gotItems[j].(map[string]any)
			if gi["name"] != wi.name || int64(gi["amount_minor"].(float64)) != wi.minor || int(gi["quantity"].(float64)) != wi.qty {
				t.Fatalf("result[%d].items[%d] = %+v, want %+v", i, j, gi, wi)
			}
			if assigned, ok := gi["assigned_to"].([]any); ok && len(assigned) != 0 {
				t.Fatalf("result[%d].items[%d].assigned_to = %+v, want empty", i, j, assigned)
			}
		}
	}
	if msg := results[5].(map[string]any)["message"].(string); !strings.Contains(msg, "assigned_to is not allowed for personal expenses") {
		t.Fatalf("expected assigned_to rejection message, got %q", msg)
	}
	if msg := results[6].(map[string]any)["message"].(string); !strings.Contains(msg, "assigned_to is not allowed for personal expenses") {
		t.Fatalf("expected blank assigned_to rejection message, got %q", msg)
	}
	if msg := results[7].(map[string]any)["message"].(string); !strings.Contains(msg, "must match") {
		t.Fatalf("expected total mismatch message, got %q", msg)
	}
	if msg := results[8].(map[string]any)["message"].(string); !strings.Contains(msg, "foreign-currency") {
		t.Fatalf("expected foreign-currency rejection message, got %q", msg)
	}

	// 2. Create an itemless personal expense, then attach items/tax/tip via update_expenses.
	plainExpID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Solo Hardware",
		"expense_date":    today,
		"amount_minor":    4305,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "personal",
	})
	updRes, updBody := h.callTool(t, rwTok, "update_expenses", map[string]any{
		"group_id": groupID,
		"updates": []map[string]any{
			{
				"expense_id": plainExpID,
				"items": []map[string]any{
					{"name": "Wrench", "amount": "40.00", "quantity": 1},
				},
				"tax": "3.05",
			},
		},
	})
	if updRes.IsError {
		t.Fatalf("update_expenses attach items failed: %+v", updBody)
	}
	updItem := updBody["results"].([]any)[0].(map[string]any)
	if updItem["status"] != "updated" {
		t.Fatalf("expected updated status, got %+v", updItem)
	}
	updExp := updItem["expense"].(map[string]any)
	if len(updExp["items"].([]any)) != 1 || int64(updExp["tax_minor"].(float64)) != 305 || int64(updExp["user_net_minor"].(float64)) != 0 {
		t.Fatalf("unexpected updated personal expense: %+v", updExp)
	}

	// Reject assigned_to on update_expenses when split_mode is omitted or assigned_to is blank.
	for _, tc := range []struct {
		name     string
		assigned []string
	}{
		{"omitted split_mode", []string{"Sam"}},
		{"blank assigned_to", []string{""}},
	} {
		t.Run("update reject "+tc.name, func(t *testing.T) {
			res, body := h.callTool(t, rwTok, "update_expenses", map[string]any{
				"group_id": groupID,
				"updates": []map[string]any{{
					"expense_id": plainExpID,
					"items": []map[string]any{
						{"name": "Wrench", "amount": "40.00", "assigned_to": tc.assigned},
					},
				}},
			})
			if !res.IsError || body["status"] != "failed" {
				t.Fatalf("update_expenses expected isError=true status=failed, got isError=%v body=%+v", res.IsError, body)
			}
			item := body["results"].([]any)[0].(map[string]any)
			msg, _ := item["message"].(string)
			if item["status"] != "failed" || !strings.Contains(msg, "assigned_to is not allowed for personal expenses") {
				t.Fatalf("expected assigned_to failure for %s, got %+v", tc.name, item)
			}
		})
	}

	// Verify MCP schema rejects empty/whitespace split_mode, AND Go-level guard still rejects assigned_to if schema is bypassed.
	directSrv := &server{deps: Deps{DB: h.srvDB, Queries: h.queries}}
	directCtx := auth.WithUser(context.Background(), &h.alex)
	for _, tc := range []struct {
		name      string
		splitMode string
	}{
		{"empty split_mode", ""},
		{"whitespace split_mode", "   "},
	} {
		t.Run("update reject "+tc.name, func(t *testing.T) {
			schemaRec := h.postMCP(t, rwTok, "2025-11-25", map[string]any{
				"jsonrpc": "2.0",
				"id":      1,
				"method":  "tools/call",
				"params": map[string]any{
					"name": "update_expenses",
					"arguments": map[string]any{
						"group_id": groupID,
						"updates": []map[string]any{{
							"expense_id": plainExpID,
							"split_mode": tc.splitMode,
							"items": []map[string]any{
								{"name": "Wrench", "amount": "40.00", "assigned_to": []string{"Sam"}},
							},
						}},
					},
				},
			}, nil)
			if !strings.Contains(schemaRec.Body.String(), "enum:") {
				t.Fatalf("expected MCP schema enum rejection for %s, got: %s", tc.name, schemaRec.Body.String())
			}
			sm := tc.splitMode
			out := directSrv.updateMCPExpenseItem(directCtx, groupID, mcpUpdateExpenseItemInput{
				ExpenseID: plainExpID,
				SplitMode: &sm,
				Items: []mcpExpenseItemEntry{
					{Name: "Wrench", Amount: json.RawMessage(`"40.00"`), AssignedTo: []string{"Sam"}},
				},
			}, time.Now().UTC())
			if out.status != "failed" || !strings.Contains(out.errMessage, "assigned_to is not allowed for personal expenses") {
				t.Fatalf("expected Go-level assigned_to failure for %s, got %+v", tc.name, out)
			}
		})
	}

	// Reject tax/tip-only update causing mismatch, then allow valid tax/tip rebalance.
	badTaxRes, badTaxBody := h.callTool(t, rwTok, "update_expenses", map[string]any{
		"group_id": groupID,
		"updates": []map[string]any{
			{
				"expense_id": plainExpID,
				"tax":        "1.00",
			},
		},
	})
	if !badTaxRes.IsError || badTaxBody["status"] != "failed" {
		t.Fatalf("update_expenses bad tax expected isError=true status=failed, got isError=%v body=%+v", badTaxRes.IsError, badTaxBody)
	}
	badTaxItem := badTaxBody["results"].([]any)[0].(map[string]any)
	if badTaxItem["status"] != "failed" || !strings.Contains(badTaxItem["message"].(string), "must match") {
		t.Fatalf("expected tax mismatch failure on update, got %+v", badTaxItem)
	}

	rebalRes, rebalBody := h.callTool(t, rwTok, "update_expenses", map[string]any{
		"group_id": groupID,
		"updates": []map[string]any{
			{
				"expense_id": plainExpID,
				"tax":        "2.05",
				"tip":        "1.00",
			},
		},
	})
	if rebalRes.IsError {
		t.Fatalf("update_expenses rebalance failed: %+v", rebalBody)
	}
	rebalItem := rebalBody["results"].([]any)[0].(map[string]any)
	if rebalItem["status"] != "updated" {
		t.Fatalf("expected updated status on rebalance, got %+v", rebalItem)
	}
	rebalExp := rebalItem["expense"].(map[string]any)
	if int64(rebalExp["tax_minor"].(float64)) != 205 || int64(rebalExp["tip_minor"].(float64)) != 100 {
		t.Fatalf("expected tax=205 tip=100 after rebalance, got %+v", rebalExp)
	}

	// Reject amount change that invalidates stored items total.
	badAmtRes, badAmtBody := h.callTool(t, rwTok, "update_expenses", map[string]any{
		"group_id": groupID,
		"updates": []map[string]any{
			{
				"expense_id": plainExpID,
				"amount":     "50.00",
			},
		},
	})
	if !badAmtRes.IsError || badAmtBody["status"] != "failed" {
		t.Fatalf("update_expenses bad amount unexpected tool error: %+v", badAmtBody)
	}
	badAmtItem := badAmtBody["results"].([]any)[0].(map[string]any)
	if badAmtItem["status"] != "failed" || !strings.Contains(badAmtItem["message"].(string), "must match") {
		t.Fatalf("expected amount mismatch failure on update, got %+v", badAmtItem)
	}

	// Reject switching itemized -> personal when items include assigned_to.
	itemizedExpID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Shared Dinner",
		"expense_date":    today,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "itemized",
		"items": []map[string]any{
			{"name": "Ramen", "amount_minor": 2000, "quantity": 1, "assigned_user_ids": []string{h.alex.ID, h.sam.ID}},
		},
	})
	swBadRes, swBadBody := h.callTool(t, rwTok, "update_expenses", map[string]any{
		"group_id": groupID,
		"updates": []map[string]any{
			{
				"expense_id": itemizedExpID,
				"split_mode": "personal",
				"items": []map[string]any{
					{"name": "Ramen", "amount": "20.00", "assigned_to": []string{"Alex"}},
				},
			},
		},
	})
	if !swBadRes.IsError || swBadBody["status"] != "failed" {
		t.Fatalf("update_expenses itemized->personal unexpected tool error: %+v", swBadBody)
	}
	swBadItem := swBadBody["results"].([]any)[0].(map[string]any)
	if swBadItem["status"] != "failed" || !strings.Contains(swBadItem["message"].(string), "assigned_to is not allowed for personal expenses") {
		t.Fatalf("expected assigned_to failure switching itemized->personal, got %+v", swBadItem)
	}

	// Clear items via items: [].
	clrRes, clrBody := h.callTool(t, rwTok, "update_expenses", map[string]any{
		"group_id": groupID,
		"updates": []map[string]any{
			{
				"expense_id": plainExpID,
				"items":      []map[string]any{},
			},
		},
	})
	if clrRes.IsError {
		t.Fatalf("update_expenses clear failed: %+v", clrBody)
	}
	clrExp := clrBody["results"].([]any)[0].(map[string]any)["expense"].(map[string]any)
	if len(clrExp["items"].([]any)) != 0 {
		t.Fatalf("expected 0 items after clear, got %+v", clrExp["items"])
	}
}

func TestMCPUpdateExpensesCollectionSemantics(t *testing.T) {
	ctx := context.Background()
	h := newMCPTestHarness(t, []string{"alex@example.com", "sam@example.com"}, nil, 40)
	rwTok := h.alexToken
	groupID := mustCreateGroup(t, h, h.alex.ID, "Semantics Group", "USD", []string{h.sam.ID})
	today := time.Now().UTC().Format("2006-01-02")
	oldDate := time.Now().UTC().AddDate(0, 0, -60).Format("2006-01-02")
	settleDate := time.Now().UTC().AddDate(0, 0, -5).Format("2006-01-02")

	// Seed an out-of-window settled expense with tags and metadata to verify visibility guard.
	oldExpID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Old Hidden Vendor",
		"expense_date":    oldDate,
		"amount_minor":    4000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
		"tags":            []string{"secret-old-tag"},
		"metadata":        map[string]string{"secret_old_key": "secret-old-val"},
	})
	mustSettle(t, h, h.alex.ID, groupID, h.sam.ID, h.alex.ID, 2000, settleDate)

	expA := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Vendor A",
		"expense_date":    today,
		"amount_minor":    1500,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
		"tags":            []string{"groceries", "weekly", "keep"},
		"metadata": map[string]string{
			"imported_at": "2026-12-20T00:00:00Z",
			"order_id":    "A-1",
			"source":      "csv",
		},
	})
	expB := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Vendor B",
		"expense_date":    today,
		"amount_minor":    2000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
		"tags":            []string{"travel", "weekly"},
	})

	// 1. Batch tags_add + tags_remove merges independently against each expense's own existing tags.
	// Also verifies normalization (#, uppercase, spaces -> "-"), dedupe, remove-then-add overlap ordering,
	// and that expA's metadata survives a tag-only update untouched.
	batchRes, batchBody := h.callTool(t, rwTok, "update_expenses", map[string]any{
		"group_id": groupID,
		"updates": []map[string]any{
			{
				"expense_id":  expA,
				"tags_remove": []string{"#WEEKLY", "keep"},
				"tags_add":    []string{"  #Keep ", "Bulk Shop", "bulk-shop"},
			},
			{
				"expense_id":  expB,
				"tags_remove": []string{"weekly"},
				"tags_add":    []string{"flight"},
			},
		},
	})
	if batchRes.IsError {
		t.Fatalf("batch tags update failed: %+v", batchBody)
	}
	results := batchBody["results"].([]any)
	expAUpdated := results[0].(map[string]any)["expense"].(map[string]any)
	expATags := toStringSlice(t, expAUpdated["tags"])
	if !slices.Equal(expATags, []string{"groceries", "keep", "bulk-shop"}) {
		t.Fatalf("expA tags = %v, want [groceries keep bulk-shop]", expATags)
	}
	expAMeta := expAUpdated["metadata"].(map[string]any)
	if len(expAMeta) != 3 || expAMeta["imported_at"] != "2026-12-20T00:00:00Z" || expAMeta["order_id"] != "A-1" || expAMeta["source"] != "csv" {
		t.Fatalf("expected expA metadata preserved on tag-only update, got %+v", expAMeta)
	}
	expBTags := toStringSlice(t, results[1].(map[string]any)["expense"].(map[string]any)["tags"])
	if !slices.Equal(expBTags, []string{"travel", "flight"}) {
		t.Fatalf("expB tags = %v, want [travel flight]", expBTags)
	}

	// 2. Mutual exclusivity & validation errors (asserting exact message substrings on every case).
	for _, tc := range []struct {
		name    string
		upd     map[string]any
		wantMsg string
	}{
		{"tags + tags_add", map[string]any{"expense_id": expA, "tags": []string{"x"}, "tags_add": []string{"y"}}, "cannot be combined"},
		{"tags + tags_remove", map[string]any{"expense_id": expA, "tags": []string{"x"}, "tags_remove": []string{"y"}}, "cannot be combined"},
		{"empty tags + empty tags_add", map[string]any{"expense_id": expA, "tags": []string{}, "tags_add": []string{}}, "cannot be combined"},
		{"empty tags + empty tags_remove", map[string]any{"expense_id": expA, "tags": []string{}, "tags_remove": []string{}}, "cannot be combined"},
		{"control char tags replace", map[string]any{"expense_id": expA, "tags": []string{"bad\x00tag"}}, "control characters"},
		{"control char tags_add", map[string]any{"expense_id": expA, "tags_add": []string{"bad\x00tag"}}, "control characters"},
		{"control char tags_remove", map[string]any{"expense_id": expA, "tags_remove": []string{"bad\ntag"}}, "control characters"},
		{"oversized tags_add", map[string]any{"expense_id": expA, "tags_add": []string{strings.Repeat("a", maxTagLength+1)}}, "exceeds maximum length"},
		{"oversized tags_remove", map[string]any{"expense_id": expA, "tags_remove": []string{strings.Repeat("b", maxTagLength+1)}}, "exceeds maximum length"},
		{"metadata + metadata_set", map[string]any{"expense_id": expA, "metadata": map[string]string{"a": "1"}, "metadata_set": map[string]string{"b": "2"}}, "cannot be combined"},
		{"metadata + metadata_remove", map[string]any{"expense_id": expA, "metadata": map[string]string{"a": "1"}, "metadata_remove": []string{"b"}}, "cannot be combined"},
		{"empty metadata + empty metadata_set", map[string]any{"expense_id": expA, "metadata": map[string]string{}, "metadata_set": map[string]string{}}, "cannot be combined"},
		{"empty metadata + empty metadata_remove", map[string]any{"expense_id": expA, "metadata": map[string]string{}, "metadata_remove": []string{}}, "cannot be combined"},
		{"metadata duplicate trimmed key", map[string]any{"expense_id": expA, "metadata": map[string]string{"a": "1", " a ": "2"}}, "duplicate metadata key"},
		{"metadata control char key", map[string]any{"expense_id": expA, "metadata": map[string]string{"bad\x00key": "v"}}, "control characters"},
		{"metadata control char value", map[string]any{"expense_id": expA, "metadata": map[string]string{"k": "bad\x00v"}}, "control characters"},
		{"metadata empty whitespace key", map[string]any{"expense_id": expA, "metadata": map[string]string{"   ": "v"}}, "must not be empty"},
		{"metadata oversized key", map[string]any{"expense_id": expA, "metadata": map[string]string{strings.Repeat("k", maxMetadataKeyLength+1): "v"}}, "exceeds maximum length"},
		{"metadata oversized value", map[string]any{"expense_id": expA, "metadata": map[string]string{"k": strings.Repeat("v", maxMetadataValueLength+1)}}, "exceeds maximum length"},
	} {
		res, body := h.callTool(t, rwTok, "update_expenses", map[string]any{
			"group_id": groupID,
			"updates":  []map[string]any{tc.upd},
		})
		if !res.IsError || body["status"] != "failed" {
			t.Fatalf("%s: expected isError=true status=failed envelope, got isError=%v body=%+v", tc.name, res.IsError, body)
		}
		item := body["results"].([]any)[0].(map[string]any)
		if item["status"] != "failed" || item["error"] != "validation_error" {
			t.Fatalf("%s: expected validation_error, got %+v", tc.name, item)
		}
		msg, _ := item["message"].(string)
		if !strings.Contains(msg, tc.wantMsg) {
			t.Fatalf("%s: message = %q, want substring %q", tc.name, msg, tc.wantMsg)
		}
	}

	// 3. Max-tags boundary: adding a 21st tag fails without mutating existing tags; removing 1 + adding 1 succeeds atomically.
	twentyTags := make([]string, maxTagsPerExpense)
	for i := range twentyTags {
		twentyTags[i] = fmt.Sprintf("t%02d", i)
	}
	fullTagExp := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Full Tags",
		"expense_date":    today,
		"amount_minor":    1000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
		"tags":            twentyTags,
	})
	overRes, overBody := h.callTool(t, rwTok, "update_expenses", map[string]any{
		"group_id": groupID,
		"updates":  []map[string]any{{"expense_id": fullTagExp, "tags_add": []string{"t20"}}},
	})
	if !overRes.IsError || overBody["status"] != "failed" {
		t.Fatalf("over-limit tags_add unexpected tool error: %+v", overBody)
	}
	overItem := overBody["results"].([]any)[0].(map[string]any)
	if overItem["status"] != "failed" || overItem["error"] != "validation_error" || !strings.Contains(overItem["message"].(string), "at most 20 tags") {
		t.Fatalf("expected validation_error with 'at most 20 tags' on 21st tag, got %+v", overItem)
	}
	rowAfterFail, err := h.queries.GetExpenseInGroup(ctx, sqlc.GetExpenseInGroupParams{ID: fullTagExp, GroupID: groupID})
	if err != nil {
		t.Fatalf("get fullTagExp after failed add: %v", err)
	}
	if got := parseTagsJSON(rowAfterFail.TagsJson); !slices.Equal(got, twentyTags) {
		t.Fatalf("existing 20 tags mutated after failed 21st add: got %v, want %v", got, twentyTags)
	}
	swapRes, swapBody := h.callTool(t, rwTok, "update_expenses", map[string]any{
		"group_id": groupID,
		"updates":  []map[string]any{{"expense_id": fullTagExp, "tags_remove": []string{"t00"}, "tags_add": []string{"t20"}}},
	})
	if swapRes.IsError {
		t.Fatalf("swap tags failed: %+v", swapBody)
	}
	swTags := toStringSlice(t, swapBody["results"].([]any)[0].(map[string]any)["expense"].(map[string]any)["tags"])
	if len(swTags) != maxTagsPerExpense || slices.Contains(swTags, "t00") || !slices.Contains(swTags, "t20") {
		t.Fatalf("unexpected swapped tags (len=%d): %v", len(swTags), swTags)
	}

	// 4. Schema checks via tools/list plus bounds and null rejections.
	listRec := h.postMCP(t, rwTok, "2025-11-25", map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "tools/list",
	}, nil)
	if listRec.Code != http.StatusOK {
		t.Fatalf("tools/list HTTP %d body=%s", listRec.Code, listRec.Body.String())
	}
	var listRPC jsonRPCResp
	if err := json.Unmarshal(listRec.Body.Bytes(), &listRPC); err != nil {
		t.Fatalf("decode tools/list rpc: %v", err)
	}
	var listRes struct {
		Tools []struct {
			Name        string `json:"name"`
			InputSchema struct {
				Properties map[string]struct {
					Items struct {
						Properties map[string]json.RawMessage `json:"properties"`
					} `json:"items"`
				} `json:"properties"`
			} `json:"inputSchema"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(listRPC.Result, &listRes); err != nil {
		t.Fatalf("decode tools/list tools: %v", err)
	}
	checkProps := func(toolName string, want []string) {
		t.Helper()
		for _, tool := range listRes.Tools {
			if tool.Name != toolName {
				continue
			}
			props := tool.InputSchema.Properties["updates"].Items.Properties
			for _, p := range want {
				if _, ok := props[p]; !ok {
					t.Fatalf("%s schema missing property %q (have: %v)", toolName, p, props)
				}
			}
			return
		}
		t.Fatalf("tool %q not found in tools/list", toolName)
	}
	checkProps("update_expenses", []string{"tags", "tags_add", "tags_remove", "metadata", "metadata_set", "metadata_remove"})
	checkProps("update_recurring_bills", []string{"tags", "tags_add", "tags_remove"})

	twentyOneTags := make([]string, maxTagsPerExpense+1)
	for i := range twentyOneTags {
		twentyOneTags[i] = fmt.Sprintf("x%02d", i)
	}
	tooManyMeta := make(map[string]string, maxMetadataEntries+1)
	tooManyMetaRemove := make([]string, maxMetadataEntries+1)
	for i := range maxMetadataEntries + 1 {
		key := fmt.Sprintf("k%02d", i)
		tooManyMeta[key] = "v"
		tooManyMetaRemove[i] = key
	}
	h.callToolExpectRejected(t, rwTok, "update_expenses", map[string]any{
		"group_id": groupID,
		"updates":  []map[string]any{{"expense_id": expA, "tags": twentyOneTags}},
	}, "maxItems")
	h.callToolExpectRejected(t, rwTok, "update_expenses", map[string]any{
		"group_id": groupID,
		"updates":  []map[string]any{{"expense_id": expA, "tags_add": twentyOneTags}},
	}, "maxItems")
	h.callToolExpectRejected(t, rwTok, "update_expenses", map[string]any{
		"group_id": groupID,
		"updates":  []map[string]any{{"expense_id": expA, "tags_remove": twentyOneTags}},
	}, "maxItems")
	h.callToolExpectRejected(t, rwTok, "update_expenses", map[string]any{
		"group_id": groupID,
		"updates":  []map[string]any{{"expense_id": expA, "metadata": tooManyMeta}},
	}, "maxProperties")
	h.callToolExpectRejected(t, rwTok, "update_expenses", map[string]any{
		"group_id": groupID,
		"updates":  []map[string]any{{"expense_id": expA, "metadata_set": tooManyMeta}},
	}, "maxProperties")
	h.callToolExpectRejected(t, rwTok, "update_expenses", map[string]any{
		"group_id": groupID,
		"updates":  []map[string]any{{"expense_id": expA, "metadata_remove": tooManyMetaRemove}},
	}, "maxItems")
	h.callToolExpectRejected(t, rwTok, "update_expenses", map[string]any{
		"group_id": groupID,
		"updates":  []map[string]any{{"expense_id": expA, "metadata": nil}},
	}, `want "object"`)
	h.callToolExpectRejected(t, rwTok, "update_expenses", map[string]any{
		"group_id": groupID,
		"updates":  []map[string]any{{"expense_id": expA, "tags": nil}},
	}, `want "array"`)

	// 5. Full-replace metadata: {} clears ALL metadata directly including imported_at, then {"fresh": "yes"} sets it.
	clrMetaRes, clrMetaBody := h.callTool(t, rwTok, "update_expenses", map[string]any{
		"group_id": groupID,
		"updates":  []map[string]any{{"expense_id": expA, "metadata": map[string]string{}}},
	})
	if clrMetaRes.IsError {
		t.Fatalf("metadata clear failed: %+v", clrMetaBody)
	}
	clrMeta := clrMetaBody["results"].([]any)[0].(map[string]any)["expense"].(map[string]any)["metadata"].(map[string]any)
	if len(clrMeta) != 0 {
		t.Fatalf("expected empty metadata (incl. imported_at cleared) after {}, got %+v", clrMeta)
	}
	repRes, repBody := h.callTool(t, rwTok, "update_expenses", map[string]any{
		"group_id": groupID,
		"updates":  []map[string]any{{"expense_id": expA, "metadata": map[string]string{"fresh": "yes"}}},
	})
	if repRes.IsError {
		t.Fatalf("full metadata replace failed: %+v", repBody)
	}
	repMeta := repBody["results"].([]any)[0].(map[string]any)["expense"].(map[string]any)["metadata"].(map[string]any)
	if len(repMeta) != 1 || repMeta["fresh"] != "yes" {
		t.Fatalf("expected metadata replaced with {fresh:yes}, got %+v", repMeta)
	}
	// Clear again so expB / expA no-op tests start cleanly.
	clrMeta2Res, clrMeta2Body := h.callTool(t, rwTok, "update_expenses", map[string]any{
		"group_id": groupID,
		"updates":  []map[string]any{{"expense_id": expA, "metadata": map[string]string{}}},
	})
	if clrMeta2Res.IsError {
		t.Fatalf("second metadata clear failed: %+v", clrMeta2Body)
	}

	// 6. No-op checks: adding existing tag, removing nonexistent tag, empty tags_add/tags_remove,
	// and metadata: {} on already-empty metadata emit zero new edited activity_logs entries.
	countEdits := func(expID string) int {
		t.Helper()
		logs, err := h.queries.ListGroupActivityLogsByCreatedDescIDDesc(ctx, groupID)
		if err != nil {
			t.Fatalf("list activity logs: %v", err)
		}
		var n int
		for _, l := range logs {
			if l.EntityType == "expense" && l.EntityID == expID && l.Action == "edited" {
				n++
			}
		}
		return n
	}
	editsBefore := countEdits(expA)
	for _, tc := range []struct {
		name string
		upd  map[string]any
	}{
		{"re-add existing tag", map[string]any{"expense_id": expA, "tags_add": []string{"#GROCERIES"}}},
		{"remove nonexistent tag", map[string]any{"expense_id": expA, "tags_remove": []string{"does-not-exist"}}},
		{"empty tags_add and tags_remove", map[string]any{"expense_id": expA, "tags_add": []string{}, "tags_remove": []string{}}},
		{"metadata {} on already-empty", map[string]any{"expense_id": expA, "metadata": map[string]string{}}},
	} {
		r, b := h.callTool(t, rwTok, "update_expenses", map[string]any{
			"group_id": groupID,
			"updates":  []map[string]any{tc.upd},
		})
		if r.IsError {
			t.Fatalf("no-op %s failed: %+v", tc.name, b)
		}
		if item := b["results"].([]any)[0].(map[string]any); item["status"] != "updated" {
			t.Fatalf("no-op %s expected updated status, got %+v", tc.name, item)
		}
	}
	if editsAfter := countEdits(expA); editsAfter != editsBefore {
		t.Fatalf("expected no-op tag/metadata updates not to emit activity logs: before=%d after=%d", editsBefore, editsAfter)
	}

	// 7. Out-of-window settled expense rejected for tags_add/tags_remove and full-replace metadata without leaking or mutating.
	for _, tc := range []struct {
		name string
		upd  map[string]any
	}{
		{"ow tags_add/remove", map[string]any{"expense_id": oldExpID, "tags_add": []string{"hijack"}, "tags_remove": []string{"secret-old-tag"}}},
		{"ow metadata replace", map[string]any{"expense_id": oldExpID, "metadata": map[string]string{"hijack": "1"}}},
	} {
		owRes, owBody := h.callTool(t, rwTok, "update_expenses", map[string]any{
			"group_id": groupID,
			"updates":  []map[string]any{tc.upd},
		})
		if !owRes.IsError || owBody["status"] != "outside_mcp_window" {
			t.Fatalf("%s unexpected tool error: %+v", tc.name, owBody)
		}
		if strings.Contains(owRes.Content[0].Text, "secret-old-tag") || strings.Contains(owRes.Content[0].Text, "secret_old_key") || strings.Contains(owRes.Content[0].Text, "secret-old-val") {
			t.Fatalf("%s leaked out-of-window fields: %s", tc.name, owRes.Content[0].Text)
		}
		owItem := owBody["results"].([]any)[0].(map[string]any)
		if owItem["status"] != "outside_mcp_window" || owItem["error"] != "outside_mcp_window" {
			t.Fatalf("%s expected outside_mcp_window, got %+v", tc.name, owItem)
		}
	}
	oldRow, err := h.queries.GetExpenseInGroup(ctx, sqlc.GetExpenseInGroupParams{ID: oldExpID, GroupID: groupID})
	if err != nil {
		t.Fatalf("get old expense: %v", err)
	}
	if got := parseTagsJSON(oldRow.TagsJson); !slices.Equal(got, []string{"secret-old-tag"}) {
		t.Fatalf("out-of-window tags mutated: %v", got)
	}
	if got := parseMetadataJSON(oldRow.MetadataJson); got["secret_old_key"] != "secret-old-val" || len(got) != 1 {
		t.Fatalf("out-of-window metadata mutated: %+v", got)
	}

	// 8. Backward compatibility: tags: [] clears all tags.
	clrTagsRes, clrTagsBody := h.callTool(t, rwTok, "update_expenses", map[string]any{
		"group_id": groupID,
		"updates":  []map[string]any{{"expense_id": expA, "tags": []string{}}},
	})
	if clrTagsRes.IsError {
		t.Fatalf("tags clear failed: %+v", clrTagsBody)
	}
	clrTags := toStringSlice(t, clrTagsBody["results"].([]any)[0].(map[string]any)["expense"].(map[string]any)["tags"])
	if len(clrTags) != 0 {
		t.Fatalf("expected 0 tags after tags:[], got %v", clrTags)
	}

	// 9. Verify concise server instructions.
	if !strings.Contains(mcpServerInstructions, "field replaces") {
		t.Fatalf("expected concise collection convention in mcpServerInstructions, got %q", mcpServerInstructions)
	}
	if len(mcpServerInstructions) > 1000 {
		t.Fatalf("mcpServerInstructions bloated to %d chars: %q", len(mcpServerInstructions), mcpServerInstructions)
	}
}

func TestMCPBatchJSONResult(t *testing.T) {
	cases := []struct {
		name       string
		counts     mcpBatchCounts
		wantErr    bool
		wantStatus string
		wantSubstr string
	}{
		{
			name:       "all created",
			counts:     mcpBatchCounts{successLabel: "created", succeeded: 2, total: 2},
			wantErr:    false,
			wantStatus: "created",
			wantSubstr: "Done: 2 of 2 created.",
		},
		{
			name:       "all possible duplicate",
			counts:     mcpBatchCounts{successLabel: "created", possibleDuplicate: 2, total: 2},
			wantErr:    true,
			wantStatus: "possible_duplicate",
			wantSubstr: "NO CHANGES SAVED (0 of 2 created; 2 possible duplicate). Review the possible duplicate",
		},
		{
			name:       "all outside window",
			counts:     mcpBatchCounts{successLabel: "updated", outsideWindow: 1, total: 1},
			wantErr:    true,
			wantStatus: "outside_mcp_window",
			wantSubstr: "NO CHANGES SAVED (0 of 1 updated; 1 outside window).",
		},
		{
			name:       "mixed zero saved",
			counts:     mcpBatchCounts{successLabel: "created", possibleDuplicate: 1, failed: 1, total: 2},
			wantErr:    true,
			wantStatus: "failed",
			wantSubstr: "NO CHANGES SAVED (0 of 2 created; 1 possible duplicate, 1 failed).",
		},
		{
			name:       "partial success keeps isError false",
			counts:     mcpBatchCounts{successLabel: "created", succeeded: 1, failed: 1, total: 2},
			wantErr:    false,
			wantStatus: "partial_failure",
			wantSubstr: "PARTIAL: 1 of 2 created (1 failed). Do NOT retry items that were already created.",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res, _, err := mcpBatchJSONResult(map[string]any{}, tc.counts)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if res.IsError != tc.wantErr {
				t.Fatalf("IsError = %v, want %v", res.IsError, tc.wantErr)
			}
			text := res.Content[0].(*mcp.TextContent).Text
			var body map[string]any
			if err := json.Unmarshal([]byte(text), &body); err != nil {
				t.Fatalf("decode JSON: %v", err)
			}
			if body["status"] != tc.wantStatus {
				t.Fatalf("status = %#v, want %q", body["status"], tc.wantStatus)
			}
			msg, _ := body["message"].(string)
			if !strings.Contains(msg, tc.wantSubstr) {
				t.Fatalf("message = %q, want substring %q", msg, tc.wantSubstr)
			}
		})
	}

	if !strings.Contains(mcpUIExpenseConfirmationHTML, "Saved \\u00b7 ") ||
		!strings.Contains(mcpUIExpenseConfirmationHTML, "\\u26a0 Not Saved") ||
		!strings.Contains(mcpUIExpenseConfirmationHTML, "\\u26a0 Duplicate") {
		t.Fatalf("expense-confirmation.html missing clear zero-saved/duplicate batch labels")
	}
}

func TestMCPEqualDefaultUseDefaultSplitAndCallerAliases(t *testing.T) {
	ctx := context.Background()
	h := newMCPTestHarness(t, []string{"alex@example.com", "sam@example.com", "pat@example.com"}, nil, 40)
	pat, err := h.queries.CreateUser(ctx, sqlc.CreateUserParams{
		ID: "u_pat", Email: "pat@example.com", Name: "Pat", CreatedAt: db.NowRFC3339(),
	})
	if err != nil {
		t.Fatalf("create pat: %v", err)
	}
	groupID := mustCreateGroup(t, h, h.alex.ID, "Three Way", "USD", []string{h.sam.ID, pat.ID})
	today := time.Now().UTC().Format("2006-01-02")

	// 1. add_expenses with split_mode: "equal" and omitted splits[] splits across all 3 members.
	addRes, addBody := h.callTool(t, h.alexToken, "add_expenses", map[string]any{
		"group_id": groupID,
		"expenses": []map[string]any{{
			"payee":      "Dinner",
			"amount":     "30.00",
			"date":       today,
			"paid_by":    "ME",
			"split_mode": "equal",
		}},
	})
	if addRes.IsError {
		t.Fatalf("add_expenses equal without splits failed: %+v", addBody)
	}
	dinnerExp := firstBatchResult(t, addBody)["expense"].(map[string]any)
	dinnerID := dinnerExp["id"].(string)
	if dinnerExp["paid_by_user_id"] != h.alex.ID || dinnerExp["split_mode"] != "equal" {
		t.Fatalf("unexpected dinner expense: %+v", dinnerExp)
	}
	owed := owedMinorByUserID(dinnerExp)
	if owed[h.alex.ID] != 1000 || owed[h.sam.ID] != 1000 || owed[pat.ID] != 1000 {
		t.Fatalf("expected 1000 each across 3 members, got %+v", owed)
	}

	// 2. update_expenses: personal -> equal with omitted splits[] splits across all 3 members.
	persRes, persBody := h.callTool(t, h.alexToken, "add_expenses", map[string]any{
		"group_id": groupID,
		"expenses": []map[string]any{{
			"payee":      "Solo Coffee",
			"amount":     "15.00",
			"date":       today,
			"paid_by":    "self",
			"split_mode": "personal",
		}},
	})
	if persRes.IsError {
		t.Fatalf("add personal failed: %+v", persBody)
	}
	soloID := firstBatchResult(t, persBody)["expense"].(map[string]any)["id"].(string)

	toEqRes, toEqBody := h.callTool(t, h.alexToken, "update_expenses", map[string]any{
		"group_id": groupID,
		"updates": []map[string]any{{
			"expense_id": soloID,
			"split_mode": "equal",
		}},
	})
	if toEqRes.IsError {
		t.Fatalf("update personal->equal without splits failed: %+v", toEqBody)
	}
	toEqExp := firstBatchResult(t, toEqBody)["expense"].(map[string]any)
	if toEqExp["split_mode"] != "equal" {
		t.Fatalf("expected equal split_mode, got %v", toEqExp["split_mode"])
	}
	owed = owedMinorByUserID(toEqExp)
	if owed[h.alex.ID] != 500 || owed[h.sam.ID] != 500 || owed[pat.ID] != 500 {
		t.Fatalf("expected 500 each after personal->equal, got %+v", owed)
	}

	// 3. Subset-equal split (using "Self" alias) is preserved on payee-only edit.
	subRes, subBody := h.callTool(t, h.alexToken, "add_expenses", map[string]any{
		"group_id": groupID,
		"expenses": []map[string]any{{
			"payee":      "Two Person Lunch",
			"amount":     "20.00",
			"date":       today,
			"paid_by":    "Alex",
			"split_mode": "equal",
			"splits": []map[string]any{
				{"member": "Self"},
				{"member": "Sam"},
			},
		}},
	})
	if subRes.IsError {
		t.Fatalf("add subset equal failed: %+v", subBody)
	}
	subID := firstBatchResult(t, subBody)["expense"].(map[string]any)["id"].(string)

	payeeRes, payeeBody := h.callTool(t, h.alexToken, "update_expenses", map[string]any{
		"group_id": groupID,
		"updates": []map[string]any{{
			"expense_id": subID,
			"payee":      "Two Person Lunch Renamed",
		}},
	})
	if payeeRes.IsError {
		t.Fatalf("payee-only update failed: %+v", payeeBody)
	}
	owed = owedMinorByUserID(firstBatchResult(t, payeeBody)["expense"].(map[string]any))
	if owed[h.alex.ID] != 1000 || owed[h.sam.ID] != 1000 || owed[pat.ID] != 0 {
		t.Fatalf("payee-only edit must preserve subset-equal split, got %+v", owed)
	}

	// 4. use_default_split resets to group's non-50/50 default (60/30/10 percent) and rejects mixing with split_mode/splits.
	defCfg, _ := json.Marshal(DefaultSplitConfigDTO{
		Percents: map[string]float64{h.alex.ID: 60, h.sam.ID: 30, pat.ID: 10},
	})
	if _, err := h.srvDB.ExecContext(ctx, `UPDATE groups SET default_split_mode = 'percent', default_split_config_json = ? WHERE id = ?`, string(defCfg), groupID); err != nil {
		t.Fatalf("update group default split: %v", err)
	}

	mixModeRes, mixModeBody := h.callTool(t, h.alexToken, "update_expenses", map[string]any{
		"group_id": groupID,
		"updates": []map[string]any{{
			"expense_id":        dinnerID,
			"use_default_split": true,
			"split_mode":        "equal",
		}},
	})
	if !mixModeRes.IsError || !strings.Contains(fmt.Sprint(mixModeBody), "cannot be combined") {
		t.Fatalf("expected mutual exclusivity error for use_default_split + split_mode, got %+v", mixModeBody)
	}
	mixSplitsRes, mixSplitsBody := h.callTool(t, h.alexToken, "update_expenses", map[string]any{
		"group_id": groupID,
		"updates": []map[string]any{{
			"expense_id":        dinnerID,
			"use_default_split": true,
			"splits":            []map[string]any{},
		}},
	})
	if !mixSplitsRes.IsError || !strings.Contains(fmt.Sprint(mixSplitsBody), "cannot be combined") {
		t.Fatalf("expected mutual exclusivity error for use_default_split + splits:[], got %+v", mixSplitsBody)
	}

	resetRes, resetBody := h.callTool(t, h.alexToken, "update_expenses", map[string]any{
		"group_id": groupID,
		"updates": []map[string]any{{
			"expense_id":        dinnerID,
			"use_default_split": true,
		}},
	})
	if resetRes.IsError {
		t.Fatalf("use_default_split reset failed: %+v", resetBody)
	}
	resetExp := firstBatchResult(t, resetBody)["expense"].(map[string]any)
	if resetExp["split_mode"] != "percent" {
		t.Fatalf("expected percent after use_default_split, got %v", resetExp["split_mode"])
	}
	owed = owedMinorByUserID(resetExp)
	if owed[h.alex.ID] != 1800 || owed[h.sam.ID] != 900 || owed[pat.ID] != 300 {
		t.Fatalf("expected 1800/900/300 after 60/30/10 default reset, got %+v", owed)
	}

	// Empty percent default config must fail explicitly rather than silently preserving existing percent splits.
	if _, err := h.srvDB.ExecContext(ctx, `UPDATE groups SET default_split_mode = 'percent', default_split_config_json = '{}' WHERE id = ?`, groupID); err != nil {
		t.Fatalf("corrupt group default split: %v", err)
	}
	emptyCfgRes, emptyCfgBody := h.callTool(t, h.alexToken, "update_expenses", map[string]any{
		"group_id": groupID,
		"updates": []map[string]any{{
			"expense_id":        dinnerID,
			"use_default_split": true,
		}},
	})
	if !emptyCfgRes.IsError || !strings.Contains(fmt.Sprint(emptyCfgBody), "percent") {
		t.Fatalf("expected validation error for empty percent default split config, got %+v", emptyCfgBody)
	}

	// 5. "me" in items[].assigned_to and "self" in search_expenses payer.
	itemRes, itemBody := h.callTool(t, h.alexToken, "add_expenses", map[string]any{
		"group_id": groupID,
		"expenses": []map[string]any{{
			"payee":      "Corner Store",
			"date":       today,
			"paid_by":    "me",
			"split_mode": "itemized",
			"items": []map[string]any{
				{"name": "Soda", "amount": "4.00", "assigned_to": []string{"me"}},
				{"name": "Chips", "amount": "6.00", "assigned_to": []string{"Sam"}},
			},
		}},
	})
	if itemRes.IsError {
		t.Fatalf("itemized add with me alias failed: %+v", itemBody)
	}
	owed = owedMinorByUserID(firstBatchResult(t, itemBody)["expense"].(map[string]any))
	if owed[h.alex.ID] != 400 || owed[h.sam.ID] != 600 {
		t.Fatalf("expected Alex=400, Sam=600 from assigned_to=[me], got %+v", owed)
	}

	searchRes, searchBody := h.callTool(t, h.alexToken, "search_expenses", map[string]any{
		"group_id": groupID,
		"payer":    "self",
	})
	if searchRes.IsError {
		t.Fatalf("search_expenses with payer=self failed: %+v", searchBody)
	}
	if int(searchBody["total_count"].(float64)) != 4 {
		t.Fatalf("expected 4 expenses paid by self/alex, got %+v", searchBody["total_count"])
	}

	// 6. Literal member named "Me" takes precedence over the "me" caller alias.
	literalMembers := groupMembersData{
		IDs: []string{h.alex.ID, "u_literal_me"},
		ByID: map[string]sqlc.ListGroupMembersRow{
			h.alex.ID:      {ID: h.alex.ID, Name: "Alex", Email: "alex@example.com"},
			"u_literal_me": {ID: "u_literal_me", Name: "Me", Email: "me@example.com"},
		},
	}
	resolved, err := resolveMCPGroupMember(literalMembers, "me", h.alex.ID)
	if err != nil {
		t.Fatalf("resolveMCPGroupMember literal Me failed: %v", err)
	}
	if resolved.ID != "u_literal_me" {
		t.Fatalf("expected literal member 'Me' (u_literal_me) to win over caller alias, got %s", resolved.ID)
	}
}

func owedMinorByUserID(exp map[string]any) map[string]int64 {
	out := make(map[string]int64)
	rawSplits, _ := exp["splits"].([]any)
	for _, raw := range rawSplits {
		sp := raw.(map[string]any)
		out[sp["user_id"].(string)] = int64(sp["owed_minor"].(float64))
	}
	return out
}
