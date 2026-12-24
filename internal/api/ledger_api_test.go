package api_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/nathanperkins/splitledger/internal/api"
	"github.com/nathanperkins/splitledger/internal/auth"
)

func mustCreateGroup(t *testing.T, h *testHarness, name string, memberEmails []string, simplifyDebts bool, ownerID string) api.GroupDetailDTO {
	t.Helper()
	rec := h.doJSON(t, http.MethodPost, "/api/groups", map[string]any{
		"name":           name,
		"member_emails":  memberEmails,
		"simplify_debts": simplifyDebts,
	}, h.sessionCookie(t, ownerID))
	if rec.Code != http.StatusCreated {
		t.Fatalf("create group %q = %d, want 201 (body=%s)", name, rec.Code, rec.Body.String())
	}
	var g api.GroupDetailDTO
	if err := json.NewDecoder(rec.Body).Decode(&g); err != nil {
		t.Fatalf("decode group: %v", err)
	}
	return g
}

func mustCreateExpense(t *testing.T, h *testHarness, groupID, actorID string, payload map[string]any) api.ExpenseDetailDTO {
	t.Helper()
	rec := h.doJSON(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses", groupID), payload, h.sessionCookie(t, actorID))
	if rec.Code != http.StatusCreated {
		t.Fatalf("create expense = %d, want 201 (body=%s)", rec.Code, rec.Body.String())
	}
	var exp api.ExpenseDetailDTO
	if err := json.NewDecoder(rec.Body).Decode(&exp); err != nil {
		t.Fatalf("decode expense: %v", err)
	}
	return exp
}

func TestCrossGroupIDORBlockedForExpensesCommentsAndReactions(t *testing.T) {
	h := newTestHarness(t, "development", true, auth.OAuthConfig{})

	groupA := mustCreateGroup(t, h, "Group A", []string{"sam@example.com"}, true, h.alex.ID)
	groupB := mustCreateGroup(t, h, "Group B", []string{"jordan@example.com"}, true, h.alex.ID)

	expA := mustCreateExpense(t, h, groupA.ID, h.alex.ID, map[string]any{
		"description":     "Private A",
		"expense_date":    "2026-12-18",
		"amount_cents":    5000,
		"paid_by_user_id": h.alex.ID,
		"comment":         "Secret comment A",
	})
	if len(expA.Comments) != 1 {
		t.Fatalf("expected 1 comment on expA, got %d", len(expA.Comments))
	}
	commentA := expA.Comments[0]

	alexCookie := h.sessionCookie(t, h.alex.ID)
	jordanCookie := h.sessionCookie(t, h.jordan.ID)

	// Alex (member of BOTH groups) must NOT be able to access or mutate Group A entities via Group B URL.
	if rec := h.doJSON(t, http.MethodGet, fmt.Sprintf("/api/groups/%s/expenses/%s", groupB.ID, expA.ID), nil, alexCookie); rec.Code != http.StatusNotFound {
		t.Fatalf("cross-group GET expense = %d, want 404", rec.Code)
	}
	if rec := h.doJSON(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses/%s/preview-edit", groupB.ID, expA.ID), map[string]any{"amount_cents": 6000}, alexCookie); rec.Code != http.StatusNotFound {
		t.Fatalf("cross-group preview-edit = %d, want 404", rec.Code)
	}
	if rec := h.doJSON(t, http.MethodPatch, fmt.Sprintf("/api/groups/%s/expenses/%s", groupB.ID, expA.ID), map[string]any{"amount_cents": 6000}, alexCookie); rec.Code != http.StatusNotFound {
		t.Fatalf("cross-group PATCH expense = %d, want 404", rec.Code)
	}
	if rec := h.doJSON(t, http.MethodDelete, fmt.Sprintf("/api/groups/%s/expenses/%s", groupB.ID, expA.ID), nil, alexCookie); rec.Code != http.StatusNotFound {
		t.Fatalf("cross-group DELETE expense = %d, want 404", rec.Code)
	}
	if rec := h.doJSON(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses/%s/restore", groupB.ID, expA.ID), nil, alexCookie); rec.Code != http.StatusNotFound {
		t.Fatalf("cross-group restore expense = %d, want 404", rec.Code)
	}
	if rec := h.doJSON(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses/%s/comments", groupB.ID, expA.ID), map[string]any{"body": "hijack"}, alexCookie); rec.Code != http.StatusNotFound {
		t.Fatalf("cross-group comment = %d, want 404", rec.Code)
	}
	if rec := h.doJSON(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/reactions", groupB.ID), map[string]any{
		"entity_type": "expense", "entity_id": expA.ID, "emoji": "🔥",
	}, alexCookie); rec.Code != http.StatusNotFound {
		t.Fatalf("cross-group react expense = %d, want 404", rec.Code)
	}
	if rec := h.doJSON(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/reactions", groupB.ID), map[string]any{
		"entity_type": "comment", "entity_id": commentA.ID, "emoji": "🔥",
	}, alexCookie); rec.Code != http.StatusNotFound {
		t.Fatalf("cross-group react comment = %d, want 404", rec.Code)
	}
	if rec := h.doJSON(t, http.MethodDelete, fmt.Sprintf("/api/groups/%s/reactions", groupB.ID), map[string]any{
		"entity_type": "comment", "entity_id": commentA.ID, "emoji": "🔥",
	}, alexCookie); rec.Code != http.StatusNotFound {
		t.Fatalf("cross-group delete reaction comment = %d, want 404", rec.Code)
	}

	// Jordan (non-member of Group A) gets 403 on all Group A expense/reaction endpoints.
	if rec := h.doJSON(t, http.MethodGet, fmt.Sprintf("/api/groups/%s/expenses/%s", groupA.ID, expA.ID), nil, jordanCookie); rec.Code != http.StatusForbidden {
		t.Fatalf("non-member GET expense = %d, want 403", rec.Code)
	}
	if rec := h.doJSON(t, http.MethodPatch, fmt.Sprintf("/api/groups/%s/expenses/%s", groupA.ID, expA.ID), map[string]any{"amount_cents": 1000}, jordanCookie); rec.Code != http.StatusForbidden {
		t.Fatalf("non-member PATCH expense = %d, want 403", rec.Code)
	}
	if rec := h.doJSON(t, http.MethodDelete, fmt.Sprintf("/api/groups/%s/expenses/%s", groupA.ID, expA.ID), nil, jordanCookie); rec.Code != http.StatusForbidden {
		t.Fatalf("non-member DELETE expense = %d, want 403", rec.Code)
	}
}

