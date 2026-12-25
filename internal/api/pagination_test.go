package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"testing"

	"github.com/nathanperkins/splitledger/internal/api"
	"github.com/nathanperkins/splitledger/internal/auth"
	"github.com/nathanperkins/splitledger/internal/db"
)

func TestSettledLedgerPaginationMultiCycleAndSingleHugeCycle(t *testing.T) {
	ctx := context.Background()
	h := newTestHarness(t, "development", true, auth.OAuthConfig{})
	alexCookie := h.sessionCookie(t, h.alex.ID)

	// Part A: Multi-cycle paging (6 complete cycles, each with 2 expenses + 1 closing settlement).
	gMulti := mustCreateGroup(t, h, "Multi Cycle Paging", []string{"sam@example.com"}, true, h.alex.ID)
	for c := 1; c <= 6; c++ {
		day := c * 2
		for e := 1; e <= 2; e++ {
			mustCreateExpense(t, h, gMulti.ID, h.alex.ID, map[string]any{
				"description":     fmt.Sprintf("C%d Expense %d", c, e),
				"expense_date":    fmt.Sprintf("2026-11-%02d", day),
				"amount_minor":    1000,
				"paid_by_user_id": h.alex.ID,
				"split_mode":      "equal",
				"participants":    []string{h.alex.ID, h.sam.ID},
			})
		}
		rec := h.doJSON(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/settlements", gMulti.ID), map[string]any{
			"from_user_id": h.sam.ID,
			"to_user_id":   h.alex.ID,
			"amount_minor": 1000,
			"method":       "venmo",
			"settled_date": fmt.Sprintf("2026-11-%02d", day+1),
		}, alexCookie)
		if rec.Code != http.StatusCreated {
			t.Fatalf("create settlement C%d = %d, want 201 (body=%s)", c, rec.Code, rec.Body.String())
		}
	}

	// Default include_settled=true returns 5 cycles (C6..C2) and has_more=true.
	rec := h.doJSON(t, http.MethodGet, fmt.Sprintf("/api/groups/%s/ledger?include_settled=true", gMulti.ID), nil, alexCookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("ledger default settled = %d: %s", rec.Code, rec.Body.String())
	}
	var defLedger api.LedgerResponse
	if err := json.NewDecoder(rec.Body).Decode(&defLedger); err != nil {
		t.Fatalf("decode default ledger: %v", err)
	}
	if defLedger.SettledCount != 12 {
		t.Fatalf("settled_count = %d, want 12", defLedger.SettledCount)
	}
	if !defLedger.SettledHasMore || defLedger.SettledNextCursor == "" {
		t.Fatalf("expected settled_has_more=true with cursor for 6 cycles with default limit 5, got has_more=%v cursor=%q", defLedger.SettledHasMore, defLedger.SettledNextCursor)
	}
	if len(defLedger.SettledCycles) != 5 {
		t.Fatalf("default settled_cycles len = %d, want 5", len(defLedger.SettledCycles))
	}

	// Page 2 cycles at a time across all 6 cycles: expect complete cycles, zero duplicates.
	seenItems := map[string]bool{}
	seenSts := map[string]bool{}
	seenCycles := []int{}
	cursor := ""
	pages := 0
	for {
		pages++
		path := fmt.Sprintf("/api/groups/%s/ledger?include_settled=true&settled_cycles_limit=2", gMulti.ID)
		if cursor != "" {
			path += "&settled_cursor=" + url.QueryEscape(cursor)
		}
		rec = h.doJSON(t, http.MethodGet, path, nil, alexCookie)
		if rec.Code != http.StatusOK {
			t.Fatalf("multi-cycle page %d = %d: %s", pages, rec.Code, rec.Body.String())
		}
		var page api.LedgerResponse
		if err := json.NewDecoder(rec.Body).Decode(&page); err != nil {
			t.Fatalf("decode page %d: %v", pages, err)
		}
		for _, c := range page.SettledCycles {
			if c.HasMore {
				t.Fatalf("expected complete cycle on page %d, got split cycle %+v", pages, c)
			}
			seenCycles = append(seenCycles, c.CheckpointSeq)
		}
		for _, it := range page.SettledItems {
			if seenItems[it.SnapshotID] {
				t.Fatalf("duplicate settled item %s on page %d", it.SnapshotID, pages)
			}
			seenItems[it.SnapshotID] = true
		}
		for _, st := range page.SettledSettlements {
			if seenSts[st.ID] {
				t.Fatalf("duplicate settled settlement %s on page %d", st.ID, pages)
			}
			seenSts[st.ID] = true
		}
		if !page.SettledHasMore {
			break
		}
		if page.SettledNextCursor == "" {
			t.Fatalf("page %d has_more=true without cursor", pages)
		}
		cursor = page.SettledNextCursor
		if pages > 10 {
			t.Fatalf("too many pages")
		}
	}
	if pages != 3 || len(seenItems) != 12 || len(seenSts) != 6 || len(seenCycles) != 6 {
		t.Fatalf("multi-cycle totals: pages=%d items=%d sts=%d cycles=%v", pages, len(seenItems), len(seenSts), seenCycles)
	}
	for i, want := range []int{6, 5, 4, 3, 2, 1} {
		if seenCycles[i] != want {
			t.Fatalf("cycle order = %v, want [6 5 4 3 2 1]", seenCycles)
		}
	}

	// settled_before_seq directly returns cycles strictly older than seq 3 (C2, C1).
	rec = h.doJSON(t, http.MethodGet, fmt.Sprintf("/api/groups/%s/ledger?include_settled=true&settled_before_seq=3", gMulti.ID), nil, alexCookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("settled_before_seq=3 = %d: %s", rec.Code, rec.Body.String())
	}
	var beforePage api.LedgerResponse
	if err := json.NewDecoder(rec.Body).Decode(&beforePage); err != nil {
		t.Fatalf("decode beforePage: %v", err)
	}
	if len(beforePage.SettledCycles) != 2 || beforePage.SettledCycles[0].CheckpointSeq != 2 || beforePage.SettledCycles[1].CheckpointSeq != 1 || beforePage.SettledHasMore {
		t.Fatalf("unexpected settled_before_seq=3 result: cycles=%+v has_more=%v", beforePage.SettledCycles, beforePage.SettledHasMore)
	}

	// Part B: Single huge cycle (> 100 items) paged cleanly with closing payment pinned on page 1.
	gHuge := mustCreateGroup(t, h, "Huge Cycle", []string{"sam@example.com"}, true, h.alex.ID)
	const totalExpenses = 125
	now := db.NowRFC3339()
	for i := 1; i <= totalExpenses; i++ {
		expID := db.NewID()
		month := 1 + ((i - 1) / 28)
		day := 1 + ((i - 1) % 28)
		expDate := fmt.Sprintf("2026-%02d-%02d", month, day)
		if _, err := h.db.ExecContext(ctx, `
			INSERT INTO expenses (id, group_id, payee, description, icon, category, tags_json, metadata_json, expense_date, amount_minor, currency, paid_by_user_id, split_mode, created_by, created_at, updated_at)
			VALUES (?, ?, ?, ?, '', 'Other', '[]', '{}', ?, 200, 'USD', ?, 'equal', ?, ?, ?)
		`, expID, gHuge.ID, fmt.Sprintf("Shop %03d", i), fmt.Sprintf("Item %03d", i), expDate, h.alex.ID, h.alex.ID, now, now); err != nil {
			t.Fatalf("insert expense %d: %v", i, err)
		}
		if _, err := h.db.ExecContext(ctx, `
			INSERT INTO expense_splits (id, expense_id, user_id, owed_minor, share_value)
			VALUES (?, ?, ?, 100, 1), (?, ?, ?, 100, 1)
		`, db.NewID(), expID, h.alex.ID, db.NewID(), expID, h.sam.ID); err != nil {
			t.Fatalf("insert splits %d: %v", i, err)
		}
	}
	// Close the huge cycle with a single payment of 125 * 100 = 12,500 minor units.
	rec = h.doJSON(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/settlements", gHuge.ID), map[string]any{
		"from_user_id": h.sam.ID,
		"to_user_id":   h.alex.ID,
		"amount_minor": totalExpenses * 100,
		"method":       "bank",
		"settled_date": "2026-12-20",
	}, alexCookie)
	if rec.Code != http.StatusCreated {
		t.Fatalf("close huge cycle = %d: %s", rec.Code, rec.Body.String())
	}

	// Page 1: default limit 100 -> 1 closing payment + 99 expenses = 100 entries.
	rec = h.doJSON(t, http.MethodGet, fmt.Sprintf("/api/groups/%s/ledger?include_settled=true", gHuge.ID), nil, alexCookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("huge page 1 = %d: %s", rec.Code, rec.Body.String())
	}
	var hugeP1 api.LedgerResponse
	if err := json.NewDecoder(rec.Body).Decode(&hugeP1); err != nil {
		t.Fatalf("decode huge p1: %v", err)
	}
	if len(hugeP1.SettledSettlements) != 1 {
		t.Fatalf("huge p1 closing settlements = %d, want 1", len(hugeP1.SettledSettlements))
	}
	if len(hugeP1.SettledItems) != 99 {
		t.Fatalf("huge p1 settled_items = %d, want 99 (1 closing + 99 items = 100)", len(hugeP1.SettledItems))
	}
	if !hugeP1.SettledHasMore || hugeP1.SettledNextCursor == "" {
		t.Fatalf("expected huge p1 has_more=true with cursor")
	}
	if len(hugeP1.SettledCycles) != 1 || hugeP1.SettledCycles[0].TotalItems != totalExpenses+1 || hugeP1.SettledCycles[0].LoadedItems != 100 || !hugeP1.SettledCycles[0].HasMore {
		t.Fatalf("unexpected huge p1 cycle info: %+v", hugeP1.SettledCycles)
	}

	// Page 2: remaining 26 expenses, 0 closing settlements (no duplicate closing payment!).
	rec = h.doJSON(t, http.MethodGet, fmt.Sprintf("/api/groups/%s/ledger?include_settled=true&settled_cursor=%s", gHuge.ID, url.QueryEscape(hugeP1.SettledNextCursor)), nil, alexCookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("huge page 2 = %d: %s", rec.Code, rec.Body.String())
	}
	var hugeP2 api.LedgerResponse
	if err := json.NewDecoder(rec.Body).Decode(&hugeP2); err != nil {
		t.Fatalf("decode huge p2: %v", err)
	}
	if len(hugeP2.SettledSettlements) != 0 {
		t.Fatalf("huge p2 closing settlements = %d, want 0 (must not duplicate closing payment)", len(hugeP2.SettledSettlements))
	}
	if len(hugeP2.SettledItems) != 26 {
		t.Fatalf("huge p2 settled_items = %d, want 26", len(hugeP2.SettledItems))
	}
	if hugeP2.SettledHasMore {
		t.Fatalf("expected huge p2 has_more=false")
	}
	if len(hugeP2.SettledCycles) != 1 || hugeP2.SettledCycles[0].LoadedItems != totalExpenses+1 || hugeP2.SettledCycles[0].HasMore {
		t.Fatalf("unexpected huge p2 cycle info: %+v", hugeP2.SettledCycles)
	}

	// Zero duplicates and strictly non-increasing expense_date across page boundary.
	hugeSeen := map[string]bool{}
	lastDate := "9999-99-99"
	for _, it := range append(hugeP1.SettledItems, hugeP2.SettledItems...) {
		if hugeSeen[it.SnapshotID] {
			t.Fatalf("duplicate huge snapshot %s", it.SnapshotID)
		}
		hugeSeen[it.SnapshotID] = true
		if it.ExpenseDate > lastDate {
			t.Fatalf("expected monotonic DESC dates across huge pages, got %s after %s", it.ExpenseDate, lastDate)
		}
		lastDate = it.ExpenseDate
	}
	if len(hugeSeen) != totalExpenses {
		t.Fatalf("huge total unique items = %d, want %d", len(hugeSeen), totalExpenses)
	}

	// Validation error checks (422).
	for _, q := range []string{
		"include_settled=true&settled_cycles_limit=21",
		"include_settled=true&settled_items_limit=301",
		"include_settled=true&settled_cursor=not-valid-base64!!!",
		"include_settled=true&settled_before_seq=2&settled_cursor=e30",
	} {
		rec = h.doJSON(t, http.MethodGet, fmt.Sprintf("/api/groups/%s/ledger?%s", gMulti.ID, q), nil, alexCookie)
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("GET ledger?%s = %d, want 422 (body=%s)", q, rec.Code, rec.Body.String())
		}
	}
}

