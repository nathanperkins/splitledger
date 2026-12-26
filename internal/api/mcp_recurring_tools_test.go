package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/nathanperkins/splitledger/internal/db/sqlc"
)

func mustCreateRecurringREST(t *testing.T, h *mcpTestHarness, actorID, groupID string, body map[string]any) string {
	t.Helper()
	rec := h.apiPost(t, actorID, "/api/groups/"+groupID+"/recurring", body)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create recurring rule: HTTP %d body=%s", rec.Code, rec.Body.String())
	}
	var resp struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode recurring rule: %v", err)
	}
	return resp.ID
}

func mustAttachRecurringREST(t *testing.T, h *mcpTestHarness, actorID, groupID, ruleID string, expenseIDs []string) {
	t.Helper()
	rec := h.apiPost(t, actorID, "/api/groups/"+groupID+"/recurring/"+ruleID+"/links", map[string]any{
		"expense_ids": expenseIDs,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("bulk attach recurring: HTTP %d body=%s", rec.Code, rec.Body.String())
	}
}

func TestMCPRecurringLifecycleAndLinking(t *testing.T) {
	ctx := context.Background()
	h := newMCPTestHarness(t, []string{"alex@example.com", "sam@example.com"}, nil, 40)
	groupID := mustCreateGroup(t, h, h.alex.ID, "Household", "USD", []string{h.sam.ID})

	now := time.Now().UTC()
	d1 := now.AddDate(0, 0, -20).Format("2006-01-02")
	d2 := now.AddDate(0, 0, -5).Format("2006-01-02")
	nextDue := now.AddDate(0, 0, 10).Format("2006-01-02")
	futureDue := now.AddDate(0, 0, 20).Format("2006-01-02")

	// Seed two matching expenses and one unrelated expense inside the window.
	exp1 := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Sonic Fiber",
		"description":     "Monthly internet",
		"expense_date":    d1,
		"amount_minor":    6500,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
	})
	exp2 := mustCreateExpense(t, h, h.sam.ID, groupID, map[string]any{
		"payee":           "Sonic Fiber",
		"description":     "Internet bill",
		"expense_date":    d2,
		"amount_minor":    7000,
		"paid_by_user_id": h.sam.ID,
		"split_mode":      "equal",
	})
	unrelatedExp := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Trader Joe's",
		"description":     "Weekly groceries",
		"expense_date":    d2,
		"amount_minor":    9200,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
	})

	// 1. create_recurring_bill with default split, empty icon (inherits category default), and atomic link_expense_ids.
	createRes, createBody := h.callTool(t, h.alexToken, "create_recurring_bill", map[string]any{
		"group_id":         groupID,
		"payee":            "Sonic Fiber",
		"description":      "Home fiber internet",
		"category":         "Utilities",
		"tags":             []string{"internet", "home"},
		"amount":           "70.00",
		"paid_by":          "Alex",
		"frequency":        "monthly",
		"next_run_date":    nextDue,
		"link_expense_ids": []string{exp1, exp1}, // duplicate deduplicated in order
	})
	if createRes.IsError {
		t.Fatalf("create_recurring_bill failed: %+v", createBody)
	}
	if createBody["status"] != "created" {
		t.Fatalf("expected status=created, got %+v", createBody)
	}
	if int(createBody["linked_count"].(float64)) != 1 {
		t.Fatalf("expected linked_count=1, got %+v", createBody["linked_count"])
	}
	rule := createBody["rule"].(map[string]any)
	ruleID := rule["id"].(string)
	if rule["amount_minor"] != float64(7000) || rule["amount_formatted"] != "$70.00" {
		t.Fatalf("unexpected rule amount: %+v", rule)
	}
	if rule["icon"] != "" || rule["resolved_icon"] == "" {
		t.Fatalf("expected empty icon override inheriting resolved_icon, got icon=%q resolved_icon=%q", rule["icon"], rule["resolved_icon"])
	}
	if rule["split_mode"] != "default" || rule["frequency"] != "monthly" || rule["instance_count"] != float64(1) {
		t.Fatalf("unexpected rule metadata: %+v", rule)
	}
	wantRuleURL := testMCPPublicURL + "/groups/" + groupID + "/recurring/" + ruleID
	if createBody["url"] != wantRuleURL || rule["url"] != wantRuleURL {
		t.Fatalf("expected rule url %q, got body.url=%q rule.url=%q", wantRuleURL, createBody["url"], rule["url"])
	}

	// 2. get_recurring_bill returns rule + linked in-window expense + stats.
	getRes, getBody := h.callTool(t, h.alexToken, "get_recurring_bill", map[string]any{
		"group_id": groupID,
		"rule_id":  ruleID,
	})
	if getRes.IsError {
		t.Fatalf("get_recurring_bill failed: %+v", getBody)
	}
	if getBody["hidden_out_of_window_count"] != float64(0) {
		t.Fatalf("expected hidden_out_of_window_count=0, got %+v", getBody["hidden_out_of_window_count"])
	}
	linked := getBody["linked_expenses"].([]any)
	if len(linked) != 1 || linked[0].(map[string]any)["id"] != exp1 {
		t.Fatalf("expected linked_expenses=[%s], got %+v", exp1, linked)
	}
	stats := getBody["stats"].(map[string]any)
	if stats["scope"] != "all" || stats["instance_count"] != float64(1) || stats["total_minor"] != float64(6500) {
		t.Fatalf("unexpected stats: %+v", stats)
	}

	// 3. list_linkable_recurring_expenses ranks Sonic Fiber first and excludes already-linked exp1.
	linkableRes, linkableBody := h.callTool(t, h.alexToken, "list_linkable_recurring_expenses", map[string]any{
		"group_id": groupID,
		"rule_id":  ruleID,
	})
	if linkableRes.IsError {
		t.Fatalf("list_linkable_recurring_expenses failed: %+v", linkableBody)
	}
	candRaw := linkableBody["expenses"].([]any)
	if len(candRaw) != 2 {
		t.Fatalf("expected 2 linkable expenses (exp2 + unrelated), got %d: %+v", len(candRaw), candRaw)
	}
	firstCand := candRaw[0].(map[string]any)
	if firstCand["id"] != exp2 || firstCand["match_score"].(float64) < 3 {
		t.Fatalf("expected exp2 ranked first with match_score>=3, got %+v", firstCand)
	}
	// Filter by query + limit=1.
	filteredRes, filteredBody := h.callTool(t, h.alexToken, "list_linkable_recurring_expenses", map[string]any{
		"group_id": groupID,
		"rule_id":  ruleID,
		"query":    "trader",
		"limit":    1,
	})
	if filteredRes.IsError {
		t.Fatalf("filtered list_linkable_recurring_expenses failed: %+v", filteredBody)
	}
	fItems := filteredBody["expenses"].([]any)
	if len(fItems) != 1 || fItems[0].(map[string]any)["id"] != unrelatedExp {
		t.Fatalf("expected filtered unrelated expense %s, got %+v", unrelatedExp, fItems)
	}

	// 4. update_recurring_bill partial update (amount, exact split, icon override, tags, frequency, next_run_date).
	updRes, updBody := h.callTool(t, h.alexToken, "update_recurring_bill", map[string]any{
		"group_id":      groupID,
		"rule_id":       ruleID,
		"description":   "Gigabit fiber",
		"icon":          "🌐",
		"tags":          []string{"utilities", "fiber"},
		"amount":        "80.00",
		"paid_by":       "sam@example.com",
		"split_mode":    "exact",
		"splits":        []map[string]any{{"member": "Alex", "amount": "50.00"}, {"member": "Sam", "amount": "30.00"}},
		"frequency":     "quarterly",
		"day_of_month":  15,
		"next_run_date": futureDue,
	})
	if updRes.IsError {
		t.Fatalf("update_recurring_bill failed: %+v", updBody)
	}
	updRule := updBody["rule"].(map[string]any)
	if updRule["description"] != "Gigabit fiber" || updRule["icon"] != "🌐" || updRule["resolved_icon"] != "🌐" ||
		updRule["amount_minor"] != float64(8000) || updRule["paid_by_user_id"] != h.sam.ID ||
		updRule["split_mode"] != "exact" || updRule["frequency"] != "quarterly" ||
		updRule["day_of_month"] != float64(15) || updRule["next_run_date"] != futureDue {
		t.Fatalf("unexpected updated rule: %+v", updRule)
	}

	// Changing amount on an exact-split rule without updating splits fails with validation_error.
	mismatchRes, mismatchBody := h.callTool(t, h.alexToken, "update_recurring_bill", map[string]any{
		"group_id": groupID,
		"rule_id":  ruleID,
		"amount":   "90.00",
	})
	if !mismatchRes.IsError || mismatchBody["error"] != "validation_error" {
		t.Fatalf("expected validation_error updating exact rule amount without splits, got isError=%v body=%+v", mismatchRes.IsError, mismatchBody)
	}

	// Switching frequency to weekly then back to monthly without day_of_month anchors to next_run_date's day.
	anchorDate := "2027-03-19"
	weeklyRes, weeklyBody := h.callTool(t, h.alexToken, "update_recurring_bill", map[string]any{
		"group_id":      groupID,
		"rule_id":       ruleID,
		"frequency":     "weekly",
		"next_run_date": anchorDate,
	})
	if weeklyRes.IsError {
		t.Fatalf("update_recurring_bill to weekly failed: %+v", weeklyBody)
	}
	monthlyRes, monthlyBody := h.callTool(t, h.alexToken, "update_recurring_bill", map[string]any{
		"group_id":  groupID,
		"rule_id":   ruleID,
		"frequency": "monthly",
	})
	if monthlyRes.IsError {
		t.Fatalf("update_recurring_bill weekly->monthly failed: %+v", monthlyBody)
	}
	monthlyRule := monthlyBody["rule"].(map[string]any)
	if monthlyRule["day_of_month"] != float64(19) || monthlyRule["next_run_date"] != anchorDate {
		t.Fatalf("expected weekly->monthly to anchor day_of_month=19 to %s, got %+v", anchorDate, monthlyRule)
	}

	// Clear icon override and tags with empty values.
	clearRes, clearBody := h.callTool(t, h.alexToken, "update_recurring_bill", map[string]any{
		"group_id": groupID,
		"rule_id":  ruleID,
		"icon":     "",
		"tags":     []string{},
	})
	if clearRes.IsError {
		t.Fatalf("update_recurring_bill clear icon/tags failed: %+v", clearBody)
	}
	clearedRule := clearBody["rule"].(map[string]any)
	if clearedRule["icon"] != "" || clearedRule["resolved_icon"] == "" {
		t.Fatalf("expected cleared icon to inherit category default, got %+v", clearedRule)
	}
	if tags, ok := clearedRule["tags"].([]any); !ok || len(tags) != 0 {
		t.Fatalf("expected cleared tags=[], got %+v", clearedRule["tags"])
	}

	// 5. link_expenses_to_recurring_bill (new + already-linked idempotency + reassignment from a second rule).
	r2Res, r2Body := h.callTool(t, h.alexToken, "create_recurring_bill", map[string]any{
		"group_id":      groupID,
		"payee":         "Second Rule",
		"amount":        "20.00",
		"paid_by":       h.alex.ID,
		"next_run_date": futureDue,
	})
	if r2Res.IsError {
		t.Fatalf("create second rule failed: %+v", r2Body)
	}
	rule2ID := r2Body["rule"].(map[string]any)["id"].(string)

	// Reassign exp1 from ruleID -> rule2ID and also link exp2 (emits batch recurring_linked row).
	linkRes, linkBody := h.callTool(t, h.alexToken, "link_expenses_to_recurring_bill", map[string]any{
		"group_id":    groupID,
		"rule_id":     rule2ID,
		"expense_ids": []string{exp1, exp2},
	})
	if linkRes.IsError {
		t.Fatalf("link_expenses_to_recurring_bill failed: %+v", linkBody)
	}
	if linkBody["status"] != "linked" || int(linkBody["linked_count"].(float64)) != 2 || int(linkBody["reassigned_count"].(float64)) != 1 {
		t.Fatalf("unexpected link response: %+v", linkBody)
	}
	// Repeating link is an idempotent no-op.
	relinkRes, relinkBody := h.callTool(t, h.alexToken, "link_expenses_to_recurring_bill", map[string]any{
		"group_id":    groupID,
		"rule_id":     rule2ID,
		"expense_ids": []string{exp1, exp2},
	})
	if relinkRes.IsError || int(relinkBody["linked_count"].(float64)) != 0 {
		t.Fatalf("expected idempotent relink linked_count=0, got isError=%v body=%+v", relinkRes.IsError, relinkBody)
	}

	// 6. unlink_expenses_from_recurring_bill (batch of 2 linked + 1 unrelated unlinked idempotent no-op).
	unlinkRes, unlinkBody := h.callTool(t, h.alexToken, "unlink_expenses_from_recurring_bill", map[string]any{
		"group_id":    groupID,
		"rule_id":     rule2ID,
		"expense_ids": []string{exp1, exp2, unrelatedExp},
	})
	if unlinkRes.IsError {
		t.Fatalf("unlink_expenses_from_recurring_bill failed: %+v", unlinkBody)
	}
	if unlinkBody["status"] != "unlinked" || int(unlinkBody["unlinked_count"].(float64)) != 2 {
		t.Fatalf("unexpected unlink response: %+v", unlinkBody)
	}
	unlinkedIDs := unlinkBody["unlinked_ids"].([]any)
	if len(unlinkedIDs) != 2 || unlinkedIDs[0] != exp1 || unlinkedIDs[1] != exp2 {
		t.Fatalf("expected unlinked_ids=[%s %s], got %+v", exp1, exp2, unlinkedIDs)
	}

	// 7. stop_recurring_bill stops the rule; repeat stop and update return conflict.
	stopRes, stopBody := h.callTool(t, h.alexToken, "stop_recurring_bill", map[string]any{
		"group_id": groupID,
		"rule_id":  ruleID,
	})
	if stopRes.IsError {
		t.Fatalf("stop_recurring_bill failed: %+v", stopBody)
	}
	stoppedRule := stopBody["rule"].(map[string]any)
	if stoppedRule["active"] != false || stoppedRule["status"] != "stopped" {
		t.Fatalf("expected stopped rule, got %+v", stoppedRule)
	}
	stopAgainRes, stopAgainBody := h.callTool(t, h.alexToken, "stop_recurring_bill", map[string]any{
		"group_id": groupID,
		"rule_id":  ruleID,
	})
	if !stopAgainRes.IsError || stopAgainBody["error"] != "conflict" {
		t.Fatalf("expected conflict on double stop, got isError=%v body=%+v", stopAgainRes.IsError, stopAgainBody)
	}
	updStoppedRes, updStoppedBody := h.callTool(t, h.alexToken, "update_recurring_bill", map[string]any{
		"group_id": groupID,
		"rule_id":  ruleID,
		"amount":   "90.00",
	})
	if !updStoppedRes.IsError || updStoppedBody["error"] != "conflict" {
		t.Fatalf("expected conflict updating stopped rule, got isError=%v body=%+v", updStoppedRes.IsError, updStoppedBody)
	}

	// 8. Verify source='mcp' and sanitized client name snapshot on EVERY recurring activity row,
	// including both the single recurring_linked emitted inside create_recurring_bill and the batch
	// (>=2 items) recurring_linked / recurring_unlinked rows.
	logs, err := h.queries.ListGroupActivityLogsByCreatedDescIDDesc(ctx, groupID)
	if err != nil {
		t.Fatalf("list activity logs: %v", err)
	}
	seenKeys := map[string]bool{
		"recurring_created:recurring":  false,
		"recurring_updated:recurring":  false,
		"recurring_linked:expense":     false, // single link inside create_recurring_bill
		"recurring_linked:recurring":   false, // batch (>=2) link
		"recurring_unlinked:recurring": false, // batch (>=2) unlink
		"recurring_stopped:recurring":  false,
	}
	for _, l := range logs {
		key := l.Action + ":" + l.EntityType
		if _, tracked := seenKeys[key]; !tracked {
			continue
		}
		if !l.Source.Valid || l.Source.String != "mcp" {
			t.Fatalf("activity %s expected source='mcp', got %+v", key, l.Source)
		}
		if !l.OauthClientName.Valid || l.OauthClientName.String != "Gemini Test" {
			t.Fatalf("activity %s expected oauth_client_name='Gemini Test', got %+v", key, l.OauthClientName)
		}
		seenKeys[key] = true
	}
	for key, seen := range seenKeys {
		if !seen {
			t.Fatalf("expected activity log row %q with source='mcp' and oauth_client_name='Gemini Test'", key)
		}
	}
}

