package api

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestMCPDeleteSettlementWindowAndUndo(t *testing.T) {
	ctx := context.Background()
	h := newMCPTestHarness(t, []string{"alex@example.com", "sam@example.com"}, nil, 40)
	groupID := mustCreateGroup(t, h, h.alex.ID, "Household", "USD", []string{h.sam.ID})
	privateGroup := mustCreateGroup(t, h, h.sam.ID, "Sam Private", "USD", nil)

	oldDate := time.Now().UTC().AddDate(0, 0, -60).Format("2006-01-02")
	midDate := time.Now().UTC().AddDate(0, 0, -10).Format("2006-01-02")
	recentDate := time.Now().UTC().AddDate(0, 0, -2).Format("2006-01-02")

	// 1. Partial settlement (0 checkpoints) undone cleanly.
	mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Dinner",
		"expense_date":    recentDate,
		"amount_minor":    10000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
	})
	partialRes, partialBody := h.callTool(t, h.alexToken, "record_settlement", map[string]any{
		"group_id":    groupID,
		"from_member": "Sam",
		"to_member":   "Alex",
		"amount":      "20.00",
		"date":        recentDate,
	})
	if partialRes.IsError {
		t.Fatalf("record partial settlement failed: %+v", partialBody)
	}
	partialID := partialBody["id"].(string)

	undoPartialRes, undoPartialBody := h.callTool(t, h.alexToken, "delete_settlement", map[string]any{
		"group_id":      groupID,
		"settlement_id": partialID,
	})
	if undoPartialRes.IsError || undoPartialBody["status"] != "deleted" {
		t.Fatalf("delete_settlement partial failed: isError=%v body=%+v", undoPartialRes.IsError, undoPartialBody)
	}
	sumAfterPartial, sumBodyPartial := h.callTool(t, h.alexToken, "get_group_summary", map[string]any{"group_id": groupID})
	if sumAfterPartial.IsError || int64(sumBodyPartial["your_balance_minor"].(float64)) != 5000 {
		t.Fatalf("expected balance restored to +5000 after undoing partial settlement, got %+v", sumBodyPartial)
	}

	// 2. Full settlement (with checkpoints) undone cleanly, removing checkpoints and logging settlement_deleted.
	fullRes, fullBody := h.callTool(t, h.alexToken, "record_settlement", map[string]any{
		"group_id":    groupID,
		"from_member": "Sam",
		"to_member":   "Alex",
		"amount":      "50.00",
		"date":        recentDate,
	})
	if fullRes.IsError {
		t.Fatalf("record full settlement failed: %+v", fullBody)
	}
	fullID := fullBody["id"].(string)
	undoFullRes, undoFullBody := h.callTool(t, h.alexToken, "delete_settlement", map[string]any{
		"group_id":      groupID,
		"settlement_id": fullID,
	})
	if undoFullRes.IsError || undoFullBody["status"] != "deleted" {
		t.Fatalf("delete_settlement full failed: isError=%v body=%+v", undoFullRes.IsError, undoFullBody)
	}
	if len(undoFullBody["removed_checkpoints"].([]any)) == 0 {
		t.Fatalf("expected removed_checkpoints non-empty for full settlement undo: %+v", undoFullBody)
	}
	cps, err := h.queries.ListGroupCheckpoints(ctx, groupID)
	if err != nil || len(cps) != 0 {
		t.Fatalf("expected 0 checkpoints after undoing sole full settlement, got %d (err=%v)", len(cps), err)
	}
	sumAfterFull, sumBodyFull := h.callTool(t, h.alexToken, "get_group_summary", map[string]any{"group_id": groupID})
	if sumAfterFull.IsError || int64(sumBodyFull["your_balance_minor"].(float64)) != 5000 {
		t.Fatalf("expected balance restored to +5000 after undoing full settlement, got %+v", sumBodyFull)
	}

	// 3. Old historical checkpoint (>40d) rejected with outside_mcp_window once a newer checkpoint exists;
	// while an older (>40d) checkpoint that IS the caller's latest checkpoint (open-cycle boundary) is allowed.
	g2 := mustCreateGroup(t, h, h.alex.ID, "History Group", "USD", []string{h.sam.ID})
	mustCreateExpense(t, h, h.alex.ID, g2, map[string]any{
		"payee":           "Old Trip",
		"expense_date":    oldDate,
		"amount_minor":    6000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
	})
	oldStRes, oldStBody := h.callTool(t, h.alexToken, "record_settlement", map[string]any{
		"group_id":    g2,
		"from_member": "Sam",
		"to_member":   "Alex",
		"amount":      "30.00",
		"date":        oldDate,
		"note":        "Secret Historical Settlement Note",
	})
	if oldStRes.IsError {
		t.Fatalf("seed old settlement failed: %+v", oldStBody)
	}
	oldStID := oldStBody["id"].(string)
	// Backdate settlement created_at and user_checkpoints created_at to 60 days ago.
	oldCreatedTS := time.Now().UTC().AddDate(0, 0, -60).Format(time.RFC3339)
	if _, err := h.srvDB.ExecContext(ctx, `UPDATE settlements SET created_at = ? WHERE id = ?`, oldCreatedTS, oldStID); err != nil {
		t.Fatalf("backdate settlement: %v", err)
	}
	if _, err := h.srvDB.ExecContext(ctx, `UPDATE user_checkpoints SET created_at = ? WHERE settlement_id = ?`, oldCreatedTS, oldStID); err != nil {
		t.Fatalf("backdate checkpoints: %v", err)
	}

	// Add a second recent expense & settlement so oldStID is no longer the caller's latest checkpoint.
	mustCreateExpense(t, h, h.alex.ID, g2, map[string]any{
		"payee":           "Mid Dinner",
		"expense_date":    midDate,
		"amount_minor":    4000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
	})
	midStRes, midStBody := h.callTool(t, h.alexToken, "record_settlement", map[string]any{
		"group_id":    g2,
		"from_member": "Sam",
		"to_member":   "Alex",
		"amount":      "20.00",
		"date":        midDate,
	})
	if midStRes.IsError {
		t.Fatalf("seed mid settlement failed: %+v", midStBody)
	}
	midStID := midStBody["id"].(string)

	// Trying to delete oldStID (outside rolling window AND superseded by midStID) returns outside_mcp_window with zero leakage.
	outRes, outBody := h.callTool(t, h.alexToken, "delete_settlement", map[string]any{
		"group_id":      g2,
		"settlement_id": oldStID,
	})
	if !outRes.IsError || outBody["error"] != "outside_mcp_window" || outBody["url"] == "" {
		t.Fatalf("expected outside_mcp_window for old historical settlement, got isError=%v body=%+v", outRes.IsError, outBody)
	}
	if strings.Contains(outRes.Content[0].Text, "Secret Historical Settlement Note") {
		t.Fatalf("delete_settlement leaked out-of-window settlement note: %s", outRes.Content[0].Text)
	}

	// Add a third recent settlement so midStID (in-window) has a newer checkpoint -> conflict.
	mustCreateExpense(t, h, h.alex.ID, g2, map[string]any{
		"payee":           "Recent Lunch",
		"expense_date":    recentDate,
		"amount_minor":    2000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
	})
	recentStRes, recentStBody := h.callTool(t, h.alexToken, "record_settlement", map[string]any{
		"group_id":    g2,
		"from_member": "Sam",
		"to_member":   "Alex",
		"amount":      "10.00",
		"date":        recentDate,
	})
	if recentStRes.IsError {
		t.Fatalf("seed recent settlement failed: %+v", recentStBody)
	}
	recentStID := recentStBody["id"].(string)

	confRes, confBody := h.callTool(t, h.alexToken, "delete_settlement", map[string]any{
		"group_id":      g2,
		"settlement_id": midStID,
	})
	if !confRes.IsError || confBody["error"] != "conflict" {
		t.Fatalf("expected conflict when deleting older in-window checkpoint, got isError=%v body=%+v", confRes.IsError, confBody)
	}

	// Undo recentStID and midStID cleanly -> now oldStID IS the caller's latest checkpoint (open-cycle boundary), so deleting it succeeds!
	for _, id := range []string{recentStID, midStID, oldStID} {
		r, b := h.callTool(t, h.alexToken, "delete_settlement", map[string]any{
			"group_id":      g2,
			"settlement_id": id,
		})
		if r.IsError || b["status"] != "deleted" {
			t.Fatalf("expected sequential undo of %s to succeed, got isError=%v body=%+v", id, r.IsError, b)
		}
	}

	// 4. Cross-group settlement ID (real settlement in a separate group) returns not_found with zero leakage.
	casey := seedInternalTestUser(t, ctx, h.queries, "u_casey_st", "casey@example.com", "Casey", "")
	samCaseyGroup := mustCreateGroup(t, h, h.sam.ID, "Sam Casey Group", "USD", []string{casey.ID})
	mustCreateExpense(t, h, h.sam.ID, samCaseyGroup, map[string]any{
		"payee":           "Sam Casey Trip",
		"expense_date":    recentDate,
		"amount_minor":    4000,
		"paid_by_user_id": h.sam.ID,
		"split_mode":      "equal",
		"participants":    []string{h.sam.ID, casey.ID},
	})
	otherStID := mustSettle(t, h, h.sam.ID, samCaseyGroup, casey.ID, h.sam.ID, 2000, recentDate)
	notFoundRes, notFoundBody := h.callTool(t, h.alexToken, "delete_settlement", map[string]any{
		"group_id":      groupID,
		"settlement_id": otherStID,
	})
	if !notFoundRes.IsError || notFoundBody["error"] != "not_found" {
		t.Fatalf("expected not_found for cross-group settlement_id, got isError=%v body=%+v", notFoundRes.IsError, notFoundBody)
	}
	_ = privateGroup
}