func TestActivityLogCursorPaginationAndServerFilters(t *testing.T) {
	ctx := context.Background()
	h := newTestHarness(t, "development", true, auth.OAuthConfig{})
	alexCookie := h.sessionCookie(t, h.alex.ID)

	g := mustCreateGroup(t, h, "Activity Paging", []string{"sam@example.com"}, true, h.alex.ID)

	// Insert a former member who authored an older log entry so actor_options includes them
	// even when their row is on page 2.
	formerID := "user-former-999"
	if _, err := h.db.ExecContext(ctx, `
		INSERT INTO users (id, email, name, is_stub, created_at)
		VALUES (?, 'former@example.com', 'Taylor Former', 0, '2026-01-01T00:00:00.000000Z')
	`, formerID); err != nil {
		t.Fatalf("insert former user: %v", err)
	}

	// Insert 60 activity rows including a block of 6 rows with identical created_at timestamps
	// right across a page boundary (limit=10) to test deterministic (created_at, id) keyset paging.
	tiedTS := "2026-12-01T02:00:00.000000Z" // Dec 2026 in UTC, Nov 2026 in America/Los_Angeles!
	insertedIDs := make([]string, 0, 60)
	for i := 0; i < 60; i++ {
		id := fmt.Sprintf("act-%03d", i)
		insertedIDs = append(insertedIDs, id)
		actor := h.alex.ID
		entityType := "expense"
		action := "created"
		ts := fmt.Sprintf("2026-12-10T10:%02d:00.000000Z", 59-i)
		summary := fmt.Sprintf("Entry %03d", i)
		afterJSON := fmt.Sprintf(`{"payee":"Merchant %03d","amount_minor":1234,"paid_by_user_id":"secret-uuid-9999","tags":["alpha-%d"]}`, i, i%3)

		if i >= 7 && i <= 12 {
			// Tie block crossing page 1 (rows 0..9) -> page 2 (rows 10..19).
			ts = tiedTS
			summary = fmt.Sprintf("Tied Entry %03d", i)
		}
		if i == 55 {
			// Oldest block authored by former member in an older month (August 2026).
			actor = formerID
			entityType = "settlement"
			action = "settled"
			ts = "2026-08-15T12:00:00.000000Z"
			summary = "Taylor settled August balance"
			afterJSON = `{"from_name":"Taylor Former","to_name":"Alex","method":"zelle","note":"specialnotevalue"}`
		}
		if i == 56 {
			entityType = "custom_misc"
			action = "weird_event"
			ts = "2026-07-01T12:00:00.000000Z"
			summary = "Other category event"
			afterJSON = `{}`
		}
		if _, err := h.db.ExecContext(ctx, `
			INSERT INTO activity_logs (id, group_id, entity_type, entity_id, action, actor_user_id, summary, before_json, after_json, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, NULL, ?, ?)
		`, id, g.ID, entityType, "ent-"+id, action, actor, summary, afterJSON, ts); err != nil {
			t.Fatalf("insert activity %d: %v", i, err)
		}
	}

	type actResp struct {
		Activities          []api.ActivityLogDTO         `json:"activities"`
		HasMore             bool                         `json:"has_more"`
		NextBeforeCreatedAt string                       `json:"next_before_created_at"`
		NextBeforeID        string                       `json:"next_before_id"`
		TotalCount          int                          `json:"total_count"`
		ActorOptions        []api.ActivityActorOptionDTO `json:"actor_options"`
		MonthOptions        []string                     `json:"month_options"`
		HasOtherCategory    bool                         `json:"has_other_category"`
	}

	// Walk all pages with limit=10 using (before_created_at, before_id).
	seen := map[string]bool{}
	var cursorTS, cursorID string
	pages := 0
	var firstPage actResp
	for {
		pages++
		qs := url.Values{}
		qs.Set("limit", "10")
		if cursorTS != "" {
			qs.Set("before_created_at", cursorTS)
			qs.Set("before_id", cursorID)
		}
		rec := h.doJSON(t, http.MethodGet, "/api/groups/"+g.ID+"/activity?"+qs.Encode(), nil, alexCookie)
		if rec.Code != http.StatusOK {
			t.Fatalf("activity page %d = %d: %s", pages, rec.Code, rec.Body.String())
		}
		var page actResp
		if err := json.NewDecoder(rec.Body).Decode(&page); err != nil {
			t.Fatalf("decode activity page %d: %v", pages, err)
		}
		if pages == 1 {
			firstPage = page
		}
		for _, a := range page.Activities {
			if seen[a.ID] {
				t.Fatalf("duplicate activity id %s on page %d", a.ID, pages)
			}
			seen[a.ID] = true
		}
		if !page.HasMore {
			break
		}
		cursorTS = page.NextBeforeCreatedAt
		cursorID = page.NextBeforeID
		if cursorTS == "" || cursorID == "" {
			t.Fatalf("page %d missing next cursor", pages)
		}
	}
	if len(seen) != len(insertedIDs) || pages != 6 {
		t.Fatalf("activity paging got %d unique across %d pages, want 60 across 6", len(seen), pages)
	}

	// Verify actor_options and month_options include older unloaded pages' values + resolved former actor name.
	if firstPage.TotalCount != 60 || !firstPage.HasOtherCategory {
		t.Fatalf("expected total_count=60 and has_other_category=true, got %d / %v", firstPage.TotalCount, firstPage.HasOtherCategory)
	}
	foundFormer := false
	for _, opt := range firstPage.ActorOptions {
		if opt.ID == formerID && opt.Name == "Taylor Former" && opt.IsHistorical {
			foundFormer = true
		}
	}
	if !foundFormer {
		t.Fatalf("expected historical actor 'Taylor Former' in actor_options, got %+v", firstPage.ActorOptions)
	}
	foundJul := false
	for _, m := range firstPage.MonthOptions {
		if m == "2026-07" {
			foundJul = true
		}
	}
	if !foundJul {
		t.Fatalf("expected '2026-07' in month_options, got %+v", firstPage.MonthOptions)
	}

	// Search q matches allowlisted detail fields (note) but does NOT leak raw JSON keys ("amount_minor") or UUIDs ("secret-uuid-9999").
	for _, tc := range []struct {
		q    string
		want int
	}{
		{"specialnotevalue", 1},
		{"merchant 042", 1},
		{"amount_minor", 0},
		{"secret-uuid-9999", 0},
		{"ent-act-001", 0},
	} {
		rec := h.doJSON(t, http.MethodGet, "/api/groups/"+g.ID+"/activity?q="+url.QueryEscape(tc.q), nil, alexCookie)
		if rec.Code != http.StatusOK {
			t.Fatalf("activity q=%q = %d: %s", tc.q, rec.Code, rec.Body.String())
		}
		var res actResp
		if err := json.NewDecoder(rec.Body).Decode(&res); err != nil {
			t.Fatalf("decode q=%q: %v", tc.q, err)
		}
		if res.TotalCount != tc.want || len(res.Activities) != tc.want {
			t.Fatalf("activity q=%q: got total=%d len=%d, want %d", tc.q, res.TotalCount, len(res.Activities), tc.want)
		}
	}

	// Category filter + actor_user_id filter.
	rec := h.doJSON(t, http.MethodGet, "/api/groups/"+g.ID+"/activity?category=settlements&actor_user_id="+formerID, nil, alexCookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("category+actor filter = %d: %s", rec.Code, rec.Body.String())
	}
	var filtered actResp
	if err := json.NewDecoder(rec.Body).Decode(&filtered); err != nil {
		t.Fatalf("decode filtered: %v", err)
	}
	if filtered.TotalCount != 1 || filtered.Activities[0].ID != "act-055" {
		t.Fatalf("expected only act-055, got %+v", filtered.Activities)
	}

	// Month filter respects IANA timezone (2026-12-01T02:00:00Z -> Nov 2026 in LA, Dec 2026 in UTC).
	rec = h.doJSON(t, http.MethodGet, "/api/groups/"+g.ID+"/activity?month=2026-11&tz=America/Los_Angeles", nil, alexCookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("month+tz LA = %d: %s", rec.Code, rec.Body.String())
	}
	var laRes actResp
	if err := json.NewDecoder(rec.Body).Decode(&laRes); err != nil {
		t.Fatalf("decode LA: %v", err)
	}
	if laRes.TotalCount != 6 {
		t.Fatalf("expected 6 tied rows in 2026-11 America/Los_Angeles, got %d", laRes.TotalCount)
	}
	rec = h.doJSON(t, http.MethodGet, "/api/groups/"+g.ID+"/activity?month=2026-11&tz=UTC", nil, alexCookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("month+tz UTC = %d: %s", rec.Code, rec.Body.String())
	}
	var utcRes actResp
	if err := json.NewDecoder(rec.Body).Decode(&utcRes); err != nil {
		t.Fatalf("decode UTC: %v", err)
	}
	if utcRes.TotalCount != 0 {
		t.Fatalf("expected 0 rows in 2026-11 UTC, got %d", utcRes.TotalCount)
	}

	// Validation errors (422).
	for _, q := range []string{
		"before_created_at=" + url.QueryEscape(tiedTS),
		"before_id=act-010",
		"before_created_at=not-a-timestamp&before_id=act-010",
		"category=unknown_bucket",
		"month=2026-13",
		"tz=Mars/Olympus_Mons",
		"limit=201",
	} {
		rec = h.doJSON(t, http.MethodGet, "/api/groups/"+g.ID+"/activity?"+q, nil, alexCookie)
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("GET activity?%s = %d, want 422 (body=%s)", q, rec.Code, rec.Body.String())
		}
	}
}

