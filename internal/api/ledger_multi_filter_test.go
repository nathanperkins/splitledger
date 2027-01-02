package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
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

func TestLedgerAvailableTagsAndFarBackSettledTagPagination(t *testing.T) {
	ts, sessions, _, alex, sam, eve, _, _ := setupRefundAPITest(t)

	resp, body := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups", map[string]any{
		"name":           "Japan History Ledger",
		"member_ids":     []string{sam.ID, eve.ID},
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

	mustCreate := func(userID string, payload map[string]any) string {
		t.Helper()
		r, b := doRefundReq(t, ts, sessions, userID, http.MethodPost, "/api/groups/"+gid+"/expenses", payload)
		if r.StatusCode != http.StatusCreated {
			t.Fatalf("create expense status=%d body=%s", r.StatusCode, string(b))
		}
		var exp ExpenseDetailDTO
		if err := json.Unmarshal(b, &exp); err != nil {
			t.Fatalf("decode expense: %v", err)
		}
		return exp.ID
	}
	mustSettle := func(fromID, toID string, amt int64, date string) {
		t.Helper()
		r, b := doRefundReq(t, ts, sessions, fromID, http.MethodPost, "/api/groups/"+gid+"/settlements", map[string]any{
			"from_user_id": fromID, "to_user_id": toID, "amount_minor": amt,
			"method": "venmo", "settled_date": date,
		})
		if r.StatusCode != http.StatusCreated {
			t.Fatalf("create settlement status=%d body=%s", r.StatusCode, string(b))
		}
	}

	// Non-caller settled expense between Sam and Eve (#other-settled).
	mustCreate(eve.ID, map[string]any{
		"payee": "Eve & Sam Coffee", "amount_minor": 2000, "expense_date": "2026-01-05",
		"paid_by_user_id": eve.ID, "split_mode": "equal", "participants": []string{sam.ID, eve.ID},
		"category": "Dining", "tags": []string{"other-settled"},
	})
	mustSettle(sam.ID, eve.ID, 1000, "2026-01-06")

	// Cycles C1..C6 (6 cycles > default settled_cycles_limit=5) with 2 #japan-2026 expenses each.
	for c := 1; c <= 6; c++ {
		month := c + 1
		for e := 1; e <= 2; e++ {
			mustCreate(alex.ID, map[string]any{
				"payee":           fmt.Sprintf("Japan Shop C%d-%d", c, e),
				"amount_minor":    2000,
				"expense_date":    fmt.Sprintf("2026-%02d-%02d", month, e),
				"paid_by_user_id": alex.ID,
				"split_mode":      "equal",
				"participants":    []string{alex.ID, sam.ID},
				"category":        "Travel",
				"tags":            []string{"#Japan-2026"},
			})
		}
		mustSettle(sam.ID, alex.ID, 2000, fmt.Sprintf("2026-%02d-10", month))
	}

	// Cycle C7: untagged settled expense only.
	mustCreate(alex.ID, map[string]any{
		"payee": "Untagged C7", "amount_minor": 2000, "expense_date": "2026-09-01",
		"paid_by_user_id": alex.ID, "split_mode": "equal", "participants": []string{alex.ID, sam.ID},
		"category": "Household", "tags": []string{},
	})
	mustSettle(sam.ID, alex.ID, 1000, "2026-09-05")

	// Cycle C8: recent #groceries settled expense.
	mustCreate(alex.ID, map[string]any{
		"payee": "Groceries C8", "amount_minor": 2000, "expense_date": "2026-10-01",
		"paid_by_user_id": alex.ID, "split_mode": "equal", "participants": []string{alex.ID, sam.ID},
		"category": "Groceries", "tags": []string{"groceries"},
	})
	mustSettle(sam.ID, alex.ID, 1000, "2026-10-05")

	// Open expense tagged #groceries.
	mustCreate(alex.ID, map[string]any{
		"payee": "Open Market", "amount_minor": 4000, "expense_date": "2026-12-05",
		"paid_by_user_id": alex.ID, "split_mode": "equal", "participants": []string{alex.ID, sam.ID},
		"category": "Groceries", "tags": []string{"groceries"},
	})

	// Soft-deleted never-settled expense tagged #ghost-deleted must NOT appear.
	ghostID := mustCreate(alex.ID, map[string]any{
		"payee": "Ghost Expense", "amount_minor": 1000, "expense_date": "2026-12-06",
		"paid_by_user_id": alex.ID, "split_mode": "equal", "participants": []string{alex.ID, sam.ID},
		"category": "Other", "tags": []string{"ghost-deleted"},
	})
	dr, db := doRefundReq(t, ts, sessions, alex.ID, http.MethodDelete, "/api/groups/"+gid+"/expenses/"+ghostID, nil)
	if dr.StatusCode != http.StatusOK && dr.StatusCode != http.StatusNoContent {
		t.Fatalf("delete ghost status=%d body=%s", dr.StatusCode, string(db))
	}

	// Due recurring rule tagged #due-bill.
	rr, rb := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gid+"/recurring", map[string]any{
		"payee": "Recurring Bill", "description": "Monthly", "amount_minor": 1500,
		"paid_by_user_id": alex.ID, "split_mode": "equal", "participants": []string{alex.ID, sam.ID},
		"category": "Utilities", "tags": []string{"due-bill"},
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

	wantTags := []string{"due-bill", "groceries", "japan-2026", "other-settled"}

	// 1. Default collapsed ledger still exposes all active tags and has_untagged.
	collapsed := getLedger("?as_of=2026-12-10")
	if !slices.Equal(collapsed.AvailableTags, wantTags) {
		t.Fatalf("collapsed available_tags = %v, want %v", collapsed.AvailableTags, wantTags)
	}
	if !collapsed.HasUntagged {
		t.Fatalf("expected collapsed has_untagged=true from settled C7")
	}
	wantBal, wantNet, wantSettledCount := collapsed.YourBalanceMinor, collapsed.OpenCycleNetMinor, collapsed.SettledCount
	// countFilteredSettledNonCallerSts omits the 1 Sam->Eve settlement whenever a tag filter is active.
	wantFilteredSettledCount := wantSettledCount - 1

	// 2. Filtering by #japan-2026 skips empty C8..C7, returns C6..C2 on page 1, then C1 on page 2.
	p1 := getLedger("?tag=japan-2026&include_settled=true&as_of=2026-12-10")
	if !slices.Equal(p1.AvailableTags, wantTags) || !p1.HasUntagged {
		t.Fatalf("filtered p1 altered catalog: tags=%v has_untagged=%v", p1.AvailableTags, p1.HasUntagged)
	}
	if p1.YourBalanceMinor != wantBal || p1.OpenCycleNetMinor != wantNet || p1.SettledCount != wantFilteredSettledCount {
		t.Fatalf("p1 altered invariants: bal=%d (want %d) net=%d (want %d) settled=%d (want %d)", p1.YourBalanceMinor, wantBal, p1.OpenCycleNetMinor, wantNet, p1.SettledCount, wantFilteredSettledCount)
	}
	if len(p1.OpenExpenses) != 0 || len(p1.SettledSettlements) != 0 {
		t.Fatalf("unexpected open/settlements under japan-2026 filter: open=%d st=%d", len(p1.OpenExpenses), len(p1.SettledSettlements))
	}
	if len(p1.SettledCycles) != 5 || len(p1.SettledItems) != 10 || !p1.SettledHasMore || p1.SettledNextCursor == "" {
		t.Fatalf("unexpected p1 pagination: cycles=%d items=%d has_more=%v cursor=%q", len(p1.SettledCycles), len(p1.SettledItems), p1.SettledHasMore, p1.SettledNextCursor)
	}
	p1Seqs := make([]int, len(p1.SettledCycles))
	for i, c := range p1.SettledCycles {
		p1Seqs[i] = c.CheckpointSeq
	}
	if !slices.Equal(p1Seqs, []int{6, 5, 4, 3, 2}) {
		t.Fatalf("p1 cycle seqs = %v, want [6 5 4 3 2]", p1Seqs)
	}

	p2 := getLedger("?tag=japan-2026&include_settled=true&as_of=2026-12-10&settled_cursor=" + url.QueryEscape(p1.SettledNextCursor))
	if p2.YourBalanceMinor != wantBal || p2.OpenCycleNetMinor != wantNet || p2.SettledCount != wantFilteredSettledCount {
		t.Fatalf("p2 altered invariants: bal=%d (want %d) net=%d (want %d) settled=%d (want %d)", p2.YourBalanceMinor, wantBal, p2.OpenCycleNetMinor, wantNet, p2.SettledCount, wantFilteredSettledCount)
	}
	if len(p2.SettledCycles) != 1 || p2.SettledCycles[0].CheckpointSeq != 1 || len(p2.SettledItems) != 2 || p2.SettledHasMore {
		t.Fatalf("unexpected p2 pagination: cycles=%+v items=%d has_more=%v", p2.SettledCycles, len(p2.SettledItems), p2.SettledHasMore)
	}
	seenSnaps := make(map[string]bool, 12)
	for _, it := range append(slices.Clone(p1.SettledItems), p2.SettledItems...) {
		if seenSnaps[it.SnapshotID] {
			t.Fatalf("duplicate snapshot_id %s across grouped pages", it.SnapshotID)
		}
		seenSnaps[it.SnapshotID] = true
	}
	if len(seenSnaps) != 12 {
		t.Fatalf("expected 12 unique #japan-2026 snapshots, got %d", len(seenSnaps))
	}

	// 3. Chronological pagination returns all 12 #japan-2026 items in 3 pages of 4 with zero duplicates.
	chronoSeen := make(map[string]bool, 12)
	cursor := ""
	pages := 0
	for {
		pages++
		qs := "?tag=japan-2026&view=chronological&limit=4&as_of=2026-12-10"
		if cursor != "" {
			qs += "&cursor=" + url.QueryEscape(cursor)
		}
		page := getLedger(qs)
		if !slices.Equal(page.AvailableTags, wantTags) || !page.HasUntagged {
			t.Fatalf("chrono page %d altered catalog: tags=%v has_untagged=%v", pages, page.AvailableTags, page.HasUntagged)
		}
		if page.YourBalanceMinor != wantBal || page.OpenCycleNetMinor != wantNet || page.SettledCount != wantFilteredSettledCount {
			t.Fatalf("chrono page %d altered invariants: bal=%d (want %d) net=%d (want %d) settled=%d (want %d)", pages, page.YourBalanceMinor, wantBal, page.OpenCycleNetMinor, wantNet, page.SettledCount, wantFilteredSettledCount)
		}
		if page.ChronologicalTotalCount != 12 {
			t.Fatalf("chrono page %d total=%d, want 12", pages, page.ChronologicalTotalCount)
		}
		for _, it := range page.SettledItems {
			if chronoSeen[it.SnapshotID] {
				t.Fatalf("duplicate snapshot_id %s on chrono page %d", it.SnapshotID, pages)
			}
			chronoSeen[it.SnapshotID] = true
		}
		if !page.ChronologicalHasMore {
			break
		}
		if page.ChronologicalNextCursor == "" || pages > 5 {
			t.Fatalf("bad chrono pagination on page %d: has_more=%v cursor=%q", pages, page.ChronologicalHasMore, page.ChronologicalNextCursor)
		}
		cursor = page.ChronologicalNextCursor
	}
	if pages != 3 || len(chronoSeen) != 12 {
		t.Fatalf("expected 3 chrono pages and 12 items, got pages=%d items=%d", pages, len(chronoSeen))
	}

	// 4. Zero-tag group returns non-null [] for available_tags and has_untagged=true.
	zr, zb := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups", map[string]any{
		"name": "Zero Tags", "member_ids": []string{sam.ID},
	})
	if zr.StatusCode != http.StatusCreated {
		t.Fatalf("create zero-tag group status=%d body=%s", zr.StatusCode, string(zb))
	}
	var zgrp GroupDetailDTO
	if err := json.Unmarshal(zb, &zgrp); err != nil {
		t.Fatalf("decode zero-tag group: %v", err)
	}
	er, eb := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+zgrp.ID+"/expenses", map[string]any{
		"payee": "Plain", "amount_minor": 1000, "expense_date": "2026-12-01",
		"paid_by_user_id": alex.ID, "split_mode": "equal", "participants": []string{alex.ID, sam.ID},
	})
	if er.StatusCode != http.StatusCreated {
		t.Fatalf("create untagged expense status=%d body=%s", er.StatusCode, string(eb))
	}
	lr, lb := doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+zgrp.ID+"/ledger", nil)
	if lr.StatusCode != http.StatusOK {
		t.Fatalf("GET zero-tag ledger status=%d body=%s", lr.StatusCode, string(lb))
	}
	if !strings.Contains(string(lb), `"available_tags":[]`) {
		t.Fatalf("expected non-null available_tags:[], got %s", string(lb))
	}
	var zLedger LedgerResponse
	if err := json.Unmarshal(lb, &zLedger); err != nil {
		t.Fatalf("decode zero-tag ledger: %v", err)
	}
	if !zLedger.HasUntagged {
		t.Fatalf("expected has_untagged=true for zero-tag group with untagged expense")
	}
}
