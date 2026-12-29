package api

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
)

func TestBulkUpdateExpensesAuthValidationAndAtomicity(t *testing.T) {
	ts, sessions, _, alex, _, eve, gA, gB := setupRefundAPITest(t)

	createExpense := func(groupID, userID, payee, desc, date string, amount int64, extra map[string]any) ExpenseDetailDTO {
		t.Helper()
		payload := map[string]any{
			"payee":           payee,
			"description":     desc,
			"expense_date":    date,
			"amount_minor":    amount,
			"paid_by_user_id": userID,
		}
		for k, v := range extra {
			payload[k] = v
		}
		resp, body := doRefundReq(t, ts, sessions, userID, http.MethodPost, "/api/groups/"+groupID+"/expenses", payload)
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("create expense %s: %d %s", desc, resp.StatusCode, string(body))
		}
		var e ExpenseDetailDTO
		if err := json.Unmarshal(body, &e); err != nil {
			t.Fatalf("decode expense: %v", err)
		}
		return e
	}

	createRule := func(groupID, userID, payee, desc string, amount int64) RecurringRuleDTO {
		t.Helper()
		resp, body := doRefundReq(t, ts, sessions, userID, http.MethodPost, "/api/groups/"+groupID+"/recurring", map[string]any{
			"payee":           payee,
			"description":     desc,
			"amount_minor":    amount,
			"paid_by_user_id": userID,
			"frequency":       "monthly",
			"next_run_date":   "2026-12-01",
		})
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("create rule %s: %d %s", desc, resp.StatusCode, string(body))
		}
		var r RecurringRuleDTO
		if err := json.Unmarshal(body, &r); err != nil {
			t.Fatalf("decode rule: %v", err)
		}
		return r
	}

	exp1 := createExpense(gA, alex.ID, "Apex Track", "Track Day Entry", "2026-11-10", 25000, map[string]any{
		"tags":     []string{"weekend"},
		"metadata": map[string]string{"old_key": "remove-me", "keep": "yes"},
	})
	exp2 := createExpense(gA, alex.ID, "Shell", "Race Fuel", "2026-11-11", 8000, nil)
	expDeleted := createExpense(gA, alex.ID, "Old Fee", "Cancelled Entry", "2026-11-12", 5000, nil)
	expOtherGroup := createExpense(gB, eve.ID, "Other Group", "Secret", "2026-11-13", 9900, nil)
	ruleOtherGroup := createRule(gB, eve.ID, "Other Club", "Dues", 10000)

	if r, b := doRefundReq(t, ts, sessions, alex.ID, http.MethodDelete, "/api/groups/"+gA+"/expenses/"+expDeleted.ID, nil); r.StatusCode != http.StatusOK {
		t.Fatalf("delete expDeleted: %d %s", r.StatusCode, string(b))
	}

	bulkPath := "/api/groups/" + gA + "/expenses/bulk"

	// 401 unauthenticated.
	if r, _ := doRefundReq(t, ts, sessions, "", http.MethodPatch, bulkPath, map[string]any{
		"expense_ids": []string{exp1.ID},
		"tags_add":    []string{"racing"},
	}); r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauth bulk edit = %d, want 401", r.StatusCode)
	}

	// 403 non-member.
	if r, _ := doRefundReq(t, ts, sessions, eve.ID, http.MethodPatch, bulkPath, map[string]any{
		"expense_ids": []string{exp1.ID},
		"tags_add":    []string{"racing"},
	}); r.StatusCode != http.StatusForbidden {
		t.Fatalf("non-member bulk edit = %d, want 403", r.StatusCode)
	}

	// 403 CSRF cross-origin Origin rejected on PATCH.
	{
		rawBody, err := json.Marshal(map[string]any{
			"expense_ids": []string{exp1.ID},
			"tags_add":    []string{"racing"},
		})
		if err != nil {
			t.Fatalf("marshal csrf body: %v", err)
		}
		tok, err := sessions.Sign(alex.ID)
		if err != nil {
			t.Fatalf("sign session for csrf test: %v", err)
		}
		req, err := http.NewRequest(http.MethodPatch, ts.URL+bulkPath, bytes.NewReader(rawBody))
		if err != nil {
			t.Fatalf("new csrf request: %v", err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", "https://evil.example")
		req.AddCookie(sessions.BuildCookie(tok))
		csrfResp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("csrf request failed: %v", err)
		}
		_, _ = io.ReadAll(csrfResp.Body)
		_ = csrfResp.Body.Close()
		if csrfResp.StatusCode != http.StatusForbidden {
			t.Fatalf("cross-origin PATCH = %d, want 403", csrfResp.StatusCode)
		}
	}

	// 422 empty patch.
	if r, b := doRefundReq(t, ts, sessions, alex.ID, http.MethodPatch, bulkPath, map[string]any{
		"expense_ids": []string{exp1.ID},
	}); r.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("empty patch = %d, want 422 (body=%s)", r.StatusCode, string(b))
	}

	// 422 invalid category.
	if r, b := doRefundReq(t, ts, sessions, alex.ID, http.MethodPatch, bulkPath, map[string]any{
		"expense_ids": []string{exp1.ID},
		"category":    "Nonexistent Category",
	}); r.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("invalid category = %d, want 422 (body=%s)", r.StatusCode, string(b))
	}

	// 422 empty expense_ids.
	if r, b := doRefundReq(t, ts, sessions, alex.ID, http.MethodPatch, bulkPath, map[string]any{
		"expense_ids": []string{},
		"tags_add":    []string{"racing"},
	}); r.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("empty expense_ids = %d, want 422 (body=%s)", r.StatusCode, string(b))
	}

	// 422 >200 expense_ids.
	tooMany := make([]string, 201)
	for i := range tooMany {
		tooMany[i] = fmt.Sprintf("exp-%d", i)
	}
	if r, b := doRefundReq(t, ts, sessions, alex.ID, http.MethodPatch, bulkPath, map[string]any{
		"expense_ids": tooMany,
		"tags_add":    []string{"racing"},
	}); r.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf(">200 expense_ids = %d, want 422 (body=%s)", r.StatusCode, string(b))
	}

	// 422 >128-char expense ID.
	if r, b := doRefundReq(t, ts, sessions, alex.ID, http.MethodPatch, bulkPath, map[string]any{
		"expense_ids": []string{strings.Repeat("x", 129)},
		"tags_add":    []string{"racing"},
	}); r.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf(">128-char expense_id = %d, want 422 (body=%s)", r.StatusCode, string(b))
	}

	// 422 mixing tags_replace with tags_add / tags_remove (including whitespace-only slices).
	for _, tc := range []struct {
		name string
		body map[string]any
	}{
		{
			name: "tags_replace + tags_add",
			body: map[string]any{"expense_ids": []string{exp1.ID}, "tags_replace": []string{"solo"}, "tags_add": []string{"extra"}},
		},
		{
			name: "tags_replace + tags_remove",
			body: map[string]any{"expense_ids": []string{exp1.ID}, "tags_replace": []string{"solo"}, "tags_remove": []string{"weekend"}},
		},
		{
			name: "tags_replace + whitespace tags_add",
			body: map[string]any{"expense_ids": []string{exp1.ID}, "tags_replace": []string{"solo"}, "tags_add": []string{"   "}},
		},
		{
			name: "tags_replace + punctuation tags_remove",
			body: map[string]any{"expense_ids": []string{exp1.ID}, "tags_replace": []string{"solo"}, "tags_remove": []string{"###"}},
		},
	} {
		if r, b := doRefundReq(t, ts, sessions, alex.ID, http.MethodPatch, bulkPath, tc.body); r.StatusCode != http.StatusUnprocessableEntity {
			t.Fatalf("%s = %d, want 422 (body=%s)", tc.name, r.StatusCode, string(b))
		}
	}

	// 422 overlapping keys in metadata_set and metadata_remove.
	if r, b := doRefundReq(t, ts, sessions, alex.ID, http.MethodPatch, bulkPath, map[string]any{
		"expense_ids":     []string{exp1.ID},
		"metadata_set":    map[string]string{"conflict": "val", "ok_key": "ok"},
		"metadata_remove": []string{" conflict ", "old_key"},
	}); r.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("overlapping metadata keys = %d, want 422 (body=%s)", r.StatusCode, string(b))
	}

	// 422 recurring validation edge cases + 404 cross-group recurring_rule_id.
	if r, b := doRefundReq(t, ts, sessions, alex.ID, http.MethodPatch, bulkPath, map[string]any{
		"expense_ids":      []string{exp1.ID},
		"recurring_action": "link",
	}); r.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("link without rule id = %d, want 422 (body=%s)", r.StatusCode, string(b))
	}
	if r, b := doRefundReq(t, ts, sessions, alex.ID, http.MethodPatch, bulkPath, map[string]any{
		"expense_ids":       []string{exp1.ID},
		"recurring_action":  "unlink",
		"recurring_rule_id": ruleOtherGroup.ID,
	}); r.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("unlink with rule id = %d, want 422 (body=%s)", r.StatusCode, string(b))
	}
	if r, b := doRefundReq(t, ts, sessions, alex.ID, http.MethodPatch, bulkPath, map[string]any{
		"expense_ids":       []string{exp1.ID},
		"recurring_rule_id": ruleOtherGroup.ID,
	}); r.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("rule id without action = %d, want 422 (body=%s)", r.StatusCode, string(b))
	}
	if r, b := doRefundReq(t, ts, sessions, alex.ID, http.MethodPatch, bulkPath, map[string]any{
		"expense_ids":       []string{exp1.ID},
		"recurring_action":  "link",
		"recurring_rule_id": ruleOtherGroup.ID,
	}); r.StatusCode != http.StatusNotFound {
		t.Fatalf("cross-group recurring_rule_id = %d, want 404 (body=%s)", r.StatusCode, string(b))
	}

	// 404 non-reflecting on missing and cross-group expense IDs (atomic rollback).
	missingID := "does-not-exist-secret-id"
	r404, b404 := doRefundReq(t, ts, sessions, alex.ID, http.MethodPatch, bulkPath, map[string]any{
		"expense_ids": []string{exp1.ID, missingID},
		"tags_add":    []string{"racing"},
	})
	if r404.StatusCode != http.StatusNotFound {
		t.Fatalf("missing id = %d, want 404 (body=%s)", r404.StatusCode, string(b404))
	}
	if strings.Contains(string(b404), missingID) {
		t.Fatalf("404 response must not reflect missing ID: %s", string(b404))
	}

	rCross, bCross := doRefundReq(t, ts, sessions, alex.ID, http.MethodPatch, bulkPath, map[string]any{
		"expense_ids": []string{exp1.ID, expOtherGroup.ID},
		"tags_add":    []string{"racing"},
	})
	if rCross.StatusCode != http.StatusNotFound {
		t.Fatalf("cross-group id = %d, want 404 (body=%s)", rCross.StatusCode, string(bCross))
	}
	if strings.Contains(string(bCross), expOtherGroup.ID) {
		t.Fatalf("404 response must not reflect cross-group ID: %s", string(bCross))
	}

	// 409 on deleted expense (atomic rollback: exp1 must remain untouched).
	if r, b := doRefundReq(t, ts, sessions, alex.ID, http.MethodPatch, bulkPath, map[string]any{
		"expense_ids": []string{exp1.ID, expDeleted.ID},
		"tags_add":    []string{"racing"},
	}); r.StatusCode != http.StatusConflict {
		t.Fatalf("deleted expense in batch = %d, want 409 (body=%s)", r.StatusCode, string(b))
	}

	// 422 metadata exceeding 30 entries per expense (atomic rollback).
	meta30 := make(map[string]string, 30)
	for i := range 30 {
		meta30[fmt.Sprintf("k_%02d", i)] = "v"
	}
	expFullMeta := createExpense(gA, alex.ID, "Store", "Full Meta", "2026-11-14", 1200, map[string]any{
		"metadata": meta30,
	})
	if r, b := doRefundReq(t, ts, sessions, alex.ID, http.MethodPatch, bulkPath, map[string]any{
		"expense_ids":  []string{exp2.ID, expFullMeta.ID},
		"metadata_set": map[string]string{"extra1": "1"},
	}); r.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("metadata >30 = %d, want 422 (body=%s)", r.StatusCode, string(b))
	}

	// 200 metadata delete-then-set stays at exactly 30 entries (30 - 1 + 1 = 30).
	if r, b := doRefundReq(t, ts, sessions, alex.ID, http.MethodPatch, bulkPath, map[string]any{
		"expense_ids":     []string{expFullMeta.ID},
		"metadata_remove": []string{"k_00"},
		"metadata_set":    map[string]string{"k_new": "ok"},
	}); r.StatusCode != http.StatusOK {
		t.Fatalf("metadata 30-1+1 = %d, want 200 (body=%s)", r.StatusCode, string(b))
	}

	// 422 >20 tags atomic rollback, and 200 when category-duplicate dedup drops final count to 20.
	respGrp, bodyGrp := doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gA, nil)
	if respGrp.StatusCode != http.StatusOK {
		t.Fatalf("get group: %d %s", respGrp.StatusCode, string(bodyGrp))
	}
	var grp GroupDetailDTO
	if err := json.Unmarshal(bodyGrp, &grp); err != nil {
		t.Fatalf("decode group: %v", err)
	}
	catForDedup := grp.Categories[0]
	tags19 := make([]string, 19)
	for i := range 19 {
		tags19[i] = fmt.Sprintf("t%02d", i)
	}
	exp19Tags := createExpense(gA, alex.ID, "Taggy", "19 Tags", "2026-11-15", 1500, map[string]any{
		"tags": tags19,
	})
	if r, b := doRefundReq(t, ts, sessions, alex.ID, http.MethodPatch, bulkPath, map[string]any{
		"expense_ids": []string{exp2.ID, exp19Tags.ID},
		"tags_add":    []string{"overflow1", "overflow2"},
	}); r.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("tags >20 = %d, want 422 (body=%s)", r.StatusCode, string(b))
	}
	// Adding 1 normal tag + 1 category-duplicate tag results in 20 tags -> succeeds!
	if r, b := doRefundReq(t, ts, sessions, alex.ID, http.MethodPatch, bulkPath, map[string]any{
		"expense_ids": []string{exp19Tags.ID},
		"category":    catForDedup,
		"tags_add":    []string{"final20", strings.ToLower(catForDedup)},
	}); r.StatusCode != http.StatusOK {
		t.Fatalf("tags category-dup relief to 20 = %d, want 200 (body=%s)", r.StatusCode, string(b))
	}

	// Verify exp1 and exp2 remained completely unchanged after all failed/rolled-back requests.
	for _, tc := range []struct {
		id       string
		wantTags []string
	}{
		{exp1.ID, []string{"weekend"}},
		{exp2.ID, []string{}},
	} {
		resp, body := doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gA+"/expenses/"+tc.id, nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("get %s: %d %s", tc.id, resp.StatusCode, string(body))
		}
		var d ExpenseDetailDTO
		if err := json.Unmarshal(body, &d); err != nil {
			t.Fatalf("decode %s: %v", tc.id, err)
		}
		if !slices.Equal(d.Tags, tc.wantTags) {
			t.Fatalf("expense %s tags=%v, want %v (rollback broken)", tc.id, d.Tags, tc.wantTags)
		}
	}
}