func TestMCPListSettlements(t *testing.T) {
	ctx := context.Background()
	h := newMCPTestHarness(t, []string{"alex@example.com", "sam@example.com"}, nil, 40)

	// Create a third member so member filtering distinguishes between participants.
	taylor := seedInternalTestUser(t, ctx, h.queries, "u_taylor", "taylor@example.com", "Taylor", "")
	groupID := mustCreateGroup(t, h, h.alex.ID, "Household", "USD", []string{h.sam.ID, taylor.ID})
	privateGroup := mustCreateGroup(t, h, h.sam.ID, "Sam Private", "USD", nil)

	// 1. Verify list_settlements appears in tools/list under ledger:read.
	_, roTok := seedOAuthGrant(t, h.queries, h.clientID, h.alex.ID, "ledger:read", time.Now().UTC().Add(time.Hour))
	roRec := h.postMCP(t, roTok, "2025-11-25", map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "tools/list",
	}, nil)
	if roRec.Code != http.StatusOK || !strings.Contains(roRec.Body.String(), `"list_settlements"`) {
		t.Fatalf("expected list_settlements in ledger:read tools/list: HTTP %d body=%s", roRec.Code, roRec.Body.String())
	}

	now := time.Now().UTC()
	d80 := now.AddDate(0, 0, -80).Format("2006-01-02")
	d60 := now.AddDate(0, 0, -60).Format("2006-01-02")
	d50 := now.AddDate(0, 0, -50).Format("2006-01-02")
	d20 := now.AddDate(0, 0, -20).Format("2006-01-02")
	d10 := now.AddDate(0, 0, -10).Format("2006-01-02")

	// Expense 1 (Alex pays $100 for Alex+Sam) settled by stOld (80d ago) -> later closed by stLatestCP (60d ago).
	_ = mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Old Rent 1",
		"expense_date":    d80,
		"amount_minor":    10000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
		"participants":    []string{h.alex.ID, h.sam.ID},
	})
	stOld := mustSettle(t, h, h.alex.ID, groupID, h.sam.ID, h.alex.ID, 5000, d80)
	if _, err := h.srvDB.ExecContext(ctx, `UPDATE settlements SET created_at = ? WHERE id = ?`, d80+"T12:00:00Z", stOld); err != nil {
		t.Fatalf("backdate stOld created_at: %v", err)
	}

	// Expense 2 (Alex pays $60 for Alex+Sam) settled by stLatestCP (60d ago, older than rolling 40d cutoff).
	_ = mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Old Rent 2",
		"expense_date":    d60,
		"amount_minor":    6000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
		"participants":    []string{h.alex.ID, h.sam.ID},
	})
	stLatestCP := mustSettle(t, h, h.alex.ID, groupID, h.sam.ID, h.alex.ID, 3000, d60)
	if _, err := h.srvDB.ExecContext(ctx, `UPDATE settlements SET created_at = ? WHERE id = ?`, d60+"T12:00:00Z", stLatestCP); err != nil {
		t.Fatalf("backdate stLatestCP created_at: %v", err)
	}

	// Open/partial settlement (50d ago, older than rolling 40d cutoff, NOT settled by any checkpoint).
	_ = mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Shared Dinner",
		"expense_date":    d50,
		"amount_minor":    10000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
		"participants":    []string{h.alex.ID, h.sam.ID},
	})
	stOpen := mustSettle(t, h, h.alex.ID, groupID, h.sam.ID, h.alex.ID, 1000, d50)

	// Recent settlements between Sam and Taylor (for member filtering + tie-break pagination + FX metadata).
	stTaylor := mustSettle(t, h, h.sam.ID, groupID, taylor.ID, h.sam.ID, 2500, d20)
	if _, err := h.srvDB.ExecContext(ctx, `
		UPDATE settlements
		SET original_amount_minor = 3750, original_currency = 'JPY', fx_rate = '150.0000', fx_rate_date = ?, fx_source = 'frankfurter_v2'
		WHERE id = ?`, d20, stTaylor); err != nil {
		t.Fatalf("update settlement FX columns: %v", err)
	}

	// Two settlements on d10 with identical created_at to test deterministic id DESC tie-breaking.
	stTieA := "st_tie_a"
	stTieB := "st_tie_b"
	tieTS := "2026-06-01T12:00:00Z"
	for _, id := range []string{stTieA, stTieB} {
		if _, err := h.srvDB.ExecContext(ctx, `
			INSERT INTO settlements (id, group_id, from_user_id, to_user_id, amount_minor, method, note, settled_date, created_by, created_at, currency)
			VALUES (?, ?, ?, ?, 500, 'bank', 'tie test', ?, ?, ?, 'USD')`,
			id, groupID, h.sam.ID, h.alex.ID, d10, h.alex.ID, tieTS); err != nil {
			t.Fatalf("insert tie settlement %s: %v", id, err)
		}
	}

	// Find caller's latest checkpoint ID for deep link verification.
	var latestCPID string
	if err := h.srvDB.QueryRowContext(ctx, `
		SELECT user_checkpoint_id FROM settlement_user_checkpoints
		WHERE settlement_id = ? AND user_id = ?`, stLatestCP, h.alex.ID).Scan(&latestCPID); err != nil {
		t.Fatalf("query latest checkpoint for stLatestCP: %v", err)
	}

	// 2. Unfiltered list_settlements enforces Section 7.6 visibility strictly.
	res, body := h.callTool(t, roTok, "list_settlements", map[string]any{
		"group_id": groupID,
		"limit":    25,
	})
	if res.IsError {
		t.Fatalf("list_settlements failed: %+v", body)
	}
	if _, ok := body["mcp_window"].(map[string]any); !ok {
		t.Fatalf("expected mcp_window metadata in list_settlements: %+v", body)
	}
	sts := body["settlements"].([]any)
	byID := make(map[string]map[string]any, len(sts))
	order := make([]string, 0, len(sts))
	for _, raw := range sts {
		m := raw.(map[string]any)
		id := m["id"].(string)
		byID[id] = m
		order = append(order, id)
	}
	if _, leaked := byID[stOld]; leaked {
		t.Fatalf("older settled settlement %s leaked despite being outside rolling window and not latest checkpoint", stOld)
	}
	if got := byID[stLatestCP]; got == nil || got["is_latest_checkpoint"] != true || got["settled"] != true {
		t.Fatalf("expected latest checkpoint %s visible with settled=true, is_latest_checkpoint=true, got %+v", stLatestCP, got)
	} else {
		wantURL := testMCPPublicURL + "/groups/" + groupID + "/settlements/" + latestCPID
		if got["url"] != wantURL {
			t.Fatalf("latest checkpoint url = %v, want %q", got["url"], wantURL)
		}
	}
	if got := byID[stOpen]; got == nil || got["settled"] != false || got["is_latest_checkpoint"] != false {
		t.Fatalf("expected open settlement %s visible with settled=false, got %+v", stOpen, got)
	} else {
		wantLedger := testMCPPublicURL + "/groups/" + groupID + "/ledger"
		if got["url"] != wantLedger {
			t.Fatalf("open settlement url = %v, want %q", got["url"], wantLedger)
		}
	}
	if got := byID[stTaylor]; got == nil {
		t.Fatalf("expected FX settlement %s visible", stTaylor)
	} else {
		if int64(got["original_amount_minor"].(float64)) != 3750 ||
			got["original_currency"] != "JPY" ||
			got["original_amount_formatted"] != "¥3,750" ||
			got["fx_rate"] != "150.0000" ||
			got["fx_rate_date"] != d20 ||
			got["fx_source"] != "frankfurter_v2" {
			t.Fatalf("unexpected FX metadata on settlement: %+v", got)
		}
	}
	if _, hasFX := byID[stOpen]["original_amount_minor"]; hasFX {
		t.Fatalf("expected FX fields omitted on non-FX settlement: %+v", byID[stOpen])
	}
	// Verify descending sort with id DESC tie-break: st_tie_b, st_tie_a, stTaylor, stOpen, stLatestCP.
	wantOrder := []string{stTieB, stTieA, stTaylor, stOpen, stLatestCP}
	if strings.Join(order, ",") != strings.Join(wantOrder, ",") {
		t.Fatalf("sort order = %v, want %v", order, wantOrder)
	}

	// 3. Cursor pagination with limit=1 splits right across the equal-date/equal-created_at tie-break pair.
	var walked []string
	cursor := ""
	for page := 0; page < len(wantOrder); page++ {
		args := map[string]any{"group_id": groupID, "limit": 1}
		if cursor != "" {
			args["cursor"] = cursor
		}
		pRes, pBody := h.callTool(t, roTok, "list_settlements", args)
		if pRes.IsError {
			t.Fatalf("paginated list_settlements page %d failed: %+v", page, pBody)
		}
		if int(pBody["total_count"].(float64)) != len(wantOrder) {
			t.Fatalf("page %d total_count = %v, want %d", page, pBody["total_count"], len(wantOrder))
		}
		pageRows := pBody["settlements"].([]any)
		if len(pageRows) != 1 {
			t.Fatalf("page %d len = %d, want 1", page, len(pageRows))
		}
		walked = append(walked, pageRows[0].(map[string]any)["id"].(string))
		wantMore := page < len(wantOrder)-1
		if pBody["has_more"].(bool) != wantMore {
			t.Fatalf("page %d has_more = %v, want %v", page, pBody["has_more"], wantMore)
		}
		if !wantMore {
			if nc, _ := pBody["next_cursor"].(string); nc != "" {
				t.Fatalf("final page next_cursor = %q, want empty", nc)
			}
			break
		}
		cursor = pBody["next_cursor"].(string)
	}
	if strings.Join(walked, ",") != strings.Join(wantOrder, ",") {
		t.Fatalf("cursor walk = %v, want %v", walked, wantOrder)
	}

	extractIDs := func(body map[string]any) string {
		var ids []string
		for _, raw := range body["settlements"].([]any) {
			ids = append(ids, raw.(map[string]any)["id"].(string))
		}
		return strings.Join(ids, ",")
	}

	// 4. Member filters: "me" excludes Sam<->Taylor; "Taylor" returns only stTaylor; "Sam" matches both directions; invalid errors.
	meRes, meBody := h.callTool(t, roTok, "list_settlements", map[string]any{
		"group_id": groupID,
		"member":   "me",
	})
	if meRes.IsError {
		t.Fatalf("member=me failed: %+v", meBody)
	}
	if got := extractIDs(meBody); got != strings.Join([]string{stTieB, stTieA, stOpen, stLatestCP}, ",") {
		t.Fatalf("member=me ids = %s, want %v", got, []string{stTieB, stTieA, stOpen, stLatestCP})
	}
	tayRes, tayBody := h.callTool(t, roTok, "list_settlements", map[string]any{
		"group_id": groupID,
		"member":   "Taylor",
	})
	if tayRes.IsError || extractIDs(tayBody) != stTaylor {
		t.Fatalf("member=Taylor unexpected result: isError=%v body=%+v", tayRes.IsError, tayBody)
	}
	samRes, samBody := h.callTool(t, roTok, "list_settlements", map[string]any{
		"group_id": groupID,
		"member":   "Sam",
	})
	if samRes.IsError || extractIDs(samBody) != strings.Join(wantOrder, ",") {
		t.Fatalf("member=Sam unexpected result: isError=%v body=%+v", samRes.IsError, samBody)
	}
	badMemRes, badMemBody := h.callTool(t, roTok, "list_settlements", map[string]any{
		"group_id": groupID,
		"member":   "NobodyHere",
	})
	if !badMemRes.IsError || badMemBody["error"] != "validation_error" {
		t.Fatalf("invalid member expected validation_error, got isError=%v body=%+v", badMemRes.IsError, badMemBody)
	}

	// 5. Date filters & invalid date range.
	dfRes, dfBody := h.callTool(t, roTok, "list_settlements", map[string]any{
		"group_id":  groupID,
		"date_from": d20,
		"date_to":   d10,
	})
	if dfRes.IsError || extractIDs(dfBody) != strings.Join([]string{stTieB, stTieA, stTaylor}, ",") {
		t.Fatalf("date range filter unexpected: isError=%v body=%+v", dfRes.IsError, dfBody)
	}
	badRangeRes, badRangeBody := h.callTool(t, roTok, "list_settlements", map[string]any{
		"group_id":  groupID,
		"date_from": d10,
		"date_to":   d20,
	})
	if !badRangeRes.IsError || badRangeBody["error"] != "validation_error" {
		t.Fatalf("invalid date range expected validation_error, got isError=%v body=%+v", badRangeRes.IsError, badRangeBody)
	}

	// 6. Write-only token rejected with insufficient_scope; non-member rejected with forbidden.
	_, woTok := seedOAuthGrant(t, h.queries, h.clientID, h.alex.ID, "ledger:write", time.Now().UTC().Add(time.Hour))
	woRes, woBody := h.callTool(t, woTok, "list_settlements", map[string]any{
		"group_id": groupID,
	})
	if !woRes.IsError || woBody["error"] != "insufficient_scope" {
		t.Fatalf("write-only token expected insufficient_scope, got isError=%v body=%+v", woRes.IsError, woBody)
	}
	forbRes, forbBody := h.callTool(t, roTok, "list_settlements", map[string]any{
		"group_id": privateGroup,
	})
	if !forbRes.IsError || forbBody["error"] != "forbidden" {
		t.Fatalf("non-member expected forbidden, got isError=%v body=%+v", forbRes.IsError, forbBody)
	}
}