func TestPatchAmountPreservesPercentAndSharesAndRejectsExactMismatch(t *testing.T) {
	h := newTestHarness(t, "development", true, auth.OAuthConfig{})
	g := mustCreateGroup(t, h, "Split Ratios", []string{"sam@example.com"}, true, h.alex.ID)
	alexCookie := h.sessionCookie(t, h.alex.ID)

	// Percent 70/30: editing amount $100 -> $200 preserves 70/30 ($140/$60).
	pctExp := mustCreateExpense(t, h, g.ID, h.alex.ID, map[string]any{
		"description":     "Rent",
		"expense_date":    "2026-12-01",
		"amount_cents":    10000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "percent",
		"percents":        map[string]float64{h.alex.ID: 70, h.sam.ID: 30},
	})
	rec := h.doJSON(t, http.MethodPatch, fmt.Sprintf("/api/groups/%s/expenses/%s", g.ID, pctExp.ID), map[string]any{
		"amount_cents": 20000,
	}, alexCookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("PATCH percent amount = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	var pctUpdated api.ExpenseDetailDTO
	if err := json.NewDecoder(rec.Body).Decode(&pctUpdated); err != nil {
		t.Fatalf("decode pctUpdated: %v", err)
	}
	owedPct := map[string]int64{}
	for _, sp := range pctUpdated.Splits {
		owedPct[sp.UserID] = sp.OwedCents
	}
	if owedPct[h.alex.ID] != 14000 || owedPct[h.sam.ID] != 6000 {
		t.Fatalf("percent ratios not preserved: %+v", owedPct)
	}

	// Shares 3:1: editing amount $40 -> $80 preserves 3:1 ($60/$20).
	shExp := mustCreateExpense(t, h, g.ID, h.alex.ID, map[string]any{
		"description":     "Utilities",
		"expense_date":    "2026-12-02",
		"amount_cents":    4000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "shares",
		"shares":          map[string]float64{h.alex.ID: 3, h.sam.ID: 1},
	})
	rec = h.doJSON(t, http.MethodPatch, fmt.Sprintf("/api/groups/%s/expenses/%s", g.ID, shExp.ID), map[string]any{
		"amount_cents": 8000,
	}, alexCookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("PATCH shares amount = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	var shUpdated api.ExpenseDetailDTO
	if err := json.NewDecoder(rec.Body).Decode(&shUpdated); err != nil {
		t.Fatalf("decode shUpdated: %v", err)
	}
	owedSh := map[string]int64{}
	for _, sp := range shUpdated.Splits {
		owedSh[sp.UserID] = sp.OwedCents
	}
	if owedSh[h.alex.ID] != 6000 || owedSh[h.sam.ID] != 2000 {
		t.Fatalf("share ratios not preserved: %+v", owedSh)
	}

	// Exact $50: editing amount to $60 without matching exact_cents rejects with 422.
	exExp := mustCreateExpense(t, h, g.ID, h.alex.ID, map[string]any{
		"description":     "Exact Split",
		"expense_date":    "2026-12-03",
		"amount_cents":    5000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "exact",
		"exact_cents":     map[string]int64{h.alex.ID: 3000, h.sam.ID: 2000},
	})
	badRec := h.doJSON(t, http.MethodPatch, fmt.Sprintf("/api/groups/%s/expenses/%s", g.ID, exExp.ID), map[string]any{
		"amount_cents": 6000,
	}, alexCookie)
	if badRec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("PATCH exact mismatch = %d, want 422 (body=%s)", badRec.Code, badRec.Body.String())
	}
}

func TestOpenCycleNetInvariantUnderSearchAndTagFilters(t *testing.T) {
	h := newTestHarness(t, "development", true, auth.OAuthConfig{})
	g := mustCreateGroup(t, h, "Filtered", []string{"sam@example.com"}, true, h.alex.ID)
	alexCookie := h.sessionCookie(t, h.alex.ID)

	mustCreateExpense(t, h, g.ID, h.alex.ID, map[string]any{
		"description":     "Trader Joe's",
		"expense_date":    "2026-12-10",
		"amount_cents":    6000,
		"paid_by_user_id": h.alex.ID,
		"tags":            []string{"groceries"},
		"comment":         "bought oatmilk",
	})
	mustCreateExpense(t, h, g.ID, h.alex.ID, map[string]any{
		"description":     "Pizza Night",
		"expense_date":    "2026-12-11",
		"amount_cents":    4000,
		"paid_by_user_id": h.alex.ID,
		"tags":            []string{"dining"},
	})

	cases := []struct {
		name      string
		query     string
		wantDescs []string
	}{
		{"unfiltered", "", []string{"Pizza Night", "Trader Joe's"}},
		{"search by comment", "?q=oatmilk", []string{"Trader Joe's"}},
		{"tag filter", "?tag=DINING", []string{"Pizza Night"}},
		{"combined q and tag match", "?q=pizza&tag=dining", []string{"Pizza Night"}},
		{"combined q and tag mismatch", "?q=oatmilk&tag=dining", []string{}},
		{"no match query", "?q=nonexistent", []string{}},
		{"no match tag", "?tag=travel", []string{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := h.doJSON(t, http.MethodGet, fmt.Sprintf("/api/groups/%s/ledger%s", g.ID, tc.query), nil, alexCookie)
			if rec.Code != http.StatusOK {
				t.Fatalf("GET ledger = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
			}
			var l api.LedgerResponse
			if err := json.NewDecoder(rec.Body).Decode(&l); err != nil {
				t.Fatalf("decode ledger: %v", err)
			}
			if len(l.OpenExpenses) != len(tc.wantDescs) {
				t.Fatalf("open_expenses count = %d, want %d", len(l.OpenExpenses), len(tc.wantDescs))
			}
			for i, wantDesc := range tc.wantDescs {
				if l.OpenExpenses[i].Description != wantDesc {
					t.Fatalf("open_expenses[%d].description = %q, want %q", i, l.OpenExpenses[i].Description, wantDesc)
				}
			}
			if l.YourBalanceCents != 5000 || l.OpenCycleNetCents != 5000 {
				t.Fatalf("invariant broken: your_balance=%d open_cycle_net=%d (want 5000)", l.YourBalanceCents, l.OpenCycleNetCents)
			}
		})
	}
}

func TestInvalidISODateAndLifecycleGuards(t *testing.T) {
	h := newTestHarness(t, "development", true, auth.OAuthConfig{})
	g := mustCreateGroup(t, h, "Dates", []string{"sam@example.com"}, true, h.alex.ID)
	alexCookie := h.sessionCookie(t, h.alex.ID)

	for _, badDate := range []string{"2026-02-30", "2026-13-01", "12/20/2026", "not-a-date", ""} {
		rec := h.doJSON(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses", g.ID), map[string]any{
			"description":     "Bad Date",
			"expense_date":    badDate,
			"amount_cents":    1000,
			"paid_by_user_id": h.alex.ID,
		}, alexCookie)
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("expense date %q = %d, want 422 (body=%s)", badDate, rec.Code, rec.Body.String())
		}
	}

	// Bad receipt URI scheme rejected with 422.
	rec := h.doJSON(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses", g.ID), map[string]any{
		"description":     "Bad URI",
		"expense_date":    "2026-12-10",
		"amount_cents":    1000,
		"paid_by_user_id": h.alex.ID,
		"receipt_uri":     "file:///etc/passwd",
	}, alexCookie)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("bad receipt_uri = %d, want 422", rec.Code)
	}

	// Invalid settlement date rejected with 422.
	stRec := h.doJSON(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/settlements", g.ID), map[string]any{
		"from_user_id": h.sam.ID,
		"to_user_id":   h.alex.ID,
		"amount_cents": 500,
		"method":       "venmo",
		"settled_date": "2026-02-30",
	}, alexCookie)
	if stRec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("bad settlement date = %d, want 422", stRec.Code)
	}

	// Deleted expense lifecycle guards.
	exp := mustCreateExpense(t, h, g.ID, h.alex.ID, map[string]any{
		"description":     "Lifecycle",
		"expense_date":    "2026-12-10",
		"amount_cents":    2000,
		"paid_by_user_id": h.alex.ID,
	})
	if r := h.doJSON(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses/%s/restore", g.ID, exp.ID), nil, alexCookie); r.Code != http.StatusConflict {
		t.Fatalf("restore non-deleted = %d, want 409", r.Code)
	}
	if r := h.doJSON(t, http.MethodDelete, fmt.Sprintf("/api/groups/%s/expenses/%s", g.ID, exp.ID), nil, alexCookie); r.Code != http.StatusOK {
		t.Fatalf("first delete = %d, want 200", r.Code)
	}
	if r := h.doJSON(t, http.MethodDelete, fmt.Sprintf("/api/groups/%s/expenses/%s", g.ID, exp.ID), nil, alexCookie); r.Code != http.StatusConflict {
		t.Fatalf("second delete = %d, want 409", r.Code)
	}
	if r := h.doJSON(t, http.MethodPatch, fmt.Sprintf("/api/groups/%s/expenses/%s", g.ID, exp.ID), map[string]any{"amount_cents": 3000}, alexCookie); r.Code != http.StatusConflict {
		t.Fatalf("edit deleted = %d, want 409", r.Code)
	}
	if r := h.doJSON(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses/%s/comments", g.ID, exp.ID), map[string]any{"body": "nope"}, alexCookie); r.Code != http.StatusConflict {
		t.Fatalf("comment deleted = %d, want 409", r.Code)
	}
}

