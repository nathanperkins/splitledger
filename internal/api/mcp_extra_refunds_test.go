package api

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/nathanperkins/splitledger/internal/db/sqlc"
)

func TestMCPUpdateAndDeleteRefunds(t *testing.T) {
	ctx := context.Background()
	h := newMCPTestHarness(t, []string{"alex@example.com", "sam@example.com"}, nil, 40)
	groupID := mustCreateGroup(t, h, h.alex.ID, "Household", "USD", []string{h.sam.ID})
	privateGroup := mustCreateGroup(t, h, h.sam.ID, "Sam Private", "USD", nil)

	oldDate := time.Now().UTC().AddDate(0, 0, -60).Format("2006-01-02")
	settleDate := time.Now().UTC().AddDate(0, 0, -5).Format("2006-01-02")
	recentDate := time.Now().UTC().AddDate(0, 0, -2).Format("2006-01-02")

	oldExpID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Secret Old Flight",
		"expense_date":    oldDate,
		"amount_minor":    20000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
	})
	// Seed a refund on oldExpID (settled by settleDate) and a second unsnapshotted refund on oldExpID.
	oldRfRec := h.apiPost(t, h.alex.ID, fmt.Sprintf("/api/groups/%s/expenses/%s/refunds", groupID, oldExpID), map[string]any{
		"mode":         "proportional",
		"amount_minor": 4000,
		"status":       "confirmed",
		"refund_date":  oldDate,
		"description":  "Secret Old Refund",
	})
	if oldRfRec.Code != http.StatusOK && oldRfRec.Code != http.StatusCreated {
		t.Fatalf("seed old refund failed: %d %s", oldRfRec.Code, oldRfRec.Body.String())
	}
	oldRfID := mustExtractJSONField(t, oldRfRec.Body.Bytes(), "id")

	// Settle oldExpID ($200) - oldRf ($40) => Sam owes $80 (8000).
	mustSettle(t, h, h.alex.ID, groupID, h.sam.ID, h.alex.ID, 8000, settleDate)

	// Private group refund for cross-group IDOR testing.
	privExpID := mustCreateExpense(t, h, h.sam.ID, privateGroup, map[string]any{
		"payee":           "Sam Secret Jacket",
		"expense_date":    recentDate,
		"amount_minor":    10000,
		"paid_by_user_id": h.sam.ID,
		"split_mode":      "equal",
		"participants":    []string{h.sam.ID},
	})
	privRfRec := h.apiPost(t, h.sam.ID, fmt.Sprintf("/api/groups/%s/expenses/%s/refunds", privateGroup, privExpID), map[string]any{
		"mode":         "proportional",
		"amount_minor": 2000,
		"status":       "confirmed",
		"refund_date":  recentDate,
		"description":  "Sam Secret Refund",
	})
	if privRfRec.Code != http.StatusOK && privRfRec.Code != http.StatusCreated {
		t.Fatalf("seed private refund failed: %d %s", privRfRec.Code, privRfRec.Body.String())
	}
	privRfID := mustExtractJSONField(t, privRfRec.Body.Bytes(), "id")

	// Recent in-window expense ($100 equal -> Sam owes $50) + pending proportional refund ($10).
	recentExpID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Target Run",
		"expense_date":    recentDate,
		"amount_minor":    10000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
	})
	addRfRes, addRfBody := h.callTool(t, h.alexToken, "add_refunds", map[string]any{
		"group_id": groupID,
		"refunds": []map[string]any{{
			"expense_id":  recentExpID,
			"mode":        "proportional",
			"amount":      "10.00",
			"status":      "pending",
			"date":        recentDate,
			"description": "Pending return",
		}},
	})
	if addRfRes.IsError {
		t.Fatalf("add_refunds failed: %+v", addRfBody)
	}
	recentRfID := addRfBody["results"].([]any)[0].(map[string]any)["refund_id"].(string)

	// 1. update_refunds: duplicate refund_id rejected; >25 rejected.
	dupRes, dupBody := h.callTool(t, h.alexToken, "update_refunds", map[string]any{
		"group_id": groupID,
		"updates": []map[string]any{
			{"refund_id": recentRfID, "note": "a"},
			{"refund_id": " " + recentRfID + " ", "note": "b"},
		},
	})
	if !dupRes.IsError || dupBody["error"] != "validation_error" {
		t.Fatalf("update_refunds duplicate refund_id expected validation_error, got isError=%v body=%+v", dupRes.IsError, dupBody)
	}
	tooManyUpd := make([]map[string]any, maxMCPBatchSize+1)
	for i := range tooManyUpd {
		tooManyUpd[i] = map[string]any{"refund_id": fmt.Sprintf("rf_%d", i), "note": "x"}
	}
	h.callToolExpectRejected(t, h.alexToken, "update_refunds", map[string]any{"group_id": groupID, "updates": tooManyUpd}, "maxItems")

	// 2. Mixed update_refunds: confirm + bump amount to $20.00, out-of-window refund, cross-group refund.
	updRes, updBody := h.callTool(t, h.alexToken, "update_refunds", map[string]any{
		"group_id": groupID,
		"updates": []map[string]any{
			{"refund_id": recentRfID, "status": "confirmed", "amount": "20.00", "description": "Confirmed return", "note": "received"},
			{"refund_id": oldRfID, "note": "hacked"},
			{"refund_id": privRfID, "note": "idor"},
		},
	})
	if updRes.IsError {
		t.Fatalf("update_refunds mixed failed: %+v", updBody)
	}
	for _, leak := range []string{"Secret Old Flight", "Secret Old Refund", "Sam Secret Jacket", "Sam Secret Refund"} {
		if strings.Contains(updRes.Content[0].Text, leak) {
			t.Fatalf("update_refunds leaked %q: %s", leak, updRes.Content[0].Text)
		}
	}
	updResults := updBody["results"].([]any)
	u0 := updResults[0].(map[string]any)
	u1 := updResults[1].(map[string]any)
	u2 := updResults[2].(map[string]any)
	if u0["status"] != "updated" {
		t.Fatalf("expected u0 updated, got %+v", u0)
	}
	rfObj := u0["refund"].(map[string]any)
	if rfObj["refund_status"] != "confirmed" || int64(rfObj["amount_minor"].(float64)) != 2000 || rfObj["description"] != "Confirmed return" {
		t.Fatalf("unexpected updated refund payload: %+v", rfObj)
	}
	if u1["status"] != "outside_mcp_window" || u1["url"] == "" {
		t.Fatalf("expected u1 outside_mcp_window with url, got %+v", u1)
	}
	if u2["status"] != "failed" || u2["error"] != "not_found" {
		t.Fatalf("expected u2 cross-group not_found, got %+v", u2)
	}
	uSum := updBody["summary"].(map[string]any)
	if int(uSum["total"].(float64)) != 3 || int(uSum["updated"].(float64)) != 1 || int(uSum["outside_mcp_window"].(float64)) != 1 || int(uSum["failed"].(float64)) != 1 {
		t.Fatalf("unexpected update_refunds summary: %+v", uSum)
	}

	// Confirm balance reflects $100 expense - $20 confirmed refund => Sam owes $40 (Alex +4000).
	sumRes, sumBody := h.callTool(t, h.alexToken, "get_group_summary", map[string]any{"group_id": groupID})
	if sumRes.IsError || int64(sumBody["your_balance_minor"].(float64)) != 4000 {
		t.Fatalf("expected Alex balance +4000 after $20 refund update, got isError=%v body=%+v", sumRes.IsError, sumBody)
	}

	// 3. delete_refunds: deduped recent refund + out-of-window refund + cross-group refund.
	delRes, delBody := h.callTool(t, h.alexToken, "delete_refunds", map[string]any{
		"group_id":   groupID,
		"refund_ids": []string{recentRfID, oldRfID, recentRfID, privRfID},
	})
	if delRes.IsError {
		t.Fatalf("delete_refunds failed: %+v", delBody)
	}
	for _, leak := range []string{"Secret Old Flight", "Secret Old Refund", "Sam Secret Jacket", "Sam Secret Refund"} {
		if strings.Contains(delRes.Content[0].Text, leak) {
			t.Fatalf("delete_refunds leaked %q: %s", leak, delRes.Content[0].Text)
		}
	}
	delResults := delBody["results"].([]any)
	if len(delResults) != 3 {
		t.Fatalf("expected 3 deduplicated delete_refunds results, got %d: %+v", len(delResults), delResults)
	}
	if delResults[0].(map[string]any)["status"] != "deleted" {
		t.Fatalf("expected delResults[0]=deleted, got %+v", delResults[0])
	}
	if delResults[1].(map[string]any)["status"] != "outside_mcp_window" || delResults[1].(map[string]any)["url"] == "" {
		t.Fatalf("expected delResults[1]=outside_mcp_window with url, got %+v", delResults[1])
	}
	if delResults[2].(map[string]any)["status"] != "failed" || delResults[2].(map[string]any)["error"] != "not_found" {
		t.Fatalf("expected delResults[2]=failed/not_found, got %+v", delResults[2])
	}

	// Confirm DB soft-deleted recentRfID and balance restored to +5000.
	rfRow, err := h.queries.GetRefundInGroup(ctx, sqlc.GetRefundInGroupParams{ID: recentRfID, GroupID: groupID})
	if err != nil || !rfRow.DeletedAt.Valid {
		t.Fatalf("expected recentRfID soft-deleted, got row=%+v err=%v", rfRow, err)
	}
	sumRes2, sumBody2 := h.callTool(t, h.alexToken, "get_group_summary", map[string]any{"group_id": groupID})
	if sumRes2.IsError || int64(sumBody2["your_balance_minor"].(float64)) != 5000 {
		t.Fatalf("expected Alex balance restored to +5000 after delete_refunds, got isError=%v body=%+v", sumRes2.IsError, sumBody2)
	}

	// 4. Settled refund within window returns conflict on delete_refunds.
	settledRfAdd, settledRfBody := h.callTool(t, h.alexToken, "add_refunds", map[string]any{
		"group_id": groupID,
		"refunds": []map[string]any{{
			"expense_id":  recentExpID,
			"mode":        "proportional",
			"amount":      "10.00",
			"status":      "confirmed",
			"date":        recentDate,
			"description": "Will be settled",
		}},
	})
	if settledRfAdd.IsError {
		t.Fatalf("add_refunds failed: %+v", settledRfBody)
	}
	settledRfID := settledRfBody["results"].([]any)[0].(map[string]any)["refund_id"].(string)
	mustSettle(t, h, h.alex.ID, groupID, h.sam.ID, h.alex.ID, 4500, recentDate)
	confDelRes, confDelBody := h.callTool(t, h.alexToken, "delete_refunds", map[string]any{
		"group_id":   groupID,
		"refund_ids": []string{settledRfID},
	})
	if !confDelRes.IsError || confDelBody["status"] != "failed" {
		t.Fatalf("delete_refunds on settled refund expected isError=true status=failed, got isError=%v body=%+v", confDelRes.IsError, confDelBody)
	}
	c0 := confDelBody["results"].([]any)[0].(map[string]any)
	if c0["status"] != "failed" || c0["error"] != "conflict" {
		t.Fatalf("expected per-item conflict on settled refund delete, got %+v", c0)
	}

	tooManyDel := make([]string, maxMCPBatchSize+1)
	for i := range tooManyDel {
		tooManyDel[i] = fmt.Sprintf("rf_%d", i)
	}
	h.callToolExpectRejected(t, h.alexToken, "delete_refunds", map[string]any{"group_id": groupID, "refund_ids": tooManyDel}, "maxItems")
}