func TestImportBatchItemsPaginationAndAuth(t *testing.T) {
	ctx := context.Background()
	h := newTestHarness(t, "development", true, auth.OAuthConfig{})
	alexCookie := h.sessionCookie(t, h.alex.ID)
	jordanCookie := h.sessionCookie(t, h.jordan.ID)

	g1 := mustCreateGroup(t, h, "Batch Group 1", []string{"sam@example.com"}, true, h.alex.ID)
	g2 := mustCreateGroup(t, h, "Batch Group 2", []string{"sam@example.com"}, true, h.alex.ID)

	draftID := db.NewID()
	now := db.NowRFC3339()
	if _, err := h.db.ExecContext(ctx, `
		INSERT INTO import_drafts (id, owner_user_id, target_group_id, source, parser_mode, filename_hint, warnings_json, created_at, updated_at)
		VALUES (?, ?, ?, 'splitwise', 'splitwise_json', 'big.json', '[]', ?, ?)
	`, draftID, h.alex.ID, g1.ID, now, now); err != nil {
		t.Fatalf("insert import_draft: %v", err)
	}

	// Insert 60 committed rows: 58 expenses (index 1 deleted), 1 refund, 1 settlement.
	var firstExpID string
	var deletedExpID string
	for i := 0; i < 60; i++ {
		rowID := db.NewID()
		month := 1 + (i / 28)
		day := 1 + (i % 28)
		rowDate := fmt.Sprintf("2026-%02d-%02d", month, day)
		switch i {
		case 58:
			refID := db.NewID()
			if _, err := h.db.ExecContext(ctx, `
				INSERT INTO refunds (id, group_id, expense_id, description, mode, status, amount_minor, currency, received_by_user_id, splits_json, refund_date, note, created_by, created_at, updated_at)
				VALUES (?, ?, ?, 'Imported Refund', 'proportional', 'confirmed', 500, 'USD', ?, '{}', ?, '', ?, ?, ?)
			`, refID, g1.ID, firstExpID, h.alex.ID, rowDate, h.alex.ID, now, now); err != nil {
				t.Fatalf("insert refund: %v", err)
			}
			if _, err := h.db.ExecContext(ctx, `
				INSERT INTO import_draft_rows (id, draft_id, row_index, row_date, payee, description, amount_minor, currency, is_refund, is_settlement, paid_by_user_id, fingerprint, selected, committed_at, committed_refund_id)
				VALUES (?, ?, ?, ?, '', 'Imported Refund', 500, 'USD', 1, 0, ?, ?, 0, ?, ?)
			`, rowID, draftID, i, rowDate, h.alex.ID, fmt.Sprintf("fp-%d", i), now, refID); err != nil {
				t.Fatalf("insert refund draft row: %v", err)
			}
		case 59:
			stID := db.NewID()
			if _, err := h.db.ExecContext(ctx, `
				INSERT INTO settlements (id, group_id, from_user_id, to_user_id, amount_minor, currency, method, note, settled_date, created_by, created_at)
				VALUES (?, ?, ?, ?, 1500, 'USD', 'venmo', '', ?, ?, ?)
			`, stID, g1.ID, h.sam.ID, h.alex.ID, rowDate, h.alex.ID, now); err != nil {
				t.Fatalf("insert settlement: %v", err)
			}
			if _, err := h.db.ExecContext(ctx, `
				INSERT INTO import_draft_rows (id, draft_id, row_index, row_date, payee, description, amount_minor, currency, is_refund, is_settlement, settlement_to_user_id, settlement_method, paid_by_user_id, fingerprint, selected, committed_at, committed_settlement_id)
				VALUES (?, ?, ?, ?, '', 'Payment', 1500, 'USD', 0, 1, ?, 'venmo', ?, ?, 0, ?, ?)
			`, rowID, draftID, i, rowDate, h.alex.ID, h.sam.ID, fmt.Sprintf("fp-%d", i), now, stID); err != nil {
				t.Fatalf("insert settlement draft row: %v", err)
			}
		default:
			expID := db.NewID()
			if i == 0 {
				firstExpID = expID
			}
			var deletedAt any
			if i == 1 {
				deletedAt = now
				deletedExpID = expID
			}
			if _, err := h.db.ExecContext(ctx, `
				INSERT INTO expenses (id, group_id, payee, description, icon, category, tags_json, metadata_json, expense_date, amount_minor, currency, paid_by_user_id, split_mode, created_by, created_at, updated_at, deleted_at)
				VALUES (?, ?, ?, ?, '', 'Other', '[]', '{}', ?, 1000, 'USD', ?, 'equal', ?, ?, ?, ?)
			`, expID, g1.ID, fmt.Sprintf("Payee %02d", i), fmt.Sprintf("Row %02d", i), rowDate, h.alex.ID, h.alex.ID, now, now, deletedAt); err != nil {
				t.Fatalf("insert expense %d: %v", i, err)
			}
			if _, err := h.db.ExecContext(ctx, `
				INSERT INTO import_draft_rows (id, draft_id, row_index, row_date, payee, description, amount_minor, currency, is_refund, is_settlement, paid_by_user_id, fingerprint, selected, committed_at, committed_expense_id)
				VALUES (?, ?, ?, ?, ?, ?, 1000, 'USD', 0, 0, ?, ?, 0, ?, ?)
			`, rowID, draftID, i, rowDate, fmt.Sprintf("Payee %02d", i), fmt.Sprintf("Row %02d", i), h.alex.ID, fmt.Sprintf("fp-%d", i), now, expID); err != nil {
				t.Fatalf("insert draft row %d: %v", i, err)
			}
		}
	}

	// Auth checks: 401 unauth, 403 non-member, 404 cross-group, 404 missing draft.
	if rec := h.doJSON(t, http.MethodGet, fmt.Sprintf("/api/groups/%s/import-batches/%s/items", g1.ID, draftID), nil, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauth batch items = %d, want 401", rec.Code)
	}
	if rec := h.doJSON(t, http.MethodGet, fmt.Sprintf("/api/groups/%s/import-batches/%s/items", g1.ID, draftID), nil, jordanCookie); rec.Code != http.StatusForbidden {
		t.Fatalf("non-member batch items = %d, want 403", rec.Code)
	}
	if rec := h.doJSON(t, http.MethodGet, fmt.Sprintf("/api/groups/%s/import-batches/%s/items", g2.ID, draftID), nil, alexCookie); rec.Code != http.StatusNotFound {
		t.Fatalf("cross-group batch items = %d, want 404", rec.Code)
	}
	if rec := h.doJSON(t, http.MethodGet, fmt.Sprintf("/api/groups/%s/import-batches/missing-id/items", g1.ID), nil, alexCookie); rec.Code != http.StatusNotFound {
		t.Fatalf("missing draft batch items = %d, want 404", rec.Code)
	}
	if rec := h.doJSON(t, http.MethodGet, fmt.Sprintf("/api/groups/%s/import-batches/%s/items?offset=-1", g1.ID, draftID), nil, alexCookie); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("negative offset = %d, want 422", rec.Code)
	}

	// Page across all 60 items (25, 25, 10) and verify order, status, refund expense_id, and zero dupes.
	type batchResp struct {
		Items      []api.ImportBatchItemPageDTO `json:"items"`
		TotalCount int                          `json:"total_count"`
		Offset     int                          `json:"offset"`
		Limit      int                          `json:"limit"`
		HasMore    bool                         `json:"has_more"`
	}
	seenIDs := map[string]bool{}
	prevDate := ""
	sawDeleted := false
	sawRefund := false
	sawSettlement := false
	for _, tc := range []struct {
		offset      int
		wantLen     int
		wantHasMore bool
	}{
		{0, 25, true},
		{25, 25, true},
		{50, 10, false},
	} {
		rec := h.doJSON(t, http.MethodGet, fmt.Sprintf("/api/groups/%s/import-batches/%s/items?limit=25&offset=%d", g1.ID, draftID, tc.offset), nil, alexCookie)
		if rec.Code != http.StatusOK {
			t.Fatalf("batch offset=%d = %d: %s", tc.offset, rec.Code, rec.Body.String())
		}
		var res batchResp
		if err := json.NewDecoder(rec.Body).Decode(&res); err != nil {
			t.Fatalf("decode offset=%d: %v", tc.offset, err)
		}
		if res.TotalCount != 60 || len(res.Items) != tc.wantLen || res.HasMore != tc.wantHasMore {
			t.Fatalf("offset=%d got total=%d len=%d has_more=%v", tc.offset, res.TotalCount, len(res.Items), res.HasMore)
		}
		for _, it := range res.Items {
			key := it.EntityType + ":" + it.ID
			if seenIDs[key] {
				t.Fatalf("duplicate batch item %s", key)
			}
			seenIDs[key] = true
			if it.Date < prevDate {
				t.Fatalf("expected row_date ASC, got %s after %s", it.Date, prevDate)
			}
			prevDate = it.Date
			if it.ID == deletedExpID {
				if !it.Deleted || it.Status != "deleted" {
					t.Fatalf("expected deleted expense status, got %+v", it)
				}
				sawDeleted = true
			}
			if it.EntityType == "refund" {
				if it.ExpenseID != firstExpID || it.Status != "live" {
					t.Fatalf("unexpected refund item: %+v", it)
				}
				sawRefund = true
			}
			if it.EntityType == "settlement" {
				if it.Status != "live" || it.Title != "Sam paid Alex (venmo)" {
					t.Fatalf("unexpected settlement item: %+v", it)
				}
				sawSettlement = true
			}
		}
	}
	if len(seenIDs) != 60 || !sawDeleted || !sawRefund || !sawSettlement {
		t.Fatalf("batch coverage: unique=%d deleted=%v refund=%v settlement=%v", len(seenIDs), sawDeleted, sawRefund, sawSettlement)
	}
}

