package api

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
)

func TestMCPMergeTags(t *testing.T) {
	ctx := context.Background()
	h := newMCPTestHarness(t, []string{"alex@example.com", "sam@example.com"}, nil, 40)
	groupID := mustCreateGroup(t, h, h.alex.ID, "Household", "USD", []string{h.sam.ID})
	otherGroupID := mustCreateGroup(t, h, h.alex.ID, "Travel", "USD", []string{h.sam.ID})
	privateGroupID := mustCreateGroup(t, h, h.sam.ID, "Sam Private", "USD", nil)

	oldDate := time.Now().UTC().AddDate(0, 0, -120).Format("2006-01-02")
	settleDate := time.Now().UTC().AddDate(0, 0, -20).Format("2006-01-02")
	recentDate := time.Now().UTC().AddDate(0, 0, -2).Format("2006-01-02")
	newerDate := time.Now().UTC().AddDate(0, 0, -1).Format("2006-01-02")

	mustGetExp := func(id, gid string) sqlc.Expense {
		t.Helper()
		row, err := h.queries.GetExpenseInGroup(ctx, sqlc.GetExpenseInGroupParams{ID: id, GroupID: gid})
		if err != nil {
			t.Fatalf("get expense %s in group %s: %v", id, gid, err)
		}
		return row
	}
	mustGetRule := func(id, gid string) sqlc.RecurringRule {
		t.Helper()
		row, err := h.queries.GetRecurringRuleInGroup(ctx, sqlc.GetRecurringRuleInGroupParams{ID: id, GroupID: gid})
		if err != nil {
			t.Fatalf("get recurring rule %s in group %s: %v", id, gid, err)
		}
		return row
	}
	countMergeLogs := func(gid string) int {
		t.Helper()
		var n int
		if err := h.srvDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM activity_logs WHERE group_id = ? AND action = 'tags_merged'`, gid).Scan(&n); err != nil {
			t.Fatalf("count tags_merged logs for %s: %v", gid, err)
		}
		return n
	}
	assertLatestMergeLog := func(wantSummary string, wantSource []string, wantTarget string, wantExp, wantRules int, forbidden []string) {
		t.Helper()
		var entType, entID, action, actorID, summary, beforeJSON, afterJSON, source, oauthClientNm string
		if err := h.srvDB.QueryRowContext(ctx, `
			SELECT entity_type, entity_id, action, actor_user_id, summary,
			       COALESCE(before_json, ''), COALESCE(after_json, ''),
			       COALESCE(source, ''), COALESCE(oauth_client_name, '')
			FROM activity_logs WHERE group_id = ? AND action = 'tags_merged'
			ORDER BY rowid DESC LIMIT 1
		`, groupID).Scan(&entType, &entID, &action, &actorID, &summary, &beforeJSON, &afterJSON, &source, &oauthClientNm); err != nil {
			t.Fatalf("read latest tags_merged log: %v", err)
		}
		if entType != "group" || entID != groupID || action != "tags_merged" {
			t.Fatalf("unexpected activity log identity: entity_type=%q entity_id=%q action=%q", entType, entID, action)
		}
		if actorID != h.alex.ID || source != "mcp" || oauthClientNm != "Gemini Test" {
			t.Fatalf("unexpected provenance: actor=%q source=%q client=%q", actorID, source, oauthClientNm)
		}
		if beforeJSON != "" {
			t.Fatalf("expected empty before_json, got %q", beforeJSON)
		}
		if summary != wantSummary {
			t.Fatalf("summary = %q, want %q", summary, wantSummary)
		}
		var afterMap map[string]any
		if err := json.Unmarshal([]byte(afterJSON), &afterMap); err != nil {
			t.Fatalf("unmarshal after_json %q: %v", afterJSON, err)
		}
		if len(afterMap) != 4 {
			t.Fatalf("after_json must have exactly 4 keys, got %+v", afterMap)
		}
		if !slices.Equal(toStringSlice(t, afterMap["source_tags"]), wantSource) ||
			afterMap["target_tag"] != wantTarget ||
			int(afterMap["updated_expenses"].(float64)) != wantExp ||
			int(afterMap["updated_recurring_rules"].(float64)) != wantRules {
			t.Fatalf("unexpected after_json payload: %+v", afterMap)
		}
		haystack := summary + beforeJSON + afterJSON
		for _, secret := range forbidden {
			if strings.Contains(haystack, secret) {
				t.Fatalf("activity_log leaked %q: summary=%q before=%q after=%q", secret, summary, beforeJSON, afterJSON)
			}
		}
	}

	// Seed active recurring rule (columns preserved + updated) and inactive rule (untouched).
	activeRule, err := h.queries.CreateRecurringRule(ctx, sqlc.CreateRecurringRuleParams{
		ID:              "rec_merge_active",
		GroupID:         groupID,
		Payee:           "Weekly Box",
		Description:     "Produce delivery",
		Icon:            "🥕",
		Category:        "Groceries",
		TagsJson:        `["grocery","weekly"]`,
		AmountMinor:     5500,
		Currency:        "USD",
		PaidByUserID:    h.alex.ID,
		SplitMode:       "equal",
		SplitConfigJson: `{"participants":["` + h.alex.ID + `","` + h.sam.ID + `"]}`,
		Frequency:       "weekly",
		IntervalCount:   1,
		IntervalUnit:    "weeks",
		DayOfMonth:      1,
		NextRunDate:     recentDate,
		Active:          1,
		CreatedBy:       h.alex.ID,
		CreatedAt:       "2026-01-01T00:00:00Z",
		UpdatedAt:       "2026-01-01T00:00:00Z",
	})
	if err != nil {
		t.Fatalf("create active recurring rule: %v", err)
	}
	inactiveRule, err := h.queries.CreateRecurringRule(ctx, sqlc.CreateRecurringRuleParams{
		ID:              "rec_merge_inactive",
		GroupID:         groupID,
		Payee:           "Old CSA",
		Description:     "Cancelled produce box",
		Icon:            "📦",
		Category:        "Groceries",
		TagsJson:        `["grocery","market"]`,
		AmountMinor:     4000,
		Currency:        "USD",
		PaidByUserID:    h.alex.ID,
		SplitMode:       "equal",
		SplitConfigJson: "{}",
		Frequency:       "monthly",
		IntervalCount:   1,
		IntervalUnit:    "months",
		DayOfMonth:      15,
		NextRunDate:     recentDate,
		Active:          0,
		CreatedBy:       h.alex.ID,
		CreatedAt:       "2026-01-01T00:00:00Z",
		UpdatedAt:       "2026-01-01T00:00:00Z",
	})
	if err != nil {
		t.Fatalf("create inactive recurring rule: %v", err)
	}

	// Cross-group isolation fixture (Alex is member of otherGroupID too).
	otherExpID := mustCreateExpense(t, h, h.alex.ID, otherGroupID, map[string]any{
		"payee":           "Airport Grocer",
		"expense_date":    recentDate,
		"amount_minor":    1500,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
		"tags":            []string{"grocery"},
	})
	otherRule, err := h.queries.CreateRecurringRule(ctx, sqlc.CreateRecurringRuleParams{
		ID:              "rec_other_group",
		GroupID:         otherGroupID,
		Payee:           "Trip Box",
		Description:     "Other group recurring",
		Icon:            "🧳",
		Category:        "Groceries",
		TagsJson:        `["grocery"]`,
		AmountMinor:     2000,
		Currency:        "USD",
		PaidByUserID:    h.alex.ID,
		SplitMode:       "equal",
		SplitConfigJson: "{}",
		Frequency:       "monthly",
		IntervalCount:   1,
		IntervalUnit:    "months",
		DayOfMonth:      5,
		NextRunDate:     recentDate,
		Active:          1,
		CreatedBy:       h.alex.ID,
		CreatedAt:       "2026-01-01T00:00:00Z",
		UpdatedAt:       "2026-01-01T00:00:00Z",
	})
	if err != nil {
		t.Fatalf("create other group recurring rule: %v", err)
	}

	// 1. Old settled out-of-window expense with sensitive payee/description/date.
	secretPayee := "Secret Historical Market"
	secretDesc := "Private bulk pantry order"
	oldExpID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           secretPayee,
		"description":     secretDesc,
		"expense_date":    oldDate,
		"amount_minor":    12000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
		"category":        "Groceries",
		"tags":            []string{"grocery", "pantry"},
		"metadata":        map[string]string{"receipt_note": "keep-me"},
	})
	// Attach recurring_rule_id and receipt_uri to verify BulkUpdateExpenseMetadata preserves them.
	if _, err := h.srvDB.ExecContext(ctx, `UPDATE expenses SET recurring_rule_id = ?, receipt_uri = 'receipts/secret.jpg' WHERE id = ?`, activeRule.ID, oldExpID); err != nil {
		t.Fatalf("set recurring_rule_id/receipt_uri on old expense: %v", err)
	}
	oldBefore := mustGetExp(oldExpID, groupID)
	mustSettle(t, h, h.alex.ID, groupID, h.sam.ID, h.alex.ID, 6000, settleDate)

	// 2. Recent expense with both source tag and target tag (verifies dedup).
	recentDedupID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Corner Store",
		"expense_date":    recentDate,
		"amount_minor":    2500,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
		"tags":            []string{"groceries", "grocery", "snacks"},
	})

	// 3. Soft-deleted expense with source tag (must remain untouched, including updated_at).
	deletedExpID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Deleted Shop",
		"expense_date":    recentDate,
		"amount_minor":    900,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
		"tags":            []string{"grocery", "market"},
	})
	if _, err := h.srvDB.ExecContext(ctx, `UPDATE expenses SET deleted_at = ?, updated_at = '2026-01-01T00:00:00Z' WHERE id = ?`, db.NowRFC3339(), deletedExpID); err != nil {
		t.Fatalf("soft-delete expense: %v", err)
	}
	deletedBefore := mustGetExp(deletedExpID, groupID)

	// 4. Unrelated expense (must remain untouched, including updated_at).
	unrelatedID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Cafe",
		"expense_date":    recentDate,
		"amount_minor":    800,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
		"tags":            []string{"coffee"},
	})
	if _, err := h.srvDB.ExecContext(ctx, `UPDATE expenses SET updated_at = '2026-01-01T00:00:00Z' WHERE id = ?`, unrelatedID); err != nil {
		t.Fatalf("set unrelated updated_at: %v", err)
	}
	unrelatedBefore := mustGetExp(unrelatedID, groupID)

	// 5. Validation errors.
	h.callToolExpectRejected(t, h.alexToken, "merge_tags", map[string]any{
		"group_id":    groupID,
		"source_tags": []string{},
		"target_tag":  "groceries",
	}, "minItems")
	tooMany := make([]string, maxMCPBatchSize+1)
	for i := range tooMany {
		tooMany[i] = fmt.Sprintf("tag-%d", i)
	}
	h.callToolExpectRejected(t, h.alexToken, "merge_tags", map[string]any{
		"group_id":    groupID,
		"source_tags": tooMany,
		"target_tag":  "groceries",
	}, "maxItems")
	overlongTag := strings.Repeat("x", maxTagLength+1)
	valCases := []struct {
		name string
		args map[string]any
	}{
		{"empty group_id", map[string]any{"group_id": "", "source_tags": []string{"a"}, "target_tag": "b"}},
		{"whitespace group_id", map[string]any{"group_id": "   ", "source_tags": []string{"a"}, "target_tag": "b"}},
		{"blank source_tags item", map[string]any{"group_id": groupID, "source_tags": []string{"  #  "}, "target_tag": "b"}},
		{"blank target_tag", map[string]any{"group_id": groupID, "source_tags": []string{"a"}, "target_tag": "  #  "}},
		{"source only target_tag", map[string]any{"group_id": groupID, "source_tags": []string{"#Groceries", "groceries"}, "target_tag": "groceries"}},
		{"control char in group_id", map[string]any{"group_id": groupID + "\n", "source_tags": []string{"a"}, "target_tag": "b"}},
		{"control char in target_tag", map[string]any{"group_id": groupID, "source_tags": []string{"a"}, "target_tag": "b\x00"}},
		{"control char in source_tags", map[string]any{"group_id": groupID, "source_tags": []string{"a\t"}, "target_tag": "b"}},
		{"target_tag exceeds maxTagLength", map[string]any{"group_id": groupID, "source_tags": []string{"a"}, "target_tag": overlongTag}},
		{"source_tag exceeds maxTagLength", map[string]any{"group_id": groupID, "source_tags": []string{overlongTag}, "target_tag": "b"}},
	}
	for _, tc := range valCases {
		res, body := h.callTool(t, h.alexToken, "merge_tags", tc.args)
		if !res.IsError || body["error"] != "validation_error" {
			t.Fatalf("%s: expected validation_error, got isError=%v body=%+v", tc.name, res.IsError, body)
		}
	}

	// 6. Non-member rejected with forbidden.
	nonMemRes, nonMemBody := h.callTool(t, h.alexToken, "merge_tags", map[string]any{
		"group_id":    privateGroupID,
		"source_tags": []string{"old"},
		"target_tag":  "new",
	})
	if !nonMemRes.IsError || nonMemBody["error"] != "forbidden" {
		t.Fatalf("non-member expected forbidden, got isError=%v body=%+v", nonMemRes.IsError, nonMemBody)
	}

	// 7. Read-only token returns insufficient_scope.
	_, roTok := seedOAuthGrant(t, h.queries, h.clientID, h.alex.ID, "ledger:read", time.Now().UTC().Add(time.Hour))
	roRes, roBody := h.callTool(t, roTok, "merge_tags", map[string]any{
		"group_id":    groupID,
		"source_tags": []string{"grocery"},
		"target_tag":  "groceries",
	})
	if !roRes.IsError || roBody["error"] != "insufficient_scope" {
		t.Fatalf("read-only expected insufficient_scope, got isError=%v body=%+v", roRes.IsError, roBody)
	}

	// 8. Single-tag rename: updates old out-of-window expense, recent dedup expense, and active recurring rule.
	forbidden := []string{oldExpID, secretPayee, secretDesc, oldDate, recentDedupID, deletedExpID, activeRule.ID, activeRule.Payee, inactiveRule.ID, otherExpID, otherRule.ID}
	res, body := h.callTool(t, h.alexToken, "merge_tags", map[string]any{
		"group_id":    groupID,
		"source_tags": []string{"#Grocery"},
		"target_tag":  "groceries",
	})
	if res.IsError {
		t.Fatalf("merge_tags rename failed: %+v", body)
	}
	if len(res.StructuredContent) != 0 {
		t.Fatalf("structuredContent must be nil, got %s", string(res.StructuredContent))
	}
	if body["status"] != "ok" || body["scope"] != "group_wide" {
		t.Fatalf("unexpected status/scope: %+v", body)
	}
	if int(body["updated_expenses"].(float64)) != 2 || int(body["updated_recurring_rules"].(float64)) != 1 {
		t.Fatalf("expected 2 updated expenses and 1 updated recurring rule, got %+v", body)
	}
	if body["target_tag"] != "groceries" || !slices.Equal(toStringSlice(t, body["source_tags"]), []string{"grocery"}) {
		t.Fatalf("unexpected source_tags/target_tag: %+v", body)
	}
	rawResp, _ := json.Marshal(body)
	for _, secret := range forbidden {
		if strings.Contains(string(rawResp), secret) {
			t.Fatalf("merge_tags response leaked %q: %s", secret, string(rawResp))
		}
	}

	// Verify DB state of old out-of-window expense (tags updated, all other fields preserved).
	oldRow := mustGetExp(oldExpID, groupID)
	if !slices.Equal(parseTagsJSON(oldRow.TagsJson), []string{"groceries", "pantry"}) {
		t.Fatalf("old expense tags = %s, want [groceries pantry]", oldRow.TagsJson)
	}
	if oldRow.AmountMinor != oldBefore.AmountMinor ||
		oldRow.Currency != oldBefore.Currency ||
		oldRow.Payee != secretPayee ||
		oldRow.Description != secretDesc ||
		oldRow.ExpenseDate != oldDate ||
		oldRow.Category != "Groceries" ||
		oldRow.Icon != oldBefore.Icon ||
		oldRow.PaidByUserID != h.alex.ID ||
		oldRow.SplitMode != "equal" ||
		oldRow.TaxMinor != oldBefore.TaxMinor ||
		oldRow.TipMinor != oldBefore.TipMinor ||
		oldRow.ReceiptUri != oldBefore.ReceiptUri ||
		oldRow.MetadataJson != `{"receipt_note":"keep-me"}` ||
		!oldRow.RecurringRuleID.Valid ||
		oldRow.RecurringRuleID.String != activeRule.ID {
		t.Fatalf("old expense non-tag fields mutated: got=%+v before=%+v", oldRow, oldBefore)
	}

	// Verify dedup on recent expense.
	recentRow := mustGetExp(recentDedupID, groupID)
	if !slices.Equal(parseTagsJSON(recentRow.TagsJson), []string{"groceries", "snacks"}) {
		t.Fatalf("recent expense tags = %s, want [groceries snacks]", recentRow.TagsJson)
	}

	// Verify soft-deleted and unrelated expenses untouched (including updated_at).
	delRow := mustGetExp(deletedExpID, groupID)
	if !slices.Equal(parseTagsJSON(delRow.TagsJson), []string{"grocery", "market"}) || delRow.UpdatedAt != deletedBefore.UpdatedAt {
		t.Fatalf("soft-deleted expense mutated: got=%+v before=%+v", delRow, deletedBefore)
	}
	unrelRow := mustGetExp(unrelatedID, groupID)
	if !slices.Equal(parseTagsJSON(unrelRow.TagsJson), []string{"coffee"}) || unrelRow.UpdatedAt != unrelatedBefore.UpdatedAt {
		t.Fatalf("unrelated expense mutated: got=%+v before=%+v", unrelRow, unrelatedBefore)
	}

	// Verify active recurring rule updated (preserving every other column) and inactive rule untouched (including updated_at).
	actRuleAfter := mustGetRule(activeRule.ID, groupID)
	if !slices.Equal(parseTagsJSON(actRuleAfter.TagsJson), []string{"groceries", "weekly"}) {
		t.Fatalf("active rule tags = %s, want [groceries weekly]", actRuleAfter.TagsJson)
	}
	if actRuleAfter.Payee != activeRule.Payee || actRuleAfter.Description != activeRule.Description || actRuleAfter.Icon != activeRule.Icon || actRuleAfter.Category != activeRule.Category || actRuleAfter.AmountMinor != activeRule.AmountMinor || actRuleAfter.Currency != activeRule.Currency || actRuleAfter.PaidByUserID != activeRule.PaidByUserID || actRuleAfter.SplitMode != activeRule.SplitMode || actRuleAfter.SplitConfigJson != activeRule.SplitConfigJson || actRuleAfter.Frequency != activeRule.Frequency || actRuleAfter.IntervalCount != activeRule.IntervalCount || actRuleAfter.IntervalUnit != activeRule.IntervalUnit || actRuleAfter.DayOfMonth != activeRule.DayOfMonth || actRuleAfter.NextRunDate != activeRule.NextRunDate || actRuleAfter.Active != 1 {
		t.Fatalf("active rule non-tag columns mutated: %+v", actRuleAfter)
	}
	inactRuleAfter := mustGetRule(inactiveRule.ID, groupID)
	if !slices.Equal(parseTagsJSON(inactRuleAfter.TagsJson), []string{"grocery", "market"}) || inactRuleAfter.UpdatedAt != inactiveRule.UpdatedAt {
		t.Fatalf("inactive rule mutated: got=%+v before=%+v", inactRuleAfter, inactiveRule)
	}

	// Verify cross-group isolation.
	otherExpAfter := mustGetExp(otherExpID, otherGroupID)
	if !slices.Equal(parseTagsJSON(otherExpAfter.TagsJson), []string{"grocery"}) {
		t.Fatalf("other group expense mutated: %s", otherExpAfter.TagsJson)
	}
	otherRuleAfter := mustGetRule(otherRule.ID, otherGroupID)
	if !slices.Equal(parseTagsJSON(otherRuleAfter.TagsJson), []string{"grocery"}) {
		t.Fatalf("other group recurring rule mutated: %s", otherRuleAfter.TagsJson)
	}

	// Verify activity_logs row: strict keys, provenance, zero leaked details.
	if got := countMergeLogs(groupID); got != 1 {
		t.Fatalf("expected 1 tags_merged log row, got %d", got)
	}
	assertLatestMergeLog(
		"Renamed tag #grocery to #groceries (2 expenses, 1 recurring rule)",
		[]string{"grocery"},
		"groceries",
		2,
		1,
		forbidden,
	)

	// 9. Idempotent second call returns status="no_op", 0 counts, ZERO extra activity_logs rows, and does not touch updated_at.
	oldAfterRename := oldRow.UpdatedAt
	noopRes, noopBody := h.callTool(t, h.alexToken, "merge_tags", map[string]any{
		"group_id":    groupID,
		"source_tags": []string{"grocery"},
		"target_tag":  "groceries",
	})
	if noopRes.IsError {
		t.Fatalf("idempotent merge_tags failed: %+v", noopBody)
	}
	if noopBody["status"] != "no_op" || int(noopBody["updated_expenses"].(float64)) != 0 || int(noopBody["updated_recurring_rules"].(float64)) != 0 {
		t.Fatalf("expected no_op with 0 counts, got %+v", noopBody)
	}
	if got := countMergeLogs(groupID); got != 1 {
		t.Fatalf("no_op call must not write extra activity_logs row, got %d", got)
	}
	if got := mustGetExp(oldExpID, groupID).UpdatedAt; got != oldAfterRename {
		t.Fatalf("no_op mutated updated_at: got=%q want=%q", got, oldAfterRename)
	}

	// 10. Multi-tag merge with include_recurring: false leaves active rule untouched, dedups target_tag, and returns no_op when only rules match.
	multiExpID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Farmers Stand",
		"expense_date":    recentDate,
		"amount_minor":    1800,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
		"tags":            []string{"groceries", "market", "food-shop"},
	})
	if _, err := h.srvDB.ExecContext(ctx, `UPDATE recurring_rules SET tags_json = ? WHERE id = ?`, `["market","weekly"]`, activeRule.ID); err != nil {
		t.Fatalf("update active rule tags: %v", err)
	}
	forbidden = append(forbidden, multiExpID, "Farmers Stand")
	incFalse := false
	mRes, mBody := h.callTool(t, h.alexToken, "merge_tags", map[string]any{
		"group_id":          groupID,
		"source_tags":       []string{"#Market", "food shop", "groceries"},
		"target_tag":        "groceries",
		"include_recurring": incFalse,
	})
	if mRes.IsError {
		t.Fatalf("multi-tag merge failed: %+v", mBody)
	}
	if mBody["status"] != "ok" || int(mBody["updated_expenses"].(float64)) != 1 || int(mBody["updated_recurring_rules"].(float64)) != 0 {
		t.Fatalf("expected 1 updated expense and 0 updated rules, got %+v", mBody)
	}
	if !slices.Equal(toStringSlice(t, mBody["source_tags"]), []string{"market", "food-shop"}) {
		t.Fatalf("expected target_tag stripped from source_tags, got %+v", mBody["source_tags"])
	}
	if got := parseTagsJSON(mustGetExp(multiExpID, groupID).TagsJson); !slices.Equal(got, []string{"groceries"}) {
		t.Fatalf("multi expense tags = %v, want [groceries]", got)
	}
	if got := parseTagsJSON(mustGetRule(activeRule.ID, groupID).TagsJson); !slices.Equal(got, []string{"market", "weekly"}) {
		t.Fatalf("include_recurring=false must leave active rule untouched, got %v", got)
	}
	assertLatestMergeLog(
		"Merged tags #market, #food-shop into #groceries (1 expense)",
		[]string{"market", "food-shop"},
		"groceries",
		1,
		0,
		forbidden,
	)

	// include_recurring=false returns no_op when only a recurring rule matches.
	onlyRuleNoopRes, onlyRuleNoopBody := h.callTool(t, h.alexToken, "merge_tags", map[string]any{
		"group_id":          groupID,
		"source_tags":       []string{"market"},
		"target_tag":        "groceries",
		"include_recurring": incFalse,
	})
	if onlyRuleNoopRes.IsError || onlyRuleNoopBody["status"] != "no_op" {
		t.Fatalf("expected no_op when only recurring rule matches with include_recurring=false, got isError=%v body=%+v", onlyRuleNoopRes.IsError, onlyRuleNoopBody)
	}

	// Duplicate source_tags normalize to a single tag and emit "Renamed tag..." wording; recurring-rule-only update.
	dupRes, dupBody := h.callTool(t, h.alexToken, "merge_tags", map[string]any{
		"group_id":    groupID,
		"source_tags": []string{"#Market", "market"},
		"target_tag":  "#Food Shop",
	})
	if dupRes.IsError {
		t.Fatalf("duplicate source_tags rename failed: %+v", dupBody)
	}
	if dupBody["target_tag"] != "food-shop" || !slices.Equal(toStringSlice(t, dupBody["source_tags"]), []string{"market"}) ||
		int(dupBody["updated_expenses"].(float64)) != 0 || int(dupBody["updated_recurring_rules"].(float64)) != 1 {
		t.Fatalf("unexpected recurring-only duplicate-source result: %+v", dupBody)
	}
	if got := parseTagsJSON(mustGetRule(activeRule.ID, groupID).TagsJson); !slices.Equal(got, []string{"food-shop", "weekly"}) {
		t.Fatalf("active rule tags = %v, want [food-shop weekly]", got)
	}
	assertLatestMergeLog(
		"Renamed tag #market to #food-shop (1 recurring rule)",
		[]string{"market"},
		"food-shop",
		0,
		1,
		forbidden,
	)

	// Default include_recurring=true multi-tag merge dedups an active rule that already contains target_tag.
	if _, err := h.srvDB.ExecContext(ctx, `UPDATE recurring_rules SET tags_json = ? WHERE id = ?`, `["groceries","weekly","pantry-box"]`, activeRule.ID); err != nil {
		t.Fatalf("seed active rule with target_tag: %v", err)
	}
	mrRes, mrBody := h.callTool(t, h.alexToken, "merge_tags", map[string]any{
		"group_id":    groupID,
		"source_tags": []string{"weekly", "pantry-box"},
		"target_tag":  "groceries",
	})
	if mrRes.IsError || int(mrBody["updated_expenses"].(float64)) != 0 || int(mrBody["updated_recurring_rules"].(float64)) != 1 {
		t.Fatalf("expected multi-tag recurring rule merge/dedup, got isError=%v body=%+v", mrRes.IsError, mrBody)
	}
	if got := parseTagsJSON(mustGetRule(activeRule.ID, groupID).TagsJson); !slices.Equal(got, []string{"groceries"}) {
		t.Fatalf("active rule dedup tags = %v, want [groceries]", got)
	}

	// 11. Tag-limit guard rolls back entire transaction if a legacy expense exceeds maxTagsPerExpense.
	logsBeforeExpRB := countMergeLogs(groupID)
	legacyTags := make([]string, 0, maxTagsPerExpense+2)
	legacyTags = append(legacyTags, "legacy-src")
	for i := 0; i < maxTagsPerExpense+1; i++ {
		legacyTags = append(legacyTags, fmt.Sprintf("t%d", i))
	}
	legacyExpID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Legacy Bulk",
		"expense_date":    recentDate,
		"amount_minor":    500,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
	})
	if _, err := h.srvDB.ExecContext(ctx, `UPDATE expenses SET tags_json = ? WHERE id = ?`, marshalJSONString(legacyTags, "[]"), legacyExpID); err != nil {
		t.Fatalf("seed legacy tags: %v", err)
	}
	// Strictly newer date so validRollbackExpID is visited first (DESC order), verifying rollback of earlier mutation.
	validRollbackExpID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Should Roll Back",
		"expense_date":    newerDate,
		"amount_minor":    500,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
		"tags":            []string{"legacy-src"},
	})
	rbRes, rbBody := h.callTool(t, h.alexToken, "merge_tags", map[string]any{
		"group_id":    groupID,
		"source_tags": []string{"legacy-src"},
		"target_tag":  "legacy-dst",
	})
	if !rbRes.IsError || rbBody["error"] != "validation_error" {
		t.Fatalf("expected validation_error from expense maxTagsPerExpense guard, got isError=%v body=%+v", rbRes.IsError, rbBody)
	}
	if got := parseTagsJSON(mustGetExp(validRollbackExpID, groupID).TagsJson); !slices.Equal(got, []string{"legacy-src"}) {
		t.Fatalf("expected rollback on sibling expense, got tags=%v", got)
	}
	if got := parseTagsJSON(mustGetExp(legacyExpID, groupID).TagsJson); !slices.Equal(got, legacyTags) {
		t.Fatalf("expected legacy expense unchanged, got tags=%v", got)
	}
	if got := countMergeLogs(groupID); got != logsBeforeExpRB {
		t.Fatalf("rolled-back expense merge wrote activity log: got=%d want=%d", got, logsBeforeExpRB)
	}

	// 12. Tag-limit guard on active recurring rule rolls back earlier expense mutation and writes zero logs.
	logsBeforeRuleRB := countMergeLogs(groupID)
	ruleRBExpID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Valid Before Rule Rollback",
		"expense_date":    newerDate,
		"amount_minor":    500,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
		"tags":            []string{"rule-rb-src"},
	})
	legacyRuleTags := make([]string, 0, maxTagsPerExpense+2)
	legacyRuleTags = append(legacyRuleTags, "rule-rb-src")
	for i := 0; i < maxTagsPerExpense+1; i++ {
		legacyRuleTags = append(legacyRuleTags, fmt.Sprintf("rt%d", i))
	}
	if _, err := h.srvDB.ExecContext(ctx, `UPDATE recurring_rules SET tags_json = ? WHERE id = ?`, marshalJSONString(legacyRuleTags, "[]"), activeRule.ID); err != nil {
		t.Fatalf("seed legacy recurring rule tags: %v", err)
	}
	rrbRes, rrbBody := h.callTool(t, h.alexToken, "merge_tags", map[string]any{
		"group_id":    groupID,
		"source_tags": []string{"rule-rb-src"},
		"target_tag":  "rule-rb-dst",
	})
	if !rrbRes.IsError || rrbBody["error"] != "validation_error" {
		t.Fatalf("expected validation_error from recurring rule maxTagsPerExpense guard, got isError=%v body=%+v", rrbRes.IsError, rrbBody)
	}
	if got := parseTagsJSON(mustGetExp(ruleRBExpID, groupID).TagsJson); !slices.Equal(got, []string{"rule-rb-src"}) {
		t.Fatalf("expected rollback on expense when recurring rule exceeds maxTagsPerExpense, got tags=%v", got)
	}
	if got := parseTagsJSON(mustGetRule(activeRule.ID, groupID).TagsJson); !slices.Equal(got, legacyRuleTags) {
		t.Fatalf("expected legacy recurring rule unchanged, got tags=%v", got)
	}
	if got := countMergeLogs(groupID); got != logsBeforeRuleRB {
		t.Fatalf("rolled-back recurring rule merge wrote activity log: got=%d want=%d", got, logsBeforeRuleRB)
	}
}
