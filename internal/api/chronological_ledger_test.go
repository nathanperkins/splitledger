package api_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/nathanperkins/splitledger/internal/api"
	"github.com/nathanperkins/splitledger/internal/auth"
	"github.com/nathanperkins/splitledger/internal/db"
)

type testChronoEntry struct {
	kind      string
	kindRank  int
	date      string
	createdAt string
	id        string
	label     string
}

func flattenChronologicalLedger(l api.LedgerResponse) []testChronoEntry {
	var out []testChronoEntry
	adjDate := func(a api.AdjustmentDTO) string {
		if a.ExpenseDate != "" {
			return a.ExpenseDate
		}
		if a.SettledDate != "" {
			return a.SettledDate
		}
		if len(a.CreatedAt) >= 10 {
			return a.CreatedAt[:10]
		}
		return ""
	}
	for _, a := range l.OpenAdjustments {
		out = append(out, testChronoEntry{kind: "open_adjustment", kindRank: 0, date: adjDate(a), createdAt: a.CreatedAt, id: a.ID, label: "open_adj:" + a.Description})
	}
	for _, a := range l.SettledAdjustments {
		out = append(out, testChronoEntry{kind: "settled_adjustment", kindRank: 1, date: adjDate(a), createdAt: a.CreatedAt, id: a.ID, label: "settled_adj:" + a.Description})
	}
	for _, e := range l.OpenExpenses {
		out = append(out, testChronoEntry{kind: "open_expense", kindRank: 2, date: e.ExpenseDate, createdAt: e.CreatedAt, id: e.ID, label: "open_exp:" + e.Description})
	}
	for _, s := range l.SettledItems {
		out = append(out, testChronoEntry{kind: "settled_expense", kindRank: 3, date: s.ExpenseDate, createdAt: s.CreatedAt, id: s.SnapshotID, label: "settled_exp:" + s.Description})
	}
	for _, r := range l.OpenRefunds {
		out = append(out, testChronoEntry{kind: "open_refund", kindRank: 4, date: r.RefundDate, createdAt: r.CreatedAt, id: r.ID, label: "open_ref:" + r.Description})
	}
	for _, r := range l.SettledRefunds {
		out = append(out, testChronoEntry{kind: "settled_refund", kindRank: 5, date: r.RefundDate, createdAt: r.CreatedAt, id: r.SnapshotID, label: "settled_ref:" + r.Description})
	}
	for _, st := range l.OpenSettlements {
		out = append(out, testChronoEntry{kind: "open_settlement", kindRank: 6, date: st.SettledDate, createdAt: st.CreatedAt, id: st.ID, label: "open_st:" + st.Note})
	}
	for _, st := range l.SettledSettlements {
		out = append(out, testChronoEntry{kind: "settled_settlement", kindRank: 7, date: st.SettledDate, createdAt: st.CreatedAt, id: st.ID + ":" + st.CheckpointID, label: "settled_st:" + st.Note})
	}
	slices.SortFunc(out, func(a, b testChronoEntry) int {
		if a.date != b.date {
			return strings.Compare(b.date, a.date)
		}
		if a.createdAt != b.createdAt {
			return strings.Compare(b.createdAt, a.createdAt)
		}
		if a.kindRank != b.kindRank {
			return a.kindRank - b.kindRank
		}
		return strings.Compare(b.id, a.id)
	})
	return out
}