func TestBulkUpdateExpensesMultiFieldSettledNoOpAndHistory(t *testing.T) {
	ts, sessions, q, alex, sam, _, gA, _ := setupRefundAPITest(t)

	// Fetch group categories so we use a valid configured category.
	resp, body := doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gA, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("get group: %d %s", resp.StatusCode, string(body))
	}
	var grp GroupDetailDTO
	if err := json.Unmarshal(body, &grp); err != nil {
		t.Fatalf("decode group: %v", err)
	}
	targetCategory := "Dining"
	if !slices.Contains(grp.Categories, targetCategory) {
		targetCategory = grp.Categories[0]
	}

	// Create a recurring rule in gA.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/recurring", map[string]any{
		"payee":           "Track Club",
		"description":     "Monthly Dues",
		"amount_minor":    15000,
		"paid_by_user_id": alex.ID,
		"frequency":       "monthly",
		"next_run_date":   "2026-12-01",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create rule: %d %s", resp.StatusCode, string(body))
	}
	var rule RecurringRuleDTO
	if err := json.Unmarshal(body, &rule); err != nil {
		t.Fatalf("decode rule: %v", err)
	}

	createExpense := func(payee, desc, date string, amount int64, extra map[string]any) ExpenseDetailDTO {
		t.Helper()
		payload := map[string]any{
			"payee":           payee,
			"description":     desc,
			"expense_date":    date,
			"amount_minor":    amount,
			"paid_by_user_id": alex.ID,
		}
		for k, v := range extra {
			payload[k] = v
		}
		r, b := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/expenses", payload)
		if r.StatusCode != http.StatusCreated {
			t.Fatalf("create expense %s: %d %s", desc, r.StatusCode, string(b))
		}
		var e ExpenseDetailDTO
		if err := json.Unmarshal(b, &e); err != nil {
			t.Fatalf("decode expense: %v", err)
		}
		return e
	}

	// Create a settled expense, settle it, then create an open expense and an untouched expense.
	expSettled := createExpense("Track Bistro", "Settled Lunch", "2026-10-01", 6000, map[string]any{
		"category": "Other",
		"tags":     []string{"lunch", strings.ToLower(targetCategory)},
		"metadata": map[string]string{"old_key": "drop", "keep": "ok"},
	})
	if expSettled.Category == targetCategory {
		t.Fatalf("pre-edit expSettled.Category=%q must differ from targetCategory=%q", expSettled.Category, targetCategory)
	}
	if r, b := doRefundReq(t, ts, sessions, sam.ID, http.MethodPost, "/api/groups/"+gA+"/settlements", map[string]any{
		"from_user_id": sam.ID,
		"to_user_id":   alex.ID,
		"amount_minor": 3000,
		"method":       "venmo",
		"settled_date": "2026-10-02",
	}); r.StatusCode != http.StatusCreated {
		t.Fatalf("settle up: %d %s", r.StatusCode, string(b))
	}

	expOpen := createExpense("Pit Stop", "Open Lunch", "2026-11-05", 4200, map[string]any{
		"tags":     []string{"pit"},
		"metadata": map[string]string{"old_key": "gone"},
	})
	expUntouched := createExpense("Grocery", "Untouched", "2026-11-06", 2000, nil)

	getLedger := func() LedgerResponse {
		t.Helper()
		r, b := doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gA+"/ledger?include_settled=true", nil)
		if r.StatusCode != http.StatusOK {
			t.Fatalf("get ledger: %d %s", r.StatusCode, string(b))
		}
		var l LedgerResponse
		if err := json.Unmarshal(b, &l); err != nil {
			t.Fatalf("decode ledger: %v", err)
		}
		return l
	}
	getExpense := func(id string) ExpenseDetailDTO {
		t.Helper()
		r, b := doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gA+"/expenses/"+id, nil)
		if r.StatusCode != http.StatusOK {
			t.Fatalf("get expense %s: %d %s", id, r.StatusCode, string(b))
		}
		var d ExpenseDetailDTO
		if err := json.Unmarshal(b, &d); err != nil {
			t.Fatalf("decode expense %s: %v", id, err)
		}
		return d
	}
	getActivity := func() []ActivityLogDTO {
		t.Helper()
		r, b := doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gA+"/activity", nil)
		if r.StatusCode != http.StatusOK {
			t.Fatalf("get activity: %d %s", r.StatusCode, string(b))
		}
		var out struct {
			Activities []ActivityLogDTO `json:"activities"`
		}
		if err := json.Unmarshal(b, &out); err != nil {
			t.Fatalf("decode activity: %v", err)
		}
		return out.Activities
	}

	assertFinancialUnchanged := func(label string, before, after ExpenseDetailDTO) {
		t.Helper()
		if after.Payee != before.Payee ||
			after.Description != before.Description ||
			after.ExpenseDate != before.ExpenseDate ||
			after.AmountMinor != before.AmountMinor ||
			after.Currency != before.Currency ||
			after.PaidByUserID != before.PaidByUserID ||
			after.SplitMode != before.SplitMode ||
			!slices.Equal(after.Splits, before.Splits) {
			t.Fatalf("%s mutated financial/core fields:\nbefore=%+v\nafter=%+v", label, before, after)
		}
	}

	ledgerBefore := getLedger()
	if len(ledgerBefore.SettledItems) != 1 || ledgerBefore.SettledItems[0].ExpenseID != expSettled.ID || ledgerBefore.SettledItems[0].Category != "Other" {
		t.Fatalf("pre-edit settled ledger items = %+v, want [%s with Other]", ledgerBefore.SettledItems, expSettled.ID)
	}
	bulkPath := "/api/groups/" + gA + "/expenses/bulk"

	// Multi-field bulk edit across settled + open expenses (incl. duplicate IDs and category-duplicate tag).
	dupCatTag := "#" + strings.ToUpper(targetCategory)
	rBulk, bBulk := doRefundReq(t, ts, sessions, alex.ID, http.MethodPatch, bulkPath, map[string]any{
		"expense_ids":       []string{expSettled.ID, " " + expOpen.ID + " ", expSettled.ID},
		"category":          targetCategory,
		"tags_add":          []string{"#Racing", dupCatTag, "racing"},
		"metadata_set":      map[string]string{"event": "Laguna Seca"},
		"metadata_remove":   []string{"old_key"},
		"recurring_action":  "link",
		"recurring_rule_id": rule.ID,
	})
	if rBulk.StatusCode != http.StatusOK {
		t.Fatalf("bulk multi-field = %d, want 200 (body=%s)", rBulk.StatusCode, string(bBulk))
	}
	var bulkRes struct {
		UpdatedCount int      `json:"updated_count"`
		SkippedCount int      `json:"skipped_count"`
		UpdatedIDs   []string `json:"updated_ids"`
	}
	if err := json.Unmarshal(bBulk, &bulkRes); err != nil {
		t.Fatalf("decode bulk result: %v", err)
	}
	if bulkRes.UpdatedCount != 2 || bulkRes.SkippedCount != 0 || len(bulkRes.UpdatedIDs) != 2 {
		t.Fatalf("unexpected bulk result: %+v", bulkRes)
	}

	// Verify balances, checkpoints, and open adjustments are 100% unchanged!
	ledgerAfter := getLedger()
	if ledgerAfter.YourBalanceMinor != ledgerBefore.YourBalanceMinor {
		t.Fatalf("balance changed: before=%d after=%d", ledgerBefore.YourBalanceMinor, ledgerAfter.YourBalanceMinor)
	}
	if ledgerAfter.OpenCycleNetMinor != ledgerBefore.OpenCycleNetMinor {
		t.Fatalf("open cycle net changed: before=%d after=%d", ledgerBefore.OpenCycleNetMinor, ledgerAfter.OpenCycleNetMinor)
	}
	if len(ledgerAfter.Checkpoints) != len(ledgerBefore.Checkpoints) {
		t.Fatalf("checkpoints changed: before=%d after=%d", len(ledgerBefore.Checkpoints), len(ledgerAfter.Checkpoints))
	}
	if len(ledgerAfter.OpenAdjustments) != len(ledgerBefore.OpenAdjustments) {
		t.Fatalf("open adjustments changed: before=%d after=%d", len(ledgerBefore.OpenAdjustments), len(ledgerAfter.OpenAdjustments))
	}
	foundSettledItem := false
	for _, item := range ledgerAfter.SettledItems {
		if item.ExpenseID == expSettled.ID {
			foundSettledItem = true
			if item.Category != targetCategory {
				t.Fatalf("settled ledger item category=%q, want %q", item.Category, targetCategory)
			}
		}
	}
	if !foundSettledItem {
		t.Fatalf("expected settled expense %s in ledgerAfter.SettledItems, got %+v", expSettled.ID, ledgerAfter.SettledItems)
	}

	// Verify updated fields & unchanged financial/core fields on settled & open expenses.
	gotSettled := getExpense(expSettled.ID)
	assertFinancialUnchanged("settled", expSettled, gotSettled)
	if gotSettled.Category != targetCategory {
		t.Fatalf("settled category=%q, want %q", gotSettled.Category, targetCategory)
	}
	if !slices.Equal(gotSettled.Tags, []string{"lunch", "racing"}) {
		t.Fatalf("settled tags=%v, want [lunch racing] (category-dup must be stripped)", gotSettled.Tags)
	}
	if gotSettled.Metadata["event"] != "Laguna Seca" || gotSettled.Metadata["keep"] != "ok" {
		t.Fatalf("settled metadata=%v", gotSettled.Metadata)
	}
	if _, exists := gotSettled.Metadata["old_key"]; exists {
		t.Fatalf("settled metadata should have removed old_key: %v", gotSettled.Metadata)
	}
	if gotSettled.RecurringRuleID != rule.ID {
		t.Fatalf("settled recurring_rule_id=%q, want %q", gotSettled.RecurringRuleID, rule.ID)
	}

	gotOpen := getExpense(expOpen.ID)
	assertFinancialUnchanged("open", expOpen, gotOpen)
	if gotOpen.Category != targetCategory || !slices.Equal(gotOpen.Tags, []string{"pit", "racing"}) {
		t.Fatalf("open unexpected category/tags: cat=%q tags=%v", gotOpen.Category, gotOpen.Tags)
	}
	if gotOpen.Metadata["event"] != "Laguna Seca" || len(gotOpen.Metadata) != 1 {
		t.Fatalf("open metadata=%v", gotOpen.Metadata)
	}
	if gotOpen.RecurringRuleID != rule.ID {
		t.Fatalf("open recurring_rule_id=%q, want %q", gotOpen.RecurringRuleID, rule.ID)
	}

	// Verify 1 bulk_edited summary activity log (no redundant expense_ids array) and synthesized history.
	activities := getActivity()
	bulkLogCount := 0
	for _, a := range activities {
		if a.Action == "bulk_edited" {
			bulkLogCount++
			if a.EntityType != "expense" || a.EntityID != gA {
				t.Fatalf("unexpected bulk_edited entity: %s/%s", a.EntityType, a.EntityID)
			}
			var rawMap map[string]any
			if err := json.Unmarshal([]byte(a.AfterJSON), &rawMap); err != nil {
				t.Fatalf("unmarshal bulk_edited after_json: %v", err)
			}
			if _, hasRedundant := rawMap["expense_ids"]; hasRedundant {
				t.Fatalf("after_json must not include redundant expense_ids: %s", a.AfterJSON)
			}
			var bs bulkEditAuditState
			if err := json.Unmarshal([]byte(a.AfterJSON), &bs); err != nil {
				t.Fatalf("unmarshal bulkEditAuditState: %v", err)
			}
			if bs.Count != 2 || len(bs.Expenses) != 2 || bs.RecurringRuleID != rule.ID {
				t.Fatalf("unexpected bulkEditAuditState: %+v", bs)
			}
		}
	}
	if bulkLogCount != 1 {
		t.Fatalf("expected 1 bulk_edited summary log, got %d", bulkLogCount)
	}
	for _, d := range []ExpenseDetailDTO{gotSettled, gotOpen} {
		foundSynth := false
		for _, h := range d.History {
			if strings.HasPrefix(h.ID, "bulk-edit-") && h.Event == "edited" {
				foundSynth = true
				if !strings.Contains(h.Detail, "bulk edit of 2 expenses") {
					t.Fatalf("unexpected synthesized detail on %s: %q", d.ID, h.Detail)
				}
			}
		}
		if !foundSynth {
			t.Fatalf("expected synthesized bulk-edit history entry on %s, got %+v", d.ID, d.History)
		}
	}
	gotUntouched := getExpense(expUntouched.ID)
	for _, h := range gotUntouched.History {
		if strings.HasPrefix(h.ID, "bulk-edit-") {
			t.Fatalf("untouched expense must not receive bulk-edit history: %+v", h)
		}
	}

	// Malformed bulk_edited after_json must be safely skipped by loadExpenseDetailTx.
	if _, err := q.CreateActivityLog(context.Background(), sqlc.CreateActivityLogParams{
		ID:          "malformed-bulk-edit-log",
		GroupID:     gA,
		EntityType:  "expense",
		EntityID:    gA,
		Action:      "bulk_edited",
		ActorUserID: alex.ID,
		Summary:     "Malformed bulk edit",
		AfterJson:   sql.NullString{String: "{not-json " + expUntouched.ID, Valid: true},
		CreatedAt:   db.NowRFC3339(),
	}); err != nil {
		t.Fatalf("insert malformed bulk_edited log: %v", err)
	}
	gotUntouchedAfterMalformed := getExpense(expUntouched.ID)
	for _, h := range gotUntouchedAfterMalformed.History {
		if strings.Contains(h.ID, "malformed-bulk-edit-log") {
			t.Fatalf("malformed bulk_edited log must be ignored: %+v", h)
		}
	}

	// Re-applying identical bulk edit is a pure no-op: updated_count=0, skipped_count=2, updated_at unchanged, 0 new logs.
	// Backdate updated_at so any unintended write produces a visibly newer timestamp without sleeping.
	const backdatedTS = "2020-01-01T00:00:00.000000000Z"
	for _, exp := range []*ExpenseDetailDTO{&gotSettled, &gotOpen} {
		row, err := q.GetExpenseInGroup(context.Background(), sqlc.GetExpenseInGroupParams{ID: exp.ID, GroupID: gA})
		if err != nil {
			t.Fatalf("get expense row %s: %v", exp.ID, err)
		}
		if _, err := q.BulkUpdateExpenseMetadata(context.Background(), sqlc.BulkUpdateExpenseMetadataParams{
			Category:        row.Category,
			TagsJson:        row.TagsJson,
			MetadataJson:    row.MetadataJson,
			RecurringRuleID: row.RecurringRuleID,
			UpdatedAt:       backdatedTS,
			ID:              row.ID,
			GroupID:         row.GroupID,
		}); err != nil {
			t.Fatalf("backdate updated_at for %s: %v", exp.ID, err)
		}
		exp.UpdatedAt = backdatedTS
	}
	logsBeforeNoOp := len(getActivity())
	rNoOp, bNoOp := doRefundReq(t, ts, sessions, alex.ID, http.MethodPatch, bulkPath, map[string]any{
		"expense_ids":       []string{expSettled.ID, expOpen.ID},
		"category":          targetCategory,
		"tags_add":          []string{"racing"},
		"metadata_set":      map[string]string{"event": "Laguna Seca"},
		"metadata_remove":   []string{"old_key"},
		"recurring_action":  "link",
		"recurring_rule_id": rule.ID,
	})
	if rNoOp.StatusCode != http.StatusOK {
		t.Fatalf("no-op bulk = %d %s", rNoOp.StatusCode, string(bNoOp))
	}
	if err := json.Unmarshal(bNoOp, &bulkRes); err != nil {
		t.Fatalf("decode no-op bulk result: %v", err)
	}
	if bulkRes.UpdatedCount != 0 || bulkRes.SkippedCount != 2 || len(bulkRes.UpdatedIDs) != 0 {
		t.Fatalf("expected no-op (0 updated, 2 skipped), got %+v", bulkRes)
	}
	if got := len(getActivity()); got != logsBeforeNoOp {
		t.Fatalf("no-op emitted activity logs: before=%d after=%d", logsBeforeNoOp, got)
	}
	if after := getExpense(expSettled.ID); after.UpdatedAt != gotSettled.UpdatedAt {
		t.Fatalf("no-op bumped updated_at on settled: %s -> %s", gotSettled.UpdatedAt, after.UpdatedAt)
	}
	if after := getExpense(expOpen.ID); after.UpdatedAt != gotOpen.UpdatedAt {
		t.Fatalf("no-op bumped updated_at on open: %s -> %s", gotOpen.UpdatedAt, after.UpdatedAt)
	}

	// tags_remove & recurring_action: unlink across 2 expenses.
	rRm, bRm := doRefundReq(t, ts, sessions, alex.ID, http.MethodPatch, bulkPath, map[string]any{
		"expense_ids":      []string{expSettled.ID, expOpen.ID},
		"tags_remove":      []string{"racing"},
		"recurring_action": "unlink",
	})
	if rRm.StatusCode != http.StatusOK {
		t.Fatalf("tags_remove + unlink = %d %s", rRm.StatusCode, string(bRm))
	}
	if got := getExpense(expSettled.ID); !slices.Equal(got.Tags, []string{"lunch"}) || got.RecurringRuleID != "" {
		t.Fatalf("after remove/unlink settled tags=%v rule=%q", got.Tags, got.RecurringRuleID)
	}
	if got := getExpense(expOpen.ID); !slices.Equal(got.Tags, []string{"pit"}) || got.RecurringRuleID != "" {
		t.Fatalf("after remove/unlink open tags=%v rule=%q", got.Tags, got.RecurringRuleID)
	}

	// tags_replace (clear all with []) on 1 changed + 1 already-empty expense -> 1-changed parity!
	logsBeforeSingle := len(getActivity())
	rSingle, bSingle := doRefundReq(t, ts, sessions, alex.ID, http.MethodPatch, bulkPath, map[string]any{
		"expense_ids":  []string{expOpen.ID, expUntouched.ID},
		"tags_replace": []string{},
	})
	if rSingle.StatusCode != http.StatusOK {
		t.Fatalf("tags_replace clear = %d %s", rSingle.StatusCode, string(bSingle))
	}
	if err := json.Unmarshal(bSingle, &bulkRes); err != nil {
		t.Fatalf("decode single replace result: %v", err)
	}
	if bulkRes.UpdatedCount != 1 || bulkRes.SkippedCount != 1 || !slices.Equal(bulkRes.UpdatedIDs, []string{expOpen.ID}) {
		t.Fatalf("expected 1 updated (expOpen) + 1 skipped (expUntouched), got %+v", bulkRes)
	}
	if got := getExpense(expOpen.ID); len(got.Tags) != 0 {
		t.Fatalf("expected empty tags after replace=[], got %v", got.Tags)
	}
	newLogs := getActivity()
	if len(newLogs) != logsBeforeSingle+1 {
		t.Fatalf("expected exactly 1 new activity log for single changed expense, got %d new", len(newLogs)-logsBeforeSingle)
	}
	foundNormalEdit := false
	for _, a := range newLogs {
		if a.Action == "edited" && a.EntityType == "expense" && a.EntityID == expOpen.ID {
			var before, after expenseAuditState
			if err := json.Unmarshal([]byte(a.BeforeJSON), &before); err != nil {
				t.Fatalf("unmarshal single edit before_json: %v", err)
			}
			if err := json.Unmarshal([]byte(a.AfterJSON), &after); err != nil {
				t.Fatalf("unmarshal single edit after_json: %v", err)
			}
			if !slices.Equal(before.Tags, []string{"pit"}) || len(after.Tags) != 0 {
				t.Fatalf("single edit #115 diff mismatch: before=%v after=%v", before.Tags, after.Tags)
			}
			foundNormalEdit = true
		}
	}
	if !foundNormalEdit {
		t.Fatalf("expected normal single-expense 'edited' log for 1-changed batch, got %+v", newLogs)
	}

	// 1-changed parity: metaFieldsChange && recurringChanged emits both edited and recurring_linked logs.
	logsBeforeBoth := len(getActivity())
	if r, b := doRefundReq(t, ts, sessions, alex.ID, http.MethodPatch, bulkPath, map[string]any{
		"expense_ids":       []string{expUntouched.ID},
		"tags_add":          []string{"solo-tag"},
		"recurring_action":  "link",
		"recurring_rule_id": rule.ID,
	}); r.StatusCode != http.StatusOK {
		t.Fatalf("1-changed meta+recurring = %d %s", r.StatusCode, string(b))
	}
	bothLogs := getActivity()
	if len(bothLogs) != logsBeforeBoth+2 {
		t.Fatalf("expected 2 logs (edited + recurring_linked) for 1-changed meta+recurring, got %d new", len(bothLogs)-logsBeforeBoth)
	}
	var sawEdited, sawLinked bool
	for _, a := range bothLogs[:len(bothLogs)-logsBeforeBoth] {
		if a.EntityType == "expense" && a.EntityID == expUntouched.ID && a.Action == "edited" {
			sawEdited = true
		}
		if a.EntityType == "expense" && a.EntityID == expUntouched.ID && a.Action == "recurring_linked" {
			sawLinked = true
		}
	}
	if !sawEdited || !sawLinked {
		t.Fatalf("expected both edited and recurring_linked logs, sawEdited=%v sawLinked=%v", sawEdited, sawLinked)
	}

	// 1-changed parity: recurring-only unlink emits only recurring_unlinked log.
	logsBeforeRecOnly := len(getActivity())
	if r, b := doRefundReq(t, ts, sessions, alex.ID, http.MethodPatch, bulkPath, map[string]any{
		"expense_ids":      []string{expUntouched.ID},
		"recurring_action": "unlink",
	}); r.StatusCode != http.StatusOK {
		t.Fatalf("1-changed recurring-only unlink = %d %s", r.StatusCode, string(b))
	}
	recOnlyLogs := getActivity()
	if len(recOnlyLogs) != logsBeforeRecOnly+1 {
		t.Fatalf("expected 1 log (recurring_unlinked) for 1-changed recurring-only unlink, got %d new", len(recOnlyLogs)-logsBeforeRecOnly)
	}
	gotUnlinkLog := recOnlyLogs[0]
	if gotUnlinkLog.EntityType != "expense" || gotUnlinkLog.EntityID != expUntouched.ID || gotUnlinkLog.Action != "recurring_unlinked" {
		t.Fatalf("unexpected recurring-only unlink log: %+v", gotUnlinkLog)
	}
}
