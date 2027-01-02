package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestMCPCheckDuplicateExpensesReconciliationFeatures(t *testing.T) {
	h := newMCPTestHarness(t, []string{"alex@example.com", "sam@example.com"}, nil, 40)
	groupID := mustCreateGroup(t, h, h.alex.ID, "Household", "USD", []string{h.sam.ID})

	today := time.Now().UTC().Format("2006-01-02")
	twoDaysAgo := time.Now().UTC().AddDate(0, 0, -2).Format("2006-01-02")
	tenDaysAgo := time.Now().UTC().AddDate(0, 0, -10).Format("2006-01-02")
	fiftyDaysAgo := time.Now().UTC().AddDate(0, 0, -50).Format("2006-01-02")

	// 1. Recurring rule + linked visible expense.
	ruleID := mustCreateRecurringREST(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Netflix",
		"description":     "Streaming",
		"amount_minor":    1599,
		"paid_by_user_id": h.alex.ID,
		"frequency":       "monthly",
		"day_of_month":    time.Now().UTC().Day(),
		"next_run_date":   today,
	})
	recExpID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Netflix",
		"expense_date":    today,
		"amount_minor":    1599,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
	})
	mustAttachRecurringREST(t, h, h.alex.ID, groupID, ruleID, []string{recExpID})

	// 2. Expense with order_id metadata, shifted >3d with partial-shipment amount diff.
	orderExpID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Amazon Marketplace",
		"expense_date":    tenDaysAgo,
		"amount_minor":    3200,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
		"metadata":        map[string]string{"order_id": "AMZ-9001"},
	})

	// 3. FX expense: ¥1500 JPY stored as $10.05 USD (plus a $15.00 USD coincidence).
	fxExpID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Tokyo Ramen",
		"expense_date":    twoDaysAgo,
		"amount_minor":    1005,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
		"currency":        "JPY",
		"fx_rate":         "149.25",
		"fx_rate_date":    twoDaysAgo,
	})
	// Force original_amount_minor to exact 1500 JPY in case fx_rate rounding differs.
	if _, err := h.srvDB.Exec(
		`UPDATE expenses SET original_amount_minor = 1500, original_currency = 'JPY' WHERE id = ?`,
		fxExpID,
	); err != nil {
		t.Fatalf("update fx original amount: %v", err)
	}
	mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Tokyo Ramen",
		"expense_date":    today,
		"amount_minor":    1500,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
	})

	// 4. Restaurant charge for near-amount tip delta test ($50.00 vs $58.00).
	tipExpID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Bistro Verde",
		"expense_date":    today,
		"amount_minor":    5000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
	})

	// 5. Parent expense + existing refund for refund candidate test.
	parentID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Target Store",
		"expense_date":    tenDaysAgo,
		"amount_minor":    8000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
		"metadata":        map[string]string{"external_id": "TGT-REF-42"},
	})
	rfRec := h.apiPost(t, h.alex.ID, fmt.Sprintf("/api/groups/%s/expenses/%s/refunds", groupID, parentID), map[string]any{
		"mode":         "proportional",
		"amount_minor": 2000,
		"status":       "confirmed",
		"refund_date":  today,
		"description":  "Returned sweater",
	})
	if rfRec.Code != http.StatusOK && rfRec.Code != http.StatusCreated {
		t.Fatalf("create refund: HTTP %d body=%s", rfRec.Code, rfRec.Body.String())
	}

	// Run batch reconciliation check.
	res, body := h.callTool(t, h.alexToken, "check_duplicate_expenses", map[string]any{
		"group_id": groupID,
		"candidates": []map[string]any{
			{ // 0: exact + recurring_rule_id + recurring_hints
				"date":   today,
				"amount": "15.99",
				"payee":  "Netflix",
			},
			{ // 1: order_id_match (shifted 10d, partial amount diff)
				"date":     today,
				"amount":   "25.00",
				"payee":    "AMZN Mktp",
				"order_id": "amz-9001",
			},
			{ // 2: foreign-currency JPY fx_original_match (must NOT match $15.00 USD)
				"date":     today,
				"amount":   "1500",
				"currency": "JPY",
				"payee":    "Tokyo Ramen",
			},
			{ // 3: near_amount_same_merchant (tip added: +$8.00)
				"date":   today,
				"amount": "58.00",
				"payee":  "Bistro Verde",
			},
			{ // 4: refund matching existing refund + parent candidate (with refund_count=1)
				"kind":        "refund",
				"date":        today,
				"amount":      "20.00",
				"payee":       "Target",
				"external_id": "tgt-ref-42",
			},
			{ // 5: recurring hint on near-amount candidate before rolling cutoff
				"date":   fiftyDaysAgo,
				"amount": "16.99",
				"payee":  "Netflix",
			},
			{ // 6: foreign currency rejected on refund
				"kind":     "refund",
				"date":     today,
				"amount":   "1500",
				"currency": "JPY",
				"payee":    "Tokyo Ramen",
			},
			{ // 7: control char in external_id rejected
				"date":        today,
				"amount":      "5.00",
				"payee":       "Bad",
				"external_id": "abc\x00def",
			},
		},
	})
	if res.IsError {
		t.Fatalf("check_duplicate_expenses failed: %+v", body)
	}
	results := body["results"].([]any)
	if len(results) != 8 {
		t.Fatalf("expected 8 results, got %d", len(results))
	}

	// 0: Netflix exact + recurring_rule_id + split_mode + refund_count + recurring_hints.
	r0 := results[0].(map[string]any)
	if r0["kind"] != "debit" || r0["candidate_before_rolling_cutoff"] != false {
		t.Fatalf("r0 unexpected kind/cutoff: %+v", r0)
	}
	m0 := r0["matches"].([]any)[0].(map[string]any)
	if m0["expense_id"] != recExpID || m0["recurring_rule_id"] != ruleID || m0["split_mode"] != "equal" || int(m0["refund_count"].(float64)) != 0 {
		t.Fatalf("r0 match enrichment mismatch: %+v", m0)
	}
	hints0, _ := r0["recurring_hints"].([]any)
	if len(hints0) != 1 || hints0[0].(map[string]any)["rule_id"] != ruleID {
		t.Fatalf("r0 expected recurring_hints for %s, got %+v", ruleID, r0["recurring_hints"])
	}

	// 1: order_id_match ignoring 10-day shift & amount diff.
	r1 := results[1].(map[string]any)
	m1 := r1["matches"].([]any)[0].(map[string]any)
	if m1["expense_id"] != orderExpID || m1["reason"] != "order_id_match" || int64(m1["amount_diff_minor"].(float64)) != -700 {
		t.Fatalf("r1 order_id_match mismatch: %+v", m1)
	}
	if m1["amount_diff_formatted"] != "-$7.00" {
		t.Fatalf("r1 amount_diff_formatted = %v, want -$7.00", m1["amount_diff_formatted"])
	}

	// 2: JPY candidate matches fxExpID via fx_original_match only.
	r2 := results[2].(map[string]any)
	m2List := r2["matches"].([]any)
	if len(m2List) != 1 {
		t.Fatalf("r2 expected exactly 1 fx_original_match (not USD coincidence), got %+v", m2List)
	}
	m2 := m2List[0].(map[string]any)
	if m2["expense_id"] != fxExpID || m2["reason"] != "fx_original_match" || m2["original_currency"] != "JPY" || int64(m2["original_amount_minor"].(float64)) != 1500 {
		t.Fatalf("r2 fx_original_match mismatch: %+v", m2)
	}
	if _, hasFP := r2["fingerprint"]; hasFP {
		t.Fatalf("r2 foreign currency candidate should not emit group-currency fingerprint: %+v", r2)
	}

	// 3: near_amount_same_merchant.
	r3 := results[3].(map[string]any)
	m3 := r3["matches"].([]any)[0].(map[string]any)
	if m3["expense_id"] != tipExpID || m3["reason"] != "near_amount_same_merchant" || int64(m3["amount_diff_minor"].(float64)) != 800 {
		t.Fatalf("r3 near_amount mismatch: %+v", m3)
	}

	// 4: refund matches existing refund & parent candidate (refund_count=1).
	r4 := results[4].(map[string]any)
	if r4["kind"] != "refund" || r4["has_matches"] != true {
		t.Fatalf("r4 unexpected refund result: %+v", r4)
	}
	er4 := r4["existing_refund_matches"].([]any)
	pc4 := r4["refund_parent_candidates"].([]any)
	if len(er4) != 1 || er4[0].(map[string]any)["expense_id"] != parentID || er4[0].(map[string]any)["reason"] != "order_id_match" {
		t.Fatalf("r4 existing_refund_matches mismatch: %+v", er4)
	}
	if len(pc4) != 1 || pc4[0].(map[string]any)["expense_id"] != parentID || int(pc4[0].(map[string]any)["refund_count"].(float64)) != 1 {
		t.Fatalf("r4 refund_parent_candidates mismatch: %+v", pc4)
	}

	// 5: candidate_before_rolling_cutoff=true (pure date check).
	r5 := results[5].(map[string]any)
	if r5["candidate_before_rolling_cutoff"] != true {
		t.Fatalf("r5 expected candidate_before_rolling_cutoff=true, got %+v", r5)
	}

	// 6 & 7: failed validations.
	for _, idx := range []int{6, 7} {
		rf := results[idx].(map[string]any)
		if rf["status"] != "failed" || rf["error"] != "validation_error" {
			t.Fatalf("results[%d] expected validation_error failure, got %+v", idx, rf)
		}
	}
	sum := body["summary"].(map[string]any)
	if int(sum["total"].(float64)) != 8 || int(sum["with_matches"].(float64)) != 5 || int(sum["without_matches"].(float64)) != 1 || int(sum["failed"].(float64)) != 2 {
		t.Fatalf("unexpected summary: %+v", sum)
	}

	// Verify custom 6-month recurring hint exposes frequency, interval_count, and interval_unit.
	gooseRuleID := mustCreateRecurringREST(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Goose Insurance",
		"description":     "6-month policy",
		"amount_minor":    245868,
		"paid_by_user_id": h.alex.ID,
		"frequency":       "custom",
		"interval_count":  6,
		"interval_unit":   "months",
		"day_of_month":    time.Now().UTC().Day(),
		"next_run_date":   today,
	})
	gooseRes, gooseBody := h.callTool(t, h.alexToken, "check_duplicate_expenses", map[string]any{
		"group_id": groupID,
		"candidates": []map[string]any{
			{
				"date":   today,
				"amount": "2458.68",
				"payee":  "Goose Insurance",
			},
		},
	})
	if gooseRes.IsError {
		t.Fatalf("goose check_duplicate_expenses failed: %+v", gooseBody)
	}
	gooseHints, _ := gooseBody["results"].([]any)[0].(map[string]any)["recurring_hints"].([]any)
	if len(gooseHints) != 1 {
		t.Fatalf("expected 1 goose recurring hint, got %+v", gooseHints)
	}
	gh := gooseHints[0].(map[string]any)
	if gh["rule_id"] != gooseRuleID || gh["frequency"] != "custom" || gh["interval_count"] != float64(6) || gh["interval_unit"] != "months" {
		t.Fatalf("unexpected goose recurring hint: %+v", gh)
	}
}

