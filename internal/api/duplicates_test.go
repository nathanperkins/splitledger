package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/nathanperkins/splitledger/internal/api"
	"github.com/nathanperkins/splitledger/internal/auth"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/ledger"
)

func assertPrivateNoStoreHeaders(t *testing.T, code int, hdr http.Header, label string) {
	t.Helper()
	if cc := hdr.Get("Cache-Control"); cc != "private, no-store" {
		t.Errorf("%s (status %d): Cache-Control = %q, want %q", label, code, cc, "private, no-store")
	}
	if !strings.Contains(hdr.Get("Vary"), "Cookie") {
		t.Errorf("%s (status %d): Vary = %q, want to include Cookie", label, code, hdr.Get("Vary"))
	}
}

func TestCheckDuplicatesAPI(t *testing.T) {
	h := newTestHarness(t, "development", true, auth.OAuthConfig{})
	groupA := mustCreateGroup(t, h, "Household", []string{"sam@example.com"}, true, h.alex.ID)
	groupB := mustCreateGroup(t, h, "Trip", []string{"jordan@example.com"}, true, h.alex.ID)

	alexCookie := h.sessionCookie(t, h.alex.ID)
	jordanCookie := h.sessionCookie(t, h.jordan.ID)
	checkURL := fmt.Sprintf("/api/groups/%s/expenses/check-duplicates", groupA.ID)

	// 1. Auth 401 + cache headers enforced.
	unauthRec := h.doJSON(t, http.MethodPost, checkURL, map[string]any{
		"description":  "Costco",
		"expense_date": "2026-12-20",
		"amount_minor": 14200,
	}, nil)
	if unauthRec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated check-duplicates = %d, want 401", unauthRec.Code)
	}
	assertPrivateNoStoreHeaders(t, unauthRec.Code, unauthRec.Header(), "unauthenticated")

	// 2. Non-member 403 + cache headers enforced.
	nonMemberRec := h.doJSON(t, http.MethodPost, checkURL, map[string]any{
		"description":  "Costco",
		"expense_date": "2026-12-20",
		"amount_minor": 14200,
	}, jordanCookie)
	if nonMemberRec.Code != http.StatusForbidden {
		t.Fatalf("non-member check-duplicates = %d, want 403", nonMemberRec.Code)
	}
	assertPrivateNoStoreHeaders(t, nonMemberRec.Code, nonMemberRec.Header(), "non-member")

	// 3. Unknown group 404 + cache headers enforced.
	notFoundRec := h.doJSON(t, http.MethodPost, "/api/groups/does-not-exist/expenses/check-duplicates", map[string]any{
		"description":  "Costco",
		"expense_date": "2026-12-20",
		"amount_minor": 14200,
	}, alexCookie)
	if notFoundRec.Code != http.StatusNotFound {
		t.Fatalf("unknown group check-duplicates = %d, want 404", notFoundRec.Code)
	}
	assertPrivateNoStoreHeaders(t, notFoundRec.Code, notFoundRec.Header(), "unknown group")

	// 4. Invalid inputs return 422 + cache headers enforced.
	invalidPayloads := []struct {
		name string
		body map[string]any
	}{
		{"empty description", map[string]any{"description": "   ", "expense_date": "2026-12-20", "amount_minor": 100}},
		{"bad date", map[string]any{"description": "Costco", "expense_date": "2026-13-01", "amount_minor": 100}},
		{"zero amount", map[string]any{"description": "Costco", "expense_date": "2026-12-20", "amount_minor": 0}},
		{"negative amount", map[string]any{"description": "Costco", "expense_date": "2026-12-20", "amount_minor": -50}},
		{"excessive amount", map[string]any{"description": "Costco", "expense_date": "2026-12-20", "amount_minor": ledger.MaxLedgerAmountMinor + 1}},
	}
	for _, tc := range invalidPayloads {
		rec := h.doJSON(t, http.MethodPost, checkURL, tc.body, alexCookie)
		if rec.Code != http.StatusUnprocessableEntity {
			t.Errorf("%s: status = %d, want 422 (body=%s)", tc.name, rec.Code, rec.Body.String())
		}
		assertPrivateNoStoreHeaders(t, rec.Code, rec.Header(), tc.name)
	}

	// 5. CreateExpense persists import_fingerprint in SQLite.
	expA := mustCreateExpense(t, h, groupA.ID, h.alex.ID, map[string]any{
		"description":     "Costco Wholesale Run",
		"expense_date":    "2026-12-20",
		"amount_minor":    14200,
		"paid_by_user_id": h.alex.ID,
	})
	row, err := h.queries.GetExpenseInGroup(context.Background(), sqlc.GetExpenseInGroupParams{
		ID:      expA.ID,
		GroupID: groupA.ID,
	})
	if err != nil {
		t.Fatalf("GetExpenseInGroup: %v", err)
	}
	wantFP := ledger.ExpenseFingerprint("2026-12-20", 14200, "Costco Wholesale Run")
	if !row.ImportFingerprint.Valid || row.ImportFingerprint.String != wantFP {
		t.Fatalf("persisted import_fingerprint = %+v, want %q", row.ImportFingerprint, wantFP)
	}

	// 5b. Empty normalized merchant persists NULL import_fingerprint.
	emptyExp := mustCreateExpense(t, h, groupA.ID, h.alex.ID, map[string]any{
		"description":     "### 1234",
		"expense_date":    "2026-12-20",
		"amount_minor":    500,
		"paid_by_user_id": h.alex.ID,
	})
	emptyRow, err := h.queries.GetExpenseInGroup(context.Background(), sqlc.GetExpenseInGroupParams{
		ID:      emptyExp.ID,
		GroupID: groupA.ID,
	})
	if err != nil {
		t.Fatalf("GetExpenseInGroup(emptyExp): %v", err)
	}
	if emptyRow.ImportFingerprint.Valid {
		t.Fatalf("expected NULL import_fingerprint for punctuation-only description, got %+v", emptyRow.ImportFingerprint)
	}

	// 5c. Itemized CreateExpense computes and persists import_fingerprint from grand total.
	itemExp := mustCreateExpense(t, h, groupA.ID, h.alex.ID, map[string]any{
		"description":     "Target Receipt",
		"expense_date":    "2026-12-22",
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "itemized",
		"tax_minor":       400,
		"items": []map[string]any{
			{"name": "Dish Soap", "amount_minor": 1000, "quantity": 1, "assigned_user_ids": []string{h.alex.ID, h.sam.ID}},
			{"name": "Hat", "amount_minor": 3000, "quantity": 1, "assigned_user_ids": []string{h.sam.ID}},
		},
	})
	itemRow, err := h.queries.GetExpenseInGroup(context.Background(), sqlc.GetExpenseInGroupParams{
		ID:      itemExp.ID,
		GroupID: groupA.ID,
	})
	if err != nil {
		t.Fatalf("GetExpenseInGroup(itemExp): %v", err)
	}
	wantItemFP := ledger.ExpenseFingerprint("2026-12-22", 4400, "Target Receipt")
	if !itemRow.ImportFingerprint.Valid || itemRow.ImportFingerprint.String != wantItemFP {
		t.Fatalf("itemized import_fingerprint = %+v, want %q", itemRow.ImportFingerprint, wantItemFP)
	}

	// Also create a private expense in Group B to verify cross-group isolation.
	_ = mustCreateExpense(t, h, groupB.ID, h.alex.ID, map[string]any{
		"description":     "Secret Trip Expense",
		"expense_date":    "2026-12-20",
		"amount_minor":    5000,
		"paid_by_user_id": h.alex.ID,
	})

	// Helper to call check-duplicates and decode response.
	check := func(body map[string]any) api.CheckDuplicatesResponse {
		t.Helper()
		rec := h.doJSON(t, http.MethodPost, checkURL, body, alexCookie)
		if rec.Code != http.StatusOK {
			t.Fatalf("check-duplicates = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
		}
		assertPrivateNoStoreHeaders(t, rec.Code, rec.Header(), "check-duplicates ok")
		var out api.CheckDuplicatesResponse
		if err := json.NewDecoder(rec.Body).Decode(&out); err != nil {
			t.Fatalf("decode response: %v", err)
		}
		return out
	}

	// 6. Punctuation-only candidate returns empty fingerprint (never exact_fingerprint)
	// while still flagging same-amount/date entries as same_amount_date.
	emptyResp := check(map[string]any{
		"description":  "---",
		"expense_date": "2026-12-20",
		"amount_minor": 500,
	})
	if emptyResp.Fingerprint != "" {
		t.Fatalf("expected empty fingerprint for punctuation-only desc, got %q", emptyResp.Fingerprint)
	}
	if len(emptyResp.Matches) != 1 || emptyResp.Matches[0].Reason != "same_amount_date" || emptyResp.Matches[0].ReasonLabel != "Same amount & date" {
		t.Fatalf("expected 1 same_amount_date match for punctuation-only desc, got %+v", emptyResp.Matches)
	}

	// 7. Exact fingerprint match.
	exactResp := check(map[string]any{
		"description":  "POS Costco Wholesale Run",
		"expense_date": "2026-12-20",
		"amount_minor": 14200,
	})
	if exactResp.Fingerprint != wantFP {
		t.Fatalf("exactResp.Fingerprint = %q, want %q", exactResp.Fingerprint, wantFP)
	}
	if len(exactResp.Matches) != 1 || exactResp.Matches[0].Reason != "exact_fingerprint" {
		t.Fatalf("expected 1 exact_fingerprint match, got %+v", exactResp.Matches)
	}
	if exactResp.Matches[0].ReasonLabel != "Exact match" || exactResp.Matches[0].PaidByName != "Alex" {
		t.Fatalf("unexpected match metadata: %+v", exactResp.Matches[0])
	}

	// 8. Fuzzy match within ±3 days.
	fuzzyResp := check(map[string]any{
		"description":  "COSTCO WHSE #0421",
		"expense_date": "2026-12-23",
		"amount_minor": 14200,
	})
	if len(fuzzyResp.Matches) != 1 || fuzzyResp.Matches[0].Reason != "similar_expense" || fuzzyResp.Matches[0].DayDiff != 3 {
		t.Fatalf("expected 1 similar_expense match at +3 days, got %+v", fuzzyResp.Matches)
	}
	if fuzzyResp.Matches[0].ReasonLabel != "Same amount, 3 days apart, similar payee" {
		t.Fatalf("unexpected fuzzy reason label: %q", fuzzyResp.Matches[0].ReasonLabel)
	}

	// 8b. Completely unrelated description with same amount within ±3 days matches as same_amount_date.
	unrelatedResp := check(map[string]any{
		"description":  "Groceries for dinner",
		"expense_date": "2026-12-21",
		"amount_minor": 14200,
	})
	if len(unrelatedResp.Matches) != 1 || unrelatedResp.Matches[0].Reason != "same_amount_date" || unrelatedResp.Matches[0].DayDiff != 1 {
		t.Fatalf("expected 1 same_amount_date match at +1 day, got %+v", unrelatedResp.Matches)
	}
	if unrelatedResp.Matches[0].ReasonLabel != "Same amount, 1 day apart" {
		t.Fatalf("unexpected same_amount_date reason label: %q", unrelatedResp.Matches[0].ReasonLabel)
	}

	// 9. ±4 days non-match (even with exact same amount).
	outOfWindow := check(map[string]any{
		"description":  "COSTCO WHSE #0421",
		"expense_date": "2026-12-24",
		"amount_minor": 14200,
	})
	if len(outOfWindow.Matches) != 0 {
		t.Fatalf("expected 0 matches at +4 days, got %+v", outOfWindow.Matches)
	}

	// 10. Different amount non-match.
	diffAmt := check(map[string]any{
		"description":  "Costco Wholesale Run",
		"expense_date": "2026-12-20",
		"amount_minor": 14201,
	})
	if len(diffAmt.Matches) != 0 {
		t.Fatalf("expected 0 matches for different amount, got %+v", diffAmt.Matches)
	}

	// 11. exclude_expense_id respected.
	excluded := check(map[string]any{
		"description":        "Costco Wholesale Run",
		"expense_date":       "2026-12-20",
		"amount_minor":       14200,
		"exclude_expense_id": expA.ID,
	})
	if len(excluded.Matches) != 0 {
		t.Fatalf("expected 0 matches when excluded, got %+v", excluded.Matches)
	}

	// 12. PATCH recomputes import_fingerprint (old value no longer matches, new value does).
	patchRec := h.doJSON(t, http.MethodPatch, fmt.Sprintf("/api/groups/%s/expenses/%s", groupA.ID, expA.ID), map[string]any{
		"description":  "Whole Foods Market",
		"amount_minor": 9500,
		"expense_date": "2026-12-21",
	}, alexCookie)
	if patchRec.Code != http.StatusOK {
		t.Fatalf("PATCH expA = %d, want 200 (body=%s)", patchRec.Code, patchRec.Body.String())
	}
	oldCheck := check(map[string]any{
		"description":  "Costco Wholesale Run",
		"expense_date": "2026-12-20",
		"amount_minor": 14200,
	})
	if len(oldCheck.Matches) != 0 {
		t.Fatalf("expected 0 matches for pre-PATCH fingerprint, got %+v", oldCheck.Matches)
	}
	newCheck := check(map[string]any{
		"description":  "WHOLEFDS MKT #102",
		"expense_date": "2026-12-21",
		"amount_minor": 9500,
	})
	if len(newCheck.Matches) != 1 || newCheck.Matches[0].Reason != "exact_fingerprint" {
		t.Fatalf("expected exact_fingerprint match for post-PATCH expense, got %+v", newCheck.Matches)
	}

	// 13. Cross-group isolation: Group B expense never appears when checking Group A.
	crossGroup := check(map[string]any{
		"description":  "Secret Trip Expense",
		"expense_date": "2026-12-20",
		"amount_minor": 5000,
	})
	if len(crossGroup.Matches) != 0 {
		t.Fatalf("expected 0 cross-group matches, got %+v", crossGroup.Matches)
	}

	// 14. Soft-deleted expenses are excluded.
	if rec := h.doJSON(t, http.MethodDelete, fmt.Sprintf("/api/groups/%s/expenses/%s", groupA.ID, expA.ID), nil, alexCookie); rec.Code != http.StatusOK {
		t.Fatalf("delete expA = %d, want 200", rec.Code)
	}
	afterDelete := check(map[string]any{
		"description":  "Whole Foods Market",
		"expense_date": "2026-12-21",
		"amount_minor": 9500,
	})
	if len(afterDelete.Matches) != 0 {
		t.Fatalf("expected 0 matches after soft-delete, got %+v", afterDelete.Matches)
	}
}

