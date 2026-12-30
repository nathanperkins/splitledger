package api

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/fx"
)

type tableCountsSnapshot struct {
	expenses      int
	expenseSplits int
	expenseItems  int
	refunds       int
	activityLogs  int
	fxRates       int
	adjustments   int
}

func snapshotMutationTables(t *testing.T, dbConn *sql.DB) tableCountsSnapshot {
	t.Helper()
	count := func(table string) int {
		t.Helper()
		var n int
		if err := dbConn.QueryRow("SELECT COUNT(*) FROM " + table).Scan(&n); err != nil {
			t.Fatalf("count %s: %v", table, err)
		}
		return n
	}
	return tableCountsSnapshot{
		expenses:      count("expenses"),
		expenseSplits: count("expense_splits"),
		expenseItems:  count("expense_items"),
		refunds:       count("refunds"),
		activityLogs:  count("activity_logs"),
		fxRates:       count("fx_rates"),
		adjustments:   count("adjustments"),
	}
}

func mcpReqAs(t *testing.T, h *mcpTestHarness, actorID, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	return doInternalJSON(t, h.router, "ledger.example.com", method, path, body, h.sessionCookie(t, actorID), nil)
}

func mustListExpenseItems(t *testing.T, h *mcpTestHarness, actorID, groupID, expenseID string) []ExpenseItemDTO {
	t.Helper()
	rec := mcpReqAs(t, h, actorID, http.MethodGet, fmt.Sprintf("/api/groups/%s/expenses/%s", groupID, expenseID), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("get expense %s: HTTP %d body=%s", expenseID, rec.Code, rec.Body.String())
	}
	var detail ExpenseDetailDTO
	if err := json.Unmarshal(rec.Body.Bytes(), &detail); err != nil {
		t.Fatalf("decode expense %s: %v", expenseID, err)
	}
	return detail.Items
}