func TestMCPCheckDuplicateExpensesReconciliationPrivacy(t *testing.T) {
	h := newMCPTestHarness(t, []string{"alex@example.com", "sam@example.com"}, nil, 30)
	groupID := mustCreateGroup(t, h, h.alex.ID, "Household", "USD", []string{h.sam.ID})

	oldDate := time.Now().UTC().AddDate(0, 0, -60).Format("2006-01-02")
	settleDate := time.Now().UTC().AddDate(0, 0, -10).Format("2006-01-02")
	today := time.Now().UTC().Format("2006-01-02")

	hiddenOrderID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Secret Vendor Alpha",
		"description":     "Confidential item",
		"expense_date":    oldDate,
		"amount_minor":    7500,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
		"metadata":        map[string]string{"order_id": "SECRET-ORD-1"},
	})
	hiddenFXID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Secret Tokyo Hotel",
		"expense_date":    oldDate,
		"amount_minor":    10000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
	})
	if _, err := h.srvDB.Exec(
		`UPDATE expenses SET original_amount_minor = 15000, original_currency = 'JPY' WHERE id = ?`,
		hiddenFXID,
	); err != nil {
		t.Fatalf("set hidden fx original: %v", err)
	}
	// In-window refund on an out-of-window parent MUST still be redacted.
	rfRec := h.apiPost(t, h.alex.ID, fmt.Sprintf("/api/groups/%s/expenses/%s/refunds", groupID, hiddenOrderID), map[string]any{
		"mode":         "proportional",
		"amount_minor": 2500,
		"status":       "confirmed",
		"refund_date":  today,
		"description":  "Secret Refund Desc",
	})
	if rfRec.Code != http.StatusOK && rfRec.Code != http.StatusCreated {
		t.Fatalf("seed hidden parent refund: HTTP %d body=%s", rfRec.Code, rfRec.Body.String())
	}

	mustSettle(t, h, h.alex.ID, groupID, h.sam.ID, h.alex.ID, 7500, settleDate)

	res, body := h.callTool(t, h.alexToken, "check_duplicate_expenses", map[string]any{
		"group_id": groupID,
		"candidates": []map[string]any{
			{ // 0: order_id_match + exclude_expense_id probing MUST NOT suppress redaction
				"date":               today,
				"amount":             "12.00",
				"payee":              "Unrelated",
				"order_id":           "SECRET-ORD-1",
				"exclude_expense_id": hiddenOrderID,
			},
			{ // 1: fx_original_match against hidden expense
				"date":     oldDate,
				"amount":   "15000",
				"currency": "JPY",
				"payee":    "Hotel",
			},
			{ // 2: near_amount_same_merchant against hidden expense
				"date":   oldDate,
				"amount": "79.00",
				"payee":  "Secret Vendor",
			},
			{ // 3: refund candidate hitting hidden parent AND in-window refund on hidden parent
				"kind":               "refund",
				"date":               today,
				"amount":             "25.00",
				"payee":              "Vendor",
				"order_id":           "SECRET-ORD-1",
				"exclude_expense_id": hiddenOrderID,
			},
		},
	})
	if res.IsError {
		t.Fatalf("check_duplicate_expenses privacy call failed: %+v", body)
	}
	raw := res.Content[0].Text
	for _, secret := range []string{
		hiddenOrderID,
		hiddenFXID,
		"Secret Vendor Alpha",
		"Confidential item",
		"Secret Tokyo Hotel",
		"Secret Refund Desc",
		"SECRET-ORD-1",
	} {
		if strings.Contains(raw, secret) {
			t.Fatalf("privacy leak: response contained %q\nraw=%s", secret, raw)
		}
	}

	results := body["results"].([]any)
	assertOnlyOutside := func(label string, arr []any) {
		t.Helper()
		if len(arr) != 1 {
			t.Fatalf("%s expected 1 redacted item, got %+v", label, arr)
		}
		item := arr[0].(map[string]any)
		if len(item) != 1 || item["outside_mcp_window"] != true {
			t.Fatalf("%s expected strictly {outside_mcp_window:true}, got %+v", label, item)
		}
	}
	assertOnlyOutside("r0.matches", results[0].(map[string]any)["matches"].([]any))
	assertOnlyOutside("r1.matches", results[1].(map[string]any)["matches"].([]any))
	assertOnlyOutside("r2.matches", results[2].(map[string]any)["matches"].([]any))
	r3 := results[3].(map[string]any)
	assertOnlyOutside("r3.existing_refund_matches", r3["existing_refund_matches"].([]any))
	assertOnlyOutside("r3.refund_parent_candidates", r3["refund_parent_candidates"].([]any))
}

