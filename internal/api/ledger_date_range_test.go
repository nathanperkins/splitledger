package api_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/nathanperkins/splitledger/internal/api"
	"github.com/nathanperkins/splitledger/internal/auth"
)

func mustGetLedger(t *testing.T, h *testHarness, groupID, query string, cookie *http.Cookie) api.LedgerResponse {
	t.Helper()
	rec := h.doJSON(t, http.MethodGet, fmt.Sprintf("/api/groups/%s/ledger%s", groupID, query), nil, cookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET ledger%s = %d, want 200 (body=%s)", query, rec.Code, rec.Body.String())
	}
	var l api.LedgerResponse
	if err := json.NewDecoder(rec.Body).Decode(&l); err != nil {
		t.Fatalf("decode ledger%s: %v", query, err)
	}
	return l
}

func TestLedgerDateRangeValidationErrors(t *testing.T) {
	h := newTestHarness(t, "development", true, auth.OAuthConfig{})
	g := mustCreateGroup(t, h, "Validation", []string{"sam@example.com"}, true, h.alex.ID)
	alexCookie := h.sessionCookie(t, h.alex.ID)

	for _, query := range []string{
		"?date_from=2026-2-1",
		"?date_to=2026-02-30",
		"?date_from=not-a-date",
		"?date_from=2026-04-01&date_to=2026-03-01",
	} {
		rec := h.doJSON(t, http.MethodGet, fmt.Sprintf("/api/groups/%s/ledger%s", g.ID, query), nil, alexCookie)
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("GET ledger%s = %d, want 422 (body=%s)", query, rec.Code, rec.Body.String())
		}
	}
}