func TestChronologicalLedgerOrderingAdjustmentsAndLiveDateEdit(t *testing.T) {
	h := newTestHarness(t, "development", true, auth.OAuthConfig{})
	alexCookie := h.sessionCookie(t, h.alex.ID)
	g := mustCreateGroup(t, h, "Chrono Order", []string{"sam@example.com"}, true, h.alex.ID)

	// Cycle 1: two expenses + a refund + closing settlement.
	expOct := mustCreateExpense(t, h, g.ID, h.alex.ID, map[string]any{
		"description":     "Oct Groceries",
		"expense_date":    "2026-10-10",
		"amount_minor":    2000,
		"category":        "Groceries",
		"tags":            []string{"food"},
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
		"participants":    []string{h.alex.ID, h.sam.ID},
	})
	mustCreateExpense(t, h, g.ID, h.alex.ID, map[string]any{
		"description":     "Nov Dinner",
		"expense_date":    "2026-11-05",
		"amount_minor":    3000,
		"category":        "Dining",
		"tags":            []string{"date-night"},
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
		"participants":    []string{h.alex.ID, h.sam.ID},
	})
	// Settled refund dated 2026-10-20 (between Oct Groceries and Nov Dinner).
	rec := h.doJSON(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses/%s/refunds", g.ID, expOct.ID), map[string]any{
		"description":         "Oct Partial Refund",
		"refund_date":         "2026-10-20",
		"amount_minor":        400,
		"received_by_user_id": h.alex.ID,
		"mode":                "proportional",
		"status":              "confirmed",
	}, alexCookie)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create settled refund = %d: %s", rec.Code, rec.Body.String())
	}

	// Close Cycle 1: Alex net = +1000 + 1500 - 200 = +2300.
	rec = h.doJSON(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/settlements", g.ID), map[string]any{
		"from_user_id": h.sam.ID,
		"to_user_id":   h.alex.ID,
		"amount_minor": 2300,
		"method":       "venmo",
		"note":         "Cycle 1 close",
		"settled_date": "2026-11-10",
	}, alexCookie)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create closing settlement = %d: %s", rec.Code, rec.Body.String())
	}

	// Edit settled Oct Groceries amount -> creates an OPEN adjustment on 2026-12-20,
	// which MUST be placed at parent's live transaction date (2026-10-10), NOT December.
	rec = h.doJSON(t, http.MethodPatch, fmt.Sprintf("/api/groups/%s/expenses/%s", g.ID, expOct.ID), map[string]any{
		"amount_minor": 2600,
	}, alexCookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("edit settled expense amount = %d: %s", rec.Code, rec.Body.String())
	}

	// Open items: a newer expense, a backdated expense created LATER, an open refund, and a partial open settlement.
	expDec := mustCreateExpense(t, h, g.ID, h.alex.ID, map[string]any{
		"description":     "Dec Coffee",
		"expense_date":    "2026-12-05",
		"amount_minor":    1200,
		"category":        "Dining",
		"tags":            []string{"coffee"},
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
		"participants":    []string{h.alex.ID, h.sam.ID},
	})
	mustCreateExpense(t, h, g.ID, h.alex.ID, map[string]any{
		"description":     "Backdated Sep Toll",
		"expense_date":    "2026-09-15",
		"amount_minor":    800,
		"category":        "Transport",
		"tags":            []string{"roadtrip"},
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
		"participants":    []string{h.alex.ID, h.sam.ID},
	})
	rec = h.doJSON(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses/%s/refunds", g.ID, expDec.ID), map[string]any{
		"description":         "Dec Coffee Refund",
		"refund_date":         "2026-12-06",
		"amount_minor":        200,
		"received_by_user_id": h.alex.ID,
		"mode":                "proportional",
		"status":              "confirmed",
	}, alexCookie)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create open refund = %d: %s", rec.Code, rec.Body.String())
	}
	rec = h.doJSON(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/settlements", g.ID), map[string]any{
		"from_user_id": h.sam.ID,
		"to_user_id":   h.alex.ID,
		"amount_minor": 100,
		"method":       "cash",
		"note":         "Partial payment",
		"settled_date": "2026-11-25",
	}, alexCookie)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create open settlement = %d: %s", rec.Code, rec.Body.String())
	}

	// Fetch chronological ledger (without passing include_settled=true — chronological includes settled automatically).
	rec = h.doJSON(t, http.MethodGet, fmt.Sprintf("/api/groups/%s/ledger?view=chronological", g.ID), nil, alexCookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET chronological ledger = %d: %s", rec.Code, rec.Body.String())
	}
	var chrono api.LedgerResponse
	if err := json.NewDecoder(rec.Body).Decode(&chrono); err != nil {
		t.Fatalf("decode chronological ledger: %v", err)
	}
	if chrono.View != "chronological" {
		t.Fatalf("view = %q, want chronological", chrono.View)
	}
	if chrono.OpenCycleNetMinor != chrono.YourBalanceMinor {
		t.Fatalf("open_cycle_net_minor=%d != your_balance_minor=%d", chrono.OpenCycleNetMinor, chrono.YourBalanceMinor)
	}

	entries := flattenChronologicalLedger(chrono)
	wantOrder := []string{
		"open_ref:Dec Coffee Refund",     // 2026-12-06
		"open_exp:Dec Coffee",            // 2026-12-05
		"open_st:Partial payment",        // 2026-11-25
		"settled_st:Cycle 1 close",       // 2026-11-10
		"settled_exp:Nov Dinner",         // 2026-11-05
		"settled_ref:Oct Partial Refund", // 2026-10-20
		"open_adj:Oct Groceries",         // parent live date 2026-10-10 (newer created_at than settled item)
		"settled_exp:Oct Groceries",      // 2026-10-10
		"open_exp:Backdated Sep Toll",    // 2026-09-15 (created last, appears oldest!)
	}
	gotOrder := make([]string, len(entries))
	for i, e := range entries {
		gotOrder[i] = e.label
	}
	if !slices.Equal(gotOrder, wantOrder) {
		t.Fatalf("chronological order mismatch:\ngot:  %v\nwant: %v", gotOrder, wantOrder)
	}

	// Verify AdjustmentDTO carries parent's live expense_date.
	if len(chrono.OpenAdjustments) != 1 || chrono.OpenAdjustments[0].ExpenseDate != "2026-10-10" {
		t.Fatalf("expected open adjustment ExpenseDate=2026-10-10, got %+v", chrono.OpenAdjustments)
	}

	// Now edit the live expense_date of settled Oct Groceries -> 2026-12-01.
	// Both the settled item AND its open adjustment MUST move to 2026-12-01!
	rec = h.doJSON(t, http.MethodPatch, fmt.Sprintf("/api/groups/%s/expenses/%s", g.ID, expOct.ID), map[string]any{
		"expense_date": "2026-12-01",
	}, alexCookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("edit settled expense date = %d: %s", rec.Code, rec.Body.String())
	}

	rec = h.doJSON(t, http.MethodGet, fmt.Sprintf("/api/groups/%s/ledger?view=chronological", g.ID), nil, alexCookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET chronological ledger after live date edit = %d: %s", rec.Code, rec.Body.String())
	}
	var afterEdit api.LedgerResponse
	if err := json.NewDecoder(rec.Body).Decode(&afterEdit); err != nil {
		t.Fatalf("decode afterEdit: %v", err)
	}
	entriesAfter := flattenChronologicalLedger(afterEdit)
	wantAfter := []string{
		"open_ref:Dec Coffee Refund",     // 2026-12-06
		"open_exp:Dec Coffee",            // 2026-12-05
		"open_adj:Oct Groceries",         // moved to parent live date 2026-12-01!
		"settled_exp:Oct Groceries",      // moved to live date 2026-12-01!
		"open_st:Partial payment",        // 2026-11-25
		"settled_st:Cycle 1 close",       // 2026-11-10
		"settled_exp:Nov Dinner",         // 2026-11-05
		"settled_ref:Oct Partial Refund", // 2026-10-20
		"open_exp:Backdated Sep Toll",    // 2026-09-15
	}
	gotAfter := make([]string, len(entriesAfter))
	for i, e := range entriesAfter {
		gotAfter[i] = e.label
	}
	if !slices.Equal(gotAfter, wantAfter) {
		t.Fatalf("order after live date edit mismatch:\ngot:  %v\nwant: %v", gotAfter, wantAfter)
	}
	if afterEdit.OpenAdjustments[0].ExpenseDate != "2026-12-01" {
		t.Fatalf("expected moved adjustment ExpenseDate=2026-12-01, got %q", afterEdit.OpenAdjustments[0].ExpenseDate)
	}

	// Close Cycle 2 so the open adjustment becomes a SETTLED adjustment.
	// Open cycle net for Alex = afterEdit.YourBalanceMinor.
	rec = h.doJSON(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/settlements", g.ID), map[string]any{
		"from_user_id": h.sam.ID,
		"to_user_id":   h.alex.ID,
		"amount_minor": afterEdit.YourBalanceMinor,
		"method":       "bank",
		"note":         "Cycle 2 close",
		"settled_date": "2026-12-20",
	}, alexCookie)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create cycle 2 settlement = %d: %s", rec.Code, rec.Body.String())
	}

	rec = h.doJSON(t, http.MethodGet, fmt.Sprintf("/api/groups/%s/ledger?view=chronological", g.ID), nil, alexCookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET chronological after cycle 2 = %d: %s", rec.Code, rec.Body.String())
	}
	var afterCycle2 api.LedgerResponse
	if err := json.NewDecoder(rec.Body).Decode(&afterCycle2); err != nil {
		t.Fatalf("decode afterCycle2: %v", err)
	}
	if len(afterCycle2.OpenAdjustments) != 0 || len(afterCycle2.SettledAdjustments) != 1 {
		t.Fatalf("expected 0 open and 1 settled adjustment, got open=%d settled=%d", len(afterCycle2.OpenAdjustments), len(afterCycle2.SettledAdjustments))
	}
	if afterCycle2.SettledAdjustments[0].ExpenseDate != "2026-12-01" {
		t.Fatalf("expected settled adjustment ExpenseDate=2026-12-01, got %q", afterCycle2.SettledAdjustments[0].ExpenseDate)
	}
	c2Entries := flattenChronologicalLedger(afterCycle2)
	wantC2 := []string{
		"settled_st:Cycle 2 close",       // 2026-12-20
		"settled_ref:Dec Coffee Refund",  // 2026-12-06
		"settled_exp:Dec Coffee",         // 2026-12-05
		"settled_adj:Oct Groceries",      // parent live date 2026-12-01 (not settled date 2026-12-20!)
		"settled_exp:Oct Groceries",      // 2026-12-01
		"settled_st:Partial payment",     // 2026-11-25
		"settled_st:Cycle 1 close",       // 2026-11-10
		"settled_exp:Nov Dinner",         // 2026-11-05
		"settled_ref:Oct Partial Refund", // 2026-10-20
		"settled_exp:Backdated Sep Toll", // 2026-09-15
	}
	gotC2 := make([]string, len(c2Entries))
	for i, e := range c2Entries {
		gotC2[i] = e.label
	}
	if !slices.Equal(gotC2, wantC2) {
		t.Fatalf("order after settling adjustment mismatch:\ngot:  %v\nwant: %v", gotC2, wantC2)
	}

	// Edit parent live date again (to 2026-10-15): both settled item and settled adjustment move together!
	rec = h.doJSON(t, http.MethodPatch, fmt.Sprintf("/api/groups/%s/expenses/%s", g.ID, expOct.ID), map[string]any{
		"expense_date": "2026-10-15",
	}, alexCookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("edit settled expense date second time = %d: %s", rec.Code, rec.Body.String())
	}
	rec = h.doJSON(t, http.MethodGet, fmt.Sprintf("/api/groups/%s/ledger?view=chronological", g.ID), nil, alexCookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET chronological after second live date edit = %d: %s", rec.Code, rec.Body.String())
	}
	var afterMove2 api.LedgerResponse
	if err := json.NewDecoder(rec.Body).Decode(&afterMove2); err != nil {
		t.Fatalf("decode afterMove2: %v", err)
	}
	if afterMove2.SettledAdjustments[0].ExpenseDate != "2026-10-15" {
		t.Fatalf("expected moved settled adjustment ExpenseDate=2026-10-15, got %q", afterMove2.SettledAdjustments[0].ExpenseDate)
	}
	move2Entries := flattenChronologicalLedger(afterMove2)
	wantMove2 := []string{
		"settled_st:Cycle 2 close",       // 2026-12-20
		"settled_ref:Dec Coffee Refund",  // 2026-12-06
		"settled_exp:Dec Coffee",         // 2026-12-05
		"settled_st:Partial payment",     // 2026-11-25
		"settled_st:Cycle 1 close",       // 2026-11-10
		"settled_exp:Nov Dinner",         // 2026-11-05
		"settled_ref:Oct Partial Refund", // 2026-10-20
		"settled_adj:Oct Groceries",      // moved with parent to 2026-10-15!
		"settled_exp:Oct Groceries",      // moved to 2026-10-15!
		"settled_exp:Backdated Sep Toll", // 2026-09-15
	}
	gotMove2 := make([]string, len(move2Entries))
	for i, e := range move2Entries {
		gotMove2[i] = e.label
	}
	if !slices.Equal(gotMove2, wantMove2) {
		t.Fatalf("order after moving settled adjustment mismatch:\ngot:  %v\nwant: %v", gotMove2, wantMove2)
	}
}

