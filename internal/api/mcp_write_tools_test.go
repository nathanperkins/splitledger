package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nathanperkins/splitledger/internal/auth"
	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/fx"
)

func TestMCPWriteToolsAnnotationsAndScopeGating(t *testing.T) {
	h := newMCPTestHarness(t, []string{"alex@example.com", "sam@example.com"}, nil, 40)

	allWriteTools := []string{
		"add_expense",
		"update_expense",
		"delete_expense",
		"restore_expense",
		"add_refund",
		"record_settlement",
		"confirm_recurring_bill",
	}

	// 1. Read-write token exposes all 7 write tools with expected annotations.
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
		if tool.Name == "restore_expense" {
			if tool.Annotations.DestructiveHint == nil || *tool.Annotations.DestructiveHint {
				t.Fatalf("restore_expense expected destructiveHint=false")
			}
			if !tool.Annotations.IdempotentHint {
				t.Fatalf("restore_expense expected idempotentHint=true")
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

	// 2. Read-only token omits ALL 7 write tools from tools/list.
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
	if len(roRes.Tools) != 8 {
		t.Fatalf("read-only tools/list returned %d tools (%+v), want 8 read tools", len(roRes.Tools), roRes.Tools)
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
	res, body := h.callTool(t, h.alexToken, "add_expense", map[string]any{
		"group_id": groupID,
		"payee":    "Trader Joe's",
		"amount":   "42.50",
		"currency": "USD",
		"date":     today,
		"paid_by":  "Alex",
	})
	if res.IsError {
		t.Fatalf("add_expense failed: %+v", body)
	}
	if len(res.StructuredContent) != 0 {
		t.Fatalf("structuredContent must be nil, got %s", string(res.StructuredContent))
	}
	if body["status"] != "created" || int64(body["amount_minor"].(float64)) != 4250 || body["amount_formatted"] != "$42.50" {
		t.Fatalf("unexpected add_expense body: %+v", body)
	}
	if body["split_mode"] != "equal" {
		t.Fatalf("expected equal split_mode, got %v", body["split_mode"])
	}
	expID := body["id"].(string)
	wantURL := fmt.Sprintf("%s/groups/%s/expenses/%s", testMCPPublicURL, groupID, expID)
	if body["url"] != wantURL {
		t.Fatalf("url = %v, want %s", body["url"], wantURL)
	}
	splits := body["splits"].([]any)
	owedByName := make(map[string]int64)
	for _, raw := range splits {
		sp := raw.(map[string]any)
		owedByName[sp["user_name"].(string)] = int64(sp["owed_minor"].(float64))
	}
	if owedByName["Alex"] != 2125 || owedByName["Sam"] != 2125 {
		t.Fatalf("expected Alex=2125, Sam=2125, got %+v", owedByName)
	}

	// 2. Duplicate guard blocks duplicate without force: true.
	dupRes, dupBody := h.callTool(t, h.alexToken, "add_expense", map[string]any{
		"group_id": groupID,
		"payee":    "Trader Joe's",
		"amount":   42.5,
		"currency": "USD",
		"date":     today,
		"paid_by":  "Alex",
	})
	if dupRes.IsError {
		t.Fatalf("duplicate guard returned isError: %+v", dupBody)
	}
	if dupBody["status"] != "possible_duplicate" {
		t.Fatalf("expected status=possible_duplicate, got %+v", dupBody)
	}
	matches := dupBody["matches"].([]any)
	if len(matches) != 1 || matches[0].(map[string]any)["expense_id"] != expID {
		t.Fatalf("expected match for %s, got %+v", expID, matches)
	}
	exps, err := h.queries.ListGroupActiveExpenses(ctx, groupID)
	if err != nil || len(exps) != 1 {
		t.Fatalf("expected exactly 1 expense after duplicate guard, got %d (err=%v)", len(exps), err)
	}

	// 3. force: true overrides duplicate guard and inserts second expense.
	forceRes, forceBody := h.callTool(t, h.alexToken, "add_expense", map[string]any{
		"group_id": groupID,
		"payee":    "Trader Joe's",
		"amount":   "42.50",
		"currency": "USD",
		"date":     today,
		"paid_by":  "Alex",
		"force":    true,
	})
	if forceRes.IsError || forceBody["status"] != "created" || forceBody["id"] == expID {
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

	owDupRes, owDupBody := h.callTool(t, h.alexToken, "add_expense", map[string]any{
		"group_id": groupID,
		"payee":    "Secret Vintage Shop",
		"amount":   "77.00",
		"currency": "USD",
		"date":     oldDate,
		"paid_by":  "Alex",
	})
	if owDupRes.IsError || owDupBody["status"] != "possible_duplicate" {
		t.Fatalf("expected possible_duplicate for out-of-window match, got isError=%v body=%+v", owDupRes.IsError, owDupBody)
	}
	owMatches := owDupBody["matches"].([]any)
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
	itemRes, itemBody := h.callTool(t, h.alexToken, "add_expense", map[string]any{
		"group_id":   groupID,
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
	})
	if itemRes.IsError {
		t.Fatalf("itemized add_expense failed: %+v", itemBody)
	}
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
	badRes, badBody := h.callTool(t, h.alexToken, "add_expense", map[string]any{
		"group_id": jpyGroup,
		"payee":    "Ramen",
		"amount":   "1000.5",
		"currency": "JPY",
		"date":     today,
		"paid_by":  "Alex",
	})
	if !badRes.IsError || badBody["error"] != "validation_error" {
		t.Fatalf("expected JPY decimal validation_error, got isError=%v body=%+v", badRes.IsError, badBody)
	}
	jpyExps, err := h.queries.ListGroupActiveExpenses(ctx, jpyGroup)
	if err != nil || len(jpyExps) != 0 {
		t.Fatalf("expected 0 JPY expenses after precision rejection, got %d (err=%v)", len(jpyExps), err)
	}
	goodJPY, goodJPYBody := h.callTool(t, h.alexToken, "add_expense", map[string]any{
		"group_id": jpyGroup,
		"payee":    "Ramen",
		"amount":   "1500",
		"currency": "JPY",
		"date":     today,
		"paid_by":  "Alex",
	})
	if goodJPY.IsError || int64(goodJPYBody["amount_minor"].(float64)) != 1500 {
		t.Fatalf("expected valid JPY expense 1500, got isError=%v body=%+v", goodJPY.IsError, goodJPYBody)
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

	// 1. Out-of-window expense rejects update, delete, restore, and add_refund with zero leakage.
	for _, tc := range []struct {
		tool string
		args map[string]any
	}{
		{"update_expense", map[string]any{"group_id": groupID, "expense_id": oldExpID, "payee": "Hacked"}},
		{"delete_expense", map[string]any{"group_id": groupID, "expense_id": oldExpID}},
		{"restore_expense", map[string]any{"group_id": groupID, "expense_id": oldExpID}},
		{"add_refund", map[string]any{"group_id": groupID, "expense_id": oldExpID, "mode": "full"}},
	} {
		res, body := h.callTool(t, h.alexToken, tc.tool, tc.args)
		if !res.IsError || body["error"] != "outside_mcp_window" {
			t.Fatalf("%s on old expense: expected outside_mcp_window, got isError=%v body=%+v", tc.tool, res.IsError, body)
		}
		wantLink := fmt.Sprintf("%s/groups/%s/expenses/%s", testMCPPublicURL, groupID, oldExpID)
		if body["url"] != wantLink {
			t.Fatalf("%s on old expense: url=%v, want %s", tc.tool, body["url"], wantLink)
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
	updRes, updBody := h.callTool(t, h.alexToken, "update_expense", map[string]any{
		"group_id":   groupID,
		"expense_id": recentExpID,
		"payee":      "Recent Groceries Updated",
		"amount":     "60.00",
	})
	if updRes.IsError {
		t.Fatalf("update_expense failed: %+v", updBody)
	}
	if updBody["status"] != "updated" || int64(updBody["amount_minor"].(float64)) != 6000 || updBody["payee"] != "Recent Groceries Updated" {
		t.Fatalf("unexpected update_expense response: %+v", updBody)
	}
	adjs, err := h.queries.ListGroupAdjustments(ctx, groupID)
	if err != nil || len(adjs) == 0 {
		t.Fatalf("expected post-settlement adjustment cards after updating settled expense, got %d (err=%v)", len(adjs), err)
	}

	// 3. Soft-delete + double-restore idempotency + activity log attribution to Alex.
	addRes, addBody := h.callTool(t, h.alexToken, "add_expense", map[string]any{
		"group_id": groupID,
		"payee":    "Coffee Shop",
		"amount":   "12.00",
		"date":     recentDate,
		"paid_by":  "Alex",
	})
	if addRes.IsError {
		t.Fatalf("add_expense coffee failed: %+v", addBody)
	}
	coffeeID := addBody["id"].(string)

	delRes, delBody := h.callTool(t, h.alexToken, "delete_expense", map[string]any{
		"group_id":   groupID,
		"expense_id": coffeeID,
	})
	if delRes.IsError || delBody["status"] != "deleted" {
		t.Fatalf("delete_expense failed: isError=%v body=%+v", delRes.IsError, delBody)
	}
	// Must be soft-deleted, never hard-deleted.
	row, err := h.queries.GetExpenseInGroup(ctx, sqlc.GetExpenseInGroupParams{ID: coffeeID, GroupID: groupID})
	if err != nil || !row.DeletedAt.Valid {
		t.Fatalf("expected soft-deleted row in DB, got row=%+v err=%v", row, err)
	}

	r1, r1Body := h.callTool(t, h.alexToken, "restore_expense", map[string]any{
		"group_id":   groupID,
		"expense_id": coffeeID,
	})
	if r1.IsError || r1Body["status"] != "restored" {
		t.Fatalf("first restore_expense failed: isError=%v body=%+v", r1.IsError, r1Body)
	}
	r2, r2Body := h.callTool(t, h.alexToken, "restore_expense", map[string]any{
		"group_id":   groupID,
		"expense_id": coffeeID,
	})
	if r2.IsError || r2Body["status"] != "already_active" {
		t.Fatalf("second restore_expense should be idempotent already_active, got isError=%v body=%+v", r2.IsError, r2Body)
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
	fullRes, fullBody := h.callTool(t, h.alexToken, "add_refund", map[string]any{
		"group_id":   groupID,
		"expense_id": expA,
		"mode":       "full",
		"date":       today,
	})
	if fullRes.IsError || int64(fullBody["amount_minor"].(float64)) != 10000 || fullBody["mode"] != "full" || fullBody["refund_status"] != "confirmed" {
		t.Fatalf("full refund failed: isError=%v body=%+v", fullRes.IsError, fullBody)
	}

	// Expense B: proportional + custom/non-payer/pending refunds.
	expB := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Amazon",
		"expense_date":    today,
		"amount_minor":    8000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
	})
	propRes, propBody := h.callTool(t, h.alexToken, "add_refund", map[string]any{
		"group_id":   groupID,
		"expense_id": expB,
		"mode":       "proportional",
		"amount":     "20.00",
		"date":       today,
	})
	if propRes.IsError || int64(propBody["amount_minor"].(float64)) != 2000 || propBody["mode"] != "proportional" {
		t.Fatalf("proportional refund failed: isError=%v body=%+v", propRes.IsError, propBody)
	}

	customRes, customBody := h.callTool(t, h.alexToken, "add_refund", map[string]any{
		"group_id":    groupID,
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
	})
	if customRes.IsError {
		t.Fatalf("custom/non-payer/pending refund failed: %+v", customBody)
	}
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
		{"add_expense", map[string]any{"group_id": privateGroup, "payee": "X", "amount": "10.00", "paid_by": "Sam"}},
		{"update_expense", map[string]any{"group_id": privateGroup, "expense_id": expID, "payee": "Y"}},
		{"delete_expense", map[string]any{"group_id": privateGroup, "expense_id": expID}},
		{"restore_expense", map[string]any{"group_id": privateGroup, "expense_id": expID}},
		{"add_refund", map[string]any{"group_id": privateGroup, "expense_id": expID, "mode": "full"}},
		{"record_settlement", map[string]any{"group_id": privateGroup, "from_member": "Sam", "to_member": "Alex", "amount": "10.00"}},
		{"confirm_recurring_bill", map[string]any{"group_id": privateGroup, "rule_id": "r1", "expected_run_date": "2026-12-15"}},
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

	// 1. Itemized add_expense with omitted amount + quantity > 1 (line-total sum, NOT unit price)
	// and duplicate check against the exact line-total sum (1000 + 500 + 150 = 1650).
	h := newMCPTestHarness(t, []string{"alex@example.com", "sam@example.com"}, nil, 40)
	groupID := mustCreateGroup(t, h, h.alex.ID, "Household", "USD", []string{h.sam.ID})

	qty2 := 2
	itemRes, itemBody := h.callTool(t, h.alexToken, "add_expense", map[string]any{
		"group_id":   groupID,
		"payee":      "Costco",
		"date":       today,
		"paid_by":    "Alex",
		"split_mode": "itemized",
		"tax":        "1.50",
		"items": []map[string]any{
			{"name": "Sparkling Water Pack", "amount": "10.00", "quantity": qty2, "assigned_to": []string{"Alex", "Sam"}},
			{"name": "Avocados", "amount": "5.00", "quantity": 1, "assigned_to": []string{"Sam"}},
		},
	})
	if itemRes.IsError {
		t.Fatalf("itemized add_expense (omitted amount, qty=2) failed: %+v", itemBody)
	}
	if int64(itemBody["amount_minor"].(float64)) != 1650 {
		t.Fatalf("expected line-total sum 1650 (NOT 2650), got %v", itemBody["amount_minor"])
	}
	costcoID := itemBody["id"].(string)
	costcoItems := itemBody["items"].([]any)
	waterItemID := costcoItems[0].(map[string]any)["id"].(string)
	avocadoItemID := costcoItems[1].(map[string]any)["id"].(string)

	// Re-submitting identical omitted-amount itemized expense triggers duplicate guard atomically.
	dupItemRes, dupItemBody := h.callTool(t, h.alexToken, "add_expense", map[string]any{
		"group_id":   groupID,
		"payee":      "Costco",
		"date":       today,
		"paid_by":    "Alex",
		"split_mode": "itemized",
		"tax":        "1.50",
		"items": []map[string]any{
			{"name": "Sparkling Water Pack", "amount": "10.00", "quantity": qty2, "assigned_to": []string{"Alex", "Sam"}},
			{"name": "Avocados", "amount": "5.00", "quantity": 1, "assigned_to": []string{"Sam"}},
		},
	})
	if dupItemRes.IsError || dupItemBody["status"] != "possible_duplicate" {
		t.Fatalf("expected possible_duplicate for omitted-amount itemized expense, got isError=%v body=%+v", dupItemRes.IsError, dupItemBody)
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
	if _, err := parseMCPItems(tooMany, members, "USD"); err == nil {
		t.Fatalf("expected error for > maxExpenseItems items")
	}
	bigQty := maxExpenseItemQty + 1
	if _, err := parseMCPItems([]mcpExpenseItemEntry{{Name: "x", Amount: json.RawMessage(`"1.00"`), Quantity: &bigQty}}, members, "USD"); err == nil {
		t.Fatalf("expected error for quantity > maxExpenseItemQty")
	}
	if _, err := parseMCPItems([]mcpExpenseItemEntry{{Name: "bad\x00name", Amount: json.RawMessage(`"1.00"`)}}, members, "USD"); err == nil {
		t.Fatalf("expected error for control char in item name")
	}

	// 3. add_refund with mode: "items" asserting exact per-member net/credit math.
	// Refunding Avocados ($5.00, assigned solely to Sam) plus proportional tax:
	// tax = 150 * 500 / 1500 = 50 -> total refund 550, credited 100% to Sam (550), Alex net +550 / Sam net -550?
	// Wait: Alex paid parent & received refund (default), so Alex's balance drops by 550 (Sam owes Alex 550 less).
	rfRes, rfBody := h.callTool(t, h.alexToken, "add_refund", map[string]any{
		"group_id":   groupID,
		"expense_id": costcoID,
		"mode":       "items",
		"date":       today,
		"items": []map[string]any{
			{"expense_item_id": avocadoItemID, "quantity": 1},
		},
	})
	if rfRes.IsError {
		t.Fatalf("items-mode add_refund failed: %+v", rfBody)
	}
	if int64(rfBody["amount_minor"].(float64)) != 550 {
		t.Fatalf("expected items refund amount_minor=550, got %v", rfBody["amount_minor"])
	}
	creditByName := make(map[string]int64)
	for _, raw := range rfBody["credits"].([]any) {
		c := raw.(map[string]any)
		creditByName[c["user_name"].(string)] = int64(c["credited_minor"].(float64))
	}
	if creditByName["Sam"] != 550 || creditByName["Alex"] != 0 {
		t.Fatalf("expected Sam=550 Alex=0 credits, got %+v", creditByName)
	}
	if int64(rfBody["user_net_minor"].(float64)) != -550 {
		t.Fatalf("expected caller (Alex) user_net_minor=-550, got %v", rfBody["user_net_minor"])
	}

	// 4. update_expense preserving existing item IDs when an active items-mode refund exists,
	// AND clearing optional items with items: [] on a non-itemized expense.
	updItemRes, updItemBody := h.callTool(t, h.alexToken, "update_expense", map[string]any{
		"group_id":   groupID,
		"expense_id": costcoID,
		"items": []map[string]any{
			{"id": waterItemID, "name": "Sparkling Water Case", "amount": "10.00", "quantity": 2, "assigned_to": []string{"Alex", "Sam"}},
			{"id": avocadoItemID, "name": "Organic Avocados", "amount": "5.00", "quantity": 1, "assigned_to": []string{"Sam"}},
		},
	})
	if updItemRes.IsError {
		t.Fatalf("update_expense preserving item IDs failed: %+v", updItemBody)
	}
	gotIDs := make(map[string]bool)
	for _, raw := range updItemBody["items"].([]any) {
		gotIDs[raw.(map[string]any)["id"].(string)] = true
	}
	if !gotIDs[waterItemID] || !gotIDs[avocadoItemID] {
		t.Fatalf("expected preserved item IDs (%s, %s), got %+v", waterItemID, avocadoItemID, gotIDs)
	}

	optExpRes, optExpBody := h.callTool(t, h.alexToken, "add_expense", map[string]any{
		"group_id":   groupID,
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
	})
	if optExpRes.IsError || len(optExpBody["items"].([]any)) != 2 {
		t.Fatalf("expected optional items on equal expense, got isError=%v body=%+v", optExpRes.IsError, optExpBody)
	}
	clearRes, clearBody := h.callTool(t, h.alexToken, "update_expense", map[string]any{
		"group_id":   groupID,
		"expense_id": optExpBody["id"].(string),
		"items":      []map[string]any{},
	})
	if clearRes.IsError || len(clearBody["items"].([]any)) != 0 {
		t.Fatalf("expected items: [] to clear optional items, got isError=%v body=%+v", clearRes.IsError, clearBody)
	}

	// 5. Foreign-currency add_expense rejects itemized/tax/tip/items BEFORE FX lookup,
	// and uses a SINGLE outbound FX lookup + FX duplicate guard on valid foreign-currency expense.
	var fxHits atomic.Int32
	sqlDB, err := db.Open(ctx, ":memory:")
	if err != nil {
		t.Fatalf("open fx db: %v", err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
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

	for _, badArgs := range []map[string]any{
		{"group_id": usdGroup, "payee": "Sushi", "currency": "JPY", "amount": "1000", "date": today, "paid_by": "Alex", "tax": "100"},
		{"group_id": usdGroup, "payee": "Sushi", "currency": "JPY", "amount": "1000", "date": today, "paid_by": "Alex", "tip": "100"},
		{"group_id": usdGroup, "payee": "Sushi", "currency": "JPY", "amount": "1000", "date": today, "paid_by": "Alex", "items": []map[string]any{{"name": "Roll", "amount": "1000", "assigned_to": []string{"Alex"}}}},
		{"group_id": usdGroup, "payee": "Sushi", "currency": "JPY", "amount": "1000", "date": today, "paid_by": "Alex", "split_mode": "itemized"},
	} {
		r, b := fxHarness.callTool(t, fxTok, "add_expense", badArgs)
		if !r.IsError || b["error"] != "validation_error" {
			t.Fatalf("expected validation_error for foreign currency itemized/tax/tip/items, got isError=%v body=%+v", r.IsError, b)
		}
	}
	if fxHits.Load() != 0 {
		t.Fatalf("expected 0 FX HTTP calls for rejected foreign-currency inputs, got %d", fxHits.Load())
	}

	fxAddRes, fxAddBody := fxHarness.callTool(t, fxTok, "add_expense", map[string]any{
		"group_id": usdGroup,
		"payee":    "Tokyo Ramen",
		"currency": "JPY",
		"amount":   "2000",
		"date":     today,
		"paid_by":  "Alex",
	})
	if fxAddRes.IsError || int64(fxAddBody["amount_minor"].(float64)) != 2000 {
		t.Fatalf("expected JPY 2000 * 0.01 = USD 2000 cents, got isError=%v body=%+v", fxAddRes.IsError, fxAddBody)
	}
	if fxHits.Load() != 1 {
		t.Fatalf("expected exactly 1 outbound FX HTTP call, got %d", fxHits.Load())
	}
	// Repeat hits FX cache (still 1 hit) and duplicate guard catches converted USD 2000 cents.
	fxDupRes, fxDupBody := fxHarness.callTool(t, fxTok, "add_expense", map[string]any{
		"group_id": usdGroup,
		"payee":    "Tokyo Ramen",
		"currency": "JPY",
		"amount":   "2000",
		"date":     today,
		"paid_by":  "Alex",
	})
	if fxDupRes.IsError || fxDupBody["status"] != "possible_duplicate" {
		t.Fatalf("expected possible_duplicate for FX expense, got isError=%v body=%+v", fxDupRes.IsError, fxDupBody)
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
	for _, tc := range []struct {
		tool string
		args map[string]any
	}{
		{"add_refund", map[string]any{"group_id": groupID, "expense_id": costcoID, "mode": "proportional", "amount": "1.00", "note": longNote}},
		{"add_refund", map[string]any{"group_id": groupID, "expense_id": costcoID, "mode": "proportional", "amount": "1.00", "note": ctrlNote}},
		{"add_refund", map[string]any{"group_id": groupID, "expense_id": costcoID, "mode": "proportional", "amount": "1.00", "description": "bad\ndesc"}},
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
