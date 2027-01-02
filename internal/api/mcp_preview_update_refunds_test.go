package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestMCPPreviewUpdateRefundsLifecycleParityAndPrivacy(t *testing.T) {
	h := newMCPTestHarness(t, []string{"alex@example.com", "sam@example.com"}, nil, 40)
	groupID := mustCreateGroup(t, h, h.alex.ID, "House", "USD", []string{h.sam.ID})
	privateGroup := mustCreateGroup(t, h, h.sam.ID, "Sam Only", "USD", nil)

	now := time.Now().UTC()
	today := now.Format("2006-01-02")
	twoDaysAgo := now.AddDate(0, 0, -2).Format("2006-01-02")
	oldDate := now.AddDate(0, 0, -70).Format("2006-01-02")
	settleDate := now.AddDate(0, 0, -10).Format("2006-01-02")

	// Out-of-window settled expense + refund (privacy + settled conflict checks).
	oldExpID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Secret Old Merchant",
		"description":     "Confidential purchase",
		"expense_date":    oldDate,
		"amount_minor":    10000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
	})
	oldRfRec := h.apiPost(t, h.alex.ID, fmt.Sprintf("/api/groups/%s/expenses/%s/refunds", groupID, oldExpID), map[string]any{
		"mode":         "proportional",
		"amount_minor": 2000,
		"status":       "pending",
		"refund_date":  oldDate,
		"description":  "Secret Old Refund",
	})
	if oldRfRec.Code != http.StatusOK && oldRfRec.Code != http.StatusCreated {
		t.Fatalf("seed old refund: HTTP %d body=%s", oldRfRec.Code, oldRfRec.Body.String())
	}
	oldRfID := mustExtractJSONField(t, oldRfRec.Body.Bytes(), "id")
	mustSettle(t, h, h.alex.ID, groupID, h.sam.ID, h.alex.ID, 5000, settleDate)

	// Recent settled expense + refund (in-window via rolling cutoff, but snapshotted).
	snapExpID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Settled Recent Shop",
		"expense_date":    twoDaysAgo,
		"amount_minor":    6000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
	})
	snapRfRec := h.apiPost(t, h.alex.ID, fmt.Sprintf("/api/groups/%s/expenses/%s/refunds", groupID, snapExpID), map[string]any{
		"mode":         "proportional",
		"amount_minor": 1000,
		"status":       "confirmed",
		"refund_date":  twoDaysAgo,
		"description":  "Settled confirmed rf",
	})
	if snapRfRec.Code != http.StatusOK && snapRfRec.Code != http.StatusCreated {
		t.Fatalf("seed settled recent refund: HTTP %d body=%s", snapRfRec.Code, snapRfRec.Body.String())
	}
	snapRfID := mustExtractJSONField(t, snapRfRec.Body.Bytes(), "id")
	mustSettle(t, h, h.alex.ID, groupID, h.sam.ID, h.alex.ID, 2500, today)

	// Private group refund for cross-group not_found.
	privExpID := mustCreateExpense(t, h, h.sam.ID, privateGroup, map[string]any{
		"payee":           "Sam Secret",
		"expense_date":    today,
		"amount_minor":    5000,
		"paid_by_user_id": h.sam.ID,
		"split_mode":      "equal",
		"participants":    []string{h.sam.ID},
	})
	privRfRec := h.apiPost(t, h.sam.ID, fmt.Sprintf("/api/groups/%s/expenses/%s/refunds", privateGroup, privExpID), map[string]any{
		"mode":         "proportional",
		"amount_minor": 1000,
		"status":       "confirmed",
		"refund_date":  today,
		"description":  "Sam private rf",
	})
	if privRfRec.Code != http.StatusOK && privRfRec.Code != http.StatusCreated {
		t.Fatalf("seed private refund: HTTP %d body=%s", privRfRec.Code, privRfRec.Body.String())
	}
	privRfID := mustExtractJSONField(t, privRfRec.Body.Bytes(), "id")

	// Open parent expense ($100 equal) with pending proportional refund ($20).
	openExpID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Target",
		"expense_date":    twoDaysAgo,
		"amount_minor":    10000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
	})
	propRfRec := h.apiPost(t, h.alex.ID, fmt.Sprintf("/api/groups/%s/expenses/%s/refunds", groupID, openExpID), map[string]any{
		"mode":         "proportional",
		"amount_minor": 2000,
		"status":       "pending",
		"refund_date":  twoDaysAgo,
		"description":  "Target return",
		"note":         "initiated",
	})
	if propRfRec.Code != http.StatusOK && propRfRec.Code != http.StatusCreated {
		t.Fatalf("seed prop refund: HTTP %d body=%s", propRfRec.Code, propRfRec.Body.String())
	}
	propRfID := mustExtractJSONField(t, propRfRec.Body.Bytes(), "id")

	// Full refund on a separate open expense (cannot edit amount).
	fullExpID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Full Store",
		"expense_date":    twoDaysAgo,
		"amount_minor":    4000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
	})
	fullRfRec := h.apiPost(t, h.alex.ID, fmt.Sprintf("/api/groups/%s/expenses/%s/refunds", groupID, fullExpID), map[string]any{
		"mode":        "full",
		"status":      "pending",
		"refund_date": twoDaysAgo,
		"description": "Full return",
	})
	if fullRfRec.Code != http.StatusOK && fullRfRec.Code != http.StatusCreated {
		t.Fatalf("seed full refund: HTTP %d body=%s", fullRfRec.Code, fullRfRec.Body.String())
	}
	fullRfID := mustExtractJSONField(t, fullRfRec.Body.Bytes(), "id")

	// Deleted refund.
	delRfRec := h.apiPost(t, h.alex.ID, fmt.Sprintf("/api/groups/%s/expenses/%s/refunds", groupID, openExpID), map[string]any{
		"mode":         "proportional",
		"amount_minor": 1000,
		"status":       "pending",
		"refund_date":  twoDaysAgo,
		"description":  "Deleted return",
	})
	if delRfRec.Code != http.StatusOK && delRfRec.Code != http.StatusCreated {
		t.Fatalf("seed del refund: HTTP %d body=%s", delRfRec.Code, delRfRec.Body.String())
	}
	delRfID := mustExtractJSONField(t, delRfRec.Body.Bytes(), "id")
	delHTTP := mcpReqAs(t, h, h.alex.ID, http.MethodDelete, fmt.Sprintf("/api/groups/%s/refunds/%s", groupID, delRfID), nil)
	if delHTTP.Code != http.StatusOK && delHTTP.Code != http.StatusNoContent {
		t.Fatalf("delete refund: HTTP %d body=%s", delHTTP.Code, delHTTP.Body.String())
	}

	// Custom refund on openExpID ($30: Alex $10, Sam $20).
	custRfRec := h.apiPost(t, h.alex.ID, fmt.Sprintf("/api/groups/%s/expenses/%s/refunds", groupID, openExpID), map[string]any{
		"mode":           "custom",
		"amount_minor":   3000,
		"status":         "pending",
		"refund_date":    twoDaysAgo,
		"description":    "Custom return",
		"custom_credits": map[string]int64{h.alex.ID: 1000, h.sam.ID: 2000},
	})
	if custRfRec.Code != http.StatusOK && custRfRec.Code != http.StatusCreated {
		t.Fatalf("seed custom refund: HTTP %d body=%s", custRfRec.Code, custRfRec.Body.String())
	}
	custRfID := mustExtractJSONField(t, custRfRec.Body.Bytes(), "id")

	// Items-mode refund (cannot edit amount directly).
	itemExpID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Hardware",
		"expense_date":    twoDaysAgo,
		"amount_minor":    5000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "itemized",
		"items": []map[string]any{
			{"name": "Saw", "amount_minor": 3000, "quantity": 1, "assigned_user_ids": []string{h.alex.ID, h.sam.ID}},
			{"name": "Gloves", "amount_minor": 2000, "quantity": 1, "assigned_user_ids": []string{h.sam.ID}},
		},
	})
	expItems := mustListExpenseItems(t, h, h.alex.ID, groupID, itemExpID)
	glovesID := expItems[0].ID
	if expItems[0].Name != "Gloves" {
		glovesID = expItems[1].ID
	}
	itemsRfRec := h.apiPost(t, h.alex.ID, fmt.Sprintf("/api/groups/%s/expenses/%s/refunds", groupID, itemExpID), map[string]any{
		"mode":        "items",
		"status":      "pending",
		"refund_date": twoDaysAgo,
		"items":       []map[string]any{{"expense_item_id": glovesID, "quantity": 1}},
	})
	if itemsRfRec.Code != http.StatusOK && itemsRfRec.Code != http.StatusCreated {
		t.Fatalf("seed items refund: HTTP %d body=%s", itemsRfRec.Code, itemsRfRec.Body.String())
	}
	itemsRfID := mustExtractJSONField(t, itemsRfRec.Body.Bytes(), "id")

	before := snapshotMutationTables(t, h.srvDB)

	res, body := h.callTool(t, h.alexToken, "preview_mutations", map[string]any{
		"group_id": groupID,
		"update_refunds": []map[string]any{
			{"refund_id": propRfID, "status": "confirmed", "date": today, "note": "posted"},
			{"refund_id": propRfID + " ", "status": "confirmed", "amount": "25.00"},
		},
	})
	if !res.IsError || body["error"] != "validation_error" {
		t.Fatalf("expected duplicate refund_id validation_error, got isError=%v body=%+v", res.IsError, body)
	}

	// Main mixed preview_mutations call across valid, no_op, invalid, and outside_mcp_window.
	res, body = h.callTool(t, h.alexToken, "preview_mutations", map[string]any{
		"group_id": groupID,
		"update_refunds": []map[string]any{
			// 0: valid pending -> confirmed + date + note
			{"refund_id": propRfID, "status": "confirmed", "date": today, "note": "posted"},
			// 1: no_op (matches existing values)
			{"refund_id": fullRfID, "status": "pending", "date": twoDaysAgo, "description": "Full return"},
			// 2: valid custom update with amount omitted (sums custom_credits)
			{
				"refund_id": custRfID,
				"status":    "confirmed",
				"custom_credits": []map[string]any{
					{"member": "alex", "amount": "15.00"},
					{"member": "sam", "amount": "20.00"},
				},
			},
			// 3: invalid settled refund status edit
			{"refund_id": snapRfID, "status": "pending"},
			// 4: invalid deleted refund
			{"refund_id": delRfID, "note": "nope"},
			// 5: invalid items-mode amount edit
			{"refund_id": itemsRfID, "amount": "15.00"},
			// 6: invalid cross-group refund
			{"refund_id": privRfID, "note": "idor"},
			// 7: out-of-window refund (zero leakage)
			{"refund_id": oldRfID, "status": "confirmed"},
		},
	})
	if res.IsError {
		t.Fatalf("preview_mutations update_refunds failed: %+v", body)
	}

	// Verify DB completely unchanged (read-only dry run).
	after := snapshotMutationTables(t, h.srvDB)
	if before != after {
		t.Fatalf("preview_mutations mutated DB: before=%+v after=%+v", before, after)
	}
	var dbStatus string
	if err := h.srvDB.QueryRow(`SELECT status FROM refunds WHERE id = ?`, propRfID).Scan(&dbStatus); err != nil {
		t.Fatalf("query refund status: %v", err)
	}
	if dbStatus != "pending" {
		t.Fatalf("expected DB refund to remain pending after dry run, got %q", dbStatus)
	}

	items := body["update_refunds"].([]any)
	u0 := items[0].(map[string]any)
	if u0["status"] != "valid" || u0["expense_id"] != openExpID || !strings.Contains(u0["url"].(string), openExpID) {
		t.Fatalf("u0 unexpected envelope: %+v", u0)
	}
	d0 := u0["diff"].(map[string]any)
	if d0["status"].(map[string]any)["before"] != "pending" || d0["status"].(map[string]any)["after"] != "confirmed" {
		t.Fatalf("u0 diff.status mismatch: %+v", d0["status"])
	}
	if d0["date"].(map[string]any)["before"] != twoDaysAgo || d0["date"].(map[string]any)["after"] != today {
		t.Fatalf("u0 diff.date mismatch: %+v", d0["date"])
	}
	if d0["note"].(map[string]any)["before"] != "initiated" || d0["note"].(map[string]any)["after"] != "posted" {
		t.Fatalf("u0 diff.note mismatch: %+v", d0["note"])
	}
	c0 := u0["computed"].(map[string]any)
	// openExp is $100, custRf is $30 => remainingBefore excluding propRf is $70 (7000), remainingAfter is $50 (5000).
	if int64(c0["remaining_refundable_before_minor"].(float64)) != 7000 || int64(c0["remaining_refundable_after_minor"].(float64)) != 5000 {
		t.Fatalf("u0 remaining caps mismatch: %+v", c0)
	}
	// Alex received $20 refund and is credited $10 => user_net_minor = -1000.
	if int64(c0["user_net_minor"].(float64)) != -1000 {
		t.Fatalf("u0 user_net_minor = %v, want -1000", c0["user_net_minor"])
	}

	u1 := items[1].(map[string]any)
	if u1["status"] != "no_op" || len(u1["diff"].(map[string]any)) != 0 {
		t.Fatalf("u1 expected no_op with empty diff, got %+v", u1)
	}

	u2 := items[2].(map[string]any)
	c2 := u2["computed"].(map[string]any)
	if u2["status"] != "valid" || int64(c2["amount_minor"].(float64)) != 3500 {
		t.Fatalf("u2 expected valid summed custom amount 3500, got %+v", u2)
	}
	if _, hasCreditsDiff := u2["diff"].(map[string]any)["credits"]; !hasCreditsDiff {
		t.Fatalf("u2 expected diff.credits, got %+v", u2["diff"])
	}

	for _, idx := range []int{3, 4, 5} {
		it := items[idx].(map[string]any)
		if it["status"] != "invalid" {
			t.Fatalf("items[%d] expected invalid, got %+v", idx, it)
		}
	}
	if items[6].(map[string]any)["status"] != "invalid" || items[6].(map[string]any)["error"] != "not_found" {
		t.Fatalf("items[6] expected cross-group not_found, got %+v", items[6])
	}

	u7 := items[7].(map[string]any)
	if u7["status"] != "outside_mcp_window" || u7["error"] != "outside_mcp_window" {
		t.Fatalf("u7 expected outside_mcp_window, got %+v", u7)
	}
	u7URL, _ := u7["url"].(string)
	if !strings.Contains(u7URL, "/ledger") || strings.Contains(u7URL, oldExpID) {
		t.Fatalf("u7 expected group ledger url without expense_id, got %q", u7URL)
	}
	rawU7, _ := json.Marshal(u7)
	for _, secret := range []string{oldExpID, "Secret Old Merchant", "Confidential purchase", "Secret Old Refund", "expense_id", "computed", "diff"} {
		if strings.Contains(string(rawU7), secret) {
			t.Fatalf("u7 leaked %q: %s", secret, string(rawU7))
		}
	}

	// Second call: settled amount edit, full-mode amount error, custom without custom_credits, cap exceeded.
	res2, body2 := h.callTool(t, h.alexToken, "preview_mutations", map[string]any{
		"group_id": groupID,
		"update_refunds": []map[string]any{
			{"refund_id": snapRfID, "amount": "12.00"},
			{"refund_id": fullRfID, "amount": "20.00"},
			{"refund_id": custRfID, "amount": "25.00"},
			{"refund_id": propRfID, "amount": "75.00"},
		},
	})
	if res2.IsError {
		t.Fatalf("unexpected error in validation batch: %+v", body2)
	}
	for i, it := range body2["update_refunds"].([]any) {
		if it.(map[string]any)["status"] != "invalid" {
			t.Fatalf("batch2[%d] expected invalid, got %+v", i, it)
		}
	}
	// custom_credits on proportional refund.
	resCC, bodyCC := h.callTool(t, h.alexToken, "preview_mutations", map[string]any{
		"group_id": groupID,
		"update_refunds": []map[string]any{
			{"refund_id": propRfID, "custom_credits": []map[string]any{{"member": "alex", "amount": "10.00"}}},
		},
	})
	if resCC.IsError || bodyCC["update_refunds"].([]any)[0].(map[string]any)["status"] != "invalid" {
		t.Fatalf("expected invalid custom_credits on proportional, got isError=%v body=%+v", resCC.IsError, bodyCC)
	}

	// >25 combined ops across all 4 arrays.
	makeAdds := func(n int) []map[string]any {
		out := make([]map[string]any, n)
		for i := range out {
			out[i] = map[string]any{"payee": fmt.Sprintf("P%d", i), "amount": "1.00", "paid_by": "me"}
		}
		return out
	}
	makeUpdExp := func(n int) []map[string]any {
		out := make([]map[string]any, n)
		for i := range out {
			out[i] = map[string]any{"expense_id": fmt.Sprintf("e-%d", i), "payee": "X"}
		}
		return out
	}
	makeAddRef := func(n int) []map[string]any {
		out := make([]map[string]any, n)
		for i := range out {
			out[i] = map[string]any{"expense_id": fmt.Sprintf("r-%d", i), "mode": "full"}
		}
		return out
	}
	makeUpdRef := func(n int) []map[string]any {
		out := make([]map[string]any, n)
		for i := range out {
			out[i] = map[string]any{"refund_id": fmt.Sprintf("rf-%d", i), "note": "n"}
		}
		return out
	}
	resOver, bodyOver := h.callTool(t, h.alexToken, "preview_mutations", map[string]any{
		"group_id":        groupID,
		"add_expenses":    makeAdds(7),
		"update_expenses": makeUpdExp(7),
		"add_refunds":     makeAddRef(6),
		"update_refunds":  makeUpdRef(6), // 26 total
	})
	if !resOver.IsError || bodyOver["error"] != "validation_error" {
		t.Fatalf("expected >25 combined ops rejection, got isError=%v body=%+v", resOver.IsError, bodyOver)
	}

	// Parity check: preview proportional pending -> confirmed + amount bump, then apply real update_refunds.
	prevRes, prevBody := h.callTool(t, h.alexToken, "preview_mutations", map[string]any{
		"group_id": groupID,
		"update_refunds": []map[string]any{
			{"refund_id": propRfID, "status": "confirmed", "amount": "25.00", "date": today, "note": "verified"},
		},
	})
	if prevRes.IsError {
		t.Fatalf("parity preview failed: %+v", prevBody)
	}
	prevItem := prevBody["update_refunds"].([]any)[0].(map[string]any)
	prevComp := prevItem["computed"].(map[string]any)
	if prevItem["status"] != "valid" {
		t.Fatalf("parity preview expected valid, got %+v", prevItem)
	}

	realRes, realBody := h.callTool(t, h.alexToken, "update_refunds", map[string]any{
		"group_id": groupID,
		"updates": []map[string]any{
			{"refund_id": propRfID, "status": "confirmed", "amount": "25.00", "date": today, "note": "verified"},
		},
	})
	if realRes.IsError {
		t.Fatalf("parity real update_refunds failed: %+v", realBody)
	}
	realRf := realBody["results"].([]any)[0].(map[string]any)["refund"].(map[string]any)
	for _, field := range []string{"refund_status", "amount_minor", "amount_formatted", "refund_date", "description", "note", "user_net_minor", "user_net_formatted"} {
		pj, _ := json.Marshal(prevComp[field])
		rj, _ := json.Marshal(realRf[field])
		if string(pj) != string(rj) {
			t.Errorf("parity mismatch on computed.%s: preview=%s real=%s", field, string(pj), string(rj))
		}
	}
	pCredits, _ := json.Marshal(prevComp["credits"])
	rCredits, _ := json.Marshal(realRf["credits"])
	if string(pCredits) != string(rCredits) {
		t.Errorf("parity mismatch on credits: preview=%s real=%s", string(pCredits), string(rCredits))
	}
}
