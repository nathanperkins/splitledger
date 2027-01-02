package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
)

func TestMCPSearchExpensesSortByAmountSummaryAndAuditFields(t *testing.T) {
	ctx := context.Background()
	h := newMCPTestHarness(t, []string{"alex@example.com", "sam@example.com"}, nil, 40)
	groupID := mustCreateGroup(t, h, h.alex.ID, "Household", "USD", []string{h.sam.ID})

	oldDate := time.Now().UTC().AddDate(0, 0, -60).Format("2006-01-02")
	settleDate := time.Now().UTC().AddDate(0, 0, -5).Format("2006-01-02")
	recentDate := time.Now().UTC().AddDate(0, 0, -2).Format("2006-01-02")

	oldID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Hidden Old Yacht",
		"category":        "Travel",
		"expense_date":    oldDate,
		"amount_minor":    50000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
	})
	mustSettle(t, h, h.alex.ID, groupID, h.sam.ID, h.alex.ID, 25000, settleDate)

	// Seed a recurring bill and confirm it to produce an expense with recurring_rule_id.
	rule, err := h.queries.CreateRecurringRule(ctx, sqlc.CreateRecurringRuleParams{
		ID:              "rec_fiber",
		GroupID:         groupID,
		Payee:           "Sonic Fiber",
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
		IntervalCount:   1,
		IntervalUnit:    "months",
		DayOfMonth:      1,
		NextRunDate:     recentDate,
		Active:          1,
		CreatedBy:       h.alex.ID,
		CreatedAt:       db.NowRFC3339(),
		UpdatedAt:       db.NowRFC3339(),
	})
	if err != nil {
		t.Fatalf("create recurring rule: %v", err)
	}
	confRes, confBody := h.callTool(t, h.alexToken, "confirm_recurring_bill", map[string]any{
		"group_id":          groupID,
		"rule_id":           rule.ID,
		"expected_run_date": recentDate,
	})
	if confRes.IsError {
		t.Fatalf("confirm recurring bill failed: %+v", confBody)
	}
	exp80ID := confBody["expense"].(map[string]any)["id"].(string)

	// Attach receipt_uri directly in DB, add a comment, and add a confirmed $20 refund on exp80ID.
	if _, err := h.srvDB.ExecContext(ctx, `UPDATE expenses SET receipt_uri = '/api/attachments/test-receipt.jpg' WHERE id = ?`, exp80ID); err != nil {
		t.Fatalf("set receipt_uri: %v", err)
	}
	cmRes, cmBody := h.callTool(t, h.alexToken, "add_comments", map[string]any{
		"group_id": groupID,
		"comments": []map[string]any{{"expense_id": exp80ID, "body": "Confirmed promo rate"}},
	})
	if cmRes.IsError {
		t.Fatalf("add_comments failed: %+v", cmBody)
	}
	rfRes, rfBody := h.callTool(t, h.alexToken, "add_refunds", map[string]any{
		"group_id": groupID,
		"refunds": []map[string]any{{
			"expense_id":  exp80ID,
			"mode":        "proportional",
			"amount":      "20.00",
			"status":      "confirmed",
			"date":        recentDate,
			"description": "Outage credit",
			"note":        "2-day outage",
		}},
	})
	if rfRes.IsError {
		t.Fatalf("add_refunds failed: %+v", rfBody)
	}

	// Add an in-window refund ($15.00) on the out-of-window oldID to test parent_expense_id redaction.
	recOldRf := h.apiPost(t, h.alex.ID, fmt.Sprintf("/api/groups/%s/expenses/%s/refunds", groupID, oldID), map[string]any{
		"mode":         "proportional",
		"amount_minor": 1500,
		"status":       "pending",
		"refund_date":  recentDate,
		"description":  "Late rebate",
	})
	if recOldRf.Code != http.StatusOK && recOldRf.Code != http.StatusCreated {
		t.Fatalf("seed refund on old expense failed: status=%d body=%s", recOldRf.Code, recOldRf.Body.String())
	}

	// Add two more visible expenses ($30 Sam Groceries, $10 Alex Dining).
	mustCreateExpense(t, h, h.sam.ID, groupID, map[string]any{
		"payee":           "Local Market",
		"category":        "Groceries",
		"expense_date":    recentDate,
		"amount_minor":    3000,
		"paid_by_user_id": h.sam.ID,
		"split_mode":      "equal",
	})
	mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Boba Shop",
		"category":        "Dining",
		"expense_date":    recentDate,
		"amount_minor":    1000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
	})

	// Search sorted by amount descending with limit=2 (smaller than total=5 to prove summary covers ALL matched visible items).
	res, body := h.callTool(t, h.alexToken, "search_expenses", map[string]any{
		"group_id": groupID,
		"sort_by":  "amount",
		"limit":    2,
	})
	if res.IsError {
		t.Fatalf("search_expenses sort_by=amount failed: %+v", body)
	}
	if strings.Contains(res.Content[0].Text, "Hidden Old Yacht") || strings.Contains(res.Content[0].Text, "/api/attachments/") {
		t.Fatalf("search_expenses leaked out-of-window expense or receipt_uri: %s", res.Content[0].Text)
	}
	if body["sort_by"] != "amount" || int(body["total_count"].(float64)) != 5 {
		t.Fatalf("expected sort_by=amount total_count=5, got %+v", body)
	}

	// Verify exact server-computed summary across all 5 matched visible items (3 expenses = $120, 1 confirmed refund = $20, 1 pending refund = $15, net = $100).
	summary := body["summary"].(map[string]any)
	if int(summary["matched_count"].(float64)) != 5 || int(summary["expense_count"].(float64)) != 3 || int(summary["refund_count"].(float64)) != 2 {
		t.Fatalf("unexpected summary counts: %+v", summary)
	}
	if int64(summary["gross_total_minor"].(float64)) != 12000 || summary["gross_total"] != "$120.00" {
		t.Fatalf("unexpected gross_total: %+v", summary)
	}
	if int64(summary["refunds_total_minor"].(float64)) != 2000 || summary["refunds_total"] != "$20.00" {
		t.Fatalf("unexpected refunds_total: %+v", summary)
	}
	if int64(summary["pending_refunds_total_minor"].(float64)) != 1500 || summary["pending_refunds_total"] != "$15.00" {
		t.Fatalf("unexpected pending_refunds_total: %+v", summary)
	}
	if int64(summary["net_total_minor"].(float64)) != 10000 || summary["net_total"] != "$100.00" {
		t.Fatalf("unexpected net_total: %+v", summary)
	}
	if len(summary["by_category"].([]any)) != 3 || len(summary["by_payer"].([]any)) != 2 {
		t.Fatalf("expected 3 categories & 2 payers in summary, got %+v", summary)
	}

	// Page 1 items: $80 Sonic Fiber, $30 Local Market. Check metadata-audit fields on Sonic Fiber!
	items1 := body["items"].([]any)
	if len(items1) != 2 {
		t.Fatalf("expected 2 items on page 1, got %d", len(items1))
	}
	i0 := items1[0].(map[string]any)
	if i0["id"] != exp80ID || int64(i0["amount_minor"].(float64)) != 8000 {
		t.Fatalf("expected exp80ID first (8000), got %+v", i0)
	}
	if i0["has_receipt"] != true || int(i0["comment_count"].(float64)) != 1 || int(i0["refund_count"].(float64)) != 1 || i0["recurring_rule_id"] != rule.ID {
		t.Fatalf("expected audit fields has_receipt=true comment_count=1 refund_count=1 recurring_rule_id=%s, got %+v", rule.ID, i0)
	}
	i1 := items1[1].(map[string]any)
	if int64(i1["amount_minor"].(float64)) != 3000 || i1["has_receipt"] != false || int(i1["comment_count"].(float64)) != 0 || int(i1["refund_count"].(float64)) != 0 {
		t.Fatalf("unexpected second item: %+v", i1)
	}

	// Cross-sort cursor must be rejected.
	amtCursor := body["next_cursor"].(string)
	badCurRes, badCurBody := h.callTool(t, h.alexToken, "search_expenses", map[string]any{
		"group_id": groupID,
		"sort_by":  "date",
		"cursor":   amtCursor,
	})
	if !badCurRes.IsError || badCurBody["error"] != "validation_error" {
		t.Fatalf("mismatched sort_by cursor expected validation_error, got isError=%v body=%+v", badCurRes.IsError, badCurBody)
	}

	// Page 2 with sort_by="amount" returns $20 refund (with visible parent_expense_id), $15 refund (parent_expense_id omitted!), $10 Boba Shop.
	res2, body2 := h.callTool(t, h.alexToken, "search_expenses", map[string]any{
		"group_id": groupID,
		"sort_by":  "amount",
		"limit":    5,
		"cursor":   amtCursor,
	})
	if res2.IsError {
		t.Fatalf("page 2 sort_by=amount failed: %+v", body2)
	}
	items2 := body2["items"].([]any)
	if len(items2) != 3 {
		t.Fatalf("expected 3 remaining items on page 2, got %d: %+v", len(items2), items2)
	}
	rfVisible := items2[0].(map[string]any)
	rfHiddenParent := items2[1].(map[string]any)
	exp10 := items2[2].(map[string]any)
	if rfVisible["item_type"] != "refund" || rfVisible["parent_expense_id"] != exp80ID || rfVisible["refund_status"] != "confirmed" || rfVisible["note"] != "2-day outage" {
		t.Fatalf("unexpected visible-parent refund item: %+v", rfVisible)
	}
	if rfHiddenParent["item_type"] != "refund" || rfHiddenParent["refund_status"] != "pending" {
		t.Fatalf("unexpected hidden-parent refund item: %+v", rfHiddenParent)
	}
	if _, hasParentID := rfHiddenParent["parent_expense_id"]; hasParentID {
		t.Fatalf("refund with out-of-window parent must NOT expose parent_expense_id: %+v", rfHiddenParent)
	}
	if exp10["item_type"] != "expense" || int64(exp10["amount_minor"].(float64)) != 1000 {
		t.Fatalf("unexpected last item: %+v", exp10)
	}
}