func TestOpenAPIExportWithNilDepsIncludesPhase1LedgerPaths(t *testing.T) {
	_, humaAPI := api.NewRouter(api.Deps{})
	spec := humaAPI.OpenAPI()
	if spec == nil {
		t.Fatal("expected non-nil OpenAPI spec")
	}
	wantPaths := []string{
		"/api/groups/{groupId}/tags/suggest",
		"/api/groups/{groupId}/expenses",
		"/api/groups/{groupId}/expenses/{expenseId}",
		"/api/groups/{groupId}/expenses/{expenseId}/preview-edit",
		"/api/groups/{groupId}/expenses/{expenseId}/restore",
		"/api/groups/{groupId}/expenses/{expenseId}/comments",
		"/api/groups/{groupId}/reactions",
		"/api/groups/{groupId}/ledger",
		"/api/groups/{groupId}/settlements",
		"/api/groups/{groupId}/venmo-link",
		"/api/groups/{groupId}/activity",
	}
	for _, p := range wantPaths {
		if _, ok := spec.Paths[p]; !ok {
			t.Errorf("OpenAPI spec missing path %q", p)
		}
	}
}

func TestUnauthenticatedAndNonMemberMatrixAcrossPhase1Routes(t *testing.T) {
	h := newTestHarness(t, "development", true, auth.OAuthConfig{})
	g := mustCreateGroup(t, h, "Private", []string{"sam@example.com"}, true, h.alex.ID)
	exp := mustCreateExpense(t, h, g.ID, h.alex.ID, map[string]any{
		"description":     "Dinner",
		"expense_date":    "2026-12-10",
		"amount_cents":    3000,
		"paid_by_user_id": h.alex.ID,
		"comment":         "yummy",
	})
	commentID := exp.Comments[0].ID

	routes := []struct {
		name   string
		method string
		path   string
		body   any
	}{
		{"tags suggest", http.MethodGet, fmt.Sprintf("/api/groups/%s/tags/suggest?description=coffee", g.ID), nil},
		{"create expense", http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses", g.ID), map[string]any{"description": "X", "expense_date": "2026-12-10", "amount_cents": 100, "paid_by_user_id": h.alex.ID}},
		{"get expense", http.MethodGet, fmt.Sprintf("/api/groups/%s/expenses/%s", g.ID, exp.ID), nil},
		{"preview edit", http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses/%s/preview-edit", g.ID, exp.ID), map[string]any{"amount_cents": 4000}},
		{"update expense", http.MethodPatch, fmt.Sprintf("/api/groups/%s/expenses/%s", g.ID, exp.ID), map[string]any{"amount_cents": 4000}},
		{"delete expense", http.MethodDelete, fmt.Sprintf("/api/groups/%s/expenses/%s", g.ID, exp.ID), nil},
		{"restore expense", http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses/%s/restore", g.ID, exp.ID), nil},
		{"create comment", http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses/%s/comments", g.ID, exp.ID), map[string]any{"body": "hi"}},
		{"add reaction", http.MethodPost, fmt.Sprintf("/api/groups/%s/reactions", g.ID), map[string]any{"entity_type": "comment", "entity_id": commentID, "emoji": "🎉"}},
		{"delete reaction", http.MethodDelete, fmt.Sprintf("/api/groups/%s/reactions", g.ID), map[string]any{"entity_type": "comment", "entity_id": commentID, "emoji": "🎉"}},
		{"get ledger", http.MethodGet, fmt.Sprintf("/api/groups/%s/ledger", g.ID), nil},
		{"create settlement", http.MethodPost, fmt.Sprintf("/api/groups/%s/settlements", g.ID), map[string]any{"from_user_id": h.sam.ID, "to_user_id": h.alex.ID, "amount_cents": 1500, "method": "venmo", "settled_date": "2026-12-12"}},
		{"venmo link", http.MethodGet, fmt.Sprintf("/api/groups/%s/venmo-link?to_user_id=%s", g.ID, h.alex.ID), nil},
		{"activity", http.MethodGet, fmt.Sprintf("/api/groups/%s/activity", g.ID), nil},
	}

	jordanCookie := h.sessionCookie(t, h.jordan.ID)
	for _, rt := range routes {
		t.Run("401_"+rt.name, func(t *testing.T) {
			rec := h.doJSON(t, rt.method, rt.path, rt.body, nil)
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("unauth %s %s = %d, want 401 (body=%s)", rt.method, rt.path, rec.Code, rec.Body.String())
			}
		})
		t.Run("403_"+rt.name, func(t *testing.T) {
			rec := h.doJSON(t, rt.method, rt.path, rt.body, jordanCookie)
			if rec.Code != http.StatusForbidden {
				t.Fatalf("non-member %s %s = %d, want 403 (body=%s)", rt.method, rt.path, rec.Code, rec.Body.String())
			}
		})
	}
}

func TestVenmoLinkEdgeCases(t *testing.T) {
	h := newTestHarness(t, "development", true, auth.OAuthConfig{})
	// Create group with simplify_debts=false so pairwise owed is used.
	g := mustCreateGroup(t, h, "Pairwise", []string{"sam@example.com", "jordan@example.com"}, false, h.alex.ID)

	samCookie := h.sessionCookie(t, h.sam.ID)
	alexCookie := h.sessionCookie(t, h.alex.ID)

	// No venmo handle configured on Alex -> 422.
	noHandle := h.doJSON(t, http.MethodGet, fmt.Sprintf("/api/groups/%s/venmo-link?to_user_id=%s&amount_cents=500", g.ID, h.alex.ID), nil, samCookie)
	if noHandle.Code != http.StatusUnprocessableEntity {
		t.Fatalf("missing venmo handle = %d, want 422", noHandle.Code)
	}

	// Set Alex's venmo handle.
	if rec := h.doJSON(t, http.MethodPatch, "/api/auth/me", map[string]string{"venmo_handle": "@alex-pay"}, alexCookie); rec.Code != http.StatusOK {
		t.Fatalf("set venmo handle = %d, want 200", rec.Code)
	}

	// Zero balance owed when amount omitted -> 422.
	zeroRec := h.doJSON(t, http.MethodGet, fmt.Sprintf("/api/groups/%s/venmo-link?to_user_id=%s", g.ID, h.alex.ID), nil, samCookie)
	if zeroRec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("zero owed venmo link = %d, want 422", zeroRec.Code)
	}

	// Pairwise expenses: Alex pays $60 split equally with Sam ($30 owed); Sam pays $10 split equally with Alex ($5 owed).
	// Meanwhile Jordan owes Alex $40. Pairwise Sam -> Alex MUST be $25.00.
	mustCreateExpense(t, h, g.ID, h.alex.ID, map[string]any{
		"description": "A-S", "expense_date": "2026-12-01", "amount_cents": 6000,
		"paid_by_user_id": h.alex.ID, "split_mode": "equal", "participants": []string{h.alex.ID, h.sam.ID},
	})
	mustCreateExpense(t, h, g.ID, h.sam.ID, map[string]any{
		"description": "S-A", "expense_date": "2026-12-02", "amount_cents": 1000,
		"paid_by_user_id": h.sam.ID, "split_mode": "equal", "participants": []string{h.alex.ID, h.sam.ID},
	})
	mustCreateExpense(t, h, g.ID, h.alex.ID, map[string]any{
		"description": "A-J", "expense_date": "2026-12-03", "amount_cents": 8000,
		"paid_by_user_id": h.alex.ID, "split_mode": "equal", "participants": []string{h.alex.ID, h.jordan.ID},
	})

	var pwResp struct {
		AmountCents    int64  `json:"amount_cents"`
		MobileDeepLink string `json:"mobile_deep_link"`
		DesktopURL     string `json:"desktop_url"`
	}
	pwRec := h.doJSON(t, http.MethodGet, fmt.Sprintf("/api/groups/%s/venmo-link?to_user_id=%s", g.ID, h.alex.ID), nil, samCookie)
	if pwRec.Code != http.StatusOK {
		t.Fatalf("pairwise venmo link = %d, want 200 (body=%s)", pwRec.Code, pwRec.Body.String())
	}
	if err := json.NewDecoder(pwRec.Body).Decode(&pwResp); err != nil {
		t.Fatalf("decode pairwise venmo: %v", err)
	}
	if pwResp.AmountCents != 2500 {
		t.Fatalf("pairwise amount = %d, want 2500", pwResp.AmountCents)
	}

	// Explicit amount_cents override + special-char note encoding.
	ovrRec := h.doJSON(t, http.MethodGet, fmt.Sprintf("/api/groups/%s/venmo-link?to_user_id=%s&amount_cents=1234&note=Food%%20%%26%%20drinks%%3F", g.ID, h.alex.ID), nil, samCookie)
	if ovrRec.Code != http.StatusOK {
		t.Fatalf("override venmo link = %d, want 200 (body=%s)", ovrRec.Code, ovrRec.Body.String())
	}
	if err := json.NewDecoder(ovrRec.Body).Decode(&pwResp); err != nil {
		t.Fatalf("decode override venmo: %v", err)
	}
	if pwResp.AmountCents != 1234 {
		t.Fatalf("override amount = %d, want 1234", pwResp.AmountCents)
	}
	if !strings.Contains(pwResp.MobileDeepLink, "note=Food%20%26%20drinks%3F") {
		t.Fatalf("unexpected encoded mobile note: %s", pwResp.MobileDeepLink)
	}
}

func TestServerGeneratedItemIDsAndValidationBounds(t *testing.T) {
	h := newTestHarness(t, "development", true, auth.OAuthConfig{})
	g := mustCreateGroup(t, h, "Validation", []string{"sam@example.com"}, true, h.alex.ID)
	alexCookie := h.sessionCookie(t, h.alex.ID)

	// Client-supplied duplicate item IDs are ignored and server-generated cleanly.
	exp1 := mustCreateExpense(t, h, g.ID, h.alex.ID, map[string]any{
		"description": "Itemized 1", "expense_date": "2026-12-10", "paid_by_user_id": h.alex.ID, "split_mode": "itemized",
		"items": []map[string]any{
			{"id": "fixed-id", "name": "Ramen", "amount_cents": 1000, "quantity": 1, "assigned_user_ids": []string{h.alex.ID}},
		},
	})
	exp2 := mustCreateExpense(t, h, g.ID, h.alex.ID, map[string]any{
		"description": "Itemized 2", "expense_date": "2026-12-11", "paid_by_user_id": h.alex.ID, "split_mode": "itemized",
		"items": []map[string]any{
			{"id": "fixed-id", "name": "Sushi", "amount_cents": 1200, "quantity": 1, "assigned_user_ids": []string{h.sam.ID}},
		},
	})
	if exp1.Items[0].ID == "fixed-id" || exp2.Items[0].ID == "fixed-id" || exp1.Items[0].ID == exp2.Items[0].ID {
		t.Fatalf("expected distinct server-generated item IDs, got %q and %q", exp1.Items[0].ID, exp2.Items[0].ID)
	}

	// Non-USD and whitespace-only currency rejected with 422 on create, patch, and preview-edit.
	for _, badCurr := range []string{"EUR", "   "} {
		if r := h.doJSON(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses", g.ID), map[string]any{
			"description": "Curr", "expense_date": "2026-12-10", "amount_cents": 1000, "paid_by_user_id": h.alex.ID, "currency": badCurr,
		}, alexCookie); r.Code != http.StatusUnprocessableEntity {
			t.Fatalf("create currency %q = %d, want 422", badCurr, r.Code)
		}
		if r := h.doJSON(t, http.MethodPatch, fmt.Sprintf("/api/groups/%s/expenses/%s", g.ID, exp1.ID), map[string]any{
			"currency": badCurr,
		}, alexCookie); r.Code != http.StatusUnprocessableEntity {
			t.Fatalf("patch currency %q = %d, want 422", badCurr, r.Code)
		}
		if r := h.doJSON(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses/%s/preview-edit", g.ID, exp1.ID), map[string]any{
			"currency": badCurr,
		}, alexCookie); r.Code != http.StatusUnprocessableEntity {
			t.Fatalf("preview-edit currency %q = %d, want 422", badCurr, r.Code)
		}
	}

	// Preview-edit rejects blank description and bad receipt_uri just like PATCH.
	if r := h.doJSON(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses/%s/preview-edit", g.ID, exp1.ID), map[string]any{
		"description": "   ",
	}, alexCookie); r.Code != http.StatusUnprocessableEntity {
		t.Fatalf("preview-edit blank description = %d, want 422", r.Code)
	}
	if r := h.doJSON(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses/%s/preview-edit", g.ID, exp1.ID), map[string]any{
		"receipt_uri": "http://evil.example/x.jpg",
	}, alexCookie); r.Code != http.StatusUnprocessableEntity {
		t.Fatalf("preview-edit bad receipt_uri = %d, want 422", r.Code)
	}

	// Oversized tags[] (> 20) and long tag (> 64 bytes) rejected with 422.
	tooManyTags := make([]string, 21)
	for i := range tooManyTags {
		tooManyTags[i] = fmt.Sprintf("t%d", i)
	}
	if r := h.doJSON(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses", g.ID), map[string]any{
		"description": "Many Tags", "expense_date": "2026-12-10", "amount_cents": 1000, "paid_by_user_id": h.alex.ID, "tags": tooManyTags,
	}, alexCookie); r.Code != http.StatusUnprocessableEntity {
		t.Fatalf("21 tags = %d, want 422", r.Code)
	}
	if r := h.doJSON(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses", g.ID), map[string]any{
		"description": "Long Tag", "expense_date": "2026-12-10", "amount_cents": 1000, "paid_by_user_id": h.alex.ID, "tags": []string{strings.Repeat("a", 65)},
	}, alexCookie); r.Code != http.StatusUnprocessableEntity {
		t.Fatalf("65-byte tag = %d, want 422", r.Code)
	}

	// Oversized metadata (> 30 keys, blank key, long value) rejected with 422.
	tooManyMeta := make(map[string]string, 31)
	for i := 0; i < 31; i++ {
		tooManyMeta[fmt.Sprintf("k%d", i)] = "v"
	}
	if r := h.doJSON(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses", g.ID), map[string]any{
		"description": "Many Meta", "expense_date": "2026-12-10", "amount_cents": 1000, "paid_by_user_id": h.alex.ID, "metadata": tooManyMeta,
	}, alexCookie); r.Code != http.StatusUnprocessableEntity {
		t.Fatalf("31 metadata entries = %d, want 422", r.Code)
	}
	if r := h.doJSON(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses", g.ID), map[string]any{
		"description": "Blank Meta Key", "expense_date": "2026-12-10", "amount_cents": 1000, "paid_by_user_id": h.alex.ID, "metadata": map[string]string{"   ": "v"},
	}, alexCookie); r.Code != http.StatusUnprocessableEntity {
		t.Fatalf("blank metadata key = %d, want 422", r.Code)
	}
	if r := h.doJSON(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses", g.ID), map[string]any{
		"description": "Long Meta Val", "expense_date": "2026-12-10", "amount_cents": 1000, "paid_by_user_id": h.alex.ID, "metadata": map[string]string{"k": strings.Repeat("x", 501)},
	}, alexCookie); r.Code != http.StatusUnprocessableEntity {
		t.Fatalf("501-byte metadata val = %d, want 422", r.Code)
	}
}