func TestMCPPreviewMutationsReadOnlyScopeAndAnnotations(t *testing.T) {
	h := newMCPTestHarness(t, []string{"alex@example.com", "sam@example.com"}, nil, 40)
	groupID := mustCreateGroup(t, h, h.alex.ID, "House", "USD", []string{h.sam.ID})
	_, roTok := seedOAuthGrant(t, h.queries, h.clientID, h.alex.ID, "ledger:read", time.Now().UTC().Add(time.Hour))

	// tools/list exposes preview_mutations to read-only callers with strict read-only annotations.
	rec := h.postMCP(t, roTok, "2025-11-25", map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "tools/list",
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("tools/list: HTTP %d body=%s", rec.Code, rec.Body.String())
	}
	var rpc jsonRPCResp
	if err := json.Unmarshal(rec.Body.Bytes(), &rpc); err != nil {
		t.Fatalf("decode rpc: %v", err)
	}
	var res struct {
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
	if err := json.Unmarshal(rpc.Result, &res); err != nil {
		t.Fatalf("decode tools: %v", err)
	}
	var found bool
	for _, tool := range res.Tools {
		if tool.Name != "preview_mutations" {
			continue
		}
		found = true
		if !tool.Annotations.ReadOnlyHint || !tool.Annotations.IdempotentHint {
			t.Fatalf("expected readOnlyHint=true & idempotentHint=true, got %+v", tool.Annotations)
		}
		if tool.Annotations.DestructiveHint == nil || *tool.Annotations.DestructiveHint {
			t.Fatalf("expected destructiveHint=false, got %+v", tool.Annotations.DestructiveHint)
		}
		if tool.Annotations.OpenWorldHint == nil || !*tool.Annotations.OpenWorldHint {
			t.Fatalf("expected openWorldHint=true, got %+v", tool.Annotations.OpenWorldHint)
		}
	}
	if !found {
		t.Fatalf("preview_mutations missing from read-only tools/list")
	}

	// Read-only token can invoke preview_mutations successfully without mutating DB.
	before := snapshotMutationTables(t, h.srvDB)
	callRes, body := h.callTool(t, roTok, "preview_mutations", map[string]any{
		"group_id": groupID,
		"add_expenses": []map[string]any{
			{
				"payee":   "Trader Joe's",
				"amount":  "40.00",
				"paid_by": "me",
			},
		},
	})
	if callRes.IsError {
		t.Fatalf("expected isError=false for read-only caller, got body=%+v", body)
	}
	if body["dry_run"] != true {
		t.Fatalf("expected dry_run=true, got %+v", body)
	}
	after := snapshotMutationTables(t, h.srvDB)
	if before != after {
		t.Fatalf("preview_mutations mutated DB tables: before=%+v after=%+v", before, after)
	}
}

func TestMCPPreviewMutationsTopLevelValidation(t *testing.T) {
	h := newMCPTestHarness(t, []string{"alex@example.com", "sam@example.com"}, nil, 40)
	groupID := mustCreateGroup(t, h, h.alex.ID, "House", "USD", []string{h.sam.ID})
	privateGroup := mustCreateGroup(t, h, h.sam.ID, "Sam Only", "USD", nil)

	// Missing group_id (MCP SDK JSON schema validation returns isError=true plain text)
	missRec := h.postMCP(t, h.alexToken, "2025-11-25", map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "preview_mutations",
			"arguments": map[string]any{
				"add_expenses": []map[string]any{{"payee": "Coffee", "amount": "5.00", "paid_by": "me"}},
			},
		},
	}, nil)
	var missRPC jsonRPCResp
	if err := json.Unmarshal(missRec.Body.Bytes(), &missRPC); err != nil {
		t.Fatalf("decode missing group_id rpc: %v body=%s", err, missRec.Body.String())
	}
	var missRes mcpToolCallResp
	if err := json.Unmarshal(missRPC.Result, &missRes); err != nil {
		t.Fatalf("decode missing group_id result: %v raw=%s", err, string(missRPC.Result))
	}
	if !missRes.IsError {
		t.Fatalf("expected isError for missing group_id, got %+v", missRes)
	}

	// Empty operations
	res, body := h.callTool(t, h.alexToken, "preview_mutations", map[string]any{
		"group_id": groupID,
	})
	if !res.IsError {
		t.Fatalf("expected isError for empty ops, got %+v", body)
	}

	// >25 combined ops
	adds := make([]map[string]any, 20)
	for i := range adds {
		adds[i] = map[string]any{"payee": fmt.Sprintf("Shop %d", i), "amount": "1.00", "paid_by": "me"}
	}
	refunds := make([]map[string]any, 6)
	for i := range refunds {
		refunds[i] = map[string]any{"expense_id": fmt.Sprintf("e-%d", i), "mode": "full"}
	}
	res, body = h.callTool(t, h.alexToken, "preview_mutations", map[string]any{
		"group_id":     groupID,
		"add_expenses": adds,
		"add_refunds":  refunds,
	})
	if !res.IsError {
		t.Fatalf("expected isError for >25 combined ops, got %+v", body)
	}

	// Duplicate expense_id in update_expenses
	res, body = h.callTool(t, h.alexToken, "preview_mutations", map[string]any{
		"group_id": groupID,
		"update_expenses": []map[string]any{
			{"expense_id": "dup-id", "payee": "A"},
			{"expense_id": "dup-id", "payee": "B"},
		},
	})
	if !res.IsError {
		t.Fatalf("expected isError for duplicate update expense_id, got %+v", body)
	}

	// Non-member group
	res, body = h.callTool(t, h.alexToken, "preview_mutations", map[string]any{
		"group_id":     privateGroup,
		"add_expenses": []map[string]any{{"payee": "Coffee", "amount": "5.00", "paid_by": "me"}},
	})
	if !res.IsError {
		t.Fatalf("expected isError for non-member group, got %+v", body)
	}
}