func TestChronologicalLedgerPaginationAcrossCyclesAndSameDateTies(t *testing.T) {
	ctx := context.Background()
	h := newTestHarness(t, "development", true, auth.OAuthConfig{})
	alexCookie := h.sessionCookie(t, h.alex.ID)
	g := mustCreateGroup(t, h, "Chrono Pagination Ties", []string{"sam@example.com"}, true, h.alex.ID)

	const tieTS = "2026-11-15T12:00:00Z"
	const tieDate = "2026-11-15"

	// Create 2 cycles + open items, forcing exact same date & created_at ties across multiple entries!
	insertExp := func(id, desc, date, createdAt string, amount int64) {
		if _, err := h.db.ExecContext(ctx, `
			INSERT INTO expenses (id, group_id, payee, description, icon, category, tags_json, metadata_json, expense_date, amount_minor, currency, paid_by_user_id, split_mode, created_by, created_at, updated_at)
			VALUES (?, ?, '', ?, '', 'Other', '[]', '{}', ?, ?, 'USD', ?, 'equal', ?, ?, ?)
		`, id, g.ID, desc, date, amount, h.alex.ID, h.alex.ID, createdAt, createdAt); err != nil {
			t.Fatalf("insert expense %s: %v", id, err)
		}
		half := amount / 2
		if _, err := h.db.ExecContext(ctx, `
			INSERT INTO expense_splits (id, expense_id, user_id, owed_minor, share_value)
			VALUES (?, ?, ?, ?, 1), (?, ?, ?, ?, 1)
		`, db.NewID(), id, h.alex.ID, half, db.NewID(), id, h.sam.ID, amount-half); err != nil {
			t.Fatalf("insert splits %s: %v", id, err)
		}
	}

	// Cycle 1 expenses (including 3 tied on 2026-11-15 @ tieTS).
	insertExp("exp-tie-1", "Tie C1 A", tieDate, tieTS, 1000)
	insertExp("exp-tie-2", "Tie C1 B", tieDate, tieTS, 1000)
	insertExp("exp-c1-old", "Old C1", "2026-10-01", "2026-10-01T10:00:00Z", 1000)

	// Close Cycle 1 (Alex net = +1500).
	rec := h.doJSON(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/settlements", g.ID), map[string]any{
		"from_user_id": h.sam.ID,
		"to_user_id":   h.alex.ID,
		"amount_minor": 1500,
		"method":       "venmo",
		"note":         "Close C1",
		"settled_date": "2026-11-15",
	}, alexCookie)
	if rec.Code != http.StatusCreated {
		t.Fatalf("close C1 = %d: %s", rec.Code, rec.Body.String())
	}
	var c1Resp struct {
		Settlement api.SettlementDTO `json:"settlement"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&c1Resp); err != nil {
		t.Fatalf("decode c1: %v", err)
	}
	if _, err := h.db.ExecContext(ctx, `UPDATE settlements SET created_at = ? WHERE id = ?`, tieTS, c1Resp.Settlement.ID); err != nil {
		t.Fatalf("update c1 settlement created_at: %v", err)
	}

	// Open items also tied on 2026-11-15 @ tieTS + older backdated open item!
	insertExp("exp-tie-open-1", "Tie Open A", tieDate, tieTS, 800)
	insertExp("exp-tie-open-2", "Tie Open B", tieDate, tieTS, 800)
	insertExp("exp-open-backdated", "Open Backdated", "2026-09-01", "2026-12-01T10:00:00Z", 600)

	// Fetch full unpaginated reference.
	rec = h.doJSON(t, http.MethodGet, fmt.Sprintf("/api/groups/%s/ledger?view=chronological&limit=100", g.ID), nil, alexCookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("full chrono = %d: %s", rec.Code, rec.Body.String())
	}
	var full api.LedgerResponse
	if err := json.NewDecoder(rec.Body).Decode(&full); err != nil {
		t.Fatalf("decode full: %v", err)
	}
	wantAll := flattenChronologicalLedger(full)
	if full.ChronologicalTotalCount != len(wantAll) || len(wantAll) != 7 {
		t.Fatalf("unexpected total count: total=%d flattened=%d", full.ChronologicalTotalCount, len(wantAll))
	}

	// Exact boundary: limit == len(all) -> total_count == 7, has_more == false, empty cursor.
	rec = h.doJSON(t, http.MethodGet, fmt.Sprintf("/api/groups/%s/ledger?view=chronological&limit=7", g.ID), nil, alexCookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("exact boundary chrono = %d: %s", rec.Code, rec.Body.String())
	}
	var exact api.LedgerResponse
	if err := json.NewDecoder(rec.Body).Decode(&exact); err != nil {
		t.Fatalf("decode exact: %v", err)
	}
	if exact.ChronologicalTotalCount != 7 || exact.ChronologicalHasMore || exact.ChronologicalNextCursor != "" {
		t.Fatalf("exact boundary mismatch: total=%d has_more=%v cursor=%q", exact.ChronologicalTotalCount, exact.ChronologicalHasMore, exact.ChronologicalNextCursor)
	}

	// Page 2 items at a time across ALL cycle boundaries & exact same-date/same-timestamp ties.
	// Collect actual page contents in response order to explicitly assert tie ordering independently of flattenChronologicalLedger.
	var gotAll []testChronoEntry
	var rawPageKinds [][]string
	seenKeys := map[string]bool{}
	var page1OpenExpIDs []string
	var page2SettledSnapIDs []string
	var page3StIDs, page3ExpDescs []string
	var page4OpenExpIDs []string
	cursor := ""
	pages := 0
	for {
		pages++
		path := fmt.Sprintf("/api/groups/%s/ledger?view=chronological&limit=2", g.ID)
		if cursor != "" {
			path += "&cursor=" + url.QueryEscape(cursor)
		}
		rec = h.doJSON(t, http.MethodGet, path, nil, alexCookie)
		if rec.Code != http.StatusOK {
			t.Fatalf("chrono page %d = %d: %s", pages, rec.Code, rec.Body.String())
		}
		var page api.LedgerResponse
		if err := json.NewDecoder(rec.Body).Decode(&page); err != nil {
			t.Fatalf("decode page %d: %v", pages, err)
		}
		if page.YourBalanceMinor != full.YourBalanceMinor || page.OpenCycleNetMinor != full.OpenCycleNetMinor {
			t.Fatalf("page %d altered balances: got bal=%d net=%d want bal=%d net=%d",
				pages, page.YourBalanceMinor, page.OpenCycleNetMinor, full.YourBalanceMinor, full.OpenCycleNetMinor)
		}
		switch pages {
		case 1:
			for _, e := range page.OpenExpenses {
				page1OpenExpIDs = append(page1OpenExpIDs, e.ID)
			}
			rawPageKinds = append(rawPageKinds, []string{fmt.Sprintf("open_exp:%d", len(page.OpenExpenses))})
		case 2:
			for _, s := range page.SettledItems {
				page2SettledSnapIDs = append(page2SettledSnapIDs, s.SnapshotID)
			}
			rawPageKinds = append(rawPageKinds, []string{fmt.Sprintf("settled_exp:%d", len(page.SettledItems))})
		case 3:
			for _, st := range page.SettledSettlements {
				page3StIDs = append(page3StIDs, st.ID)
			}
			for _, s := range page.SettledItems {
				page3ExpDescs = append(page3ExpDescs, s.Description)
			}
		case 4:
			for _, e := range page.OpenExpenses {
				page4OpenExpIDs = append(page4OpenExpIDs, e.ID)
			}
		}
		pageEntries := flattenChronologicalLedger(page)
		if len(pageEntries) > 2 {
			t.Fatalf("page %d exceeded limit=2: got %d", pages, len(pageEntries))
		}
		for _, e := range pageEntries {
			key := fmt.Sprintf("%s:%s", e.kind, e.id)
			if seenKeys[key] {
				t.Fatalf("duplicate entry %s on page %d", key, pages)
			}
			seenKeys[key] = true
			gotAll = append(gotAll, e)
		}
		if !page.ChronologicalHasMore {
			break
		}
		if page.ChronologicalNextCursor == "" {
			t.Fatalf("page %d has_more=true without cursor", pages)
		}
		cursor = page.ChronologicalNextCursor
		if pages > 20 {
			t.Fatalf("pagination did not terminate")
		}
	}

	if pages != 4 {
		t.Fatalf("expected 4 pages for 7 entries at limit=2, got %d", pages)
	}
	// Explicitly assert the 5 tied entries on 2026-11-15 @ tieTS land in strict deterministic order:
	// 1-2: open expenses (kindRank 2, ID DESC: exp-tie-open-2, exp-tie-open-1)
	// 3-4: settled expenses (kindRank 3, SnapshotID DESC)
	// 5:   settled settlement (kindRank 7: c1Resp.Settlement.ID), paired on page 3 with Old C1 (2026-10-01)
	// 6:   backdated open expense (2026-09-01) alone on page 4.
	if !slices.Equal(page1OpenExpIDs, []string{"exp-tie-open-2", "exp-tie-open-1"}) {
		t.Fatalf("page 1 tied open expenses = %v, want [exp-tie-open-2 exp-tie-open-1] (pages=%v)", page1OpenExpIDs, rawPageKinds)
	}
	if len(page2SettledSnapIDs) != 2 || page2SettledSnapIDs[0] <= page2SettledSnapIDs[1] {
		t.Fatalf("page 2 tied settled snapshots should be 2 IDs in DESC order, got %v", page2SettledSnapIDs)
	}
	if !slices.Equal(page3StIDs, []string{c1Resp.Settlement.ID}) || !slices.Equal(page3ExpDescs, []string{"Old C1"}) {
		t.Fatalf("page 3 mismatch: stIDs=%v expDescs=%v, want stIDs=[%s] expDescs=[Old C1]", page3StIDs, page3ExpDescs, c1Resp.Settlement.ID)
	}
	if !slices.Equal(page4OpenExpIDs, []string{"exp-open-backdated"}) {
		t.Fatalf("page 4 open expenses = %v, want [exp-open-backdated]", page4OpenExpIDs)
	}
	if len(gotAll) != len(wantAll) {
		t.Fatalf("got %d entries, want %d", len(gotAll), len(wantAll))
	}
	for i := range wantAll {
		if gotAll[i].kind != wantAll[i].kind || gotAll[i].id != wantAll[i].id {
			t.Fatalf("entry %d mismatch: got %+v, want %+v", i, gotAll[i], wantAll[i])
		}
	}
}

func TestChronologicalLedgerFiltersAndValidation(t *testing.T) {
	h := newTestHarness(t, "development", true, auth.OAuthConfig{})
	alexCookie := h.sessionCookie(t, h.alex.ID)
	g := mustCreateGroup(t, h, "Chrono Filters", []string{"sam@example.com"}, true, h.alex.ID)

	mustCreateExpense(t, h, g.ID, h.alex.ID, map[string]any{
		"payee":           "Trader Joe's",
		"description":     "Weekly produce",
		"expense_date":    "2026-10-05",
		"amount_minor":    2000,
		"category":        "Groceries",
		"tags":            []string{"kitchen"},
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
		"participants":    []string{h.alex.ID, h.sam.ID},
	})
	rec := h.doJSON(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/settlements", g.ID), map[string]any{
		"from_user_id": h.sam.ID,
		"to_user_id":   h.alex.ID,
		"amount_minor": 1000,
		"method":       "zelle",
		"note":         "Settle groceries",
		"settled_date": "2026-10-10",
	}, alexCookie)
	if rec.Code != http.StatusCreated {
		t.Fatalf("close cycle = %d: %s", rec.Code, rec.Body.String())
	}
	mustCreateExpense(t, h, g.ID, h.alex.ID, map[string]any{
		"payee":           "Blue Bottle",
		"description":     "Morning latte",
		"expense_date":    "2026-11-02",
		"amount_minor":    1200,
		"category":        "Dining",
		"tags":            []string{"coffee"},
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
		"participants":    []string{h.alex.ID, h.sam.ID},
	})

	// Reference unfiltered balances.
	rec = h.doJSON(t, http.MethodGet, fmt.Sprintf("/api/groups/%s/ledger?include_settled=true", g.ID), nil, alexCookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("grouped baseline = %d: %s", rec.Code, rec.Body.String())
	}
	var baseline api.LedgerResponse
	if err := json.NewDecoder(rec.Body).Decode(&baseline); err != nil {
		t.Fatalf("decode baseline: %v", err)
	}

	// Category filter across open & settled entries must not alter balance totals.
	rec = h.doJSON(t, http.MethodGet, fmt.Sprintf("/api/groups/%s/ledger?view=chronological&category=Groceries", g.ID), nil, alexCookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("category filter = %d: %s", rec.Code, rec.Body.String())
	}
	var byCat api.LedgerResponse
	if err := json.NewDecoder(rec.Body).Decode(&byCat); err != nil {
		t.Fatalf("decode byCat: %v", err)
	}
	if len(byCat.OpenExpenses) != 0 || len(byCat.SettledItems) != 1 || len(byCat.SettledSettlements) != 0 {
		t.Fatalf("unexpected Groceries filter result: open=%d settled=%d sts=%d", len(byCat.OpenExpenses), len(byCat.SettledItems), len(byCat.SettledSettlements))
	}
	if byCat.YourBalanceMinor != baseline.YourBalanceMinor || byCat.OpenCycleNetMinor != baseline.OpenCycleNetMinor {
		t.Fatalf("category filter altered balances: got bal=%d net=%d want bal=%d net=%d",
			byCat.YourBalanceMinor, byCat.OpenCycleNetMinor, baseline.YourBalanceMinor, baseline.OpenCycleNetMinor)
	}

	// Tag filter.
	rec = h.doJSON(t, http.MethodGet, fmt.Sprintf("/api/groups/%s/ledger?view=chronological&tag=coffee", g.ID), nil, alexCookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("tag filter = %d: %s", rec.Code, rec.Body.String())
	}
	var byTag api.LedgerResponse
	if err := json.NewDecoder(rec.Body).Decode(&byTag); err != nil {
		t.Fatalf("decode byTag: %v", err)
	}
	if len(byTag.OpenExpenses) != 1 || len(byTag.SettledItems) != 0 {
		t.Fatalf("unexpected coffee tag filter result: open=%d settled=%d", len(byTag.OpenExpenses), len(byTag.SettledItems))
	}
	if byTag.YourBalanceMinor != baseline.YourBalanceMinor || byTag.OpenCycleNetMinor != baseline.OpenCycleNetMinor {
		t.Fatalf("tag filter altered balances")
	}

	// Search query matching settled expense + amount without altering balances.
	rec = h.doJSON(t, http.MethodGet, fmt.Sprintf("/api/groups/%s/ledger?view=chronological&q=trader", g.ID), nil, alexCookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("search filter = %d: %s", rec.Code, rec.Body.String())
	}
	var byQ api.LedgerResponse
	if err := json.NewDecoder(rec.Body).Decode(&byQ); err != nil {
		t.Fatalf("decode byQ: %v", err)
	}
	if len(byQ.OpenExpenses) != 0 || len(byQ.SettledItems) != 1 || byQ.YourBalanceMinor != baseline.YourBalanceMinor {
		t.Fatalf("unexpected search filter result: open=%d settled=%d bal=%d", len(byQ.OpenExpenses), len(byQ.SettledItems), byQ.YourBalanceMinor)
	}

	// Zero-match filter returns 200 with empty non-null arrays and unaltered balances.
	rec = h.doJSON(t, http.MethodGet, fmt.Sprintf("/api/groups/%s/ledger?view=chronological&q=nomatch-xyz", g.ID), nil, alexCookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("zero-match filter = %d: %s", rec.Code, rec.Body.String())
	}
	var rawNoMatch map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &rawNoMatch); err != nil {
		t.Fatalf("unmarshal zero-match: %v", err)
	}
	for _, key := range []string{
		"open_expenses",
		"open_refunds",
		"open_adjustments",
		"open_settlements",
		"settled_items",
		"settled_refunds",
		"settled_settlements",
		"settled_adjustments",
	} {
		arr, ok := rawNoMatch[key].([]any)
		if !ok || len(arr) != 0 {
			t.Fatalf("zero-match %s = %#v, want non-null empty array", key, rawNoMatch[key])
		}
	}
	var noMatch api.LedgerResponse
	if err := json.NewDecoder(rec.Body).Decode(&noMatch); err != nil {
		t.Fatalf("decode noMatch: %v", err)
	}
	if noMatch.ChronologicalTotalCount != 0 || noMatch.ChronologicalHasMore || noMatch.ChronologicalNextCursor != "" {
		t.Fatalf("unexpected zero-match pagination: total=%d has_more=%v cursor=%q", noMatch.ChronologicalTotalCount, noMatch.ChronologicalHasMore, noMatch.ChronologicalNextCursor)
	}
	if noMatch.YourBalanceMinor != baseline.YourBalanceMinor || noMatch.OpenCycleNetMinor != baseline.OpenCycleNetMinor {
		t.Fatalf("zero-match filter altered balances")
	}

	// Empty group returns 200 with empty non-null arrays and zero pagination metadata.
	gEmpty := mustCreateGroup(t, h, "Chrono Empty", []string{"sam@example.com"}, true, h.alex.ID)
	rec = h.doJSON(t, http.MethodGet, fmt.Sprintf("/api/groups/%s/ledger?view=chronological", gEmpty.ID), nil, alexCookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("empty group chrono = %d: %s", rec.Code, rec.Body.String())
	}
	var rawEmpty map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &rawEmpty); err != nil {
		t.Fatalf("unmarshal empty group: %v", err)
	}
	for _, key := range []string{
		"open_expenses",
		"open_refunds",
		"open_adjustments",
		"open_settlements",
		"settled_items",
		"settled_refunds",
		"settled_settlements",
		"settled_adjustments",
	} {
		arr, ok := rawEmpty[key].([]any)
		if !ok || len(arr) != 0 {
			t.Fatalf("empty group %s = %#v, want non-null empty array", key, rawEmpty[key])
		}
	}
	var emptyResp api.LedgerResponse
	if err := json.NewDecoder(rec.Body).Decode(&emptyResp); err != nil {
		t.Fatalf("decode emptyResp: %v", err)
	}
	if emptyResp.ChronologicalTotalCount != 0 || emptyResp.ChronologicalHasMore || emptyResp.ChronologicalNextCursor != "" {
		t.Fatalf("unexpected empty group pagination: total=%d has_more=%v cursor=%q", emptyResp.ChronologicalTotalCount, emptyResp.ChronologicalHasMore, emptyResp.ChronologicalNextCursor)
	}

	// Validation error checks (422), including all decodeChronologicalCursor rejection branches.
	encodeCursor := func(raw string) string {
		return url.QueryEscape(base64.RawURLEncoding.EncodeToString([]byte(raw)))
	}
	for _, q := range []string{
		"view=bogus",
		"view=chronological&limit=301",
		"view=chronological&limit=-1",
		"view=chronological&cursor=not-valid-base64!!!",
		"cursor=e30",
		"view=chronological&settled_before_seq=1",
		"view=chronological&settled_cursor=e30",
		"view=chronological&cursor=" + encodeCursor(`{"date":"2026-11-01","created_at":"2026-11-01T00:00:00Z","kind":2,"id":""}`),
		"view=chronological&cursor=" + encodeCursor(`{"date":"2026-11-01","created_at":"2026-11-01T00:00:00Z","kind":8,"id":"x"}`),
		"view=chronological&cursor=" + encodeCursor(`{"date":"2026-11-01","created_at":"2026-11-01T00:00:00Z","id":"x"}`),
		"view=chronological&cursor=" + encodeCursor(`{"date":"2026-13-45","created_at":"2026-11-01T00:00:00Z","kind":2,"id":"x"}`),
		"view=chronological&cursor=" + encodeCursor(`{"date":"2026-11-01","created_at":"2026-11-01T00:00:00Z","kind":2,"id":"x","extra":1}`),
		"view=chronological&cursor=" + encodeCursor(`{"date":"2026-11-01","created_at":"2026-11-01T00:00:00Z","kind":2,"id":"x"} trailing`),
	} {
		rec = h.doJSON(t, http.MethodGet, fmt.Sprintf("/api/groups/%s/ledger?%s", g.ID, q), nil, alexCookie)
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("GET ledger?%s = %d, want 422 (body=%s)", q, rec.Code, rec.Body.String())
		}
	}
}