func TestLinkableRecurringExpensesTruncationFlag(t *testing.T) {
	ctx := context.Background()
	h := newTestHarness(t, "development", true, auth.OAuthConfig{})
	alexCookie := h.sessionCookie(t, h.alex.ID)
	g := mustCreateGroup(t, h, "Linkable Truncation", []string{"sam@example.com"}, true, h.alex.ID)

	ruleRec := h.doJSON(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/recurring", g.ID), map[string]any{
		"payee":           "Comcast",
		"description":     "Internet",
		"amount_minor":    6500,
		"paid_by_user_id": h.alex.ID,
		"frequency":       "monthly",
		"day_of_month":    15,
		"next_run_date":   "2026-12-15",
		"split_mode":      "equal",
		"participants":    []string{h.alex.ID, h.sam.ID},
	}, alexCookie)
	if ruleRec.Code != http.StatusCreated {
		t.Fatalf("create recurring rule = %d: %s", ruleRec.Code, ruleRec.Body.String())
	}
	var rule api.RecurringRuleDTO
	if err := json.NewDecoder(ruleRec.Body).Decode(&rule); err != nil {
		t.Fatalf("decode rule: %v", err)
	}

	now := db.NowRFC3339()
	for i := 0; i < 55; i++ {
		expID := db.NewID()
		payee := fmt.Sprintf("Store %02d", i)
		if i < 2 {
			payee = "SpecialNeedle " + payee
		}
		if _, err := h.db.ExecContext(ctx, `
			INSERT INTO expenses (id, group_id, payee, description, icon, category, tags_json, metadata_json, expense_date, amount_minor, currency, paid_by_user_id, split_mode, created_by, created_at, updated_at)
			VALUES (?, ?, ?, 'Bill', '', 'Utilities', '[]', '{}', '2026-12-01', 1000, 'USD', ?, 'equal', ?, ?, ?)
		`, expID, g.ID, payee, h.alex.ID, h.alex.ID, now, now); err != nil {
			t.Fatalf("insert expense %d: %v", i, err)
		}
	}

	type linkResp struct {
		Expenses   []api.LinkableExpenseDTO `json:"expenses"`
		HasMore    bool                     `json:"has_more"`
		Truncated  bool                     `json:"truncated"`
		TotalCount int                      `json:"total_count"`
	}

	rec := h.doJSON(t, http.MethodGet, fmt.Sprintf("/api/groups/%s/recurring/%s/linkable-expenses", g.ID, rule.ID), nil, alexCookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("list linkable = %d: %s", rec.Code, rec.Body.String())
	}
	var all linkResp
	if err := json.NewDecoder(rec.Body).Decode(&all); err != nil {
		t.Fatalf("decode linkable: %v", err)
	}
	if len(all.Expenses) != 50 || !all.HasMore || !all.Truncated || all.TotalCount != 55 {
		t.Fatalf("expected 50/55 truncated, got len=%d has_more=%v truncated=%v total=%d", len(all.Expenses), all.HasMore, all.Truncated, all.TotalCount)
	}

	rec = h.doJSON(t, http.MethodGet, fmt.Sprintf("/api/groups/%s/recurring/%s/linkable-expenses?q=SpecialNeedle", g.ID, rule.ID), nil, alexCookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("list linkable filtered = %d: %s", rec.Code, rec.Body.String())
	}
	var filtered linkResp
	if err := json.NewDecoder(rec.Body).Decode(&filtered); err != nil {
		t.Fatalf("decode filtered linkable: %v", err)
	}
	if len(filtered.Expenses) != 2 || filtered.HasMore || filtered.Truncated || filtered.TotalCount != 2 {
		t.Fatalf("expected 2/2 non-truncated, got len=%d has_more=%v truncated=%v total=%d", len(filtered.Expenses), filtered.HasMore, filtered.Truncated, filtered.TotalCount)
	}
}