func TestLedgerDateRangeFiltersAllEntitiesAndPreservesBalanceInvariant(t *testing.T) {
	h := newTestHarness(t, "development", true, auth.OAuthConfig{})
	g := mustCreateGroup(t, h, "Date Ranges", []string{"sam@example.com"}, true, h.alex.ID)
	alexCookie := h.sessionCookie(t, h.alex.ID)
	samCookie := h.sessionCookie(t, h.sam.ID)

	// Cycle 1 (January 2026): expense + refund + settlement closing to $0.00.
	janExp := mustCreateExpense(t, h, g.ID, h.alex.ID, map[string]any{
		"description":     "Jan Electric",
		"expense_date":    "2026-01-10",
		"amount_minor":    6000,
		"paid_by_user_id": h.alex.ID,
		"category":        "Utilities",
		"tags":            []string{"home"},
	})
	recRef := h.doJSON(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses/%s/refunds", g.ID, janExp.ID), map[string]any{
		"description":         "Jan Credit",
		"refund_date":         "2026-01-15",
		"amount_minor":        1000,
		"received_by_user_id": h.alex.ID,
		"mode":                "proportional",
		"status":              "confirmed",
	}, alexCookie)
	if recRef.Code != http.StatusCreated {
		t.Fatalf("create jan refund = %d (body=%s)", recRef.Code, recRef.Body.String())
	}
	// Net after Jan expense (+3000) and Jan refund (-500) = +2500. Settle Jan cycle on 2026-01-20.
	recSettle := h.doJSON(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/settlements", g.ID), map[string]any{
		"from_user_id": h.sam.ID,
		"to_user_id":   h.alex.ID,
		"amount_minor": 2500,
		"method":       "venmo",
		"settled_date": "2026-01-20",
	}, samCookie)
	if recSettle.Code != http.StatusCreated {
		t.Fatalf("create jan settlement = %d (body=%s)", recSettle.Code, recSettle.Body.String())
	}

	// Edit the settled Jan expense to produce an open adjustment anchored to Jan 10.
	recPatch := h.doJSON(t, http.MethodPatch, fmt.Sprintf("/api/groups/%s/expenses/%s", g.ID, janExp.ID), map[string]any{
		"amount_minor": 6600,
	}, alexCookie)
	if recPatch.Code != http.StatusOK {
		t.Fatalf("patch jan expense = %d (body=%s)", recPatch.Code, recPatch.Body.String())
	}

	// Cycle 2 (open): February & March items + partial open settlement in March.
	febExp := mustCreateExpense(t, h, g.ID, h.alex.ID, map[string]any{
		"description":     "Feb Dinner",
		"expense_date":    "2026-02-14",
		"amount_minor":    4000,
		"paid_by_user_id": h.alex.ID,
		"category":        "Dining",
		"tags":            []string{"date-night"},
	})
	recFebRef := h.doJSON(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses/%s/refunds", g.ID, febExp.ID), map[string]any{
		"description":         "Feb Promo",
		"refund_date":         "2026-02-16",
		"amount_minor":        400,
		"received_by_user_id": h.alex.ID,
		"mode":                "proportional",
		"status":              "confirmed",
	}, alexCookie)
	if recFebRef.Code != http.StatusCreated {
		t.Fatalf("create feb refund = %d (body=%s)", recFebRef.Code, recFebRef.Body.String())
	}
	mustCreateExpense(t, h, g.ID, h.alex.ID, map[string]any{
		"description":     "Mar Groceries",
		"expense_date":    "2026-03-08",
		"amount_minor":    8000,
		"paid_by_user_id": h.alex.ID,
		"category":        "Groceries",
		"tags":            []string{"weekly"},
	})
	recPartial := h.doJSON(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/settlements", g.ID), map[string]any{
		"from_user_id": h.sam.ID,
		"to_user_id":   h.alex.ID,
		"amount_minor": 1000,
		"method":       "cash",
		"settled_date": "2026-03-10",
	}, samCookie)
	if recPartial.Code != http.StatusCreated {
		t.Fatalf("create partial settlement = %d (body=%s)", recPartial.Code, recPartial.Body.String())
	}

	// Due recurring bill in Feb 2026.
	recRule := h.doJSON(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/recurring", g.ID), map[string]any{
		"description":     "Feb Internet",
		"amount_minor":    5000,
		"paid_by_user_id": h.alex.ID,
		"category":        "Utilities",
		"frequency":       "monthly",
		"next_run_date":   "2026-02-25",
	}, alexCookie)
	if recRule.Code != http.StatusCreated {
		t.Fatalf("create recurring rule = %d (body=%s)", recRule.Code, recRule.Body.String())
	}

	// Unfiltered lifetime balance for Alex:
	// Jan adj (+300) + Feb exp (+2000) - Feb refund (200) + Mar exp (+4000) - Mar partial (1000) = +5100.
	unfiltered := mustGetLedger(t, h, g.ID, "?include_settled=true", alexCookie)
	const wantBalance = int64(5100)
	if unfiltered.YourBalanceMinor != wantBalance || unfiltered.OpenCycleNetMinor != wantBalance {
		t.Fatalf("unfiltered balance=%d open_cycle_net=%d, want %d", unfiltered.YourBalanceMinor, unfiltered.OpenCycleNetMinor, wantBalance)
	}

	// 1. January window (settled items + Jan settlement + open adjustment anchored to Jan 10).
	jan := mustGetLedger(t, h, g.ID, "?date_from=2026-01-01&date_to=2026-01-31&include_settled=true&as_of=2026-03-31", alexCookie)
	if jan.YourBalanceMinor != wantBalance || jan.OpenCycleNetMinor != wantBalance {
		t.Fatalf("jan invariant broken: balance=%d open_cycle_net=%d, want %d", jan.YourBalanceMinor, jan.OpenCycleNetMinor, wantBalance)
	}
	if len(jan.SettledItems) != 1 || jan.SettledItems[0].Description != "Jan Electric" {
		t.Fatalf("jan settled_items = %+v, want [Jan Electric]", jan.SettledItems)
	}
	if len(jan.SettledRefunds) != 1 || jan.SettledRefunds[0].Description != "Jan Credit" {
		t.Fatalf("jan settled_refunds = %+v, want [Jan Credit]", jan.SettledRefunds)
	}
	if len(jan.SettledSettlements) != 1 || jan.SettledSettlements[0].SettledDate != "2026-01-20" {
		t.Fatalf("jan settled_settlements = %+v, want [2026-01-20]", jan.SettledSettlements)
	}
	if len(jan.OpenAdjustments) != 1 || jan.OpenAdjustments[0].ExpenseDate != "2026-01-10" {
		t.Fatalf("jan open_adjustments = %+v, want [2026-01-10]", jan.OpenAdjustments)
	}
	if len(jan.OpenExpenses) != 0 || len(jan.OpenRefunds) != 0 || len(jan.OpenSettlements) != 0 || len(jan.DueRecurring) != 0 {
		t.Fatalf("jan unexpected open entries: exp=%d ref=%d st=%d rec=%d", len(jan.OpenExpenses), len(jan.OpenRefunds), len(jan.OpenSettlements), len(jan.DueRecurring))
	}

	// 2. February window (open expense + open refund + due recurring).
	feb := mustGetLedger(t, h, g.ID, "?date_from=2026-02-01&date_to=2026-02-28&view=chronological&as_of=2026-03-31", alexCookie)
	if feb.YourBalanceMinor != wantBalance || feb.OpenCycleNetMinor != wantBalance {
		t.Fatalf("feb invariant broken: balance=%d open_cycle_net=%d, want %d", feb.YourBalanceMinor, feb.OpenCycleNetMinor, wantBalance)
	}
	if len(feb.OpenExpenses) != 1 || feb.OpenExpenses[0].Description != "Feb Dinner" {
		t.Fatalf("feb open_expenses = %+v, want [Feb Dinner]", feb.OpenExpenses)
	}
	if len(feb.OpenRefunds) != 1 || feb.OpenRefunds[0].Description != "Feb Promo" {
		t.Fatalf("feb open_refunds = %+v, want [Feb Promo]", feb.OpenRefunds)
	}
	if len(feb.DueRecurring) != 1 || feb.DueRecurring[0].Description != "Feb Internet" {
		t.Fatalf("feb due_recurring = %+v, want [Feb Internet]", feb.DueRecurring)
	}
	if feb.ChronologicalTotalCount != 2 {
		t.Fatalf("feb chronological_total_count = %d, want 2", feb.ChronologicalTotalCount)
	}

	// 3. Single-day range + from-only + to-only + combined tag/q/category.
	single := mustGetLedger(t, h, g.ID, "?date_from=2026-03-08&date_to=2026-03-08&view=chronological", alexCookie)
	if len(single.OpenExpenses) != 1 || single.OpenExpenses[0].Description != "Mar Groceries" || len(single.OpenSettlements) != 0 {
		t.Fatalf("single day mismatch: exp=%+v st=%+v", single.OpenExpenses, single.OpenSettlements)
	}
	fromOnly := mustGetLedger(t, h, g.ID, "?date_from=2026-03-01&view=chronological&limit=1", alexCookie)
	if fromOnly.ChronologicalTotalCount != 2 || !fromOnly.ChronologicalHasMore || fromOnly.ChronologicalNextCursor == "" {
		t.Fatalf("fromOnly page 1 mismatch: total=%d hasMore=%v cursor=%q", fromOnly.ChronologicalTotalCount, fromOnly.ChronologicalHasMore, fromOnly.ChronologicalNextCursor)
	}
	fromPage2 := mustGetLedger(t, h, g.ID, "?date_from=2026-03-01&view=chronological&limit=1&cursor="+fromOnly.ChronologicalNextCursor, alexCookie)
	if fromPage2.ChronologicalHasMore || len(fromPage2.OpenExpenses) != 1 || fromPage2.OpenExpenses[0].Description != "Mar Groceries" {
		t.Fatalf("fromOnly page 2 mismatch: hasMore=%v exp=%+v", fromPage2.ChronologicalHasMore, fromPage2.OpenExpenses)
	}
	toOnly := mustGetLedger(t, h, g.ID, "?date_to=2026-01-12&include_settled=true", alexCookie)
	if len(toOnly.SettledItems) != 1 || len(toOnly.SettledRefunds) != 0 || len(toOnly.SettledSettlements) != 0 {
		t.Fatalf("toOnly mismatch: items=%d ref=%d st=%d", len(toOnly.SettledItems), len(toOnly.SettledRefunds), len(toOnly.SettledSettlements))
	}
	combined := mustGetLedger(t, h, g.ID, "?date_from=2026-01-01&date_to=2026-12-31&category=Dining&tag=date-night&q=dinner", alexCookie)
	if len(combined.OpenExpenses) != 1 || combined.OpenExpenses[0].Description != "Feb Dinner" {
		t.Fatalf("combined filter mismatch: %+v", combined.OpenExpenses)
	}
}