func TestMCPCheckDuplicateExpensesRefundCountHidesOutOfWindowRefund(t *testing.T) {
	h := newMCPTestHarness(t, []string{"alex@example.com", "sam@example.com"}, nil, 30)
	groupID := mustCreateGroup(t, h, h.alex.ID, "Household", "USD", []string{h.sam.ID})

	oldDate := time.Now().UTC().AddDate(0, 0, -60).Format("2006-01-02")
	settleDate := time.Now().UTC().AddDate(0, 0, -10).Format("2006-01-02")

	// Create old expense ($100) and old refund ($20), then settle net ($40) so both sit beneath settlement line.
	liftedExpID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Lifted Store",
		"expense_date":    oldDate,
		"amount_minor":    10000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
	})
	rfRec := h.apiPost(t, h.alex.ID, fmt.Sprintf("/api/groups/%s/expenses/%s/refunds", groupID, liftedExpID), map[string]any{
		"mode":         "proportional",
		"amount_minor": 2000,
		"status":       "confirmed",
		"refund_date":  oldDate,
		"description":  "Hidden Settled Refund",
	})
	if rfRec.Code != http.StatusOK && rfRec.Code != http.StatusCreated {
		t.Fatalf("seed old refund: HTTP %d body=%s", rfRec.Code, rfRec.Body.String())
	}
	mustSettle(t, h, h.alex.ID, groupID, h.sam.ID, h.alex.ID, 4000, settleDate)

	// Lift the parent expense back into the open cycle via a post-settlement edit (creating an open adjustment card).
	// The old settled refund remains out-of-window and MUST NOT be counted in refund_count.
	patchBody, _ := json.Marshal(map[string]any{"amount_minor": 11000})
	patchReq := httptest.NewRequest(http.MethodPatch, fmt.Sprintf("/api/groups/%s/expenses/%s", groupID, liftedExpID), strings.NewReader(string(patchBody)))
	patchReq.Host = "ledger.example.com"
	patchReq.Header.Set("Content-Type", "application/json")
	patchReq.AddCookie(h.sessionCookie(t, h.alex.ID))
	patchRec := httptest.NewRecorder()
	h.router.ServeHTTP(patchRec, patchReq)
	if patchRec.Code != http.StatusOK {
		t.Fatalf("lift expense via post-settlement edit: HTTP %d body=%s", patchRec.Code, patchRec.Body.String())
	}

	res, body := h.callTool(t, h.alexToken, "check_duplicate_expenses", map[string]any{
		"group_id": groupID,
		"candidates": []map[string]any{
			{"date": oldDate, "amount": "110.00", "payee": "Lifted Store"},
		},
	})
	if res.IsError {
		t.Fatalf("check_duplicate_expenses failed: %+v", body)
	}
	if strings.Contains(res.Content[0].Text, "Hidden Settled Refund") {
		t.Fatalf("leaked hidden refund description: %s", res.Content[0].Text)
	}
	matches := body["results"].([]any)[0].(map[string]any)["matches"].([]any)
	if len(matches) != 1 {
		t.Fatalf("expected 1 visible lifted match, got %+v", matches)
	}
	m := matches[0].(map[string]any)
	if m["expense_id"] != liftedExpID {
		t.Fatalf("expected match %s, got %+v", liftedExpID, m)
	}
	if gotCount := int(m["refund_count"].(float64)); gotCount != 0 {
		t.Fatalf("expected refund_count=0 (hidden settled refund excluded), got %d (%+v)", gotCount, m)
	}
}