func TestPaginationEdgeCasesAndAuth(t *testing.T) {
	ctx := context.Background()
	h := newTestHarness(t, "development", true, auth.OAuthConfig{})
	alexCookie := h.sessionCookie(t, h.alex.ID)
	jordanCookie := h.sessionCookie(t, h.jordan.ID)

	// 1. Auth denials (401/403) on /ledger and /activity.
	gAuth := mustCreateGroup(t, h, "Auth Group", []string{"sam@example.com"}, true, h.alex.ID)
	for _, path := range []string{
		fmt.Sprintf("/api/groups/%s/ledger?include_settled=true", gAuth.ID),
		fmt.Sprintf("/api/groups/%s/activity", gAuth.ID),
	} {
		if rec := h.doJSON(t, http.MethodGet, path, nil, nil); rec.Code != http.StatusUnauthorized {
			t.Fatalf("unauth GET %s = %d, want 401", path, rec.Code)
		}
		if rec := h.doJSON(t, http.MethodGet, path, nil, jordanCookie); rec.Code != http.StatusForbidden {
			t.Fatalf("non-member GET %s = %d, want 403", path, rec.Code)
		}
	}

	// 2. Unknown fields in settled_cursor -> 422.
	// {"before_seq":1,"extra":99} base64url-encoded:
	badCursor := "eyJiZWZvcmVfc2VxIjoxLCJleHRyYSI6OTl9"
	if rec := h.doJSON(t, http.MethodGet, fmt.Sprintf("/api/groups/%s/ledger?include_settled=true&settled_cursor=%s", gAuth.ID, badCursor), nil, alexCookie); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("unknown field settled_cursor = %d, want 422 (body=%s)", rec.Code, rec.Body.String())
	}

	// 3. Former member name search (absent from summary/after_json) + tz=Local rejection + non-UTC cursor normalization.
	formerID := "user-former-search-1"
	if _, err := h.db.ExecContext(ctx, `
		INSERT INTO users (id, email, name, is_stub, created_at)
		VALUES (?, 'ghost@example.com', 'Quinn Departed', 0, '2026-01-01T00:00:00.000000Z')
	`, formerID); err != nil {
		t.Fatalf("insert former user: %v", err)
	}
	if _, err := h.db.ExecContext(ctx, `
		INSERT INTO activity_logs (id, group_id, entity_type, entity_id, action, actor_user_id, summary, before_json, after_json, created_at)
		VALUES
			('edge-act-1', ?, 'expense', 'e1', 'created', ?, 'Recorded groceries', NULL, '{}', '2026-12-05T10:00:00.000000Z'),
			('edge-act-2', ?, 'expense', 'e2', 'created', ?, 'Recorded coffee', NULL, '{}', '2026-12-05T08:00:00.000000Z')
	`, gAuth.ID, formerID, gAuth.ID, h.alex.ID); err != nil {
		t.Fatalf("insert edge activity logs: %v", err)
	}
	rec := h.doJSON(t, http.MethodGet, fmt.Sprintf("/api/groups/%s/activity?q=%s", gAuth.ID, url.QueryEscape("quinn departed")), nil, alexCookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("former member q search = %d: %s", rec.Code, rec.Body.String())
	}
	var formerRes struct {
		Activities []api.ActivityLogDTO `json:"activities"`
		TotalCount int                  `json:"total_count"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&formerRes); err != nil {
		t.Fatalf("decode former search: %v", err)
	}
	if formerRes.TotalCount != 1 || formerRes.Activities[0].ID != "edge-act-1" {
		t.Fatalf("expected edge-act-1 when searching former actor name, got total=%d rows=%+v", formerRes.TotalCount, formerRes.Activities)
	}
	if rec := h.doJSON(t, http.MethodGet, fmt.Sprintf("/api/groups/%s/activity?tz=Local", gAuth.ID), nil, alexCookie); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("tz=Local = %d, want 422 (body=%s)", rec.Code, rec.Body.String())
	}
	// Non-UTC RFC3339 cursor equivalent to 2026-12-05T10:00:00Z must cleanly return only edge-act-2 (08:00Z).
	nonUTCCursor := url.QueryEscape("2026-12-05T12:00:00+02:00")
	rec = h.doJSON(t, http.MethodGet, fmt.Sprintf("/api/groups/%s/activity?before_created_at=%s&before_id=edge-act-1", gAuth.ID, nonUTCCursor), nil, alexCookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("non-UTC cursor = %d: %s", rec.Code, rec.Body.String())
	}
	var normRes struct {
		Activities []api.ActivityLogDTO `json:"activities"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&normRes); err != nil {
		t.Fatalf("decode non-UTC cursor response: %v", err)
	}
	if len(normRes.Activities) != 1 || normRes.Activities[0].ID != "edge-act-2" {
		t.Fatalf("expected edge-act-2 with normalized non-UTC cursor, got %+v", normRes.Activities)
	}

	// 4. Settled ledger: older cycle C1 + huge cycle C2 (WithinSeq resume -> C1) + orphan/non-caller settled items.
	gMix := mustCreateGroup(t, h, "Mix Cycles And Orphans", []string{"sam@example.com", "jordan@example.com"}, true, h.alex.ID)
	// C1 (older caller cycle: 1 expense + 1 closing settlement).
	mustCreateExpense(t, h, gMix.ID, h.alex.ID, map[string]any{
		"description":     "C1 Old Expense",
		"expense_date":    "2026-09-01",
		"amount_minor":    2000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
		"participants":    []string{h.alex.ID, h.sam.ID},
	})
	if rec := h.doJSON(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/settlements", gMix.ID), map[string]any{
		"from_user_id": h.sam.ID,
		"to_user_id":   h.alex.ID,
		"amount_minor": 1000,
		"method":       "venmo",
		"settled_date": "2026-09-02",
	}, alexCookie); rec.Code != http.StatusCreated {
		t.Fatalf("settle C1 = %d: %s", rec.Code, rec.Body.String())
	}
	// C2 (huge caller cycle: 5 expenses + 1 closing settlement, paged with settled_items_limit=3).
	for i := 1; i <= 5; i++ {
		mustCreateExpense(t, h, gMix.ID, h.alex.ID, map[string]any{
			"description":     fmt.Sprintf("C2 Expense %d", i),
			"expense_date":    fmt.Sprintf("2026-10-%02d", i),
			"amount_minor":    200,
			"paid_by_user_id": h.alex.ID,
			"split_mode":      "equal",
			"participants":    []string{h.alex.ID, h.sam.ID},
		})
	}
	if rec := h.doJSON(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/settlements", gMix.ID), map[string]any{
		"from_user_id": h.sam.ID,
		"to_user_id":   h.alex.ID,
		"amount_minor": 500,
		"method":       "bank",
		"settled_date": "2026-10-10",
	}, alexCookie); rec.Code != http.StatusCreated {
		t.Fatalf("settle C2 = %d: %s", rec.Code, rec.Body.String())
	}
	// Non-caller settled expenses (Sam & Jordan only, settled by Jordan) -> appear in Alex's orphan section.
	for i := 1; i <= 3; i++ {
		mustCreateExpense(t, h, gMix.ID, h.sam.ID, map[string]any{
			"description":     fmt.Sprintf("Orphan %d", i),
			"expense_date":    fmt.Sprintf("2026-11-%02d", i),
			"amount_minor":    400,
			"paid_by_user_id": h.sam.ID,
			"split_mode":      "equal",
			"participants":    []string{h.sam.ID, h.jordan.ID},
		})
	}
	if rec := h.doJSON(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/settlements", gMix.ID), map[string]any{
		"from_user_id": h.jordan.ID,
		"to_user_id":   h.sam.ID,
		"amount_minor": 600,
		"method":       "zelle",
		"settled_date": "2026-11-10",
	}, jordanCookie); rec.Code != http.StatusCreated {
		t.Fatalf("settle orphan = %d: %s", rec.Code, rec.Body.String())
	}

	seenMixItems := map[string]bool{}
	seenMixSts := map[string]bool{}
	cursor := ""
	pages := 0
	for {
		pages++
		path := fmt.Sprintf("/api/groups/%s/ledger?include_settled=true&settled_items_limit=3", gMix.ID)
		if cursor != "" {
			path += "&settled_cursor=" + url.QueryEscape(cursor)
		}
		rec := h.doJSON(t, http.MethodGet, path, nil, alexCookie)
		if rec.Code != http.StatusOK {
			t.Fatalf("mix page %d = %d: %s", pages, rec.Code, rec.Body.String())
		}
		var page api.LedgerResponse
		if err := json.NewDecoder(rec.Body).Decode(&page); err != nil {
			t.Fatalf("decode mix page %d: %v", pages, err)
		}
		if len(page.SettledItems)+len(page.SettledSettlements) > 3 {
			t.Fatalf("mix page %d exceeded row budget 3: items=%d sts=%d", pages, len(page.SettledItems), len(page.SettledSettlements))
		}
		for _, it := range page.SettledItems {
			if seenMixItems[it.SnapshotID] {
				t.Fatalf("duplicate mix item %s on page %d", it.SnapshotID, pages)
			}
			seenMixItems[it.SnapshotID] = true
		}
		for _, st := range page.SettledSettlements {
			if seenMixSts[st.ID] {
				t.Fatalf("duplicate mix settlement %s on page %d", st.ID, pages)
			}
			seenMixSts[st.ID] = true
		}
		if !page.SettledHasMore {
			break
		}
		cursor = page.SettledNextCursor
		if pages > 10 {
			t.Fatalf("too many mix pages")
		}
	}
	// Expect C1 (1 exp + 1 st) + C2 (5 exp + 1 st) + Orphan (3 exp + 1 st) = 9 items, 3 settlements.
	if len(seenMixItems) != 9 || len(seenMixSts) != 3 {
		t.Fatalf("mix coverage: items=%d (want 9) sts=%d (want 3) across %d pages", len(seenMixItems), len(seenMixSts), pages)
	}

	// 5. Import batch items: limit=201/-1 -> 422, status="missing", and cross-group LEFT JOIN isolation.
	gOther := mustCreateGroup(t, h, "Other Group", []string{"sam@example.com"}, true, h.alex.ID)
	otherExp := mustCreateExpense(t, h, gOther.ID, h.alex.ID, map[string]any{
		"description":     "Secret Other Group Expense",
		"expense_date":    "2026-12-01",
		"amount_minor":    9999,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
		"participants":    []string{h.alex.ID, h.sam.ID},
	})
	draftID := db.NewID()
	now := db.NowRFC3339()
	if _, err := h.db.ExecContext(ctx, `
		INSERT INTO import_drafts (id, owner_user_id, target_group_id, source, parser_mode, filename_hint, warnings_json, created_at, updated_at)
		VALUES (?, ?, ?, 'splitwise', 'splitwise_json', 'edge.json', '[]', ?, ?)
	`, draftID, h.alex.ID, gAuth.ID, now, now); err != nil {
		t.Fatalf("insert edge draft: %v", err)
	}
	// Row 0: committed_expense_id is NULL (missing).
	// Row 1: committed_expense_id points to an expense in gOther (must NOT leak title/amount across groups).
	if _, err := h.db.ExecContext(ctx, `
		INSERT INTO import_draft_rows (id, draft_id, row_index, row_date, payee, description, amount_minor, currency, is_refund, is_settlement, paid_by_user_id, fingerprint, selected, committed_at, committed_expense_id)
		VALUES
			(?, ?, 0, '2026-12-01', 'Ghost Shop', 'Removed row', 500, 'USD', 0, 0, ?, 'fp-edge-0', 0, ?, NULL),
			(?, ?, 1, '2026-12-02', 'Draft Payee', 'Cross-group ref', 700, 'USD', 0, 0, ?, 'fp-edge-1', 0, ?, ?)
	`, db.NewID(), draftID, h.alex.ID, now, db.NewID(), draftID, h.alex.ID, now, otherExp.ID); err != nil {
		t.Fatalf("insert edge draft rows: %v", err)
	}
	for _, q := range []string{"limit=201", "limit=-1"} {
		if rec := h.doJSON(t, http.MethodGet, fmt.Sprintf("/api/groups/%s/import-batches/%s/items?%s", gAuth.ID, draftID, q), nil, alexCookie); rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("batch items?%s = %d, want 422", q, rec.Code)
		}
	}
	rec = h.doJSON(t, http.MethodGet, fmt.Sprintf("/api/groups/%s/import-batches/%s/items", gAuth.ID, draftID), nil, alexCookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("edge batch items = %d: %s", rec.Code, rec.Body.String())
	}
	var edgeBatch struct {
		Items []api.ImportBatchItemPageDTO `json:"items"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&edgeBatch); err != nil {
		t.Fatalf("decode edge batch: %v", err)
	}
	if len(edgeBatch.Items) != 2 {
		t.Fatalf("edge batch len = %d, want 2", len(edgeBatch.Items))
	}
	if edgeBatch.Items[0].Status != "missing" || edgeBatch.Items[0].Deleted {
		t.Fatalf("row 0 expected status=missing deleted=false, got %+v", edgeBatch.Items[0])
	}
	if edgeBatch.Items[1].Status != "missing" || edgeBatch.Items[1].Title == "Secret Other Group Expense" || edgeBatch.Items[1].AmountMinor != 700 {
		t.Fatalf("row 1 leaked cross-group expense: %+v", edgeBatch.Items[1])
	}
}
