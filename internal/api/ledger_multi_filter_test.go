package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func TestLedgerMultiSelectCategoryTagAndUntaggedFilters(t *testing.T) {
	ts, sessions, _, alex, sam, _, _, _ := setupRefundAPITest(t)

	resp, body := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups", map[string]any{
		"name":           "Multi Filter Ledger",
		"member_ids":     []string{sam.ID},
		"simplify_debts": false,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create group status=%d body=%s", resp.StatusCode, string(body))
	}
	var grp GroupDetailDTO
	if err := json.Unmarshal(body, &grp); err != nil {
		t.Fatalf("decode group: %v", err)
	}
	gid := grp.ID

	mustExp := func(payload map[string]any) {
		t.Helper()
		r, b := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gid+"/expenses", payload)
		if r.StatusCode != http.StatusCreated {
			t.Fatalf("create expense status=%d body=%s", r.StatusCode, string(b))
		}
	}

	// Settled expense (closed by checkpoint below).
	mustExp(map[string]any{
		"payee": "Settled Cafe", "amount_minor": 2000, "expense_date": "2026-10-05",
		"paid_by_user_id": alex.ID, "split_mode": "equal", "participants": []string{alex.ID, sam.ID},
		"category": "Dining", "tags": []string{"coffee"},
	})
	sr, sb := doRefundReq(t, ts, sessions, sam.ID, http.MethodPost, "/api/groups/"+gid+"/settlements", map[string]any{
		"from_user_id": sam.ID, "to_user_id": alex.ID, "amount_minor": 1000, "method": "venmo", "settled_date": "2026-10-10",
	})
	if sr.StatusCode != http.StatusCreated {
		t.Fatalf("settle status=%d body=%s", sr.StatusCode, string(sb))
	}

	// Open expenses spanning multiple categories, mixed line-item overrides, tags, and untagged.
	mustExp(map[string]any{
		"payee": "Corner Market", "amount_minor": 4000, "expense_date": "2026-12-01",
		"paid_by_user_id": alex.ID, "split_mode": "equal", "participants": []string{alex.ID, sam.ID},
		"category": "Groceries", "tags": []string{"food"},
	})
	mustExp(map[string]any{
		"payee": "Bistro Nine", "amount_minor": 5000, "expense_date": "2026-12-02",
		"paid_by_user_id": alex.ID, "split_mode": "equal", "participants": []string{alex.ID, sam.ID},
		"category": "Dining", "tags": []string{"date-night"},
	})
	mustExp(map[string]any{
		"payee": "Mixed Warehouse", "amount_minor": 6000, "expense_date": "2026-12-03",
		"paid_by_user_id": alex.ID, "split_mode": "itemized", "participants": []string{alex.ID, sam.ID},
		"category": "Household",
		"items": []map[string]any{
			{"name": "Soap", "quantity": 1, "amount_minor": 4000, "allocation_mode": "assigned", "assigned_user_ids": []string{alex.ID, sam.ID}},
			{"name": "Apples", "quantity": 1, "amount_minor": 2000, "category": "Groceries", "allocation_mode": "assigned", "assigned_user_ids": []string{alex.ID, sam.ID}},
		},
	})
	mustExp(map[string]any{
		"payee": "Metro Rail", "amount_minor": 1000, "expense_date": "2026-12-04",
		"paid_by_user_id": alex.ID, "split_mode": "equal", "participants": []string{alex.ID, sam.ID},
		"category": "Transport", "tags": []string{"travel"},
	})

	// Due recurring rule matching Groceries + food.
	rr, rb := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gid+"/recurring", map[string]any{
		"payee": "Farm Box", "description": "Weekly produce", "amount_minor": 3000,
		"paid_by_user_id": alex.ID, "split_mode": "equal", "participants": []string{alex.ID, sam.ID},
		"category": "Groceries", "tags": []string{"food"},
		"frequency": "monthly", "day_of_month": 1, "next_run_date": "2026-12-01",
	})
	if rr.StatusCode != http.StatusCreated {
		t.Fatalf("create recurring status=%d body=%s", rr.StatusCode, string(rb))
	}

	getLedger := func(qs string) LedgerResponse {
		t.Helper()
		r, b := doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gid+"/ledger"+qs, nil)
		if r.StatusCode != http.StatusOK {
			t.Fatalf("GET ledger%s status=%d body=%s", qs, r.StatusCode, string(b))
		}
		var out LedgerResponse
		if err := json.Unmarshal(b, &out); err != nil {
			t.Fatalf("decode ledger: %v", err)
		}
		return out
	}
	payeeSet := func(exps []OpenExpenseSummaryDTO) map[string]bool {
		m := make(map[string]bool, len(exps))
		for _, e := range exps {
			m[e.Payee] = true
		}
		return m
	}

	base := getLedger("?as_of=2026-12-10")
	wantBalance := base.YourBalanceMinor
	wantCycleNet := base.OpenCycleNetMinor
	if wantBalance != 8000 || wantCycleNet != 8000 {
		t.Fatalf("unexpected base balance=%d cycleNet=%d", wantBalance, wantCycleNet)
	}

	// Open refund linked to Mixed Warehouse (Household/Groceries, untagged).
	// Multi-category OR union matches Groceries, Dining, and mixed-item Household->Groceries.
	multiCat := getLedger("?category=groceries&category=DINING&as_of=2026-12-10&include_settled=true")
	gotCats := payeeSet(multiCat.OpenExpenses)
	if !gotCats["Corner Market"] || !gotCats["Bistro Nine"] || !gotCats["Mixed Warehouse"] || gotCats["Metro Rail"] {
		t.Fatalf("unexpected multi-category open expenses: %+v", gotCats)
	}
	if len(multiCat.SettledSettlements) != 0 {
		t.Fatalf("expected closed settlements hidden when category filter active, got %d", len(multiCat.SettledSettlements))
	}
	if len(multiCat.SettledItems) != 1 || multiCat.SettledItems[0].Payee != "Settled Cafe" {
		t.Fatalf("expected Settled Cafe under multi-category filter, got %+v", multiCat.SettledItems)
	}
	if len(multiCat.DueRecurring) != 1 || multiCat.DueRecurring[0].Payee != "Farm Box" {
		t.Fatalf("expected Farm Box recurring rule under Groceries filter, got %+v", multiCat.DueRecurring)
	}
	if multiCat.YourBalanceMinor != wantBalance || multiCat.OpenCycleNetMinor != wantCycleNet {
		t.Fatalf("filters must not alter balances: got bal=%d net=%d", multiCat.YourBalanceMinor, multiCat.OpenCycleNetMinor)
	}

	// Standalone single-tag backward compat (with # prefix normalization) hides closed settlements and keeps balances invariant.
	singleTag := getLedger("?tag=%23COFFEE&include_settled=true&as_of=2026-12-10")
	if len(singleTag.SettledSettlements) != 0 || len(singleTag.SettledItems) != 1 || singleTag.SettledItems[0].Payee != "Settled Cafe" {
		t.Fatalf("unexpected single-tag settled result: items=%+v sts=%d", singleTag.SettledItems, len(singleTag.SettledSettlements))
	}
	if singleTag.YourBalanceMinor != wantBalance || singleTag.OpenCycleNetMinor != wantCycleNet {
		t.Fatalf("single-tag filter altered balances: got bal=%d net=%d", singleTag.YourBalanceMinor, singleTag.OpenCycleNetMinor)
	}

	// Multi-tag OR union (including duplicates and # prefix).
	multiTag := getLedger("?tag=food&tag=%23Travel&tag=FOOD&as_of=2026-12-10")
	gotTags := payeeSet(multiTag.OpenExpenses)
	if !gotTags["Corner Market"] || !gotTags["Metro Rail"] || gotTags["Bistro Nine"] || gotTags["Mixed Warehouse"] {
		t.Fatalf("unexpected multi-tag open expenses: %+v", gotTags)
	}
	if multiTag.YourBalanceMinor != wantBalance || multiTag.OpenCycleNetMinor != wantCycleNet {
		t.Fatalf("multi-tag filter altered balances: got bal=%d net=%d", multiTag.YourBalanceMinor, multiTag.OpenCycleNetMinor)
	}
	if len(multiTag.DueRecurring) != 1 || multiTag.DueRecurring[0].Payee != "Farm Box" {
		t.Fatalf("expected Farm Box recurring rule under food tag filter, got %+v", multiTag.DueRecurring)
	}

	// Untagged only hides closed settlements, excludes tagged recurring rules, and keeps untagged expenses only.
	untaggedOnly := getLedger("?untagged=true&include_settled=true&as_of=2026-12-10")
	gotUntagged := payeeSet(untaggedOnly.OpenExpenses)
	if !gotUntagged["Mixed Warehouse"] || len(gotUntagged) != 1 {
		t.Fatalf("unexpected untagged open expenses: %+v", gotUntagged)
	}
	if len(untaggedOnly.SettledSettlements) != 0 || len(untaggedOnly.DueRecurring) != 0 {
		t.Fatalf("expected closed settlements and tagged recurring rules hidden when untagged=true, got sts=%d rec=%d", len(untaggedOnly.SettledSettlements), len(untaggedOnly.DueRecurring))
	}
	if untaggedOnly.YourBalanceMinor != wantBalance || untaggedOnly.OpenCycleNetMinor != wantCycleNet {
		t.Fatalf("untagged filter altered balances: got bal=%d net=%d", untaggedOnly.YourBalanceMinor, untaggedOnly.OpenCycleNetMinor)
	}

	// Tag OR untagged combinable union + AND with category.
	combined := getLedger("?category=Groceries&category=Dining&tag=food&untagged=true&view=chronological&as_of=2026-12-10")
	gotComb := payeeSet(combined.OpenExpenses)
	if !gotComb["Corner Market"] || !gotComb["Mixed Warehouse"] || gotComb["Bistro Nine"] || gotComb["Metro Rail"] {
		t.Fatalf("unexpected combined category+tag+untagged expenses: %+v", gotComb)
	}
	if len(combined.SettledSettlements) != 0 || len(combined.SettledItems) != 0 {
		t.Fatalf("expected no settled items/settlements matching combined filter, got items=%d sts=%d", len(combined.SettledItems), len(combined.SettledSettlements))
	}
	if combined.YourBalanceMinor != wantBalance || combined.OpenCycleNetMinor != wantCycleNet {
		t.Fatalf("combined filter altered balances: got bal=%d net=%d", combined.YourBalanceMinor, combined.OpenCycleNetMinor)
	}

	// Validation: >50 categories/tags, >40-rune category, or >64-rune tag returns HTTP 422.
	tooManyCats := make([]string, 51)
	tooManyTags := make([]string, 51)
	for i := range tooManyCats {
		tooManyCats[i] = fmt.Sprintf("category=Cat%d", i)
		tooManyTags[i] = fmt.Sprintf("tag=t%d", i)
	}
	for _, badQS := range []string{
		strings.Join(tooManyCats, "&"),
		strings.Join(tooManyTags, "&"),
		"category=" + url.QueryEscape(strings.Repeat("a", 41)),
		"tag=" + url.QueryEscape(strings.Repeat("t", 65)),
	} {
		r, b := doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gid+"/ledger?"+badQS, nil)
		if r.StatusCode != http.StatusUnprocessableEntity {
			t.Fatalf("GET ledger?%s expected 422, got %d body=%s", badQS, r.StatusCode, string(b))
		}
	}
}
