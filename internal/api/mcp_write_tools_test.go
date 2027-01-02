package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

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
		switch tool.Name {
		case "restore_expenses":
			if tool.Annotations.DestructiveHint == nil || *tool.Annotations.DestructiveHint {
				t.Fatalf("restore_expenses expected destructiveHint=false")
			}
			if !tool.Annotations.IdempotentHint {
				t.Fatalf("restore_expenses expected idempotentHint=true")
			}
		case "update_group_categories", "merge_tags", "update_recurring_bills",
			"link_expenses_to_recurring_bill", "unlink_expenses_from_recurring_bill":
			if tool.Annotations.DestructiveHint == nil || !*tool.Annotations.DestructiveHint {
				t.Fatalf("%s expected destructiveHint=true", tool.Name)
			}
			if !tool.Annotations.IdempotentHint {
				t.Fatalf("%s expected idempotentHint=true", tool.Name)
			}
		default:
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

	// 2. Read-only token omits ALL 19 write tools from tools/list (returns 17 read tools).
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
	if len(roRes.Tools) != 17 {
		t.Fatalf("read-only tools/list returned %d tools (%+v), want 17 read tools", len(roRes.Tools), roRes.Tools)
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
	fxHarness := newMCPTestHarnessWithConfigure(t, []string{"alex@example.com", "sam@example.com"}, nil, 40, func(sqlDB *sql.DB, fxQueries *sqlc.Queries, deps *Deps) {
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
		deps.FXService = fx.NewService(fxQueries, fx.WithBaseURL(fxServer.URL))
	})
	fxTok := fxHarness.alexToken
	usdGroup := mustCreateGroup(t, fxHarness, fxHarness.alex.ID, "US Home", "USD", []string{fxHarness.sam.ID})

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
		IntervalCount:   1,
		IntervalUnit:    "months",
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

func owedMinorByUserID(exp map[string]any) map[string]int64 {
	out := make(map[string]int64)
	rawSplits, _ := exp["splits"].([]any)
	for _, raw := range rawSplits {
		sp := raw.(map[string]any)
		out[sp["user_id"].(string)] = int64(sp["owed_minor"].(float64))
	}
	return out
}