func TestMCPPendingRefundAgeDays(t *testing.T) {
	if got := computePendingRefundAgeDays("not-a-date", time.Now().UTC()); got != nil {
		t.Fatalf("expected nil age_days for invalid date, got %d", *got)
	}

	h := newMCPTestHarness(t, []string{"alex@example.com", "sam@example.com"}, nil, 40)
	groupID := mustCreateGroup(t, h, h.alex.ID, "Household", "USD", []string{h.sam.ID})

	now := time.Now().UTC()
	d7 := now.AddDate(0, 0, -7).Format("2006-01-02")
	d5 := now.AddDate(0, 0, -5).Format("2006-01-02")
	today := now.Format("2006-01-02")
	future3 := now.AddDate(0, 0, 3).Format("2006-01-02")

	expID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Department Store",
		"expense_date":    d7,
		"amount_minor":    10000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
		"participants":    []string{h.alex.ID, h.sam.ID},
	})

	rfRes, rfBody := h.callTool(t, h.alexToken, "add_refunds", map[string]any{
		"group_id": groupID,
		"refunds": []map[string]any{
			{"expense_id": expID, "mode": "proportional", "amount": "10.00", "status": "pending", "date": d7, "description": "Pending 7d"},
			{"expense_id": expID, "mode": "proportional", "amount": "10.00", "status": "confirmed", "date": d5, "description": "Confirmed 5d"},
			{"expense_id": expID, "mode": "proportional", "amount": "10.00", "status": "pending", "date": today, "description": "Pending today"},
			{"expense_id": expID, "mode": "proportional", "amount": "10.00", "status": "pending", "date": future3, "description": "Pending future"},
		},
	})
	if rfRes.IsError {
		t.Fatalf("add_refunds failed: %+v", rfBody)
	}
	results := rfBody["results"].([]any)
	rf7 := results[0].(map[string]any)["refund_id"].(string)
	rfConf := results[1].(map[string]any)["refund_id"].(string)
	rfToday := results[2].(map[string]any)["refund_id"].(string)
	rfFuture := results[3].(map[string]any)["refund_id"].(string)

	assertRefundAgeMap := func(surface string, byID map[string]map[string]any) {
		t.Helper()
		if len(byID) != 4 {
			t.Fatalf("%s refund count = %d, want 4", surface, len(byID))
		}
		if v, ok := byID[rf7]["age_days"]; !ok || int(v.(float64)) != 7 {
			t.Fatalf("%s pending 7d refund age_days = %v (present=%v), want 7", surface, v, ok)
		}
		if _, exists := byID[rfConf]; !exists {
			t.Fatalf("%s missing confirmed refund %s", surface, rfConf)
		}
		if v, ok := byID[rfConf]["age_days"]; ok {
			t.Fatalf("%s confirmed refund must omit age_days, got %v", surface, v)
		}
		if v, ok := byID[rfToday]["age_days"]; !ok || int(v.(float64)) != 0 {
			t.Fatalf("%s pending today refund age_days = %v (present=%v), want 0", surface, v, ok)
		}
		if v, ok := byID[rfFuture]["age_days"]; !ok || int(v.(float64)) != 0 {
			t.Fatalf("%s pending future refund age_days = %v (present=%v), want 0", surface, v, ok)
		}
	}

	// Fixed-clock unit checks for computePendingRefundAgeDays.
	fixedNow := time.Date(2026, 12, 28, 23, 59, 0, 0, time.UTC)
	if got := computePendingRefundAgeDays("2026-12-21", fixedNow); got == nil || *got != 7 {
		t.Fatalf("computePendingRefundAgeDays(7d ago) = %v, want 7", got)
	}
	if got := computePendingRefundAgeDays("2026-12-28", fixedNow); got == nil || *got != 0 {
		t.Fatalf("computePendingRefundAgeDays(today) = %v, want 0", got)
	}
	if got := computePendingRefundAgeDays("2027-01-02", fixedNow); got == nil || *got != 0 {
		t.Fatalf("computePendingRefundAgeDays(future) = %v, want 0", got)
	}
	if got := computePendingRefundAgeDays("not-a-date", fixedNow); got != nil {
		t.Fatalf("computePendingRefundAgeDays(invalid) = %v, want nil", got)
	}

	// 1. search_expenses
	sRes, sBody := h.callTool(t, h.alexToken, "search_expenses", map[string]any{"group_id": groupID, "limit": 25})
	if sRes.IsError {
		t.Fatalf("search_expenses failed: %+v", sBody)
	}
	sByID := make(map[string]map[string]any)
	for _, raw := range sBody["items"].([]any) {
		m := raw.(map[string]any)
		if m["item_type"] == "refund" {
			sByID[m["id"].(string)] = m
		}
	}
	assertRefundAgeMap("search_expenses", sByID)

	// 2. get_expense_detail
	dRes, dBody := h.callTool(t, h.alexToken, "get_expense_detail", map[string]any{"group_id": groupID, "expense_id": expID})
	if dRes.IsError {
		t.Fatalf("get_expense_detail failed: %+v", dBody)
	}
	dByID := make(map[string]map[string]any)
	for _, raw := range dBody["refunds"].([]any) {
		m := raw.(map[string]any)
		dByID[m["id"].(string)] = m
	}
	assertRefundAgeMap("get_expense_detail", dByID)

	// 3. get_group_summary
	gRes, gBody := h.callTool(t, h.alexToken, "get_group_summary", map[string]any{"group_id": groupID, "limit": 25})
	if gRes.IsError {
		t.Fatalf("get_group_summary failed: %+v", gBody)
	}
	gByID := make(map[string]map[string]any)
	for _, raw := range gBody["recent_items"].([]any) {
		m := raw.(map[string]any)
		if m["item_type"] == "refund" {
			gByID[m["id"].(string)] = m
		}
	}
	assertRefundAgeMap("get_group_summary", gByID)
}
