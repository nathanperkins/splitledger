package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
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

func firstBatchResult(t *testing.T, body map[string]any) map[string]any {
	t.Helper()
	results, ok := body["results"].([]any)
	if !ok || len(results) == 0 {
		t.Fatalf("expected non-empty results array, got %+v", body)
	}
	entry, ok := results[0].(map[string]any)
	if !ok {
		t.Fatalf("expected object in results[0], got %+v", results[0])
	}
	return entry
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

	// 1. create_recurring_bills (single-item batch) with default split, empty icon (inherits category default), and atomic link_expense_ids.
	createRes, createBody := h.callTool(t, h.alexToken, "create_recurring_bills", map[string]any{
		"group_id": groupID,
		"bills": []map[string]any{
			{
				"payee":            "Sonic Fiber",
				"description":      "Home fiber internet",
				"category":         "Utilities",
				"tags":             []string{"internet", "home"},
				"amount":           "70.00",
				"paid_by":          "Alex",
				"frequency":        "monthly",
				"next_run_date":    nextDue,
				"link_expense_ids": []string{exp1, exp1}, // duplicate within same bill deduplicated in order
			},
		},
	})
	if createRes.IsError {
		t.Fatalf("create_recurring_bills failed: %+v", createBody)
	}
	wantGroupRecURL := testMCPPublicURL + "/groups/" + groupID + "/recurring"
	if createBody["url"] != wantGroupRecURL {
		t.Fatalf("expected top-level url %q, got %+v", wantGroupRecURL, createBody["url"])
	}
	createSum := createBody["summary"].(map[string]any)
	if int(createSum["total"].(float64)) != 1 || int(createSum["created"].(float64)) != 1 || int(createSum["failed"].(float64)) != 0 {
		t.Fatalf("unexpected create summary: %+v", createSum)
	}
	createdItem := firstBatchResult(t, createBody)
	if createdItem["status"] != "created" {
		t.Fatalf("expected status=created, got %+v", createdItem)
	}
	if int(createdItem["linked_count"].(float64)) != 1 {
		t.Fatalf("expected linked_count=1, got %+v", createdItem["linked_count"])
	}
	rule := createdItem["rule"].(map[string]any)
	ruleID := rule["id"].(string)
	if createdItem["rule_id"] != ruleID {
		t.Fatalf("expected rule_id=%q, got %+v", ruleID, createdItem["rule_id"])
	}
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
	if createdItem["url"] != wantRuleURL || rule["url"] != wantRuleURL {
		t.Fatalf("expected rule url %q, got item.url=%q rule.url=%q", wantRuleURL, createdItem["url"], rule["url"])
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

	// 4. update_recurring_bills partial update (amount, exact split, icon override, tags, frequency, next_run_date).
	updRes, updBody := h.callTool(t, h.alexToken, "update_recurring_bills", map[string]any{
		"group_id": groupID,
		"updates": []map[string]any{
			{
				"rule_id":     ruleID,
				"description": "Gigabit fiber",
				"icon":        "🌐",
				"tags":        []string{"utilities", "fiber"},
				"amount":      "80.00",
				"paid_by":     "sam@example.com",
				"split_mode":  "exact",
				"splits":      []map[string]any{{"member": "Alex", "amount": "50.00"}, {"member": "Sam", "amount": "30.00"}},
				"frequency":   "custom", "interval_count": 3, "interval_unit": "months",
				"day_of_month":  15,
				"next_run_date": futureDue,
			},
		},
	})
	if updRes.IsError {
		t.Fatalf("update_recurring_bills failed: %+v", updBody)
	}
	updItem := firstBatchResult(t, updBody)
	if updItem["status"] != "updated" {
		t.Fatalf("expected status=updated, got %+v", updItem)
	}
	updRule := updItem["rule"].(map[string]any)
	if updRule["description"] != "Gigabit fiber" || updRule["icon"] != "🌐" || updRule["resolved_icon"] != "🌐" ||
		updRule["amount_minor"] != float64(8000) || updRule["paid_by_user_id"] != h.sam.ID ||
		updRule["split_mode"] != "exact" || updRule["frequency"] != "custom" || updRule["interval_count"] != float64(3) || updRule["interval_unit"] != "months" ||
		updRule["day_of_month"] != float64(15) || updRule["next_run_date"] != futureDue {
		t.Fatalf("unexpected updated rule: %+v", updRule)
	}

	// Changing amount on an exact-split rule without updating splits fails per-item with validation_error.
	mismatchRes, mismatchBody := h.callTool(t, h.alexToken, "update_recurring_bills", map[string]any{
		"group_id": groupID,
		"updates": []map[string]any{
			{"rule_id": ruleID, "amount": "90.00"},
		},
	})
	if !mismatchRes.IsError || mismatchBody["status"] != "failed" {
		t.Fatalf("expected isError=true status=failed envelope, got isError=%v body=%+v", mismatchRes.IsError, mismatchBody)
	}
	mismatchItem := firstBatchResult(t, mismatchBody)
	if mismatchItem["status"] != "failed" || mismatchItem["error"] != "validation_error" {
		t.Fatalf("expected failed validation_error updating exact rule amount without splits, got %+v", mismatchItem)
	}

	// Switching frequency to weekly then back to monthly without day_of_month anchors to next_run_date's day.
	anchorDate := "2027-03-19"
	weeklyRes, weeklyBody := h.callTool(t, h.alexToken, "update_recurring_bills", map[string]any{
		"group_id": groupID,
		"updates": []map[string]any{
			{"rule_id": ruleID, "frequency": "weekly", "next_run_date": anchorDate},
		},
	})
	if weeklyRes.IsError || firstBatchResult(t, weeklyBody)["status"] != "updated" {
		t.Fatalf("update_recurring_bills to weekly failed: %+v", weeklyBody)
	}
	monthlyRes, monthlyBody := h.callTool(t, h.alexToken, "update_recurring_bills", map[string]any{
		"group_id": groupID,
		"updates": []map[string]any{
			{"rule_id": ruleID, "frequency": "monthly"},
		},
	})
	if monthlyRes.IsError {
		t.Fatalf("update_recurring_bills weekly->monthly failed: %+v", monthlyBody)
	}
	monthlyRule := firstBatchResult(t, monthlyBody)["rule"].(map[string]any)
	if monthlyRule["day_of_month"] != float64(19) || monthlyRule["next_run_date"] != anchorDate {
		t.Fatalf("expected weekly->monthly to anchor day_of_month=19 to %s, got %+v", anchorDate, monthlyRule)
	}

	// Clear icon override and tags with empty values.
	clearRes, clearBody := h.callTool(t, h.alexToken, "update_recurring_bills", map[string]any{
		"group_id": groupID,
		"updates": []map[string]any{
			{"rule_id": ruleID, "icon": "", "tags": []string{}},
		},
	})
	if clearRes.IsError {
		t.Fatalf("update_recurring_bills clear icon/tags failed: %+v", clearBody)
	}
	clearedRule := firstBatchResult(t, clearBody)["rule"].(map[string]any)
	if clearedRule["icon"] != "" || clearedRule["resolved_icon"] == "" {
		t.Fatalf("expected cleared icon to inherit category default, got %+v", clearedRule)
	}
	if tags, ok := clearedRule["tags"].([]any); !ok || len(tags) != 0 {
		t.Fatalf("expected cleared tags=[], got %+v", clearedRule["tags"])
	}

	// 5. link_expenses_to_recurring_bill (new + already-linked idempotency + reassignment from a second rule).
	r2Res, r2Body := h.callTool(t, h.alexToken, "create_recurring_bills", map[string]any{
		"group_id": groupID,
		"bills": []map[string]any{
			{"payee": "Second Rule", "amount": "20.00", "paid_by": h.alex.ID, "next_run_date": futureDue},
		},
	})
	if r2Res.IsError || firstBatchResult(t, r2Body)["status"] != "created" {
		t.Fatalf("create second rule failed: %+v", r2Body)
	}
	rule2ID := firstBatchResult(t, r2Body)["rule_id"].(string)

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

	// 7. stop_recurring_bills stops the rule; repeat stop and update return per-item conflict.
	stopRes, stopBody := h.callTool(t, h.alexToken, "stop_recurring_bills", map[string]any{
		"group_id": groupID,
		"rule_ids": []string{ruleID},
	})
	if stopRes.IsError {
		t.Fatalf("stop_recurring_bills failed: %+v", stopBody)
	}
	stopItem := firstBatchResult(t, stopBody)
	stoppedRule := stopItem["rule"].(map[string]any)
	if stopItem["status"] != "stopped" || stoppedRule["active"] != false || stoppedRule["status"] != "stopped" {
		t.Fatalf("expected stopped rule, got %+v", stopItem)
	}
	stopAgainRes, stopAgainBody := h.callTool(t, h.alexToken, "stop_recurring_bills", map[string]any{
		"group_id": groupID,
		"rule_ids": []string{ruleID},
	})
	if !stopAgainRes.IsError || stopAgainBody["status"] != "failed" {
		t.Fatalf("expected isError=true status=failed envelope, got isError=%v body=%+v", stopAgainRes.IsError, stopAgainBody)
	}
	if item := firstBatchResult(t, stopAgainBody); item["status"] != "failed" || item["error"] != "conflict" {
		t.Fatalf("expected conflict on double stop, got %+v", item)
	}
	updStoppedRes, updStoppedBody := h.callTool(t, h.alexToken, "update_recurring_bills", map[string]any{
		"group_id": groupID,
		"updates": []map[string]any{
			{"rule_id": ruleID, "amount": "90.00"},
		},
	})
	if !updStoppedRes.IsError || updStoppedBody["status"] != "failed" {
		t.Fatalf("expected per-item conflict envelope, got %+v", updStoppedBody)
	}
	if item := firstBatchResult(t, updStoppedBody); item["status"] != "failed" || item["error"] != "conflict" {
		t.Fatalf("expected conflict updating stopped rule, got %+v", item)
	}

	// 8. Verify source='mcp' and sanitized client name snapshot on EVERY recurring activity row,
	// including both the single recurring_linked emitted inside create_recurring_bills and the batch
	// (>=2 items) recurring_linked / recurring_unlinked rows.
	logs, err := h.queries.ListGroupActivityLogsByCreatedDescIDDesc(ctx, groupID)
	if err != nil {
		t.Fatalf("list activity logs: %v", err)
	}
	seenKeys := map[string]bool{
		"recurring_created:recurring":  false,
		"recurring_updated:recurring":  false,
		"recurring_linked:expense":     false, // single link inside create_recurring_bills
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

func TestMCPRecurringBatchPartialFailureAndDuplicateGuards(t *testing.T) {
	ctx := context.Background()
	h := newMCPTestHarness(t, []string{"alex@example.com", "sam@example.com"}, nil, 40)
	groupID := mustCreateGroup(t, h, h.alex.ID, "Household", "USD", []string{h.sam.ID})

	now := time.Now().UTC()
	oldDate := now.AddDate(0, 0, -90).Format("2006-01-02")
	settleDate := now.AddDate(0, 0, -60).Format("2006-01-02")
	recentDate := now.AddDate(0, 0, -5).Format("2006-01-02")
	nextDue := now.AddDate(0, 0, 12).Format("2006-01-02")

	oldOutID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Old Secret Rule Charge",
		"expense_date":    oldDate,
		"amount_minor":    12346,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
	})
	mustSettle(t, h, h.alex.ID, groupID, h.sam.ID, h.alex.ID, 6173, settleDate)

	recent1 := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Water Co",
		"expense_date":    recentDate,
		"amount_minor":    4000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
	})
	recent2 := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Trash Co",
		"expense_date":    recentDate,
		"amount_minor":    2500,
		"paid_by_user_id": h.sam.ID,
		"split_mode":      "equal",
	})

	// 1. Upfront rejection of overlapping link_expense_ids across bills (even with surrounding whitespace) mutates zero rows.
	beforeRules, err := h.queries.ListGroupRecurringRules(ctx, groupID)
	if err != nil {
		t.Fatalf("list rules before overlap check: %v", err)
	}
	overlapRes, overlapBody := h.callTool(t, h.alexToken, "create_recurring_bills", map[string]any{
		"group_id": groupID,
		"bills": []map[string]any{
			{"payee": "Rule A", "amount": "40.00", "paid_by": "Alex", "next_run_date": nextDue, "link_expense_ids": []string{recent1}},
			{"payee": "Rule B", "amount": "40.00", "paid_by": "Alex", "next_run_date": nextDue, "link_expense_ids": []string{" " + recent1 + " "}},
		},
	})
	if !overlapRes.IsError || overlapBody["error"] != "validation_error" {
		t.Fatalf("expected upfront validation_error on overlapping link_expense_ids, got isError=%v body=%+v", overlapRes.IsError, overlapBody)
	}
	afterOverlap, err := h.queries.ListGroupRecurringRules(ctx, groupID)
	if err != nil || len(afterOverlap) != len(beforeRules) {
		t.Fatalf("expected zero rules created on overlap rejection; before=%d after=%d err=%v", len(beforeRules), len(afterOverlap), err)
	}
	r1Check, _ := h.queries.GetExpenseInGroup(ctx, sqlc.GetExpenseInGroupParams{ID: recent1, GroupID: groupID})
	if r1Check.RecurringRuleID.Valid {
		t.Fatalf("expected recent1 unlinked after overlap rejection, got %+v", r1Check.RecurringRuleID)
	}

	// 2. Multi-item create_recurring_bills with partial failure independence:
	// [0] valid rule with linked recent1 -> created
	// [1] invalid rule (bad date) -> failed validation_error
	// [2] valid rule with out-of-window link_expense_ids -> outside_mcp_window (rolled back!)
	// [3] valid rule with linked recent2 -> created
	batchRes, batchBody := h.callTool(t, h.alexToken, "create_recurring_bills", map[string]any{
		"group_id": groupID,
		"bills": []map[string]any{
			{"payee": "Water Co", "amount": "40.00", "paid_by": "Alex", "next_run_date": nextDue, "link_expense_ids": []string{recent1}},
			{"payee": "Bad Date Rule", "amount": "10.00", "paid_by": "Alex", "next_run_date": "bad-date"},
			{"payee": "Out Of Window Rule", "amount": "55.00", "paid_by": "Alex", "next_run_date": nextDue, "link_expense_ids": []string{oldOutID}},
			{"payee": "Trash Co", "amount": "25.00", "paid_by": "Sam", "next_run_date": nextDue, "link_expense_ids": []string{recent2}},
		},
	})
	if batchRes.IsError {
		t.Fatalf("expected partial-success envelope (isError=false), got %+v", batchBody)
	}
	if strings.Contains(batchRes.Content[0].Text, "Old Secret Rule Charge") || strings.Contains(batchRes.Content[0].Text, "12346") {
		t.Fatalf("batch create leaked out-of-window expense: %s", batchRes.Content[0].Text)
	}
	sum := batchBody["summary"].(map[string]any)
	if int(sum["total"].(float64)) != 4 || int(sum["created"].(float64)) != 2 || int(sum["outside_mcp_window"].(float64)) != 1 || int(sum["failed"].(float64)) != 1 {
		t.Fatalf("unexpected batch create summary: %+v", sum)
	}
	results := batchBody["results"].([]any)
	res0 := results[0].(map[string]any)
	res1 := results[1].(map[string]any)
	res2 := results[2].(map[string]any)
	res3 := results[3].(map[string]any)
	if res0["status"] != "created" || res1["status"] != "failed" || res1["error"] != "validation_error" ||
		res2["status"] != "outside_mcp_window" || res2["url"] == "" || res2["mcp_window"] == nil ||
		res3["status"] != "created" {
		t.Fatalf("unexpected per-item create results: %+v", results)
	}
	ruleWaterID := res0["rule_id"].(string)
	ruleTrashID := res3["rule_id"].(string)

	allRules, err := h.queries.ListGroupRecurringRules(ctx, groupID)
	if err != nil || len(allRules) != 2 {
		t.Fatalf("expected exactly 2 persisted rules after partial rollback, got %d err=%v", len(allRules), err)
	}

	// Verify source='mcp' on activity logs for both created rules and zero activity log for rolled-back rule.
	logs, err := h.queries.ListGroupActivityLogsByCreatedDescIDDesc(ctx, groupID)
	if err != nil {
		t.Fatalf("list activity logs: %v", err)
	}
	createdLogs := 0
	for _, l := range logs {
		if l.Action == "recurring_created" {
			createdLogs++
			if !l.Source.Valid || l.Source.String != "mcp" {
				t.Fatalf("expected source='mcp' on recurring_created, got %+v", l.Source)
			}
		}
		if strings.Contains(l.Summary, "Out Of Window Rule") || strings.Contains(l.Summary, "Bad Date Rule") {
			t.Fatalf("rolled-back/failed rule leaked into activity log: %+v", l)
		}
	}
	if createdLogs != 2 {
		t.Fatalf("expected exactly 2 recurring_created logs, got %d", createdLogs)
	}

	// 3. Upfront duplicate rule_id rejection in update_recurring_bills (with whitespace) mutates zero rows.
	dupUpdRes, dupUpdBody := h.callTool(t, h.alexToken, "update_recurring_bills", map[string]any{
		"group_id": groupID,
		"updates": []map[string]any{
			{"rule_id": ruleWaterID, "amount": "45.00"},
			{"rule_id": " " + ruleWaterID + " ", "amount": "50.00"},
		},
	})
	if !dupUpdRes.IsError || dupUpdBody["error"] != "validation_error" {
		t.Fatalf("expected upfront validation_error for duplicate rule_id in update_recurring_bills, got isError=%v body=%+v", dupUpdRes.IsError, dupUpdBody)
	}
	waterRow, _ := h.queries.GetRecurringRuleInGroup(ctx, sqlc.GetRecurringRuleInGroupParams{ID: ruleWaterID, GroupID: groupID})
	if waterRow.AmountMinor != 4000 {
		t.Fatalf("expected ruleWater unchanged after duplicate update rejection, got %d", waterRow.AmountMinor)
	}

	// 4. Multi-item update_recurring_bills with partial failure (valid update + missing rule).
	updRes, updBody := h.callTool(t, h.alexToken, "update_recurring_bills", map[string]any{
		"group_id": groupID,
		"updates": []map[string]any{
			{"rule_id": ruleWaterID, "amount": "42.00"},
			{"rule_id": "rec_missing", "amount": "12.00"},
			{"rule_id": ruleTrashID, "amount": "28.00"},
		},
	})
	if updRes.IsError {
		t.Fatalf("expected partial-success envelope on update_recurring_bills, got %+v", updBody)
	}
	updSum := updBody["summary"].(map[string]any)
	if int(updSum["total"].(float64)) != 3 || int(updSum["updated"].(float64)) != 2 || int(updSum["failed"].(float64)) != 1 {
		t.Fatalf("unexpected update summary: %+v", updSum)
	}
	updResults := updBody["results"].([]any)
	if updResults[0].(map[string]any)["status"] != "updated" ||
		updResults[1].(map[string]any)["status"] != "failed" || updResults[1].(map[string]any)["error"] != "not_found" ||
		updResults[2].(map[string]any)["status"] != "updated" {
		t.Fatalf("unexpected update results: %+v", updResults)
	}

	// 5. Upfront duplicate rule_id rejection in stop_recurring_bills (with whitespace) mutates zero rows.
	dupStopRes, dupStopBody := h.callTool(t, h.alexToken, "stop_recurring_bills", map[string]any{
		"group_id": groupID,
		"rule_ids": []string{ruleWaterID, " " + ruleWaterID + " "},
	})
	if !dupStopRes.IsError || dupStopBody["error"] != "validation_error" {
		t.Fatalf("expected upfront validation_error for duplicate rule_id in stop_recurring_bills, got isError=%v body=%+v", dupStopRes.IsError, dupStopBody)
	}
	waterRow, _ = h.queries.GetRecurringRuleInGroup(ctx, sqlc.GetRecurringRuleInGroupParams{ID: ruleWaterID, GroupID: groupID})
	if waterRow.Active != 1 {
		t.Fatalf("expected ruleWater still active after duplicate stop rejection")
	}

	// 6. Multi-item stop_recurring_bills with partial failure (2 valid + 1 missing).
	stopRes, stopBody := h.callTool(t, h.alexToken, "stop_recurring_bills", map[string]any{
		"group_id": groupID,
		"rule_ids": []string{ruleWaterID, "rec_missing", ruleTrashID},
	})
	if stopRes.IsError {
		t.Fatalf("expected partial-success envelope on stop_recurring_bills, got %+v", stopBody)
	}
	stopSum := stopBody["summary"].(map[string]any)
	if int(stopSum["total"].(float64)) != 3 || int(stopSum["stopped"].(float64)) != 2 || int(stopSum["failed"].(float64)) != 1 {
		t.Fatalf("unexpected stop summary: %+v", stopSum)
	}
	stopResults := stopBody["results"].([]any)
	if stopResults[0].(map[string]any)["status"] != "stopped" ||
		stopResults[1].(map[string]any)["status"] != "failed" || stopResults[1].(map[string]any)["error"] != "not_found" ||
		stopResults[2].(map[string]any)["status"] != "stopped" {
		t.Fatalf("unexpected stop results: %+v", stopResults)
	}

	// 7. maxItems: 25 JSON Schema rejection across all 3 plural tools.
	tooManyBills := make([]map[string]any, maxMCPBatchSize+1)
	tooManyUpdates := make([]map[string]any, maxMCPBatchSize+1)
	tooManyIDs := make([]string, maxMCPBatchSize+1)
	for i := range maxMCPBatchSize + 1 {
		tooManyBills[i] = map[string]any{"payee": "R", "amount": "5.00", "paid_by": "Alex", "next_run_date": nextDue}
		tooManyUpdates[i] = map[string]any{"rule_id": "r_x", "amount": "5.00"}
		tooManyIDs[i] = "r_x"
	}
	h.callToolExpectRejected(t, h.alexToken, "create_recurring_bills", map[string]any{"group_id": groupID, "bills": tooManyBills}, "maxItems")
	h.callToolExpectRejected(t, h.alexToken, "update_recurring_bills", map[string]any{"group_id": groupID, "updates": tooManyUpdates}, "maxItems")
	h.callToolExpectRejected(t, h.alexToken, "stop_recurring_bills", map[string]any{"group_id": groupID, "rule_ids": tooManyIDs}, "maxItems")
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

	// 2. create_recurring_bills with out-of-window link_expense_ids rolls back atomically (no half-created rule!).
	beforeRules, err := h.queries.ListGroupRecurringRules(ctx, groupID)
	if err != nil {
		t.Fatalf("list rules before: %v", err)
	}
	atomicRes, atomicBody := h.callTool(t, h.alexToken, "create_recurring_bills", map[string]any{
		"group_id": groupID,
		"bills": []map[string]any{
			{
				"payee":            "Should Rollback",
				"amount":           "25.00",
				"paid_by":          "Alex",
				"next_run_date":    nextDue,
				"link_expense_ids": []string{recentID, oldUnlinkedID},
			},
		},
	})
	if !atomicRes.IsError || atomicBody["status"] != "outside_mcp_window" {
		t.Fatalf("expected isError=true status=outside_mcp_window envelope, got isError=%v body=%+v", atomicRes.IsError, atomicBody)
	}
	if atomicItem := firstBatchResult(t, atomicBody); atomicItem["status"] != "outside_mcp_window" || atomicItem["error"] != "outside_mcp_window" {
		t.Fatalf("expected outside_mcp_window on create_recurring_bills item, got %+v", atomicItem)
	}
	if strings.Contains(atomicRes.Content[0].Text, "Secret Old Trash") || strings.Contains(atomicRes.Content[0].Text, "22200") {
		t.Fatalf("create_recurring_bills leaked out-of-window expense: %s", atomicRes.Content[0].Text)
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
		{"create_recurring_bills", map[string]any{"group_id": privateGroupID, "bills": []map[string]any{{"payee": "X", "amount": "5.00", "paid_by": "Alex", "next_run_date": nextDue}}}, "forbidden"},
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
	for _, tc := range []struct {
		name string
		args map[string]any
	}{
		{"update_recurring_bills", map[string]any{"group_id": groupID, "updates": []map[string]any{{"rule_id": privRuleID, "amount": "5.00"}}}},
		{"stop_recurring_bills", map[string]any{"group_id": groupID, "rule_ids": []string{privRuleID}}},
	} {
		r, b := h.callTool(t, h.alexToken, tc.name, tc.args)
		if !r.IsError || b["status"] != "failed" {
			t.Fatalf("%s expected per-item not_found envelope, got %+v", tc.name, b)
		}
		if item := firstBatchResult(t, b); item["status"] != "failed" || item["error"] != "not_found" {
			t.Fatalf("%s expected per-item not_found, got %+v", tc.name, item)
		}
		if strings.Contains(r.Content[0].Text, "Private Secret") {
			t.Fatalf("%s leaked private rule payee: %s", tc.name, r.Content[0].Text)
		}
	}

	// 6. Validation errors (bad cadence, precision, currency, payer, splits, deleted link/unlink, control chars, empty link_expense_ids).
	createValidationCases := []map[string]any{
		{"amount": "10.00", "paid_by": "Alex", "next_run_date": nextDue},
		{"payee": "Bad", "amount": "10.123", "paid_by": "Alex", "next_run_date": nextDue},
		{"payee": "Bad", "amount": "1000", "currency": "JPY", "paid_by": "Alex", "next_run_date": nextDue},
		{"payee": "Bad", "amount": "10.00", "paid_by": "Ghost", "next_run_date": nextDue},
		{"payee": "Bad", "amount": "10.00", "paid_by": "Alex", "next_run_date": nextDue, "split_mode": "exact", "splits": []map[string]any{{"member": "Alex", "amount": "4.00"}}},
		{"payee": "Bad", "amount": "10.00", "paid_by": "Alex", "next_run_date": nextDue, "split_mode": "default", "splits": []map[string]any{{"member": "Alex"}}},
		{"payee": "Bad", "amount": "10.00", "paid_by": "Alex", "next_run_date": "not-a-date"},
		{"payee": "Bad", "amount": "10.00", "paid_by": "Alex", "next_run_date": nextDue, "tags": []string{"ok", "bad\x00tag"}},
	}
	for _, bill := range createValidationCases {
		r, b := h.callTool(t, h.alexToken, "create_recurring_bills", map[string]any{
			"group_id": groupID,
			"bills":    []map[string]any{bill},
		})
		if !r.IsError || b["status"] != "failed" {
			t.Fatalf("create_recurring_bills(%+v) expected per-item envelope, got isError=true body=%+v", bill, b)
		}
		if item := firstBatchResult(t, b); item["status"] != "failed" || item["error"] != "validation_error" {
			t.Fatalf("create_recurring_bills(%+v) expected failed validation_error, got %+v", bill, item)
		}
	}
	validationCases := []struct {
		name string
		args map[string]any
		want string
	}{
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
	h.callToolExpectRejected(t, h.alexToken, "create_recurring_bills", map[string]any{
		"group_id": groupID,
		"bills": []map[string]any{
			{
				"payee":            "Bad",
				"amount":           "10.00",
				"paid_by":          "Alex",
				"next_run_date":    nextDue,
				"link_expense_ids": []string{},
			},
		},
	}, "minItems")

	// 7. create_recurring_bills atomic rollback on missing and deleted link_expense_ids.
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
		r, b := h.callTool(t, h.alexToken, "create_recurring_bills", map[string]any{
			"group_id": groupID,
			"bills": []map[string]any{
				{
					"payee":            "Should Not Persist",
					"amount":           "15.00",
					"paid_by":          "Alex",
					"next_run_date":    nextDue,
					"link_expense_ids": tc.ids,
				},
			},
		})
		if !r.IsError || b["status"] != "failed" {
			t.Fatalf("create_recurring_bills %s expected per-item envelope, got %+v", tc.label, b)
		}
		if item := firstBatchResult(t, b); item["status"] != "failed" || item["error"] != tc.want {
			t.Fatalf("create_recurring_bills %s expected %s, got %+v", tc.label, tc.want, item)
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

	// 8. percent and shares split happy paths (in a single multi-item batch).
	splitRes, splitBody := h.callTool(t, h.alexToken, "create_recurring_bills", map[string]any{
		"group_id": groupID,
		"bills": []map[string]any{
			{
				"payee":         "Percent Utility",
				"amount":        "100.00",
				"paid_by":       "Alex",
				"split_mode":    "percent",
				"splits":        []map[string]any{{"member": "Alex", "percent": 60}, {"member": "Sam", "percent": 40}},
				"next_run_date": nextDue,
			},
			{
				"payee":         "Shares Utility",
				"amount":        "90.00",
				"paid_by":       "Sam",
				"split_mode":    "shares",
				"splits":        []map[string]any{{"member": "Alex", "shares": 2}, {"member": "Sam", "shares": 1}},
				"next_run_date": nextDue,
			},
		},
	})
	if splitRes.IsError {
		t.Fatalf("create_recurring_bills percent+shares failed: %+v", splitBody)
	}
	sResults := splitBody["results"].([]any)
	if sResults[0].(map[string]any)["rule"].(map[string]any)["split_mode"] != "percent" ||
		sResults[1].(map[string]any)["rule"].(map[string]any)["split_mode"] != "shares" {
		t.Fatalf("unexpected split modes in batch create: %+v", sResults)
	}

	// 9. JPY group rejects decimal amounts (e.g. "1000.5") and accepts whole yen ("1000").
	jpyGroupID := mustCreateGroup(t, h, h.alex.ID, "Tokyo", "JPY", []string{h.sam.ID})
	jpyRes, jpyBody := h.callTool(t, h.alexToken, "create_recurring_bills", map[string]any{
		"group_id": jpyGroupID,
		"bills": []map[string]any{
			{"payee": "Tokyo Fiber Bad", "amount": "1000.5", "paid_by": "Alex", "next_run_date": nextDue},
			{"payee": "Tokyo Fiber", "amount": "1000", "paid_by": "Alex", "next_run_date": nextDue},
		},
	})
	if jpyRes.IsError {
		t.Fatalf("expected partial-success envelope for JPY batch, got %+v", jpyBody)
	}
	jpyResults := jpyBody["results"].([]any)
	if jpyResults[0].(map[string]any)["status"] != "failed" || jpyResults[0].(map[string]any)["error"] != "validation_error" {
		t.Fatalf("expected validation_error for JPY decimal 1000.5, got %+v", jpyResults[0])
	}
	jpyRule := jpyResults[1].(map[string]any)["rule"].(map[string]any)
	if jpyRule["amount_minor"] != float64(1000) || jpyRule["currency"] != "JPY" {
		t.Fatalf("expected valid JPY recurring rule, got %+v", jpyRule)
	}

	// 10. Ambiguous member display name on paid_by returns per-item validation_error listing matches.
	dupUser, err := h.queries.CreateUser(ctx, sqlc.CreateUserParams{
		ID: "u_alex_2", Email: "alex2@example.com", Name: "Alex", CreatedAt: now.Format(time.RFC3339),
	})
	if err != nil {
		t.Fatalf("create duplicate-name user: %v", err)
	}
	ambigGroupID := mustCreateGroup(t, h, h.alex.ID, "Ambiguous", "USD", []string{dupUser.ID})
	ambigRes, ambigBody := h.callTool(t, h.alexToken, "create_recurring_bills", map[string]any{
		"group_id": ambigGroupID,
		"bills": []map[string]any{
			{"payee": "Gym", "amount": "40.00", "paid_by": "Alex", "next_run_date": nextDue},
		},
	})
	if !ambigRes.IsError || ambigBody["status"] != "failed" {
		t.Fatalf("expected per-item validation_error envelope, got %+v", ambigBody)
	}
	ambigItem := firstBatchResult(t, ambigBody)
	if ambigItem["status"] != "failed" || ambigItem["error"] != "validation_error" || !strings.Contains(ambigItem["message"].(string), "ambiguous") {
		t.Fatalf("expected ambiguous member validation_error, got %+v", ambigItem)
	}
}

func TestMCPUpdateRecurringBillsTagSemantics(t *testing.T) {
	ctx := context.Background()
	h := newMCPTestHarness(t, []string{"alex@example.com", "sam@example.com"}, nil, 40)
	groupID := mustCreateGroup(t, h, h.alex.ID, "Recurring Tags", "USD", []string{h.sam.ID})
	nextDue := time.Now().UTC().AddDate(0, 0, 10).Format("2006-01-02")

	ruleA := mustCreateRecurringREST(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Fiber ISP",
		"amount_minor":    7000,
		"paid_by_user_id": h.alex.ID,
		"frequency":       "monthly",
		"next_run_date":   nextDue,
		"tags":            []string{"utilities", "autopay", "keep"},
	})
	ruleB := mustCreateRecurringREST(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Music Sub",
		"amount_minor":    1500,
		"paid_by_user_id": h.alex.ID,
		"frequency":       "monthly",
		"next_run_date":   nextDue,
		"tags":            []string{"entertainment", "autopay"},
	})

	// 1. Batch incremental tags_add + tags_remove merges independently per rule (remove first, then add).
	res, body := h.callTool(t, h.alexToken, "update_recurring_bills", map[string]any{
		"group_id": groupID,
		"updates": []map[string]any{
			{
				"rule_id":     ruleA,
				"tags_remove": []string{"#AUTOPAY", "keep"},
				"tags_add":    []string{"  #Keep ", "Home Office", "home-office"},
			},
			{
				"rule_id":     ruleB,
				"tags_remove": []string{"autopay"},
				"tags_add":    []string{"family"},
			},
		},
	})
	if res.IsError {
		t.Fatalf("update_recurring_bills tags merge failed: %+v", body)
	}
	results := body["results"].([]any)
	ruleATags := toStringSlice(t, results[0].(map[string]any)["rule"].(map[string]any)["tags"])
	if !slices.Equal(ruleATags, []string{"utilities", "keep", "home-office"}) {
		t.Fatalf("ruleA tags = %v, want [utilities keep home-office]", ruleATags)
	}
	ruleBTags := toStringSlice(t, results[1].(map[string]any)["rule"].(map[string]any)["tags"])
	if !slices.Equal(ruleBTags, []string{"entertainment", "family"}) {
		t.Fatalf("ruleB tags = %v, want [entertainment family]", ruleBTags)
	}

	// 2. Mutual exclusivity & validation errors with exact message substring assertions.
	for _, tc := range []struct {
		name    string
		upd     map[string]any
		wantMsg string
	}{
		{"tags + tags_add", map[string]any{"rule_id": ruleA, "tags": []string{"x"}, "tags_add": []string{"y"}}, "cannot be combined"},
		{"tags + tags_remove", map[string]any{"rule_id": ruleA, "tags": []string{"x"}, "tags_remove": []string{"y"}}, "cannot be combined"},
		{"empty tags + empty tags_add", map[string]any{"rule_id": ruleA, "tags": []string{}, "tags_add": []string{}}, "cannot be combined"},
		{"empty tags + empty tags_remove", map[string]any{"rule_id": ruleA, "tags": []string{}, "tags_remove": []string{}}, "cannot be combined"},
		{"control char tags_add", map[string]any{"rule_id": ruleA, "tags_add": []string{"bad\x00tag"}}, "control characters"},
		{"control char tags_remove", map[string]any{"rule_id": ruleA, "tags_remove": []string{"bad\ntag"}}, "control characters"},
		{"oversized tags_add", map[string]any{"rule_id": ruleA, "tags_add": []string{strings.Repeat("z", maxTagLength+1)}}, "exceeds maximum length"},
		{"oversized tags_remove", map[string]any{"rule_id": ruleA, "tags_remove": []string{strings.Repeat("w", maxTagLength+1)}}, "exceeds maximum length"},
	} {
		r, b := h.callTool(t, h.alexToken, "update_recurring_bills", map[string]any{
			"group_id": groupID,
			"updates":  []map[string]any{tc.upd},
		})
		if !r.IsError || b["status"] != "failed" {
			t.Fatalf("%s: expected isError=true status=failed envelope, got isError=%v body=%+v", tc.name, r.IsError, b)
		}
		item := firstBatchResult(t, b)
		if item["status"] != "failed" || item["error"] != "validation_error" {
			t.Fatalf("%s: expected validation_error, got %+v", tc.name, item)
		}
		msg, _ := item["message"].(string)
		if !strings.Contains(msg, tc.wantMsg) {
			t.Fatalf("%s: message = %q, want substring %q", tc.name, msg, tc.wantMsg)
		}
	}

	// 3. Max-tags boundary: 21st tag fails without mutating existing tags; re-adding existing tag at 20 succeeds; remove 1 + add 1 succeeds atomically.
	twentyTags := make([]string, maxTagsPerExpense)
	for i := range twentyTags {
		twentyTags[i] = fmt.Sprintf("r%02d", i)
	}
	fullRule := mustCreateRecurringREST(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Full Tags Rule",
		"amount_minor":    1200,
		"paid_by_user_id": h.alex.ID,
		"frequency":       "monthly",
		"next_run_date":   nextDue,
		"tags":            twentyTags,
	})
	overRes, overBody := h.callTool(t, h.alexToken, "update_recurring_bills", map[string]any{
		"group_id": groupID,
		"updates":  []map[string]any{{"rule_id": fullRule, "tags_add": []string{"r20"}}},
	})
	if !overRes.IsError || overBody["status"] != "failed" {
		t.Fatalf("over-limit tags_add unexpected tool error: %+v", overBody)
	}
	overItem := firstBatchResult(t, overBody)
	if overItem["status"] != "failed" || overItem["error"] != "validation_error" || !strings.Contains(overItem["message"].(string), "at most 20 tags") {
		t.Fatalf("expected validation_error with 'at most 20 tags' on 21st tag, got %+v", overItem)
	}
	ruleAfterFail, err := h.queries.GetRecurringRuleInGroup(ctx, sqlc.GetRecurringRuleInGroupParams{ID: fullRule, GroupID: groupID})
	if err != nil {
		t.Fatalf("get fullRule after failed add: %v", err)
	}
	if got := parseTagsJSON(ruleAfterFail.TagsJson); !slices.Equal(got, twentyTags) {
		t.Fatalf("existing 20 recurring tags mutated after failed 21st add: got %v, want %v", got, twentyTags)
	}
	reAddRes, reAddBody := h.callTool(t, h.alexToken, "update_recurring_bills", map[string]any{
		"group_id": groupID,
		"updates":  []map[string]any{{"rule_id": fullRule, "tags_add": []string{"#R00", "r00"}}},
	})
	if reAddRes.IsError {
		t.Fatalf("re-add existing tag at cap failed: %+v", reAddBody)
	}
	reAddTags := toStringSlice(t, firstBatchResult(t, reAddBody)["rule"].(map[string]any)["tags"])
	if len(reAddTags) != maxTagsPerExpense || !slices.Equal(reAddTags, twentyTags) {
		t.Fatalf("re-add existing tag at cap changed tags: got %v (len=%d), want %v", reAddTags, len(reAddTags), twentyTags)
	}
	swapRes, swapBody := h.callTool(t, h.alexToken, "update_recurring_bills", map[string]any{
		"group_id": groupID,
		"updates":  []map[string]any{{"rule_id": fullRule, "tags_remove": []string{"r00"}, "tags_add": []string{"r20"}}},
	})
	if swapRes.IsError {
		t.Fatalf("swap tags failed: %+v", swapBody)
	}
	swTags := toStringSlice(t, firstBatchResult(t, swapBody)["rule"].(map[string]any)["tags"])
	if len(swTags) != maxTagsPerExpense || slices.Contains(swTags, "r00") || !slices.Contains(swTags, "r20") {
		t.Fatalf("unexpected swapped recurring tags (len=%d): %v", len(swTags), swTags)
	}

	// 4. Backward compatibility: tags: [] clears all tags.
	clrRes, clrBody := h.callTool(t, h.alexToken, "update_recurring_bills", map[string]any{
		"group_id": groupID,
		"updates":  []map[string]any{{"rule_id": ruleA, "tags": []string{}}},
	})
	if clrRes.IsError {
		t.Fatalf("tags clear failed: %+v", clrBody)
	}
	if clrTags := toStringSlice(t, firstBatchResult(t, clrBody)["rule"].(map[string]any)["tags"]); len(clrTags) != 0 {
		t.Fatalf("expected 0 tags after tags:[], got %v", clrTags)
	}

	// 5. Schema rejects >20 tags_add and >20 tags_remove, and rejects tags: null.
	twentyOneTags := make([]string, maxTagsPerExpense+1)
	for i := range twentyOneTags {
		twentyOneTags[i] = fmt.Sprintf("y%02d", i)
	}
	h.callToolExpectRejected(t, h.alexToken, "update_recurring_bills", map[string]any{
		"group_id": groupID,
		"updates":  []map[string]any{{"rule_id": ruleA, "tags_add": twentyOneTags}},
	}, "maxItems")
	h.callToolExpectRejected(t, h.alexToken, "update_recurring_bills", map[string]any{
		"group_id": groupID,
		"updates":  []map[string]any{{"rule_id": ruleA, "tags_remove": twentyOneTags}},
	}, "maxItems")
	h.callToolExpectRejected(t, h.alexToken, "update_recurring_bills", map[string]any{
		"group_id": groupID,
		"updates":  []map[string]any{{"rule_id": ruleA, "tags": nil}},
	}, `want "array"`)
}