func TestMCPSearchExpensesFiltersAndPrivacy(t *testing.T) {
	ctx := context.Background()
	h := newMCPTestHarness(t, []string{"alex@example.com", "sam@example.com"}, nil, 40)
	groupID := mustCreateGroup(t, h, h.alex.ID, "Household", "USD", []string{h.sam.ID})

	now := time.Now().UTC()
	oldDate := now.AddDate(0, 0, -60).Format("2006-01-02")
	settleDate := now.AddDate(0, 0, -55).Format("2006-01-02")
	recentDate := now.AddDate(0, 0, -3).Format("2006-01-02")

	// Out-of-window settled expense: tagged, recurring, personal — parent privacy check.
	for _, rr := range []struct {
		id, payee, splitMode string
		amt                  int64
	}{
		{"rule_secret_old", "Secret Old Personal Bill", "personal", 4000},
		{"rule_fiber", "Fiber Internet", "equal", 8000},
	} {
		if _, err := h.queries.CreateRecurringRule(ctx, sqlc.CreateRecurringRuleParams{
			ID:              rr.id,
			GroupID:         groupID,
			Payee:           rr.payee,
			Category:        "Utilities",
			TagsJson:        `[]`,
			AmountMinor:     rr.amt,
			Currency:        "USD",
			PaidByUserID:    h.alex.ID,
			SplitMode:       rr.splitMode,
			SplitConfigJson: `{}`,
			Frequency:       "monthly",
			IntervalCount:   1,
			IntervalUnit:    "months",
			DayOfMonth:      1,
			NextRunDate:     recentDate,
			Active:          1,
			CreatedBy:       h.alex.ID,
			CreatedAt:       db.NowRFC3339(),
			UpdatedAt:       db.NowRFC3339(),
		}); err != nil {
			t.Fatalf("create recurring rule %s: %v", rr.id, err)
		}
	}
	oldExpID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Secret Old Personal Bill",
		"tags":            []string{"secret-parent-tag"},
		"expense_date":    oldDate,
		"amount_minor":    4000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "personal",
	})
	if _, err := h.srvDB.ExecContext(ctx, `UPDATE expenses SET recurring_rule_id = 'rule_secret_old' WHERE id = ?`, oldExpID); err != nil {
		t.Fatalf("set old recurring_rule_id: %v", err)
	}
	// Balance-creating expense so settlement succeeds and pushes oldExpID beneath settlement line.
	_ = mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Old Shared Rent",
		"expense_date":    oldDate,
		"amount_minor":    2000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
		"participants":    []string{h.alex.ID, h.sam.ID},
	})
	mustSettle(t, h, h.alex.ID, groupID, h.sam.ID, h.alex.ID, 1000, settleDate)

	// In-window refund on out-of-window parent (inserted directly via sqlc).
	orphanRefID := "rf_orphan_parent"
	nowTS := db.NowRFC3339()
	if _, err := h.queries.CreateRefund(ctx, sqlc.CreateRefundParams{
		ID:                orphanRefID,
		GroupID:           groupID,
		ExpenseID:         oldExpID,
		Description:       "In-Window Mystery Refund",
		RefundDate:        recentDate,
		AmountMinor:       500,
		Currency:          "USD",
		ReceivedByUserID:  h.alex.ID,
		Mode:              "proportional",
		RefundedItemsJson: "[]",
		SplitsJson:        fmt.Sprintf(`{%q:500}`, h.alex.ID),
		Status:            "pending",
		Note:              "",
		CreatedBy:         h.alex.ID,
		CreatedAt:         nowTS,
		UpdatedAt:         nowTS,
	}); err != nil {
		t.Fatalf("insert orphan-parent refund: %v", err)
	}

	// Visible expenses covering every filter dimension.
	expEqualRecReceipt := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Fiber Internet",
		"tags":            []string{"utilities"},
		"expense_date":    recentDate,
		"amount_minor":    8000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
		"participants":    []string{h.alex.ID, h.sam.ID},
	})
	if _, err := h.srvDB.ExecContext(ctx, `UPDATE expenses SET receipt_uri = '/api/attachments/internet.jpg', recurring_rule_id = 'rule_fiber' WHERE id = ?`, expEqualRecReceipt); err != nil {
		t.Fatalf("update Fiber Internet receipt/recurring: %v", err)
	}

	expPersonalUntagged := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Solo Coffee",
		"expense_date":    recentDate,
		"amount_minor":    600,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "personal",
	})
	expExact := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Exact Split Dinner",
		"expense_date":    recentDate,
		"amount_minor":    5000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "exact",
		"exact_minor": map[string]int64{
			h.alex.ID: 3000,
			h.sam.ID:  2000,
		},
	})

	// Add a confirmed refund on expEqualRecReceipt (tagged, recurring, equal/shared).
	rfRes, rfBody := h.callTool(t, h.alexToken, "add_refunds", map[string]any{
		"group_id": groupID,
		"refunds": []map[string]any{{
			"expense_id":  expEqualRecReceipt,
			"mode":        "proportional",
			"amount":      "10.00",
			"status":      "confirmed",
			"description": "ISP promo credit",
			"date":        recentDate,
		}},
	})
	if rfRes.IsError {
		t.Fatalf("add_refunds failed: %+v", rfBody)
	}
	confRefID := rfBody["results"].([]any)[0].(map[string]any)["refund_id"].(string)

	searchWithSummary := func(args map[string]any) (map[string]bool, map[string]any) {
		t.Helper()
		a := map[string]any{"group_id": groupID, "limit": 50}
		for k, v := range args {
			a[k] = v
		}
		res, body := h.callTool(t, h.alexToken, "search_expenses", a)
		if res.IsError {
			t.Fatalf("search_expenses(%+v) failed: %+v", args, body)
		}
		if strings.Contains(res.Content[0].Text, "secret-parent-tag") || strings.Contains(res.Content[0].Text, "Secret Old Personal Bill") {
			t.Fatalf("search_expenses leaked out-of-window parent: %s", res.Content[0].Text)
		}
		out := make(map[string]bool)
		for _, raw := range body["items"].([]any) {
			out[raw.(map[string]any)["id"].(string)] = true
		}
		return out, body["summary"].(map[string]any)
	}
	assertExactSet := func(label string, got map[string]bool, want ...string) {
		t.Helper()
		if len(got) != len(want) {
			t.Fatalf("%s got %d items (%+v), want %v", label, len(got), got, want)
		}
		for _, id := range want {
			if !got[id] {
				t.Fatalf("%s missing %s in %+v", label, id, got)
			}
		}
	}

	// untagged true/false & privacy on out-of-window parent refund.
	untaggedTrue, sumUT := searchWithSummary(map[string]any{"untagged": true})
	assertExactSet("untagged=true", untaggedTrue, expPersonalUntagged, expExact)
	if int(sumUT["expense_count"].(float64)) != 2 || int(sumUT["refund_count"].(float64)) != 0 {
		t.Fatalf("untagged=true summary unexpected: %+v", sumUT)
	}
	untaggedFalse, _ := searchWithSummary(map[string]any{"untagged": false})
	assertExactSet("untagged=false", untaggedFalse, expEqualRecReceipt, confRefID)
	// untagged=false + tag is allowed and narrows consistently.
	untaggedFalseTag, _ := searchWithSummary(map[string]any{"untagged": false, "tag": "utilities"})
	assertExactSet("untagged=false+tag", untaggedFalseTag, expEqualRecReceipt, confRefID)
	// Mutual exclusion: untagged=true + tag.
	if res, body := h.callTool(t, h.alexToken, "search_expenses", map[string]any{
		"group_id": groupID, "untagged": true, "tag": "utilities",
	}); !res.IsError || body["error"] != "validation_error" {
		t.Fatalf("expected validation_error for untagged=true + tag, got %+v", body)
	}

	// has_receipt true/false excludes all refunds.
	hasRecTrue, sumHRT := searchWithSummary(map[string]any{"has_receipt": true})
	assertExactSet("has_receipt=true", hasRecTrue, expEqualRecReceipt)
	if int(sumHRT["expense_count"].(float64)) != 1 || int(sumHRT["refund_count"].(float64)) != 0 {
		t.Fatalf("has_receipt=true summary unexpected: %+v", sumHRT)
	}
	hasRecFalse, sumHRF := searchWithSummary(map[string]any{"has_receipt": false})
	assertExactSet("has_receipt=false", hasRecFalse, expPersonalUntagged, expExact)
	if int(sumHRF["refund_count"].(float64)) != 0 {
		t.Fatalf("has_receipt=false summary must exclude refunds: %+v", sumHRF)
	}

	// refund_status pending/confirmed returns refunds only + validation errors.
	refPending, sumRP := searchWithSummary(map[string]any{"refund_status": "pending"})
	assertExactSet("refund_status=pending", refPending, orphanRefID)
	if int(sumRP["expense_count"].(float64)) != 0 || int64(sumRP["gross_total_minor"].(float64)) != 0 || int64(sumRP["pending_refunds_total_minor"].(float64)) <= 0 {
		t.Fatalf("refund_status=pending summary unexpected: %+v", sumRP)
	}
	refConfirmed, sumRC := searchWithSummary(map[string]any{"refund_status": "confirmed"})
	assertExactSet("refund_status=confirmed", refConfirmed, confRefID)
	if int(sumRC["expense_count"].(float64)) != 0 || int64(sumRC["gross_total_minor"].(float64)) != 0 || int(sumRC["refund_count"].(float64)) != 1 || int64(sumRC["refunds_total_minor"].(float64)) <= 0 {
		t.Fatalf("refund_status=confirmed summary unexpected: %+v", sumRC)
	}
	if res, body := h.callTool(t, h.alexToken, "search_expenses", map[string]any{
		"group_id": groupID, "refund_status": "confirmed", "include_refunds": false,
	}); !res.IsError || body["error"] != "validation_error" {
		t.Fatalf("expected validation_error for refund_status with include_refunds=false, got %+v", body)
	}
	if res, body := h.callTool(t, h.alexToken, "search_expenses", map[string]any{
		"group_id": groupID, "refund_status": "pending", "has_receipt": false,
	}); !res.IsError || body["error"] != "validation_error" {
		t.Fatalf("expected validation_error for refund_status with has_receipt, got %+v", body)
	}
	assertSchemaEnumRejected := func(args map[string]any, field string) {
		t.Helper()
		rec := h.postMCP(t, h.alexToken, "2025-11-25", map[string]any{
			"jsonrpc": "2.0",
			"id":      99,
			"method":  "tools/call",
			"params": map[string]any{
				"name":      "search_expenses",
				"arguments": args,
			},
		}, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("tools/call search_expenses (%s): HTTP %d body=%s", field, rec.Code, rec.Body.String())
		}
		var rpc jsonRPCResp
		if err := json.Unmarshal(rec.Body.Bytes(), &rpc); err != nil {
			t.Fatalf("decode rpc (%s): %v", field, err)
		}
		if rpc.Error != nil {
			if !strings.Contains(rpc.Error.Message, field) {
				t.Fatalf("expected RPC error mentioning %q, got %+v", field, rpc.Error)
			}
			return
		}
		var res mcpToolCallResp
		if err := json.Unmarshal(rpc.Result, &res); err != nil {
			t.Fatalf("decode result (%s): %v", field, err)
		}
		if !res.IsError || len(res.Content) != 1 || !strings.Contains(res.Content[0].Text, field) || !strings.Contains(res.Content[0].Text, "enum") {
			t.Fatalf("expected schema enum rejection for %s, got isError=%v content=%+v", field, res.IsError, res.Content)
		}
	}
	assertSchemaEnumRejected(map[string]any{"group_id": groupID, "refund_status": "bogus"}, "refund_status")

	// recurring true/false & privacy on out-of-window parent refund.
	recTrue, sumRec := searchWithSummary(map[string]any{"recurring": true})
	assertExactSet("recurring=true", recTrue, expEqualRecReceipt, confRefID)
	if int(sumRec["expense_count"].(float64)) != 1 || int(sumRec["refund_count"].(float64)) != 1 {
		t.Fatalf("recurring=true summary unexpected: %+v", sumRec)
	}
	recFalse, _ := searchWithSummary(map[string]any{"recurring": false})
	assertExactSet("recurring=false", recFalse, expPersonalUntagged, expExact)

	// split_mode shared/personal/exact/equal & privacy on out-of-window parent refund.
	smPersonal, _ := searchWithSummary(map[string]any{"split_mode": "personal"})
	assertExactSet("split_mode=personal", smPersonal, expPersonalUntagged)
	smShared, sumSh := searchWithSummary(map[string]any{"split_mode": "shared"})
	assertExactSet("split_mode=shared", smShared, expEqualRecReceipt, expExact, confRefID)
	if int(sumSh["expense_count"].(float64)) != 2 || int(sumSh["refund_count"].(float64)) != 1 {
		t.Fatalf("split_mode=shared summary unexpected: %+v", sumSh)
	}
	smExact, _ := searchWithSummary(map[string]any{"split_mode": "exact"})
	assertExactSet("split_mode=exact", smExact, expExact)
	smEqual, _ := searchWithSummary(map[string]any{"split_mode": "equal"})
	assertExactSet("split_mode=equal", smEqual, expEqualRecReceipt, confRefID)
	for _, unusedMode := range []string{"percent", "shares", "itemized"} {
		gotUnused, _ := searchWithSummary(map[string]any{"split_mode": unusedMode})
		assertExactSet("split_mode="+unusedMode, gotUnused)
	}
	assertSchemaEnumRejected(map[string]any{"group_id": groupID, "split_mode": "invalid_mode"}, "split_mode")

	// Unfiltered search still surfaces orphanRefID with no leaked parent metadata.
	allIDs, _ := searchWithSummary(nil)
	assertExactSet("unfiltered", allIDs, expEqualRecReceipt, expPersonalUntagged, expExact, confRefID, orphanRefID)
}