func TestMCPCheckDuplicateExpensesPendingRefundMatchAndPrivacy(t *testing.T) {
	h := newMCPTestHarness(t, []string{"alex@example.com", "sam@example.com"}, nil, 30)
	groupID := mustCreateGroup(t, h, h.alex.ID, "Household", "USD", []string{h.sam.ID})

	now := time.Now().UTC()
	today := now.Format("2006-01-02")
	fourteenDaysAgo := now.AddDate(0, 0, -14).Format("2006-01-02")
	oldDate := now.AddDate(0, 0, -60).Format("2006-01-02")
	settleDate := now.AddDate(0, 0, -10).Format("2006-01-02")

	// Hidden settled parent (>30d ago) with a pending refund — settle BEFORE creating visParentID
	// so the settlement line lands cleanly at zero balance and hides hiddenParentID.
	hiddenParentID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Secret Boutique",
		"description":     "Hidden Gift",
		"expense_date":    oldDate,
		"amount_minor":    9000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
	})
	hiddenRfRec := h.apiPost(t, h.alex.ID, fmt.Sprintf("/api/groups/%s/expenses/%s/refunds", groupID, hiddenParentID), map[string]any{
		"mode":         "proportional",
		"amount_minor": 3000,
		"status":       "pending",
		"refund_date":  fourteenDaysAgo,
		"description":  "Secret Pending Refund",
	})
	if hiddenRfRec.Code != http.StatusOK && hiddenRfRec.Code != http.StatusCreated {
		t.Fatalf("create hidden pending refund: HTTP %d body=%s", hiddenRfRec.Code, hiddenRfRec.Body.String())
	}
	mustSettle(t, h, h.alex.ID, groupID, h.sam.ID, h.alex.ID, 4500, settleDate)

	// Visible pending refund created 14 days ago.
	visParentID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Nordstrom",
		"expense_date":    fourteenDaysAgo,
		"amount_minor":    15000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
	})
	visRfRec := h.apiPost(t, h.alex.ID, fmt.Sprintf("/api/groups/%s/expenses/%s/refunds", groupID, visParentID), map[string]any{
		"mode":         "proportional",
		"amount_minor": 4500,
		"status":       "pending",
		"refund_date":  fourteenDaysAgo,
		"description":  "Nordstrom coat return",
	})
	if visRfRec.Code != http.StatusOK && visRfRec.Code != http.StatusCreated {
		t.Fatalf("create visible pending refund: HTTP %d body=%s", visRfRec.Code, visRfRec.Body.String())
	}
	visRfID := mustExtractJSONField(t, visRfRec.Body.Bytes(), "id")

	res, body := h.callTool(t, h.alexToken, "check_duplicate_expenses", map[string]any{
		"group_id": groupID,
		"candidates": []map[string]any{
			{ // 0: posted 14 days after visible pending refund
				"kind":        "refund",
				"date":        today,
				"amount":      "45.00",
				"payee":       "Nordstrom",
				"description": "Coat return credit",
			},
			{ // 1: matches pending refund whose parent is settled & out-of-window
				"kind":        "refund",
				"date":        today,
				"amount":      "30.00",
				"payee":       "Boutique",
				"description": "Boutique refund",
			},
		},
	})
	if res.IsError {
		t.Fatalf("check_duplicate_expenses failed: %+v", body)
	}

	results := body["results"].([]any)
	r0Matches := results[0].(map[string]any)["existing_refund_matches"].([]any)
	if len(r0Matches) != 1 {
		t.Fatalf("r0 expected 1 existing_refund_match, got %+v", r0Matches)
	}
	m0 := r0Matches[0].(map[string]any)
	if m0["refund_id"] != visRfID || m0["status"] != "pending" || m0["reason"] != "pending_refund_match" {
		t.Fatalf("r0 match mismatch: %+v", m0)
	}
	if m0["reason_label"] != "Pending refund, posted 14 days later" {
		t.Fatalf("r0 reason_label = %v, want %q", m0["reason_label"], "Pending refund, posted 14 days later")
	}
	ageRaw, hasAge := m0["age_days"]
	if !hasAge || int(ageRaw.(float64)) < 13 || int(ageRaw.(float64)) > 15 {
		t.Fatalf("r0 expected age_days ~14, got %v (present=%v)", ageRaw, hasAge)
	}

	raw := res.Content[0].Text
	for _, secret := range []string{hiddenParentID, "Secret Boutique", "Hidden Gift", "Secret Pending Refund"} {
		if strings.Contains(raw, secret) {
			t.Fatalf("privacy leak: response contained %q\nraw=%s", secret, raw)
		}
	}
	r1Matches := results[1].(map[string]any)["existing_refund_matches"].([]any)
	if len(r1Matches) != 1 {
		t.Fatalf("r1 expected 1 redacted match, got %+v", r1Matches)
	}
	m1 := r1Matches[0].(map[string]any)
	if len(m1) != 1 || m1["outside_mcp_window"] != true {
		t.Fatalf("r1 expected strictly {outside_mcp_window:true}, got %+v", m1)
	}
}
