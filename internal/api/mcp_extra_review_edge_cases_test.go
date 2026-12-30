package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
)

func TestMCPExtraReviewEdgeCases(t *testing.T) {
	t.Run("list_activity_events_fail_closed_edge_cases", func(t *testing.T) {
		ctx := context.Background()
		h := newMCPTestHarness(t, []string{"alex@example.com", "sam@example.com"}, nil, 40)
		groupID := mustCreateGroup(t, h, h.alex.ID, "Household", "USD", []string{h.sam.ID})

		oldDate := time.Now().UTC().AddDate(0, 0, -60).Format("2006-01-02")
		settleDate := time.Now().UTC().AddDate(0, 0, -5).Format("2006-01-02")
		recentDate := time.Now().UTC().AddDate(0, 0, -2).Format("2006-01-02")

		oldExpID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
			"payee":           "Secret Old Internet",
			"expense_date":    oldDate,
			"amount_minor":    6000,
			"paid_by_user_id": h.alex.ID,
			"split_mode":      "equal",
		})
		mustSettle(t, h, h.alex.ID, groupID, h.sam.ID, h.alex.ID, 3000, settleDate)

		recentExpID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
			"payee":           "Recent Coffee",
			"expense_date":    recentDate,
			"amount_minor":    1000,
			"paid_by_user_id": h.alex.ID,
			"split_mode":      "equal",
		})

		nowTS := db.NowRFC3339()
		logs := []sqlc.CreateActivityLogParams{
			{
				ID:          "act_rec_created_hidden_src",
				GroupID:     groupID,
				EntityType:  "recurring",
				EntityID:    "rec_1",
				Action:      "recurring_created",
				ActorUserID: h.alex.ID,
				Summary:     "Alex created recurring rule from Secret Old Internet",
				AfterJson:   sql.NullString{String: fmt.Sprintf(`{"source_expense_id":%q}`, oldExpID), Valid: true},
				CreatedAt:   nowTS,
			},
			{
				ID:          "act_rec_linked_malformed",
				GroupID:     groupID,
				EntityType:  "recurring",
				EntityID:    "rec_1",
				Action:      "recurring_linked",
				ActorUserID: h.alex.ID,
				Summary:     "Alex linked recurring rule malformed",
				AfterJson:   sql.NullString{String: `{not-valid-json`, Valid: true},
				CreatedAt:   nowTS,
			},
			{
				ID:          "act_refund_missing_id",
				GroupID:     groupID,
				EntityType:  "expense",
				EntityID:    recentExpID,
				Action:      "refund_created",
				ActorUserID: h.alex.ID,
				Summary:     "Alex recorded refund without refund_id",
				AfterJson:   sql.NullString{String: `{"amount_minor":500}`, Valid: true},
				CreatedAt:   nowTS,
			},
		}
		for _, p := range logs {
			if _, err := h.queries.CreateActivityLog(ctx, p); err != nil {
				t.Fatalf("seed activity log %s: %v", p.ID, err)
			}
		}

		res, body := h.callTool(t, h.alexToken, "list_activity_events", map[string]any{
			"group_id": groupID,
			"limit":    50,
		})
		if res.IsError {
			t.Fatalf("list_activity_events failed: %+v", body)
		}
		raw := res.Content[0].Text
		for _, hidden := range []string{"act_rec_created_hidden_src", "act_rec_linked_malformed", "act_refund_missing_id", "Secret Old Internet"} {
			if strings.Contains(raw, hidden) {
				t.Fatalf("list_activity_events failed to fail-closed on %q: %s", hidden, raw)
			}
		}
	})

	t.Run("update_and_delete_refunds_window_custom_and_deleted_parent", func(t *testing.T) {
		ctx := context.Background()
		h := newMCPTestHarness(t, []string{"alex@example.com", "sam@example.com"}, nil, 40)
		groupID := mustCreateGroup(t, h, h.alex.ID, "Household", "USD", []string{h.sam.ID})

		oldDate := time.Now().UTC().AddDate(0, 0, -60).Format("2006-01-02")
		settleDate := time.Now().UTC().AddDate(0, 0, -5).Format("2006-01-02")
		recentDate := time.Now().UTC().AddDate(0, 0, -2).Format("2006-01-02")

		// 1. Settled out-of-window refund under an adjustment-lifted visible parent returns outside_mcp_window
		// with group ledger URL (never leaking hidden parent expense URL).
		oldExpID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
			"payee":           "Old Hotel",
			"expense_date":    oldDate,
			"amount_minor":    20000,
			"paid_by_user_id": h.alex.ID,
			"split_mode":      "equal",
		})
		oldRfRec := h.apiPost(t, h.alex.ID, fmt.Sprintf("/api/groups/%s/expenses/%s/refunds", groupID, oldExpID), map[string]any{
			"mode":         "proportional",
			"amount_minor": 4000,
			"status":       "confirmed",
			"refund_date":  oldDate,
			"description":  "Old Settled Refund",
		})
		if oldRfRec.Code != http.StatusOK && oldRfRec.Code != http.StatusCreated {
			t.Fatalf("seed old refund: %d %s", oldRfRec.Code, oldRfRec.Body.String())
		}
		oldRfID := mustExtractJSONField(t, oldRfRec.Body.Bytes(), "id")
		mustSettle(t, h, h.alex.ID, groupID, h.sam.ID, h.alex.ID, 8000, settleDate)

		// Lift oldExpID into caller's open cycle by editing it via REST so it gets an open post-settlement adjustment.
		patchBody, _ := json.Marshal(map[string]any{"amount_minor": 22000})
		patchReq := httptest.NewRequest(http.MethodPatch, fmt.Sprintf("/api/groups/%s/expenses/%s", groupID, oldExpID), strings.NewReader(string(patchBody)))
		patchReq.Host = "ledger.example.com"
		patchReq.Header.Set("Content-Type", "application/json")
		patchReq.AddCookie(h.sessionCookie(t, h.alex.ID))
		patchRec := httptest.NewRecorder()
		h.router.ServeHTTP(patchRec, patchReq)
		if patchRec.Code != http.StatusOK {
			t.Fatalf("post-settlement edit failed: %d %s", patchRec.Code, patchRec.Body.String())
		}

		wantLedgerURL := fmt.Sprintf("%s/groups/%s/ledger", testMCPPublicURL, groupID)
		updOldRes, updOldBody := h.callTool(t, h.alexToken, "update_refunds", map[string]any{
			"group_id": groupID,
			"updates":  []map[string]any{{"refund_id": oldRfID, "note": "should fail window"}},
		})
		if !updOldRes.IsError || updOldBody["status"] != "outside_mcp_window" {
			t.Fatalf("update_refunds expected isError=true status=outside_mcp_window, got isError=%v body=%+v", updOldRes.IsError, updOldBody)
		}
		u0 := updOldBody["results"].([]any)[0].(map[string]any)
		if u0["status"] != "outside_mcp_window" || u0["url"] != wantLedgerURL {
			t.Fatalf("expected outside_mcp_window with ledger url %s, got %+v", wantLedgerURL, u0)
		}
		delOldRes, delOldBody := h.callTool(t, h.alexToken, "delete_refunds", map[string]any{
			"group_id":   groupID,
			"refund_ids": []string{oldRfID},
		})
		if !delOldRes.IsError || delOldBody["status"] != "outside_mcp_window" {
			t.Fatalf("delete_refunds expected isError=true status=outside_mcp_window, got isError=%v body=%+v", delOldRes.IsError, delOldBody)
		}
		d0 := delOldBody["results"].([]any)[0].(map[string]any)
		if d0["status"] != "outside_mcp_window" || d0["url"] != wantLedgerURL {
			t.Fatalf("expected delete_refunds outside_mcp_window with ledger url %s, got %+v", wantLedgerURL, d0)
		}

		// 2. custom_credits valid update, amount mismatch (422), duplicate member (validation_error),
		// and full/items mode amount rejection (422).
		expID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
			"payee":           "Hardware Store",
			"expense_date":    recentDate,
			"amount_minor":    10000,
			"paid_by_user_id": h.alex.ID,
			"split_mode":      "equal",
		})
		addCustRes, addCustBody := h.callTool(t, h.alexToken, "add_refunds", map[string]any{
			"group_id": groupID,
			"refunds": []map[string]any{{
				"expense_id": expID,
				"mode":       "custom",
				"amount":     "20.00",
				"date":       recentDate,
				"custom_credits": []map[string]any{
					{"member": "Alex", "amount": "5.00"},
					{"member": "Sam", "amount": "15.00"},
				},
			}},
		})
		if addCustRes.IsError {
			t.Fatalf("add custom refund failed: %+v", addCustBody)
		}
		custRfID := addCustBody["results"].([]any)[0].(map[string]any)["refund_id"].(string)

		// Valid custom_credits update (omitting amount -> sums via big.Int to $25.00).
		okCustRes, okCustBody := h.callTool(t, h.alexToken, "update_refunds", map[string]any{
			"group_id": groupID,
			"updates": []map[string]any{{
				"refund_id": custRfID,
				"custom_credits": []map[string]any{
					{"member": "Alex", "amount": "10.00"},
					{"member": "Sam", "amount": "15.00"},
				},
			}},
		})
		if okCustRes.IsError {
			t.Fatalf("valid custom_credits update failed: %+v", okCustBody)
		}
		okCustR0 := okCustBody["results"].([]any)[0].(map[string]any)
		if okCustR0["status"] != "updated" || int64(okCustR0["refund"].(map[string]any)["amount_minor"].(float64)) != 2500 {
			t.Fatalf("expected custom_credits sum=2500, got %+v", okCustR0)
		}

		// Mismatched amount vs custom_credits sum -> validation_error (422).
		misRes, misBody := h.callTool(t, h.alexToken, "update_refunds", map[string]any{
			"group_id": groupID,
			"updates": []map[string]any{{
				"refund_id": custRfID,
				"amount":    "30.00",
				"custom_credits": []map[string]any{
					{"member": "Alex", "amount": "10.00"},
					{"member": "Sam", "amount": "15.00"},
				},
			}},
		})
		if !misRes.IsError || misBody["status"] != "failed" {
			t.Fatalf("mismatched custom_credits expected isError=true status=failed, got isError=%v body=%+v", misRes.IsError, misBody)
		}
		if misR0 := misBody["results"].([]any)[0].(map[string]any); misR0["status"] != "failed" || misR0["error"] != "validation_error" {
			t.Fatalf("expected validation_error on custom_credits sum mismatch, got %+v", misR0)
		}

		// Duplicate member in custom_credits -> validation_error.
		dupMemRes, dupMemBody := h.callTool(t, h.alexToken, "update_refunds", map[string]any{
			"group_id": groupID,
			"updates": []map[string]any{{
				"refund_id": custRfID,
				"custom_credits": []map[string]any{
					{"member": "Alex", "amount": "5.00"},
					{"member": "Alex", "amount": "5.00"},
				},
			}},
		})
		if !dupMemRes.IsError || dupMemBody["status"] != "failed" {
			t.Fatalf("dup member custom_credits expected per-item failure, got %+v", dupMemBody)
		}
		if dmR0 := dupMemBody["results"].([]any)[0].(map[string]any); dmR0["status"] != "failed" || dmR0["error"] != "validation_error" {
			t.Fatalf("expected validation_error on duplicate member in custom_credits, got %+v", dmR0)
		}

		// Full-mode refund rejects direct amount edit (422 -> validation_error).
		fullExpID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
			"payee":           "Bookshop",
			"expense_date":    recentDate,
			"amount_minor":    3000,
			"paid_by_user_id": h.alex.ID,
			"split_mode":      "equal",
		})
		addFullRes, addFullBody := h.callTool(t, h.alexToken, "add_refunds", map[string]any{
			"group_id": groupID,
			"refunds":  []map[string]any{{"expense_id": fullExpID, "mode": "full", "date": recentDate}},
		})
		if addFullRes.IsError {
			t.Fatalf("add full refund failed: %+v", addFullBody)
		}
		fullRfID := addFullBody["results"].([]any)[0].(map[string]any)["refund_id"].(string)
		fullAmtRes, fullAmtBody := h.callTool(t, h.alexToken, "update_refunds", map[string]any{
			"group_id": groupID,
			"updates":  []map[string]any{{"refund_id": fullRfID, "amount": "10.00"}},
		})
		if !fullAmtRes.IsError || fullAmtBody["status"] != "failed" {
			t.Fatalf("full refund amount update expected per-item error, got %+v", fullAmtBody)
		}
		if faR0 := fullAmtBody["results"].([]any)[0].(map[string]any); faR0["status"] != "failed" || faR0["error"] != "validation_error" {
			t.Fatalf("expected validation_error for amount edit on full refund, got %+v", faR0)
		}

		// Items-mode refund also rejects direct amount edit (422 -> validation_error).
		itemizedAddRes, itemizedAddBody := h.callTool(t, h.alexToken, "add_expenses", map[string]any{
			"group_id": groupID,
			"expenses": []map[string]any{{
				"payee":      "Grocery Items",
				"date":       recentDate,
				"paid_by":    "Alex",
				"split_mode": "itemized",
				"items": []map[string]any{
					{"name": "Milk", "amount": "5.00", "quantity": 1, "assigned_to": []string{"Alex", "Sam"}},
					{"name": "Eggs", "amount": "6.00", "quantity": 1, "assigned_to": []string{"Sam"}},
				},
			}},
		})
		if itemizedAddRes.IsError {
			t.Fatalf("add itemized expense failed: %+v", itemizedAddBody)
		}
		itemizedExp := itemizedAddBody["results"].([]any)[0].(map[string]any)["expense"].(map[string]any)
		itemizedExpID := itemizedExp["id"].(string)
		milkItemID := itemizedExp["items"].([]any)[0].(map[string]any)["id"].(string)
		addItemsRfRes, addItemsRfBody := h.callTool(t, h.alexToken, "add_refunds", map[string]any{
			"group_id": groupID,
			"refunds": []map[string]any{{
				"expense_id": itemizedExpID,
				"mode":       "items",
				"date":       recentDate,
				"items":      []map[string]any{{"expense_item_id": milkItemID, "quantity": 1}},
			}},
		})
		if addItemsRfRes.IsError {
			t.Fatalf("add items refund failed: %+v", addItemsRfBody)
		}
		itemsRfID := addItemsRfBody["results"].([]any)[0].(map[string]any)["refund_id"].(string)
		itemsAmtRes, itemsAmtBody := h.callTool(t, h.alexToken, "update_refunds", map[string]any{
			"group_id": groupID,
			"updates":  []map[string]any{{"refund_id": itemsRfID, "amount": "3.00"}},
		})
		if !itemsAmtRes.IsError || itemsAmtBody["status"] != "failed" {
			t.Fatalf("items refund amount update expected per-item error, got %+v", itemsAmtBody)
		}
		if iaR0 := itemsAmtBody["results"].([]any)[0].(map[string]any); iaR0["status"] != "failed" || iaR0["error"] != "validation_error" {
			t.Fatalf("expected validation_error for amount edit on items refund, got %+v", iaR0)
		}

		// 3. pending -> confirmed on a soft-deleted parent returns conflict (409).
		delParentExpID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
			"payee":           "Cancelled Order",
			"expense_date":    recentDate,
			"amount_minor":    4000,
			"paid_by_user_id": h.alex.ID,
			"split_mode":      "equal",
		})
		pendRes, pendBody := h.callTool(t, h.alexToken, "add_refunds", map[string]any{
			"group_id": groupID,
			"refunds": []map[string]any{{
				"expense_id": delParentExpID,
				"mode":       "proportional",
				"amount":     "10.00",
				"status":     "pending",
				"date":       recentDate,
			}},
		})
		if pendRes.IsError {
			t.Fatalf("add pending refund failed: %+v", pendBody)
		}
		pendRfID := pendBody["results"].([]any)[0].(map[string]any)["refund_id"].(string)
		// Soft-delete the parent expense directly in DB (or via delete_expenses) while pending refund exists.
		if _, err := h.srvDB.ExecContext(ctx, `UPDATE expenses SET deleted_at = ? WHERE id = ?`, db.NowRFC3339(), delParentExpID); err != nil {
			t.Fatalf("soft-delete parent expense: %v", err)
		}
		confDelParentRes, confDelParentBody := h.callTool(t, h.alexToken, "update_refunds", map[string]any{
			"group_id": groupID,
			"updates":  []map[string]any{{"refund_id": pendRfID, "status": "confirmed"}},
		})
		if !confDelParentRes.IsError || confDelParentBody["status"] != "failed" {
			t.Fatalf("confirm refund on deleted parent expected per-item conflict, got %+v", confDelParentBody)
		}
		if cdR0 := confDelParentBody["results"].([]any)[0].(map[string]any); cdR0["status"] != "failed" || cdR0["error"] != "conflict" {
			t.Fatalf("expected conflict confirming pending refund on deleted parent, got %+v", cdR0)
		}
	})

	t.Run("search_expenses_ties_summary_hidden_parent_jpy_and_refund_count", func(t *testing.T) {
		h := newMCPTestHarness(t, []string{"alex@example.com", "sam@example.com"}, nil, 40)
		groupID := mustCreateGroup(t, h, h.alex.ID, "Household", "USD", []string{h.sam.ID})

		oldDate := time.Now().UTC().AddDate(0, 0, -60).Format("2006-01-02")
		settleDate := time.Now().UTC().AddDate(0, 0, -5).Format("2006-01-02")
		recentDate := time.Now().UTC().AddDate(0, 0, -2).Format("2006-01-02")

		// Seed two old expenses:
		// - oldHiddenExp: stays out-of-window, gets a recent confirmed refund ($15) -> category buckets into "Other" & get_group_summary omits parent_expense_id!
		// - oldLiftedExp: gets a settled old refund ($10), then post-settlement edited so parent becomes visible while old refund remains hidden -> refund_count MUST be 0!
		oldHiddenExp := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
			"payee":           "Secret Old Hidden Parent",
			"category":        "Travel",
			"expense_date":    oldDate,
			"amount_minor":    10000,
			"paid_by_user_id": h.alex.ID,
			"split_mode":      "equal",
		})
		oldLiftedExp := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
			"payee":           "Lifted Parent",
			"category":        "Utilities",
			"expense_date":    oldDate,
			"amount_minor":    8000,
			"paid_by_user_id": h.alex.ID,
			"split_mode":      "equal",
		})
		oldSettledRfRec := h.apiPost(t, h.alex.ID, fmt.Sprintf("/api/groups/%s/expenses/%s/refunds", groupID, oldLiftedExp), map[string]any{
			"mode":         "proportional",
			"amount_minor": 1000,
			"status":       "confirmed",
			"refund_date":  oldDate,
			"description":  "Hidden Old Settled Refund",
		})
		if oldSettledRfRec.Code != http.StatusOK && oldSettledRfRec.Code != http.StatusCreated {
			t.Fatalf("seed old settled refund: %d %s", oldSettledRfRec.Code, oldSettledRfRec.Body.String())
		}
		// Net Sam owes before settlement: 5000 + 4000 - 500 = 8500.
		mustSettle(t, h, h.alex.ID, groupID, h.sam.ID, h.alex.ID, 8500, settleDate)

		// Lift oldLiftedExp via REST post-settlement edit (amount 8000 -> 9000).
		patchBody, _ := json.Marshal(map[string]any{"amount_minor": 9000})
		patchReq := httptest.NewRequest(http.MethodPatch, fmt.Sprintf("/api/groups/%s/expenses/%s", groupID, oldLiftedExp), strings.NewReader(string(patchBody)))
		patchReq.Host = "ledger.example.com"
		patchReq.Header.Set("Content-Type", "application/json")
		patchReq.AddCookie(h.sessionCookie(t, h.alex.ID))
		patchRec := httptest.NewRecorder()
		h.router.ServeHTTP(patchRec, patchReq)
		if patchRec.Code != http.StatusOK {
			t.Fatalf("lift oldLiftedExp failed: %d %s", patchRec.Code, patchRec.Body.String())
		}

		// Add recent confirmed refund ($15) on out-of-window oldHiddenExp.
		recHiddenParentRf := h.apiPost(t, h.alex.ID, fmt.Sprintf("/api/groups/%s/expenses/%s/refunds", groupID, oldHiddenExp), map[string]any{
			"mode":         "proportional",
			"amount_minor": 1500,
			"status":       "confirmed",
			"refund_date":  recentDate,
			"description":  "Late Hidden Parent Refund",
		})
		if recHiddenParentRf.Code != http.StatusOK && recHiddenParentRf.Code != http.StatusCreated {
			t.Fatalf("seed hidden parent refund: %d %s", recHiddenParentRf.Code, recHiddenParentRf.Body.String())
		}

		// Verify get_group_summary omits parent_expense_id on Late Hidden Parent Refund.
		gsRes, gsBody := h.callTool(t, h.alexToken, "get_group_summary", map[string]any{"group_id": groupID})
		if gsRes.IsError {
			t.Fatalf("get_group_summary failed: %+v", gsBody)
		}
		if strings.Contains(gsRes.Content[0].Text, "Secret Old Hidden Parent") {
			t.Fatalf("get_group_summary leaked hidden parent payee: %s", gsRes.Content[0].Text)
		}
		for _, raw := range gsBody["recent_items"].([]any) {
			it := raw.(map[string]any)
			if it["item_type"] == "refund" && it["description"] == "Late Hidden Parent Refund" {
				if pid, ok := it["parent_expense_id"]; ok && pid != "" {
					t.Fatalf("get_group_summary leaked parent_expense_id on hidden-parent refund: %+v", it)
				}
			}
		}

		// Seed 3 identical-amount ($25.00) expenses to test amount tie-breaking across page boundaries.
		tieIDs := make([]string, 3)
		for i := 0; i < 3; i++ {
			tieIDs[i] = mustCreateExpense(t, h, h.sam.ID, groupID, map[string]any{
				"payee":           fmt.Sprintf("Tie Merchant %d", i),
				"category":        "Groceries",
				"expense_date":    recentDate,
				"amount_minor":    2500,
				"paid_by_user_id": h.sam.ID,
				"split_mode":      "equal",
			})
		}

		// Walk all pages with limit=2, sort_by="amount": assert no skips/dups, identical summary across pages,
		// sum(by_category) == net_total_minor, and oldLiftedExp.refund_count == 0.
		var allItems []map[string]any
		var page1SummaryJSON string
		cursor := ""
		seen := make(map[string]bool)
		for page := 0; page < 10; page++ {
			args := map[string]any{"group_id": groupID, "sort_by": "amount", "limit": 2}
			if cursor != "" {
				args["cursor"] = cursor
			}
			pRes, pBody := h.callTool(t, h.alexToken, "search_expenses", args)
			if pRes.IsError {
				t.Fatalf("search_expenses page %d failed: %+v", page, pBody)
			}
			sumBytes, _ := json.Marshal(pBody["summary"])
			if page == 0 {
				page1SummaryJSON = string(sumBytes)
			} else if string(sumBytes) != page1SummaryJSON {
				t.Fatalf("summary changed between page 0 and page %d:\np0=%s\np%d=%s", page, page1SummaryJSON, page, string(sumBytes))
			}
			for _, raw := range pBody["items"].([]any) {
				it := raw.(map[string]any)
				id := it["id"].(string)
				if seen[id] {
					t.Fatalf("duplicate item %s across amount-sorted pages", id)
				}
				seen[id] = true
				allItems = append(allItems, it)
				if id == oldLiftedExp {
					if int(it["refund_count"].(float64)) != 0 {
						t.Fatalf("expected refund_count=0 (excluding hidden settled refund) on %s, got %+v", oldLiftedExp, it)
					}
				}
			}
			if !pBody["has_more"].(bool) {
				break
			}
			cursor = pBody["next_cursor"].(string)
		}
		if len(allItems) != 5 {
			t.Fatalf("expected 5 total visible items (oldLiftedExp + 3 tie exps + 1 hidden-parent refund), got %d", len(allItems))
		}
		for _, id := range tieIDs {
			if !seen[id] {
				t.Fatalf("tie-break pagination skipped expense %s", id)
			}
		}

		// Verify exact by_category sum == net_total_minor (Utilities 9000 + Groceries 7500 + Other -1500 = 15000) and exact by_payer.
		var sumObj map[string]any
		_ = json.Unmarshal([]byte(page1SummaryJSON), &sumObj)
		netMinor := int64(sumObj["net_total_minor"].(float64))
		if netMinor != 15000 {
			t.Fatalf("expected net_total_minor=15000, got %d (%+v)", netMinor, sumObj)
		}
		var catSum int64
		catTotals := make(map[string]int64)
		for _, raw := range sumObj["by_category"].([]any) {
			c := raw.(map[string]any)
			tot := int64(c["total_minor"].(float64))
			catSum += tot
			catTotals[c["category"].(string)] = tot
		}
		if catSum != netMinor || catTotals["Utilities"] != 9000 || catTotals["Groceries"] != 7500 || catTotals["Other"] != -1500 {
			t.Fatalf("expected sum(by_category)==net_total_minor (15000) with Other=-1500, got sum=%d map=%+v", catSum, catTotals)
		}
		payerTotals := make(map[string]int64)
		for _, raw := range sumObj["by_payer"].([]any) {
			p := raw.(map[string]any)
			payerTotals[p["name"].(string)] = int64(p["total_minor"].(float64))
		}
		if payerTotals["Alex"] != 9000 || payerTotals["Sam"] != 7500 {
			t.Fatalf("unexpected by_payer totals: %+v", payerTotals)
		}

		// Reverse cross-sort cursor rejection: pass date cursor to sort_by="amount".
		dateRes, dateBody := h.callTool(t, h.alexToken, "search_expenses", map[string]any{
			"group_id": groupID,
			"sort_by":  "date",
			"limit":    2,
		})
		if dateRes.IsError || dateBody["next_cursor"].(string) == "" {
			t.Fatalf("date search expected next_cursor, got isError=%v body=%+v", dateRes.IsError, dateBody)
		}
		revRes, revBody := h.callTool(t, h.alexToken, "search_expenses", map[string]any{
			"group_id": groupID,
			"sort_by":  "amount",
			"cursor":   dateBody["next_cursor"].(string),
		})
		if !revRes.IsError || revBody["error"] != "validation_error" {
			t.Fatalf("date cursor with sort_by=amount expected validation_error, got isError=%v body=%+v", revRes.IsError, revBody)
		}

		// JPY formatting in search_expenses summary (zero decimals).
		jpyGroup := mustCreateGroup(t, h, h.alex.ID, "Tokyo", "JPY", []string{h.sam.ID})
		mustCreateExpense(t, h, h.alex.ID, jpyGroup, map[string]any{
			"payee":           "Ichiran Ramen",
			"category":        "Dining",
			"expense_date":    recentDate,
			"amount_minor":    1500,
			"paid_by_user_id": h.alex.ID,
			"split_mode":      "equal",
		})
		jpyRes, jpyBody := h.callTool(t, h.alexToken, "search_expenses", map[string]any{"group_id": jpyGroup})
		if jpyRes.IsError {
			t.Fatalf("JPY search_expenses failed: %+v", jpyBody)
		}
		jpySum := jpyBody["summary"].(map[string]any)
		if jpySum["gross_total"] != "¥1,500" || jpySum["net_total"] != "¥1,500" {
			t.Fatalf("expected JPY zero-decimal summary formatting ¥1,500, got %+v", jpySum)
		}
	})

	t.Run("get_monthly_spending_year_boundary_leap_year_and_12m_cap", func(t *testing.T) {
		h := newMCPTestHarness(t, []string{"alex@example.com", "sam@example.com"}, nil, 40)
		groupID := mustCreateGroup(t, h, h.alex.ID, "Household", "USD", []string{h.sam.ID})

		mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
			"payee":           "Leap Day Dinner",
			"category":        "Dining",
			"expense_date":    "2024-02-29",
			"amount_minor":    4200,
			"paid_by_user_id": h.alex.ID,
			"split_mode":      "equal",
		})
		mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
			"payee":           "Nov Groceries",
			"category":        "Groceries",
			"expense_date":    "2025-11-15",
			"amount_minor":    5000,
			"paid_by_user_id": h.alex.ID,
			"split_mode":      "equal",
		})
		mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
			"payee":           "Dec Gift",
			"category":        "Shopping",
			"expense_date":    "2025-12-20",
			"amount_minor":    7500,
			"paid_by_user_id": h.alex.ID,
			"split_mode":      "equal",
		})
		mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
			"payee":           "Jan Transit",
			"category":        "Travel",
			"expense_date":    "2026-01-10",
			"amount_minor":    3000,
			"paid_by_user_id": h.alex.ID,
			"split_mode":      "equal",
		})
		mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
			"payee":           "Feb Cafe",
			"category":        "Dining",
			"expense_date":    "2026-02-05",
			"amount_minor":    2000,
			"paid_by_user_id": h.alex.ID,
			"split_mode":      "equal",
		})

		// 1. Leap year single & range (2024-02).
		leapRes, leapBody := h.callTool(t, h.alexToken, "get_monthly_spending", map[string]any{
			"group_id":   groupID,
			"from_month": "2024-02",
			"to_month":   "2024-02",
		})
		if leapRes.IsError || int64(leapBody["totals"].(map[string]any)["net_spend_minor"].(float64)) != 4200 {
			t.Fatalf("leap year 2024-02 failed: isError=%v body=%+v", leapRes.IsError, leapBody)
		}

		// 2. Year-boundary 4-month range (2025-11 -> 2026-02) with programmatic sum(months[]) == totals.
		ybRes, ybBody := h.callTool(t, h.alexToken, "get_monthly_spending", map[string]any{
			"group_id":   groupID,
			"from_month": "2025-11",
			"to_month":   "2026-02",
		})
		if ybRes.IsError || int(ybBody["month_count"].(float64)) != 4 {
			t.Fatalf("year-boundary range failed: isError=%v body=%+v", ybRes.IsError, ybBody)
		}
		var sumGross, sumNet, sumConfRf, sumPendRf int64
		gotMonths := make([]string, 0, 4)
		for _, raw := range ybBody["months"].([]any) {
			m := raw.(map[string]any)
			gotMonths = append(gotMonths, m["month"].(string))
			sumGross += int64(m["gross_spend_minor"].(float64))
			sumNet += int64(m["net_spend_minor"].(float64))
			sumConfRf += int64(m["confirmed_refunds_minor"].(float64))
			sumPendRf += int64(m["pending_refunds_minor"].(float64))
		}
		wantMonths := "2025-11,2025-12,2026-01,2026-02"
		if strings.Join(gotMonths, ",") != wantMonths {
			t.Fatalf("year-boundary months = %v, want %s", gotMonths, wantMonths)
		}
		tot := ybBody["totals"].(map[string]any)
		if sumGross != int64(tot["gross_spend_minor"].(float64)) || sumNet != int64(tot["net_spend_minor"].(float64)) ||
			sumConfRf != int64(tot["confirmed_refunds_minor"].(float64)) || sumPendRf != int64(tot["pending_refunds_minor"].(float64)) ||
			sumNet != 17500 {
			t.Fatalf("months sum != totals: gross=%d net=%d tot=%+v", sumGross, sumNet, tot)
		}

		// 3. Exact 12-month inclusive range OK (2026-01 -> 2026-12), 13-month rejected (2025-12 -> 2026-12).
		ok12Res, ok12Body := h.callTool(t, h.alexToken, "get_monthly_spending", map[string]any{
			"group_id":   groupID,
			"from_month": "2026-01",
			"to_month":   "2026-12",
		})
		if ok12Res.IsError || int(ok12Body["month_count"].(float64)) != 12 {
			t.Fatalf("12-month inclusive range expected ok, got isError=%v body=%+v", ok12Res.IsError, ok12Body)
		}
		bad13Res, bad13Body := h.callTool(t, h.alexToken, "get_monthly_spending", map[string]any{
			"group_id":   groupID,
			"from_month": "2025-12",
			"to_month":   "2026-12",
		})
		if !bad13Res.IsError || bad13Body["error"] != "validation_error" {
			t.Fatalf("13-month range expected validation_error, got isError=%v body=%+v", bad13Res.IsError, bad13Body)
		}
	})

	t.Run("delete_settlement_reconciliation_partial_closing_and_checkpoint_id", func(t *testing.T) {
		ctx := context.Background()
		h := newMCPTestHarness(t, []string{"alex@example.com", "sam@example.com"}, nil, 40)
		groupID := mustCreateGroup(t, h, h.alex.ID, "Household", "USD", []string{h.sam.ID})
		recentDate := time.Now().UTC().AddDate(0, 0, -2).Format("2006-01-02")

		// 1. Partial S1 ($20) + closing S2 ($30) on $100 expense (Sam owes $50):
		//    - Deleting S1 while closed by S2's checkpoint returns 409 conflict.
		//    - Deleting S2 via its user_checkpoint ID reopens S1 cleanly.
		//    - Deleting S1 then succeeds and restores full +$50 balance.
		expID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
			"payee":           "Weekend Groceries",
			"expense_date":    recentDate,
			"amount_minor":    10000,
			"paid_by_user_id": h.alex.ID,
			"split_mode":      "equal",
		})
		s1Res, s1Body := h.callTool(t, h.alexToken, "record_settlement", map[string]any{
			"group_id":    groupID,
			"from_member": "Sam",
			"to_member":   "Alex",
			"amount":      "20.00",
			"date":        recentDate,
		})
		if s1Res.IsError {
			t.Fatalf("record S1 failed: %+v", s1Body)
		}
		s1ID := s1Body["id"].(string)

		s2Res, s2Body := h.callTool(t, h.alexToken, "record_settlement", map[string]any{
			"group_id":    groupID,
			"from_member": "Sam",
			"to_member":   "Alex",
			"amount":      "30.00",
			"date":        recentDate,
		})
		if s2Res.IsError {
			t.Fatalf("record S2 failed: %+v", s2Body)
		}
		s2ID := s2Body["id"].(string)

		// Post-settlement edit on expID ($100 -> $120) creates an open adjustment anchored on S2's checkpoint!
		updRes, updBody := h.callTool(t, h.alexToken, "update_expenses", map[string]any{
			"group_id": groupID,
			"updates":  []map[string]any{{"expense_id": expID, "amount": "120.00"}},
		})
		if updRes.IsError {
			t.Fatalf("post-settlement edit failed: %+v", updBody)
		}
		adjsBefore, err := h.queries.ListGroupAdjustments(ctx, groupID)
		if err != nil || len(adjsBefore) == 0 {
			t.Fatalf("expected open post-settlement adjustment before undo, got %d (err=%v)", len(adjsBefore), err)
		}

		// Attempting to delete partial S1 (already closed by S2's checkpoint) returns conflict (409).
		delS1EarlyRes, delS1EarlyBody := h.callTool(t, h.alexToken, "delete_settlement", map[string]any{
			"group_id":      groupID,
			"settlement_id": s1ID,
		})
		if !delS1EarlyRes.IsError || delS1EarlyBody["error"] != "conflict" {
			t.Fatalf("expected conflict deleting partial S1 closed by S2, got isError=%v body=%+v", delS1EarlyRes.IsError, delS1EarlyBody)
		}

		// Find a checkpoint ID stamped by S2 and pass THAT checkpoint ID to delete_settlement!
		cps, err := h.queries.ListGroupCheckpoints(ctx, groupID)
		if err != nil || len(cps) == 0 {
			t.Fatalf("expected checkpoints from S2, got %d (err=%v)", len(cps), err)
		}
		var s2CheckpointID string
		for _, cp := range cps {
			if cp.SettlementID == s2ID {
				s2CheckpointID = cp.ID
				break
			}
		}
		if s2CheckpointID == "" {
			t.Fatalf("no checkpoint found for S2 (%s)", s2ID)
		}

		delS2Res, delS2Body := h.callTool(t, h.alexToken, "delete_settlement", map[string]any{
			"group_id":      groupID,
			"settlement_id": s2CheckpointID,
		})
		if delS2Res.IsError || delS2Body["status"] != "deleted" || delS2Body["id"] != s2ID {
			t.Fatalf("delete_settlement by checkpoint ID failed: isError=%v body=%+v", delS2Res.IsError, delS2Body)
		}

		// Open adjustment anchored to S2's removed checkpoint must be cleaned up / reconciled to 0!
		adjsAfter, err := h.queries.ListGroupAdjustments(ctx, groupID)
		if err != nil || len(adjsAfter) != 0 {
			t.Fatalf("expected 0 adjustments after undoing S2 (no earlier checkpoint), got %d (err=%v)", len(adjsAfter), err)
		}

		// Now S1 is reopened and deleting S1 succeeds, restoring full +$60 balance (from $120 expense).
		delS1Res, delS1Body := h.callTool(t, h.alexToken, "delete_settlement", map[string]any{
			"group_id":      groupID,
			"settlement_id": s1ID,
		})
		if delS1Res.IsError || delS1Body["status"] != "deleted" {
			t.Fatalf("delete reopened S1 failed: isError=%v body=%+v", delS1Res.IsError, delS1Body)
		}
		sumRes, sumBody := h.callTool(t, h.alexToken, "get_group_summary", map[string]any{"group_id": groupID})
		if sumRes.IsError || int64(sumBody["your_balance_minor"].(float64)) != 6000 {
			t.Fatalf("expected Alex balance +6000 after undoing S2 & S1, got isError=%v body=%+v", sumRes.IsError, sumBody)
		}
	})
}