func TestMCPRecurringWindowIsolationAuthAndValidation(t *testing.T) {
	ctx := context.Background()
	h := newMCPTestHarness(t, []string{"alex@example.com", "sam@example.com"}, nil, 40)
	groupID := mustCreateGroup(t, h, h.alex.ID, "Household", "USD", []string{h.sam.ID})
	privateGroupID := mustCreateGroup(t, h, h.sam.ID, "Private", "USD", nil)

	now := time.Now().UTC()
	oldDate := now.AddDate(0, 0, -90).Format("2006-01-02")
	settleDate := now.AddDate(0, 0, -60).Format("2006-01-02")
	recentDate := now.AddDate(0, 0, -5).Format("2006-01-02")
	nextDue := now.AddDate(0, 0, 15).Format("2006-01-02")

	oldLinkedID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Secret Old Cable",
		"expense_date":    oldDate,
		"amount_minor":    11100,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
	})
	oldUnlinkedID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Secret Old Trash",
		"expense_date":    oldDate,
		"amount_minor":    22200,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
	})
	oldDeletedID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Secret Old Deleted",
		"expense_date":    oldDate,
		"amount_minor":    33300,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
	})
	mustSettle(t, h, h.alex.ID, groupID, h.sam.ID, h.alex.ID, 33300, settleDate)
	// Mark oldDeletedID soft-deleted after settlement (no open adjustment) to verify guard runs before DeletedAt check.
	if _, err := h.srvDB.ExecContext(ctx, `UPDATE expenses SET deleted_at = ? WHERE id = ?`, oldDate+"T00:00:00Z", oldDeletedID); err != nil {
		t.Fatalf("mark oldDeletedID deleted: %v", err)
	}

	recentID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Cable Co",
		"expense_date":    recentDate,
		"amount_minor":    5500,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
	})
	deletedID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Deleted Charge",
		"expense_date":    recentDate,
		"amount_minor":    1000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
	})
	delRes, delBody := h.callTool(t, h.alexToken, "delete_expenses", map[string]any{
		"group_id":    groupID,
		"expense_ids": []string{deletedID},
	})
	if delRes.IsError {
		t.Fatalf("delete_expenses failed: %+v", delBody)
	}

	// Create rule in REST directly and attach oldLinkedID via REST (bypassing MCP window).
	ruleID := mustCreateRecurringREST(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Cable Co",
		"amount_minor":    5500,
		"paid_by_user_id": h.alex.ID,
		"next_run_date":   nextDue,
	})
	mustAttachRecurringREST(t, h, h.alex.ID, groupID, ruleID, []string{oldLinkedID})

	// Private rule for cross-group authorization checks.
	privRuleID := mustCreateRecurringREST(t, h, h.sam.ID, privateGroupID, map[string]any{
		"payee":           "Private Secret",
		"amount_minor":    9999,
		"paid_by_user_id": h.sam.ID,
		"next_run_date":   nextDue,
	})

	// 1. Read-only token can call get_recurring_bill and list_linkable_recurring_expenses, and window hides out-of-window items + stats.
	_, roTok := seedOAuthGrant(t, h.queries, h.clientID, h.alex.ID, "ledger:read", time.Now().UTC().Add(time.Hour))
	getRes, getBody := h.callTool(t, roTok, "get_recurring_bill", map[string]any{
		"group_id": groupID,
		"rule_id":  ruleID,
	})
	if getRes.IsError {
		t.Fatalf("read-only get_recurring_bill failed: %+v", getBody)
	}
	if strings.Contains(getRes.Content[0].Text, "Secret Old Cable") || strings.Contains(getRes.Content[0].Text, "11100") {
		t.Fatalf("get_recurring_bill leaked out-of-window expense data: %s", getRes.Content[0].Text)
	}
	if int(getBody["hidden_out_of_window_count"].(float64)) != 1 {
		t.Fatalf("expected hidden_out_of_window_count=1, got %+v", getBody["hidden_out_of_window_count"])
	}
	stats := getBody["stats"].(map[string]any)
	if stats["scope"] != "mcp_window" || stats["instance_count"] != float64(0) || stats["total_minor"] != float64(0) {
		t.Fatalf("expected stats scoped to visible instances only, got %+v", stats)
	}

	// list_linkable_recurring_expenses hides oldUnlinkedID and hidden_out_of_window_count stays query-independent.
	llResAll, llBodyAll := h.callTool(t, roTok, "list_linkable_recurring_expenses", map[string]any{
		"group_id": groupID,
		"rule_id":  ruleID,
	})
	if llResAll.IsError {
		t.Fatalf("list_linkable_recurring_expenses failed: %+v", llBodyAll)
	}
	if strings.Contains(llResAll.Content[0].Text, "Secret Old Trash") {
		t.Fatalf("list_linkable_recurring_expenses leaked out-of-window payee: %s", llResAll.Content[0].Text)
	}
	if int(llBodyAll["hidden_out_of_window_count"].(float64)) != 1 {
		t.Fatalf("expected hidden_out_of_window_count=1, got %+v", llBodyAll["hidden_out_of_window_count"])
	}
	llResQuery, llBodyQuery := h.callTool(t, roTok, "list_linkable_recurring_expenses", map[string]any{
		"group_id": groupID,
		"rule_id":  ruleID,
		"query":    "Secret Old Trash",
	})
	if llResQuery.IsError {
		t.Fatalf("queried list_linkable_recurring_expenses failed: %+v", llBodyQuery)
	}
	if len(llBodyQuery["expenses"].([]any)) != 0 || int(llBodyQuery["hidden_out_of_window_count"].(float64)) != 1 {
		t.Fatalf("expected query-independent hidden count=1 and 0 results, got %+v", llBodyQuery)
	}

	// 2. create_recurring_bill with out-of-window link_expense_ids rolls back atomically (no half-created rule!).
	beforeRules, err := h.queries.ListGroupRecurringRules(ctx, groupID)
	if err != nil {
		t.Fatalf("list rules before: %v", err)
	}
	atomicRes, atomicBody := h.callTool(t, h.alexToken, "create_recurring_bill", map[string]any{
		"group_id":         groupID,
		"payee":            "Should Rollback",
		"amount":           "25.00",
		"paid_by":          "Alex",
		"next_run_date":    nextDue,
		"link_expense_ids": []string{recentID, oldUnlinkedID},
	})
	if !atomicRes.IsError || atomicBody["error"] != "outside_mcp_window" {
		t.Fatalf("expected outside_mcp_window on create_recurring_bill, got isError=%v body=%+v", atomicRes.IsError, atomicBody)
	}
	if strings.Contains(atomicRes.Content[0].Text, "Secret Old Trash") || strings.Contains(atomicRes.Content[0].Text, "22200") {
		t.Fatalf("create_recurring_bill leaked out-of-window expense: %s", atomicRes.Content[0].Text)
	}
	afterRules, err := h.queries.ListGroupRecurringRules(ctx, groupID)
	if err != nil {
		t.Fatalf("list rules after: %v", err)
	}
	if len(afterRules) != len(beforeRules) {
		t.Fatalf("expected rule creation rollback; before=%d after=%d", len(beforeRules), len(afterRules))
	}
	recentRow, err := h.queries.GetExpenseInGroup(ctx, sqlc.GetExpenseInGroupParams{ID: recentID, GroupID: groupID})
	if err != nil || recentRow.RecurringRuleID.Valid {
		t.Fatalf("expected recentID to remain unlinked after rollback, got %+v err=%v", recentRow.RecurringRuleID, err)
	}

	// 3. link_expenses_to_recurring_bill rejects out-of-window expense atomically (even mixed with valid in-window ID).
	badLinkRes, badLinkBody := h.callTool(t, h.alexToken, "link_expenses_to_recurring_bill", map[string]any{
		"group_id":    groupID,
		"rule_id":     ruleID,
		"expense_ids": []string{recentID, oldUnlinkedID},
	})
	if !badLinkRes.IsError || badLinkBody["error"] != "outside_mcp_window" {
		t.Fatalf("expected outside_mcp_window on link, got isError=%v body=%+v", badLinkRes.IsError, badLinkBody)
	}
	recentRow, _ = h.queries.GetExpenseInGroup(ctx, sqlc.GetExpenseInGroupParams{ID: recentID, GroupID: groupID})
	if recentRow.RecurringRuleID.Valid {
		t.Fatalf("expected recentID unlinked after failed bulk link, got %+v", recentRow.RecurringRuleID)
	}

	// 4. unlink_expenses_from_recurring_bill rejects out-of-window expense without leaking details.
	badUnlinkRes, badUnlinkBody := h.callTool(t, h.alexToken, "unlink_expenses_from_recurring_bill", map[string]any{
		"group_id":    groupID,
		"rule_id":     ruleID,
		"expense_ids": []string{oldLinkedID},
	})
	if !badUnlinkRes.IsError || badUnlinkBody["error"] != "outside_mcp_window" {
		t.Fatalf("expected outside_mcp_window on unlink, got isError=%v body=%+v", badUnlinkRes.IsError, badUnlinkBody)
	}
	if strings.Contains(badUnlinkRes.Content[0].Text, "Secret Old Cable") {
		t.Fatalf("unlink leaked out-of-window payee: %s", badUnlinkRes.Content[0].Text)
	}

	// 4b. Out-of-window deleted expense returns outside_mcp_window (NOT conflict), and
	// out-of-window already-linked expense returns outside_mcp_window (NOT silent linked_count: 0).
	for _, tc := range []struct {
		tool string
		ids  []string
		desc string
	}{
		{"link_expenses_to_recurring_bill", []string{oldDeletedID}, "out-of-window deleted on link"},
		{"unlink_expenses_from_recurring_bill", []string{oldDeletedID}, "out-of-window deleted on unlink"},
		{"link_expenses_to_recurring_bill", []string{oldLinkedID}, "out-of-window already-linked on link"},
	} {
		r, b := h.callTool(t, h.alexToken, tc.tool, map[string]any{
			"group_id":    groupID,
			"rule_id":     ruleID,
			"expense_ids": tc.ids,
		})
		if !r.IsError || b["error"] != "outside_mcp_window" {
			t.Fatalf("%s: expected outside_mcp_window, got isError=%v body=%+v", tc.desc, r.IsError, b)
		}
		if strings.Contains(r.Content[0].Text, "Secret Old") {
			t.Fatalf("%s leaked out-of-window expense text: %s", tc.desc, r.Content[0].Text)
		}
	}

	// 5. Cross-group / non-member rejection.
	for _, tc := range []struct {
		name string
		args map[string]any
		want string
	}{
		{"get_recurring_bill", map[string]any{"group_id": privateGroupID, "rule_id": privRuleID}, "forbidden"},
		{"get_recurring_bill", map[string]any{"group_id": groupID, "rule_id": privRuleID}, "not_found"},
		{"list_linkable_recurring_expenses", map[string]any{"group_id": privateGroupID, "rule_id": privRuleID}, "forbidden"},
		{"list_linkable_recurring_expenses", map[string]any{"group_id": groupID, "rule_id": privRuleID}, "not_found"},
		{"create_recurring_bill", map[string]any{"group_id": privateGroupID, "payee": "X", "amount": "5.00", "paid_by": "Alex", "next_run_date": nextDue}, "forbidden"},
		{"update_recurring_bill", map[string]any{"group_id": groupID, "rule_id": privRuleID, "amount": "5.00"}, "not_found"},
		{"stop_recurring_bill", map[string]any{"group_id": groupID, "rule_id": privRuleID}, "not_found"},
		{"link_expenses_to_recurring_bill", map[string]any{"group_id": groupID, "rule_id": privRuleID, "expense_ids": []string{recentID}}, "not_found"},
		{"unlink_expenses_from_recurring_bill", map[string]any{"group_id": groupID, "rule_id": privRuleID, "expense_ids": []string{recentID}}, "not_found"},
	} {
		r, b := h.callTool(t, h.alexToken, tc.name, tc.args)
		if !r.IsError || b["error"] != tc.want {
			t.Fatalf("%s(%+v) expected %s, got isError=%v body=%+v", tc.name, tc.args, tc.want, r.IsError, b)
		}
		if strings.Contains(r.Content[0].Text, "Private Secret") {
			t.Fatalf("%s leaked private rule payee: %s", tc.name, r.Content[0].Text)
		}
	}

	// 6. Validation errors (bad cadence, precision, currency, payer, splits, deleted link/unlink, control chars, empty link_expense_ids).
	validationCases := []struct {
		name string
		args map[string]any
		want string
	}{
		{"create_recurring_bill", map[string]any{"group_id": groupID, "amount": "10.00", "paid_by": "Alex", "next_run_date": nextDue}, "validation_error"},
		{"create_recurring_bill", map[string]any{"group_id": groupID, "payee": "Bad", "amount": "10.123", "paid_by": "Alex", "next_run_date": nextDue}, "validation_error"},
		{"create_recurring_bill", map[string]any{"group_id": groupID, "payee": "Bad", "amount": "1000", "currency": "JPY", "paid_by": "Alex", "next_run_date": nextDue}, "validation_error"},
		{"create_recurring_bill", map[string]any{"group_id": groupID, "payee": "Bad", "amount": "10.00", "paid_by": "Ghost", "next_run_date": nextDue}, "validation_error"},
		{"create_recurring_bill", map[string]any{"group_id": groupID, "payee": "Bad", "amount": "10.00", "paid_by": "Alex", "next_run_date": nextDue, "split_mode": "exact", "splits": []map[string]any{{"member": "Alex", "amount": "4.00"}}}, "validation_error"},
		{"create_recurring_bill", map[string]any{"group_id": groupID, "payee": "Bad", "amount": "10.00", "paid_by": "Alex", "next_run_date": nextDue, "split_mode": "default", "splits": []map[string]any{{"member": "Alex"}}}, "validation_error"},
		{"create_recurring_bill", map[string]any{"group_id": groupID, "payee": "Bad", "amount": "10.00", "paid_by": "Alex", "next_run_date": "not-a-date"}, "validation_error"},
		{"create_recurring_bill", map[string]any{"group_id": groupID, "payee": "Bad", "amount": "10.00", "paid_by": "Alex", "next_run_date": nextDue, "tags": []string{"ok", "bad\x00tag"}}, "validation_error"},
		{"link_expenses_to_recurring_bill", map[string]any{"group_id": groupID, "rule_id": ruleID, "expense_ids": []string{" "}}, "validation_error"},
		{"link_expenses_to_recurring_bill", map[string]any{"group_id": groupID, "rule_id": ruleID, "expense_ids": []string{deletedID}}, "conflict"},
		{"unlink_expenses_from_recurring_bill", map[string]any{"group_id": groupID, "rule_id": ruleID, "expense_ids": []string{deletedID}}, "conflict"},
		{"get_recurring_bill", map[string]any{"group_id": groupID, "rule_id": "bad\nid"}, "validation_error"},
	}
	for _, tc := range validationCases {
		r, b := h.callTool(t, h.alexToken, tc.name, tc.args)
		if !r.IsError || b["error"] != tc.want {
			t.Fatalf("validation %s(%+v) expected %s, got isError=%v body=%+v", tc.name, tc.args, tc.want, r.IsError, b)
		}
	}
	// Empty link_expense_ids is rejected at JSON Schema validation (minItems: 1).
	h.callToolExpectRejected(t, h.alexToken, "create_recurring_bill", map[string]any{
		"group_id":         groupID,
		"payee":            "Bad",
		"amount":           "10.00",
		"paid_by":          "Alex",
		"next_run_date":    nextDue,
		"link_expense_ids": []string{},
	}, "minItems")

	// 7. create_recurring_bill atomic rollback on missing and deleted link_expense_ids.
	rulesBeforeRollback, err := h.queries.ListGroupRecurringRules(ctx, groupID)
	if err != nil {
		t.Fatalf("list rules before rollback checks: %v", err)
	}
	for _, tc := range []struct {
		label string
		ids   []string
		want  string
	}{
		{"missing expense id", []string{recentID, "exp_nonexistent"}, "not_found"},
		{"deleted expense id", []string{recentID, deletedID}, "conflict"},
	} {
		r, b := h.callTool(t, h.alexToken, "create_recurring_bill", map[string]any{
			"group_id":         groupID,
			"payee":            "Should Not Persist",
			"amount":           "15.00",
			"paid_by":          "Alex",
			"next_run_date":    nextDue,
			"link_expense_ids": tc.ids,
		})
		if !r.IsError || b["error"] != tc.want {
			t.Fatalf("create_recurring_bill %s expected %s, got isError=%v body=%+v", tc.label, tc.want, r.IsError, b)
		}
		rulesNow, listErr := h.queries.ListGroupRecurringRules(ctx, groupID)
		if listErr != nil || len(rulesNow) != len(rulesBeforeRollback) {
			t.Fatalf("expected rollback on %s; before=%d after=%d err=%v", tc.label, len(rulesBeforeRollback), len(rulesNow), listErr)
		}
		recentRow, getErr := h.queries.GetExpenseInGroup(ctx, sqlc.GetExpenseInGroupParams{ID: recentID, GroupID: groupID})
		if getErr != nil || recentRow.RecurringRuleID.Valid {
			t.Fatalf("expected recentID unlinked after rollback on %s, got %+v err=%v", tc.label, recentRow.RecurringRuleID, getErr)
		}
	}

	// 8. percent and shares split happy paths.
	pctRes, pctBody := h.callTool(t, h.alexToken, "create_recurring_bill", map[string]any{
		"group_id":      groupID,
		"payee":         "Percent Utility",
		"amount":        "100.00",
		"paid_by":       "Alex",
		"split_mode":    "percent",
		"splits":        []map[string]any{{"member": "Alex", "percent": 60}, {"member": "Sam", "percent": 40}},
		"next_run_date": nextDue,
	})
	if pctRes.IsError || pctBody["rule"].(map[string]any)["split_mode"] != "percent" {
		t.Fatalf("create_recurring_bill percent split failed: isError=%v body=%+v", pctRes.IsError, pctBody)
	}
	shRes, shBody := h.callTool(t, h.alexToken, "create_recurring_bill", map[string]any{
		"group_id":      groupID,
		"payee":         "Shares Utility",
		"amount":        "90.00",
		"paid_by":       "Sam",
		"split_mode":    "shares",
		"splits":        []map[string]any{{"member": "Alex", "shares": 2}, {"member": "Sam", "shares": 1}},
		"next_run_date": nextDue,
	})
	if shRes.IsError || shBody["rule"].(map[string]any)["split_mode"] != "shares" {
		t.Fatalf("create_recurring_bill shares split failed: isError=%v body=%+v", shRes.IsError, shBody)
	}

	// 9. JPY group rejects decimal amounts (e.g. "1000.5") and accepts whole yen ("1000").
	jpyGroupID := mustCreateGroup(t, h, h.alex.ID, "Tokyo", "JPY", []string{h.sam.ID})
	jpyBadRes, jpyBadBody := h.callTool(t, h.alexToken, "create_recurring_bill", map[string]any{
		"group_id":      jpyGroupID,
		"payee":         "Tokyo Fiber",
		"amount":        "1000.5",
		"paid_by":       "Alex",
		"next_run_date": nextDue,
	})
	if !jpyBadRes.IsError || jpyBadBody["error"] != "validation_error" {
		t.Fatalf("expected validation_error for JPY decimal 1000.5, got isError=%v body=%+v", jpyBadRes.IsError, jpyBadBody)
	}
	jpyOkRes, jpyOkBody := h.callTool(t, h.alexToken, "create_recurring_bill", map[string]any{
		"group_id":      jpyGroupID,
		"payee":         "Tokyo Fiber",
		"amount":        "1000",
		"paid_by":       "Alex",
		"next_run_date": nextDue,
	})
	if jpyOkRes.IsError || jpyOkBody["rule"].(map[string]any)["amount_minor"] != float64(1000) || jpyOkBody["rule"].(map[string]any)["currency"] != "JPY" {
		t.Fatalf("expected valid JPY recurring rule, got isError=%v body=%+v", jpyOkRes.IsError, jpyOkBody)
	}

	// 10. Ambiguous member display name on paid_by returns validation_error listing matches.
	dupUser, err := h.queries.CreateUser(ctx, sqlc.CreateUserParams{
		ID: "u_alex_2", Email: "alex2@example.com", Name: "Alex", CreatedAt: now.Format(time.RFC3339),
	})
	if err != nil {
		t.Fatalf("create duplicate-name user: %v", err)
	}
	ambigGroupID := mustCreateGroup(t, h, h.alex.ID, "Ambiguous", "USD", []string{dupUser.ID})
	ambigRes, ambigBody := h.callTool(t, h.alexToken, "create_recurring_bill", map[string]any{
		"group_id":      ambigGroupID,
		"payee":         "Gym",
		"amount":        "40.00",
		"paid_by":       "Alex",
		"next_run_date": nextDue,
	})
	if !ambigRes.IsError || ambigBody["error"] != "validation_error" || !strings.Contains(ambigRes.Content[0].Text, "ambiguous") {
		t.Fatalf("expected ambiguous member validation_error, got isError=%v body=%+v", ambigRes.IsError, ambigBody)
	}
}