func TestMCPPreviewMutationsAddExpensesAndNoFXCacheWrite(t *testing.T) {
	var fxCalls atomic.Int32
	fxServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fxCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"base":"JPY","quote":"USD","date":"2026-12-20","rate":0.0065}`)
	}))
	t.Cleanup(fxServer.Close)

	h := newMCPTestHarnessWithConfigure(t, []string{"alex@example.com", "sam@example.com"}, nil, 40, func(_ *sql.DB, q *sqlc.Queries, deps *Deps) {
		deps.FXService = fx.NewService(q, fx.WithBaseURL(fxServer.URL), fx.WithHTTPClient(fxServer.Client()))
	})
	groupID := mustCreateGroup(t, h, h.alex.ID, "Household", "USD", []string{h.sam.ID})

	// Configure a 60/40 percent default split.
	rec := mcpReqAs(t, h, h.alex.ID, http.MethodPatch, "/api/groups/"+groupID+"/default-split", map[string]any{
		"default_split_mode": "percent",
		"default_split_config": map[string]any{
			"percents": map[string]float64{
				h.alex.ID: 60,
				h.sam.ID:  40,
			},
		},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("update group default split: HTTP %d body=%s", rec.Code, rec.Body.String())
	}

	today := time.Now().UTC().Format("2006-01-02")
	oldDate := time.Now().UTC().AddDate(0, 0, -60).Format("2006-01-02")

	// Seed an out-of-window duplicate FIRST (settled to advance checkpoint before open items).
	oldExpID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Old Diner",
		"amount_minor":    5000,
		"expense_date":    oldDate,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
	})
	_ = mustSettle(t, h, h.sam.ID, groupID, h.sam.ID, h.alex.ID, 2500, oldDate)

	// Seed an in-window duplicate.
	_ = mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Blue Bottle",
		"amount_minor":    1200,
		"expense_date":    today,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
	})

	before := snapshotMutationTables(t, h.srvDB)

	callRes, body := h.callTool(t, h.alexToken, "preview_mutations", map[string]any{
		"group_id": groupID,
		"add_expenses": []map[string]any{
			// 0: valid equal
			{"payee": "Market", "amount": "20.00", "paid_by": "me", "split_mode": "equal", "date": today},
			// 1: valid itemized with category_breakdown
			{
				"payee":      "Target",
				"paid_by":    "me",
				"split_mode": "itemized",
				"category":   "Groceries",
				"tax":        "1.00",
				"items": []map[string]any{
					{"name": "Milk", "amount": "5.00", "assigned_to": []string{"alex", "sam"}, "category": "Groceries"},
					{"name": "Game", "amount": "10.00", "assigned_to": []string{"sam"}, "category": "Entertainment"},
				},
			},
			// 2: valid negative proportional item (coupon)
			{
				"payee":      "Costco",
				"paid_by":    "me",
				"split_mode": "itemized",
				"items": []map[string]any{
					{"name": "Paper Towels", "amount": "20.00", "assigned_to": []string{"alex", "sam"}},
					{"name": "Instant Rebate", "amount": "-4.00", "allocation_mode": "proportional"},
				},
			},
			// 3: valid FX with manual override
			{"payee": "Tokyo Ramen", "amount": "1500", "currency": "JPY", "fx_rate": "0.007", "fx_rate_date": "2026-12-20", "paid_by": "me", "split_mode": "equal", "date": "2026-12-20"},
			// 4: valid FX with live provider (must NOT persist to fx_rates!)
			{"payee": "Sushi Bar", "amount": "2000", "currency": "JPY", "paid_by": "me", "split_mode": "equal", "date": "2026-12-20"},
			// 5: valid default split (60/40)
			{"payee": "Utilities", "amount": "100.00", "paid_by": "me", "date": today},
			// 6: invalid ValidateItemsTotal (sum mismatch)
			{
				"payee":      "Broken Receipt",
				"amount":     "30.00",
				"paid_by":    "me",
				"split_mode": "itemized",
				"items": []map[string]any{
					{"name": "Item", "amount": "10.00", "assigned_to": []string{"alex"}},
				},
			},
			// 7: invalid category
			{"payee": "Mystery", "amount": "15.00", "paid_by": "me", "category": "NotARealCategory"},
			// 8: possible_duplicate (in-window)
			{"payee": "Blue Bottle", "amount": "12.00", "paid_by": "me", "date": today},
			// 9: possible_duplicate (out-of-window match must be redacted!)
			{"payee": "Old Diner", "amount": "50.00", "paid_by": "me", "date": oldDate},
		},
	})
	if callRes.IsError {
		t.Fatalf("expected isError=false for dry-run report, got body=%+v", body)
	}
	if fxCalls.Load() != 1 {
		t.Fatalf("expected 1 uncached FX fetch for live preview, got %d", fxCalls.Load())
	}

	after := snapshotMutationTables(t, h.srvDB)
	if before != after {
		t.Fatalf("preview_mutations mutated DB (including fx_rates!): before=%+v after=%+v", before, after)
	}

	sum := body["summary"].(map[string]any)
	if int(sum["total"].(float64)) != 10 ||
		int(sum["valid"].(float64)) != 6 ||
		int(sum["possible_duplicate"].(float64)) != 2 ||
		int(sum["invalid"].(float64)) != 2 {
		t.Fatalf("unexpected summary: %+v", sum)
	}

	adds := body["add_expenses"].([]any)
	entry := func(i int) map[string]any { return adds[i].(map[string]any) }

	// 0: equal
	if entry(0)["status"] != "valid" {
		t.Fatalf("entry 0 expected valid, got %+v", entry(0))
	}
	// 1: itemized + category_breakdown
	c1 := entry(1)["computed"].(map[string]any)
	if int64(c1["amount_minor"].(float64)) != 1600 {
		t.Fatalf("entry 1 amount_minor=%v, want 1600", c1["amount_minor"])
	}
	if len(c1["category_breakdown"].([]any)) != 2 {
		t.Fatalf("entry 1 expected 2 category_breakdown entries, got %+v", c1["category_breakdown"])
	}
	// 2: negative proportional
	c2 := entry(2)["computed"].(map[string]any)
	if int64(c2["amount_minor"].(float64)) != 1600 {
		t.Fatalf("entry 2 amount_minor=%v, want 1600 (20 - 4)", c2["amount_minor"])
	}
	// 3: manual FX
	c3 := entry(3)["computed"].(map[string]any)
	if int64(c3["amount_minor"].(float64)) != 1050 || c3["fx_source"] != "manual" {
		t.Fatalf("entry 3 unexpected FX computed: %+v", c3)
	}
	// 4: live FX
	c4 := entry(4)["computed"].(map[string]any)
	if int64(c4["amount_minor"].(float64)) != 1300 || c4["fx_source"] != "frankfurter_v2" {
		t.Fatalf("entry 4 unexpected live FX computed: %+v", c4)
	}
	// 5: default split
	c5 := entry(5)["computed"].(map[string]any)
	if c5["default_split_applied"] != true || c5["split_mode"] != "percent" {
		t.Fatalf("entry 5 expected default_split_applied=true & percent, got %+v", c5)
	}
	// 6: invalid items total
	if entry(6)["status"] != "invalid" {
		t.Fatalf("entry 6 expected invalid, got %+v", entry(6))
	}
	// 7: invalid category
	if entry(7)["status"] != "invalid" {
		t.Fatalf("entry 7 expected invalid, got %+v", entry(7))
	}
	// 8: in-window duplicate
	if entry(8)["status"] != "possible_duplicate" || len(entry(8)["matches"].([]any)) == 0 {
		t.Fatalf("entry 8 expected possible_duplicate with matches, got %+v", entry(8))
	}
	// 9: out-of-window duplicate must be strictly redacted!
	if entry(9)["status"] != "possible_duplicate" {
		t.Fatalf("entry 9 expected possible_duplicate, got %+v", entry(9))
	}
	raw9, _ := json.Marshal(entry(9)["matches"])
	if strings.Contains(string(raw9), oldExpID) || strings.Contains(string(raw9), "Old Diner") {
		t.Fatalf("entry 9 leaked out-of-window duplicate info: %s", string(raw9))
	}
	if !strings.Contains(string(raw9), `"outside_mcp_window":true`) {
		t.Fatalf("entry 9 missing outside_mcp_window redaction: %s", string(raw9))
	}
}

func TestMCPPreviewMutationsUpdateExpensesAndWindowPrivacy(t *testing.T) {
	h := newMCPTestHarness(t, []string{"alex@example.com", "sam@example.com"}, nil, 40)
	groupID := mustCreateGroup(t, h, h.alex.ID, "House", "USD", []string{h.sam.ID})

	// Set a non-equal default split for use_default_split test.
	rec := mcpReqAs(t, h, h.alex.ID, http.MethodPatch, "/api/groups/"+groupID+"/default-split", map[string]any{
		"default_split_mode": "percent",
		"default_split_config": map[string]any{
			"percents": map[string]float64{
				h.alex.ID: 70,
				h.sam.ID:  30,
			},
		},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("update group default split: HTTP %d body=%s", rec.Code, rec.Body.String())
	}

	today := time.Now().UTC().Format("2006-01-02")
	oldDate := time.Now().UTC().AddDate(0, 0, -90).Format("2006-01-02")

	// Out-of-window expense for zero-leakage check (settle full balance FIRST to stamp old checkpoint).
	secretOldID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Secret Vintage Store",
		"amount_minor":    9999,
		"expense_date":    oldDate,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
	})
	_ = mustSettle(t, h, h.sam.ID, groupID, h.sam.ID, h.alex.ID, 4999, oldDate)

	// Settled-but-in-window expense for will_create_adjustment: true (settle full balance to stamp checkpoint).
	settledRecentID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Recent Dinner",
		"amount_minor":    6000,
		"expense_date":    today,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
	})
	_ = mustSettle(t, h, h.sam.ID, groupID, h.sam.ID, h.alex.ID, 3000, today)

	// Open expense for diff / no_op / tags_add / metadata_set / use_default_split.
	openExpID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Grocery Store",
		"amount_minor":    4000,
		"expense_date":    today,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
		"tags":            []string{"weekly"},
		"metadata":        map[string]string{"order_id": "123"},
	})

	// Itemized expense with active items-mode refund (protects item.id and amount floor).
	itemExpID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Online Shop",
		"amount_minor":    5000,
		"expense_date":    today,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "itemized",
		"items": []map[string]any{
			{"name": "Shirt", "amount_minor": 3000, "quantity": 1, "assigned_user_ids": []string{h.alex.ID}},
			{"name": "Hat", "amount_minor": 2000, "quantity": 1, "assigned_user_ids": []string{h.sam.ID}},
		},
	})
	items := mustListExpenseItems(t, h, h.alex.ID, groupID, itemExpID)
	shirtID := items[0].ID
	if items[0].Name != "Shirt" {
		shirtID = items[1].ID
	}
	rRec := mcpReqAs(t, h, h.alex.ID, http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses/%s/refunds", groupID, itemExpID), map[string]any{
		"mode":        "items",
		"refund_date": today,
		"items":       []map[string]any{{"expense_item_id": shirtID, "quantity": 1}},
	})
	if rRec.Code != http.StatusCreated && rRec.Code != http.StatusOK {
		t.Fatalf("create item refund: HTTP %d body=%s", rRec.Code, rRec.Body.String())
	}

	before := snapshotMutationTables(t, h.srvDB)

	newPayee := "Corner Market"
	samePayee := "Grocery Store"
	callRes, body := h.callTool(t, h.alexToken, "preview_mutations", map[string]any{
		"group_id": groupID,
		"update_expenses": []map[string]any{
			// 0: valid patch with tags_add, metadata_set, use_default_split, payee change
			{
				"expense_id":        openExpID,
				"payee":             newPayee,
				"tags_add":          []string{"pantry"},
				"metadata_set":      map[string]string{"store": "downtown"},
				"use_default_split": true,
			},
			// 1: settled in-window edit -> will_create_adjustment: true
			{
				"expense_id": settledRecentID,
				"amount":     "80.00",
			},
			// 2: missing item.id rejected when active items-mode refund exists
			{
				"expense_id": itemExpID,
				"items": []map[string]any{
					{"name": "Shirt", "amount": "30.00", "quantity": 1, "assigned_to": []string{"alex"}},
					{"name": "Hat", "amount": "20.00", "quantity": 1, "assigned_to": []string{"sam"}},
				},
			},
			// 3: out-of-window zero-leakage (even with invalid amount!)
			{
				"expense_id": secretOldID,
				"amount":     "not-a-number",
			},
		},
	})
	if callRes.IsError {
		t.Fatalf("expected isError=false, got body=%+v", body)
	}

	updates := body["update_expenses"].([]any)
	u0 := updates[0].(map[string]any)
	if u0["status"] != "valid" {
		t.Fatalf("u0 expected valid, got %+v", u0)
	}
	diff0 := u0["diff"].(map[string]any)
	if _, ok := diff0["payee"]; !ok {
		t.Fatalf("u0 diff missing payee: %+v", diff0)
	}
	if _, ok := diff0["tags"]; !ok {
		t.Fatalf("u0 diff missing tags: %+v", diff0)
	}
	if _, ok := diff0["metadata"]; !ok {
		t.Fatalf("u0 diff missing metadata: %+v", diff0)
	}
	if _, ok := diff0["split_mode"]; !ok {
		t.Fatalf("u0 diff missing split_mode: %+v", diff0)
	}
	c0 := u0["computed"].(map[string]any)
	meta0 := c0["metadata"].(map[string]any)
	if meta0["order_id"] != "123" || meta0["store"] != "downtown" {
		t.Fatalf("u0 expected merged metadata, got %+v", meta0)
	}

	u1 := updates[1].(map[string]any)
	if u1["status"] != "valid" || u1["will_create_adjustment"] != true {
		t.Fatalf("u1 expected valid & will_create_adjustment=true, got %+v", u1)
	}

	u2 := updates[2].(map[string]any)
	if u2["status"] != "invalid" || !strings.Contains(fmt.Sprint(u2["message"]), "refunded") {
		t.Fatalf("u2 expected invalid refund protection error, got %+v", u2)
	}

	u3 := updates[3].(map[string]any)
	if u3["status"] != "outside_mcp_window" {
		t.Fatalf("u3 expected outside_mcp_window, got %+v", u3)
	}
	rawU3, _ := json.Marshal(u3)
	if strings.Contains(string(rawU3), "Secret Vintage Store") || strings.Contains(string(rawU3), "9999") || strings.Contains(string(rawU3), "diff") || strings.Contains(string(rawU3), "computed") {
		t.Fatalf("u3 leaked out-of-window expense fields: %s", string(rawU3))
	}

	if after1 := snapshotMutationTables(t, h.srvDB); before != after1 {
		t.Fatalf("first preview_mutations update mutated DB: before=%+v after=%+v", before, after1)
	}

	// Equal-split expense with partial refund for refund-floor rejection test.
	floorExpID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Furniture Outlet",
		"amount_minor":    5000,
		"expense_date":    today,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
	})
	fRec := mcpReqAs(t, h, h.alex.ID, http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses/%s/refunds", groupID, floorExpID), map[string]any{
		"mode":         "proportional",
		"amount_minor": 3000,
		"refund_date":  today,
	})
	if fRec.Code != http.StatusCreated && fRec.Code != http.StatusOK {
		t.Fatalf("create partial refund for floor check: HTTP %d body=%s", fRec.Code, fRec.Body.String())
	}
	before = snapshotMutationTables(t, h.srvDB)

	// Second call checks no_op and lowering amount below refunded total.
	callRes2, body2 := h.callTool(t, h.alexToken, "preview_mutations", map[string]any{
		"group_id": groupID,
		"update_expenses": []map[string]any{
			{"expense_id": openExpID, "payee": samePayee},
			{"expense_id": floorExpID, "amount": "10.00"},
		},
	})
	if callRes2.IsError {
		t.Fatalf("expected isError=false, got body=%+v", body2)
	}
	updates2 := body2["update_expenses"].([]any)
	if updates2[0].(map[string]any)["status"] != "no_op" {
		t.Fatalf("expected no_op, got %+v", updates2[0])
	}
	if updates2[1].(map[string]any)["status"] != "invalid" || !strings.Contains(fmt.Sprint(updates2[1].(map[string]any)["message"]), "already refunded") {
		t.Fatalf("expected invalid lowering below refunded total, got %+v", updates2[1])
	}

	after := snapshotMutationTables(t, h.srvDB)
	if before != after {
		t.Fatalf("preview_mutations update mutated DB: before=%+v after=%+v", before, after)
	}
}

func TestMCPPreviewMutationsAddRefunds(t *testing.T) {
	h := newMCPTestHarness(t, []string{"alex@example.com", "sam@example.com"}, nil, 40)
	groupID := mustCreateGroup(t, h, h.alex.ID, "House", "USD", []string{h.sam.ID})
	today := time.Now().UTC().Format("2006-01-02")
	oldDate := time.Now().UTC().AddDate(0, 0, -90).Format("2006-01-02")

	// Out-of-window expense (create and settle FIRST so checkpoint hides it outside mcp_window).
	oldExpID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Old Secret Merchant",
		"amount_minor":    8000,
		"expense_date":    oldDate,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
	})
	_ = mustSettle(t, h, h.sam.ID, groupID, h.sam.ID, h.alex.ID, 4000, oldDate)

	// Unrefunded expense for valid full/proportional/custom preview.
	fullExpID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Furniture Co",
		"amount_minor":    10000,
		"expense_date":    today,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
	})

	// Itemized expense for valid items refund preview.
	itemExpID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Hardware Store",
		"amount_minor":    4000,
		"expense_date":    today,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "itemized",
		"items": []map[string]any{
			{"name": "Drill", "amount_minor": 3000, "quantity": 1, "assigned_user_ids": []string{h.alex.ID, h.sam.ID}},
			{"name": "Bits", "amount_minor": 1000, "quantity": 1, "assigned_user_ids": []string{h.sam.ID}},
		},
	})
	items := mustListExpenseItems(t, h, h.alex.ID, groupID, itemExpID)
	bitsID := items[0].ID
	if items[0].Name != "Bits" {
		bitsID = items[1].ID
	}

	// Expense with an existing partial refund (tests full-refund conflict and cap check).
	partialExpID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Airline",
		"amount_minor":    5000,
		"expense_date":    today,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
	})
	rRec := mcpReqAs(t, h, h.alex.ID, http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses/%s/refunds", groupID, partialExpID), map[string]any{
		"mode":         "proportional",
		"amount_minor": 2000,
		"refund_date":  today,
	})
	if rRec.Code != http.StatusCreated && rRec.Code != http.StatusOK {
		t.Fatalf("seed partial refund: HTTP %d body=%s", rRec.Code, rRec.Body.String())
	}

	before := snapshotMutationTables(t, h.srvDB)

	callRes, body := h.callTool(t, h.alexToken, "preview_mutations", map[string]any{
		"group_id": groupID,
		"add_refunds": []map[string]any{
			// 0: valid full
			{"expense_id": fullExpID, "mode": "full"},
			// 1: valid proportional
			{"expense_id": fullExpID, "mode": "proportional", "amount": "25.00"},
			// 2: valid items
			{"expense_id": itemExpID, "mode": "items", "items": []map[string]any{{"expense_item_id": bitsID, "quantity": 1}}},
			// 3: valid custom
			{
				"expense_id": fullExpID,
				"mode":       "custom",
				"amount":     "30.00",
				"custom_credits": []map[string]any{
					{"member": "alex", "amount": "10.00"},
					{"member": "sam", "amount": "20.00"},
				},
			},
			// 4: invalid full refund when partial exists
			{"expense_id": partialExpID, "mode": "full"},
			// 5: invalid exceeding remaining refundable cap ($30 remaining)
			{"expense_id": partialExpID, "mode": "proportional", "amount": "35.00"},
			// 6: outside_mcp_window zero-leakage
			{"expense_id": oldExpID, "mode": "full"},
		},
	})
	if callRes.IsError {
		t.Fatalf("expected isError=false, got body=%+v", body)
	}

	after := snapshotMutationTables(t, h.srvDB)
	if before != after {
		t.Fatalf("preview_mutations refunds mutated DB: before=%+v after=%+v", before, after)
	}

	sum := body["summary"].(map[string]any)
	if int(sum["total"].(float64)) != 7 ||
		int(sum["valid"].(float64)) != 4 ||
		int(sum["invalid"].(float64)) != 2 ||
		int(sum["outside_mcp_window"].(float64)) != 1 {
		t.Fatalf("unexpected summary: %+v", sum)
	}

	refs := body["add_refunds"].([]any)
	r0 := refs[0].(map[string]any)["computed"].(map[string]any)
	if int64(r0["amount_minor"].(float64)) != 10000 || int64(r0["remaining_refundable_after_minor"].(float64)) != 0 {
		t.Fatalf("r0 unexpected full refund computed: %+v", r0)
	}
	r1 := refs[1].(map[string]any)["computed"].(map[string]any)
	if int64(r1["amount_minor"].(float64)) != 2500 || int64(r1["remaining_refundable_after_minor"].(float64)) != 7500 {
		t.Fatalf("r1 unexpected proportional refund computed: %+v", r1)
	}
	r2 := refs[2].(map[string]any)["computed"].(map[string]any)
	if int64(r2["amount_minor"].(float64)) != 1000 || len(r2["refunded_items"].([]any)) != 1 {
		t.Fatalf("r2 unexpected items refund computed: %+v", r2)
	}
	r3 := refs[3].(map[string]any)["computed"].(map[string]any)
	if int64(r3["amount_minor"].(float64)) != 3000 || len(r3["credits"].([]any)) != 2 {
		t.Fatalf("r3 unexpected custom refund computed: %+v", r3)
	}
	if refs[4].(map[string]any)["status"] != "invalid" {
		t.Fatalf("r4 expected invalid full-with-partial conflict, got %+v", refs[4])
	}
	if refs[5].(map[string]any)["status"] != "invalid" {
		t.Fatalf("r5 expected invalid cap exceeded, got %+v", refs[5])
	}
	r6 := refs[6].(map[string]any)
	if r6["status"] != "outside_mcp_window" {
		t.Fatalf("r6 expected outside_mcp_window, got %+v", r6)
	}
	rawR6, _ := json.Marshal(r6)
	if strings.Contains(string(rawR6), "Old Secret Merchant") || strings.Contains(string(rawR6), "8000") || strings.Contains(string(rawR6), "computed") {
		t.Fatalf("r6 leaked out-of-window expense fields: %s", string(rawR6))
	}
}