func TestCheckDuplicatesRateLimit(t *testing.T) {
	h := newTestHarness(t, "development", true, auth.OAuthConfig{})
	group := mustCreateGroup(t, h, "RateLimit Group", []string{"sam@example.com"}, true, h.alex.ID)
	alexCookie := h.sessionCookie(t, h.alex.ID)
	checkURL := fmt.Sprintf("/api/groups/%s/expenses/check-duplicates", group.ID)

	got429 := false
	for i := 0; i < 125; i++ {
		rec := h.doJSON(t, http.MethodPost, checkURL, map[string]any{
			"description":  "Costco",
			"expense_date": "2026-12-20",
			"amount_minor": 1000,
		}, alexCookie)
		if rec.Code == http.StatusTooManyRequests {
			assertPrivateNoStoreHeaders(t, rec.Code, rec.Header(), "rate-limited")
			got429 = true
			break
		}
		if rec.Code != http.StatusOK {
			t.Fatalf("request %d = %d, want 200 or 429", i+1, rec.Code)
		}
	}
	if !got429 {
		t.Fatalf("expected HTTP 429 after exceeding 120 duplicate checks/min")
	}
}

func TestSuggestTagsUsesRawMerchantPrefixFromHistory(t *testing.T) {
	h := newTestHarness(t, "development", true, auth.OAuthConfig{})
	group := mustCreateGroup(t, h, "TagHist", []string{"sam@example.com"}, true, h.alex.ID)
	alexCookie := h.sessionCookie(t, h.alex.ID)

	_ = mustCreateExpense(t, h, group.ID, h.alex.ID, map[string]any{
		"description":     "SQ *Target #10",
		"expense_date":    "2026-12-20",
		"amount_minor":    2500,
		"paid_by_user_id": h.alex.ID,
		"tags":            []string{"essentials"},
	})

	rec := h.doJSON(t, http.MethodGet, fmt.Sprintf("/api/groups/%s/tags/suggest?description=Target", group.ID), nil, alexCookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("suggest tags = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	var out struct {
		Tags []string `json:"tags"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&out); err != nil {
		t.Fatalf("decode suggest response: %v", err)
	}
	if len(out.Tags) != 1 || out.Tags[0] != "essentials" {
		t.Fatalf("Target suggested tags from SQ *Target #10 history = %v, want [essentials]", out.Tags)
	}
}

func TestConfirmRecurringPersistsImportFingerprint(t *testing.T) {
	h := newTestHarness(t, "development", true, auth.OAuthConfig{})
	group := mustCreateGroup(t, h, "Home", []string{"sam@example.com"}, true, h.alex.ID)
	alexCookie := h.sessionCookie(t, h.alex.ID)

	ruleRec := h.doJSON(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/recurring", group.ID), map[string]any{
		"description":     "Sonic Fiber",
		"amount_minor":    5000,
		"paid_by_user_id": h.alex.ID,
		"next_run_date":   "2026-12-01",
	}, alexCookie)
	if ruleRec.Code != http.StatusCreated {
		t.Fatalf("create recurring = %d, want 201 (body=%s)", ruleRec.Code, ruleRec.Body.String())
	}
	var rule api.RecurringRuleDTO
	if err := json.NewDecoder(ruleRec.Body).Decode(&rule); err != nil {
		t.Fatalf("decode rule: %v", err)
	}

	confirmRec := h.doJSON(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/recurring/%s/confirm", group.ID, rule.ID), map[string]any{
		"expected_run_date": "2026-12-01",
	}, alexCookie)
	if confirmRec.Code != http.StatusCreated {
		t.Fatalf("confirm recurring = %d, want 201 (body=%s)", confirmRec.Code, confirmRec.Body.String())
	}
	var confirmed struct {
		Expense api.ExpenseDetailDTO `json:"expense"`
	}
	if err := json.NewDecoder(confirmRec.Body).Decode(&confirmed); err != nil {
		t.Fatalf("decode confirm response: %v", err)
	}

	row, err := h.queries.GetExpenseInGroup(context.Background(), sqlc.GetExpenseInGroupParams{
		ID:      confirmed.Expense.ID,
		GroupID: group.ID,
	})
	if err != nil {
		t.Fatalf("GetExpenseInGroup: %v", err)
	}
	wantFP := ledger.ExpenseFingerprint("2026-12-01", 5000, "Sonic Fiber")
	if !row.ImportFingerprint.Valid || row.ImportFingerprint.String != wantFP {
		t.Fatalf("recurring expense import_fingerprint = %+v, want %q", row.ImportFingerprint, wantFP)
	}
}

func TestDuplicateReplaceOpenPreservesHistoryAndMetadata(t *testing.T) {
	h := newTestHarness(t, "development", true, auth.OAuthConfig{})
	group := mustCreateGroup(t, h, "Home", []string{"sam@example.com"}, true, h.alex.ID)
	alexCookie := h.sessionCookie(t, h.alex.ID)
	samCookie := h.sessionCookie(t, h.sam.ID)

	// Create original expense with metadata, comment, reaction, and linked refund.
	createRec := h.doJSON(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses", group.ID), map[string]any{
		"payee":           "Trader Joe's",
		"description":     "Groceries",
		"expense_date":    "2026-12-10",
		"amount_minor":    10000,
		"category":        "Groceries",
		"tags":            []string{"weekly"},
		"metadata":        map[string]string{"order_id": "TJ-999"},
		"paid_by_user_id": h.alex.ID,
	}, alexCookie)
	if createRec.Code != http.StatusCreated {
		t.Fatalf("create expense = %d, want 201 (%s)", createRec.Code, createRec.Body.String())
	}
	var orig api.ExpenseDetailDTO
	if err := json.NewDecoder(createRec.Body).Decode(&orig); err != nil {
		t.Fatalf("decode orig: %v", err)
	}

	// Add comment, reaction, and linked refund.
	cRec := h.doJSON(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses/%s/comments", group.ID, orig.ID), map[string]any{
		"body": "Keep this receipt note",
	}, samCookie)
	if cRec.Code != http.StatusCreated {
		t.Fatalf("create comment = %d, want 201 (%s)", cRec.Code, cRec.Body.String())
	}
	rRec := h.doJSON(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/reactions", group.ID), map[string]any{
		"entity_type": "expense",
		"entity_id":   orig.ID,
		"emoji":       "🛒",
	}, samCookie)
	if rRec.Code != http.StatusOK {
		t.Fatalf("add reaction = %d, want 200 (%s)", rRec.Code, rRec.Body.String())
	}
	refRec := h.doJSON(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses/%s/refunds", group.ID, orig.ID), map[string]any{
		"description":         "Returned cheese",
		"refund_date":         "2026-12-11",
		"amount_minor":        1500,
		"received_by_user_id": h.alex.ID,
		"mode":                "proportional",
		"status":              "confirmed",
	}, alexCookie)
	if refRec.Code != http.StatusCreated {
		t.Fatalf("create refund = %d, want 201 (%s)", refRec.Code, refRec.Body.String())
	}

	// Replace in place via PATCH (omitting metadata and category so existing values stay intact).
	patchRec := h.doJSON(t, http.MethodPatch, fmt.Sprintf("/api/groups/%s/expenses/%s", group.ID, orig.ID), map[string]any{
		"payee":           "Trader Joe's",
		"description":     "Groceries & snacks",
		"expense_date":    "2026-12-10",
		"amount_minor":    11200,
		"paid_by_user_id": h.alex.ID,
	}, alexCookie)
	if patchRec.Code != http.StatusOK {
		t.Fatalf("replace patch = %d, want 200 (%s)", patchRec.Code, patchRec.Body.String())
	}
	var updated api.ExpenseDetailDTO
	if err := json.NewDecoder(patchRec.Body).Decode(&updated); err != nil {
		t.Fatalf("decode updated: %v", err)
	}
	if updated.ID != orig.ID {
		t.Fatalf("id changed: got %s, want %s", updated.ID, orig.ID)
	}
	if updated.AmountMinor != 11200 || updated.Description != "Groceries & snacks" {
		t.Fatalf("expected updated amount/description, got %d / %q", updated.AmountMinor, updated.Description)
	}
	if updated.Category != "Groceries" {
		t.Fatalf("expected category preserved as Groceries, got %q", updated.Category)
	}
	if updated.Metadata["order_id"] != "TJ-999" {
		t.Fatalf("expected metadata preserved, got %+v", updated.Metadata)
	}
	if len(updated.Comments) != 1 || updated.Comments[0].Body != "Keep this receipt note" {
		t.Fatalf("expected comment preserved, got %+v", updated.Comments)
	}
	if len(updated.Reactions) != 1 || updated.Reactions[0].Emoji != "🛒" {
		t.Fatalf("expected reaction preserved, got %+v", updated.Reactions)
	}
	if len(updated.Refunds) != 1 || updated.Refunds[0].AmountMinor != 1500 {
		t.Fatalf("expected linked refund preserved, got %+v", updated.Refunds)
	}
	var sawEdited bool
	for _, hItem := range updated.History {
		if hItem.Event == "edited" {
			sawEdited = true
		}
	}
	if !sawEdited {
		t.Fatalf("expected edited activity log entry in history, got %+v", updated.History)
	}
}

func TestDuplicateReplaceSettledCreatesAdjustment(t *testing.T) {
	h := newTestHarness(t, "development", true, auth.OAuthConfig{})
	group := mustCreateGroup(t, h, "Home", []string{"sam@example.com"}, true, h.alex.ID)
	alexCookie := h.sessionCookie(t, h.alex.ID)
	samCookie := h.sessionCookie(t, h.sam.ID)

	createRec := h.doJSON(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses", group.ID), map[string]any{
		"payee":           "Target",
		"description":     "Household supplies",
		"expense_date":    "2026-12-01",
		"amount_minor":    8000,
		"paid_by_user_id": h.alex.ID,
	}, alexCookie)
	if createRec.Code != http.StatusCreated {
		t.Fatalf("create expense = %d, want 201 (%s)", createRec.Code, createRec.Body.String())
	}
	var orig api.ExpenseDetailDTO
	if err := json.NewDecoder(createRec.Body).Decode(&orig); err != nil {
		t.Fatalf("decode orig: %v", err)
	}

	// Settle up completely so the expense sits below a settlement line.
	settleRec := h.doJSON(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/settlements", group.ID), map[string]any{
		"from_user_id": h.sam.ID,
		"to_user_id":   h.alex.ID,
		"amount_minor": 4000,
		"method":       "venmo",
		"settled_date": "2026-12-05",
	}, samCookie)
	if settleRec.Code != http.StatusCreated {
		t.Fatalf("settle = %d, want 201 (%s)", settleRec.Code, settleRec.Body.String())
	}

	// Preview edit before replacing.
	prevRec := h.doJSON(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses/%s/preview-edit", group.ID, orig.ID), map[string]any{
		"amount_minor": 10000,
	}, alexCookie)
	if prevRec.Code != http.StatusOK {
		t.Fatalf("preview-edit = %d, want 200 (%s)", prevRec.Code, prevRec.Body.String())
	}
	var prev api.EditPreviewResponse
	if err := json.NewDecoder(prevRec.Body).Decode(&prev); err != nil {
		t.Fatalf("decode preview: %v", err)
	}
	if prev.CallerPreview == nil || !prev.CallerPreview.CreatesOrUpdatesAdjustment {
		t.Fatalf("expected post-settlement adjustment preview, got %+v", prev)
	}
	if prev.CallerPreview.AlreadySettledTotalMinor != 8000 || prev.CallerPreview.UpdatedTotalMinor != 10000 || prev.CallerPreview.WillSettleNextDeltaMinor != 1000 {
		t.Fatalf("unexpected preview delta: %+v", prev.CallerPreview)
	}

	// Confirm replace via PATCH.
	patchRec := h.doJSON(t, http.MethodPatch, fmt.Sprintf("/api/groups/%s/expenses/%s", group.ID, orig.ID), map[string]any{
		"amount_minor": 10000,
	}, alexCookie)
	if patchRec.Code != http.StatusOK {
		t.Fatalf("replace patch = %d, want 200 (%s)", patchRec.Code, patchRec.Body.String())
	}
	var updated api.ExpenseDetailDTO
	if err := json.NewDecoder(patchRec.Body).Decode(&updated); err != nil {
		t.Fatalf("decode updated: %v", err)
	}
	if len(updated.Adjustments) == 0 || updated.Adjustments[0].DeltaMinor != 1000 {
		t.Fatalf("expected adjustment delta 1000, got %+v", updated.Adjustments)
	}
}