func TestMCPRecurringEqualSplitOmittedSplits(t *testing.T) {
	h := newMCPTestHarness(t, []string{"alex@example.com", "sam@example.com"}, nil, 40)
	groupID := mustCreateGroup(t, h, h.alex.ID, "Recurring Equal", "USD", []string{h.sam.ID})
	nextRun := time.Now().UTC().AddDate(0, 1, 0).Format("2006-01-02")

	createRes, createBody := h.callTool(t, h.alexToken, "create_recurring_bills", map[string]any{
		"group_id": groupID,
		"bills": []map[string]any{
			{
				"payee":         "Internet",
				"amount":        "80.00",
				"paid_by":       "me",
				"split_mode":    "equal",
				"frequency":     "monthly",
				"next_run_date": nextRun,
			},
			{
				"payee":         "Gym",
				"amount":        "50.00",
				"paid_by":       "self",
				"split_mode":    "personal",
				"frequency":     "monthly",
				"next_run_date": nextRun,
			},
		},
	})
	if createRes.IsError {
		t.Fatalf("create_recurring_bills equal without splits failed: %+v", createBody)
	}
	results := createBody["results"].([]any)
	internetRule := results[0].(map[string]any)["rule"].(map[string]any)
	gymRule := results[1].(map[string]any)["rule"].(map[string]any)
	if internetRule["split_mode"] != "equal" || internetRule["paid_by_user_id"] != h.alex.ID {
		t.Fatalf("unexpected internet rule: %+v", internetRule)
	}
	if gymRule["paid_by_user_id"] != h.alex.ID {
		t.Fatalf("expected gym paid_by_user_id=%s for 'self', got %+v", h.alex.ID, gymRule["paid_by_user_id"])
	}
	if sc, ok := internetRule["split_config"].(map[string]any); ok {
		parts := toStringSlice(t, sc["participants"])
		if !slices.Contains(parts, h.alex.ID) || !slices.Contains(parts, h.sam.ID) {
			t.Fatalf("expected both members in internetRule split_config.participants, got %+v", parts)
		}
	}

	updRes, updBody := h.callTool(t, h.alexToken, "update_recurring_bills", map[string]any{
		"group_id": groupID,
		"updates": []map[string]any{{
			"rule_id":    gymRule["id"].(string),
			"split_mode": "equal",
		}},
	})
	if updRes.IsError {
		t.Fatalf("update_recurring_bills personal->equal without splits failed: %+v", updBody)
	}
	updatedGym := firstBatchResult(t, updBody)["rule"].(map[string]any)
	if updatedGym["split_mode"] != "equal" {
		t.Fatalf("expected equal split_mode after update, got %+v", updatedGym)
	}
	if sc, ok := updatedGym["split_config"].(map[string]any); ok {
		parts := toStringSlice(t, sc["participants"])
		if !slices.Contains(parts, h.alex.ID) || !slices.Contains(parts, h.sam.ID) {
			t.Fatalf("expected both members in updatedGym split_config.participants, got %+v", parts)
		}
	}
}
