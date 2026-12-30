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

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/fx"
)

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
	today := time.Now().UTC().Format("2006-01-02")

	var fxHits atomic.Int32
	h := newMCPTestHarnessWithConfigure(t, []string{"alex@example.com", "sam@example.com"}, nil, 40, func(sqlDB *sql.DB, queries *sqlc.Queries, deps *Deps) {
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
		deps.FXService = fx.NewService(queries, fx.WithBaseURL(fxServer.URL))
	})
	alex, sam, rwTok := h.alex, h.sam, h.alexToken
	_, roTok := seedOAuthGrant(t, h.queries, h.clientID, alex.ID, "ledger:read", time.Now().UTC().Add(time.Hour))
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
	h := newMCPTestHarnessWithConfigure(t, []string{"alex@example.com", "sam@example.com"}, nil, 40, func(_ *sql.DB, queries *sqlc.Queries, deps *Deps) {
		fxServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			fxHits.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprintf(w, `{"base":"JPY","quote":"USD","date":%q,"rate":0.01}`, today)
		}))
		t.Cleanup(fxServer.Close)
		deps.FXService = fx.NewService(queries, fx.WithBaseURL(fxServer.URL))
	})
	alex, sam, rwTok := h.alex, h.sam, h.alexToken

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
	privRow, err := h.queries.GetExpenseInGroup(ctx, sqlc.GetExpenseInGroupParams{ID: privateExpID, GroupID: privateGroup})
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
	srv := &server{deps: Deps{DB: h.srvDB, Queries: h.queries}}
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
