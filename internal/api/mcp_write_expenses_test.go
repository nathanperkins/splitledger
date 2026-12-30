package api

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/nathanperkins/splitledger/internal/db/sqlc"
)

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

func TestMCPEqualDefaultUseDefaultSplitAndCallerAliases(t *testing.T) {
	ctx := context.Background()
	h := newMCPTestHarness(t, []string{"alex@example.com", "sam@example.com", "pat@example.com"}, nil, 40)
	pat := seedInternalTestUser(t, ctx, h.queries, "u_pat", "pat@example.com", "Pat", "")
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
