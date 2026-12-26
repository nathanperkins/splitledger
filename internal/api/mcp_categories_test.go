package api

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/ledger"
)

func toStringSlice(t *testing.T, v any) []string {
	t.Helper()
	raw, ok := v.([]any)
	if !ok {
		t.Fatalf("expected []any, got %T (%v)", v, v)
	}
	out := make([]string, len(raw))
	for i, item := range raw {
		s, ok := item.(string)
		if !ok {
			t.Fatalf("element %d: expected string, got %T (%v)", i, item, item)
		}
		out[i] = s
	}
	return out
}

func TestMCPGroupCategoriesVisibilityAndManagement(t *testing.T) {
	ctx := context.Background()
	h := newMCPTestHarness(t, []string{"alex@example.com", "sam@example.com"}, nil, 40)

	groupID := mustCreateGroup(t, h, h.alex.ID, "Cat House", "USD", []string{h.sam.ID})
	privateGroupID := mustCreateGroup(t, h, h.sam.ID, "Sam Solo", "USD", nil)
	defaultCats := ledger.DefaultCategories()

	// Seed an expense with "Dining" so we can confirm existing expenses retain their category string.
	expID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Corner Taco",
		"expense_date":    time.Now().UTC().Format("2006-01-02"),
		"amount_minor":    1500,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
		"category":        "Dining",
		"participants":    []string{h.alex.ID, h.sam.ID},
	})

	// 1. get_group_summary includes default categories.
	sumRes, sumBody := h.callTool(t, h.alexToken, "get_group_summary", map[string]any{
		"group_id": groupID,
	})
	if sumRes.IsError {
		t.Fatalf("get_group_summary failed: %+v", sumBody)
	}
	gotSumCats := toStringSlice(t, sumBody["categories"])
	if !slices.Equal(gotSumCats, defaultCats) {
		t.Fatalf("get_group_summary categories = %v, want %v", gotSumCats, defaultCats)
	}

	// 2. read-only token is rejected with insufficient_scope.
	_, roTok := seedOAuthGrant(t, h.queries, h.clientID, h.alex.ID, "ledger:read", time.Now().UTC().Add(time.Hour))
	roRes, roBody := h.callTool(t, roTok, "update_group_categories", map[string]any{
		"group_id": groupID,
		"add":      []string{"Pets"},
	})
	if !roRes.IsError || roBody["error"] != "insufficient_scope" {
		t.Fatalf("read-only update_group_categories expected insufficient_scope, got isError=%v body=%+v", roRes.IsError, roBody)
	}

	// 3. non-member group is rejected (forbidden, matching all other MCP tools via requireGroupMemberTx);
	// nonexistent group is rejected (not_found).
	nmRes, nmBody := h.callTool(t, h.alexToken, "update_group_categories", map[string]any{
		"group_id": privateGroupID,
		"add":      []string{"Pets"},
	})
	if !nmRes.IsError || nmBody["error"] != "forbidden" {
		t.Fatalf("non-member update_group_categories expected forbidden, got isError=%v body=%+v", nmRes.IsError, nmBody)
	}
	missRes, missBody := h.callTool(t, h.alexToken, "update_group_categories", map[string]any{
		"group_id": "g_does_not_exist",
		"add":      []string{"Pets"},
	})
	if !missRes.IsError || missBody["error"] != "not_found" {
		t.Fatalf("missing group update_group_categories expected not_found, got isError=%v body=%+v", missRes.IsError, missBody)
	}

	// 4. Validation errors: mutually exclusive, missing/empty, control chars, whitespace-only.
	badCases := []struct {
		label string
		args  map[string]any
	}{
		{"neither provided", map[string]any{"group_id": groupID}},
		{"categories + add", map[string]any{"group_id": groupID, "categories": []string{"Food"}, "add": []string{"Pets"}}},
		{"categories + remove", map[string]any{"group_id": groupID, "categories": []string{"Food"}, "remove": []string{"Dining"}}},
		{"categories + empty add", map[string]any{"group_id": groupID, "categories": []string{"Food"}, "add": []string{}}},
		{"empty categories", map[string]any{"group_id": groupID, "categories": []string{}}},
		{"empty add and remove", map[string]any{"group_id": groupID, "add": []string{}, "remove": []string{}}},
		{"whitespace category", map[string]any{"group_id": groupID, "categories": []string{"   "}}},
		{"control char in categories", map[string]any{"group_id": groupID, "categories": []string{"Bad\nCat"}}},
		{"control char in add", map[string]any{"group_id": groupID, "add": []string{"Pets\x00"}}},
		{"control char in remove", map[string]any{"group_id": groupID, "remove": []string{"Dining\t"}}},
	}
	for _, tc := range badCases {
		res, body := h.callTool(t, h.alexToken, "update_group_categories", tc.args)
		if !res.IsError || body["error"] != "validation_error" {
			t.Fatalf("%s: expected validation_error, got isError=%v body=%+v", tc.label, res.IsError, body)
		}
	}

	// Confirm zero group_updated activity logs were written before the first real update.
	countGroupUpdates := func() []sqlc.ActivityLog {
		t.Helper()
		rows, err := h.queries.ListGroupActivityLogs(ctx, groupID)
		if err != nil {
			t.Fatalf("list activity logs: %v", err)
		}
		var out []sqlc.ActivityLog
		for _, r := range rows {
			if r.Action == "group_updated" {
				out = append(out, r)
			}
		}
		return out
	}
	if logs := countGroupUpdates(); len(logs) != 0 {
		t.Fatalf("expected 0 group_updated activity logs before changes, got %d", len(logs))
	}

	// 5. Full replacement list (deduplicates case-insensitively and preserves "Other").
	repRes, repBody := h.callTool(t, h.alexToken, "update_group_categories", map[string]any{
		"group_id":   groupID,
		"categories": []string{"Groceries", "  groceries ", "Utilities", "Pets"},
	})
	if repRes.IsError {
		t.Fatalf("full replacement failed: %+v", repBody)
	}
	wantAfterReplace := []string{"Groceries", "Utilities", "Pets", "Other"}
	if repBody["group_id"] != groupID {
		t.Fatalf("group_id = %v, want %v", repBody["group_id"], groupID)
	}
	if repBody["changed"] != true {
		t.Fatalf("changed = %v, want true", repBody["changed"])
	}
	if got := toStringSlice(t, repBody["categories"]); !slices.Equal(got, wantAfterReplace) {
		t.Fatalf("categories = %v, want %v", got, wantAfterReplace)
	}
	if prev := toStringSlice(t, repBody["previous_categories"]); !slices.Equal(prev, defaultCats) {
		t.Fatalf("previous_categories = %v, want %v", prev, defaultCats)
	}
	wantURL := testMCPPublicURL + "/groups/" + groupID + "/settings"
	if repBody["web_url"] != wantURL {
		t.Fatalf("web_url = %v, want %v", repBody["web_url"], wantURL)
	}

	logs := countGroupUpdates()
	if len(logs) != 1 {
		t.Fatalf("expected 1 group_updated activity log after replace, got %d", len(logs))
	}
	var beforeState, afterState groupDetailsAuditState
	if err := json.Unmarshal([]byte(logs[0].BeforeJson.String), &beforeState); err != nil {
		t.Fatalf("unmarshal before_json: %v", err)
	}
	if err := json.Unmarshal([]byte(logs[0].AfterJson.String), &afterState); err != nil {
		t.Fatalf("unmarshal after_json: %v", err)
	}
	if !slices.Equal(beforeState.Categories, defaultCats) || !slices.Equal(afterState.Categories, wantAfterReplace) {
		t.Fatalf("unexpected audit diff: before=%v after=%v", beforeState.Categories, afterState.Categories)
	}
	if !strings.Contains(logs[0].Summary, "categories") {
		t.Fatalf("expected summary to mention categories, got %q", logs[0].Summary)
	}

	// 6. Existing expense retains its current category string ("Dining") even though removed from group list.
	expRow, err := h.queries.GetExpenseInGroup(ctx, sqlc.GetExpenseInGroupParams{ID: expID, GroupID: groupID})
	if err != nil {
		t.Fatalf("get expense: %v", err)
	}
	if expRow.Category != "Dining" {
		t.Fatalf("expense category changed to %q, want %q", expRow.Category, "Dining")
	}

	// 7. Incremental add + remove ("Other" always preserved, case-insensitive add dedup).
	incRes, incBody := h.callTool(t, h.alexToken, "update_group_categories", map[string]any{
		"group_id": groupID,
		"add":      []string{"utilities", "Kids"},
		"remove":   []string{"Pets", "Other"},
	})
	if incRes.IsError {
		t.Fatalf("incremental update failed: %+v", incBody)
	}
	wantAfterInc := []string{"Groceries", "Utilities", "Other", "Kids"}
	if incBody["changed"] != true {
		t.Fatalf("incremental changed = %v, want true", incBody["changed"])
	}
	if got := toStringSlice(t, incBody["categories"]); !slices.Equal(got, wantAfterInc) {
		t.Fatalf("incremental categories = %v, want %v", got, wantAfterInc)
	}
	if prev := toStringSlice(t, incBody["previous_categories"]); !slices.Equal(prev, wantAfterReplace) {
		t.Fatalf("incremental previous_categories = %v, want %v", prev, wantAfterReplace)
	}
	if logs = countGroupUpdates(); len(logs) != 2 {
		t.Fatalf("expected 2 group_updated activity logs after incremental change, got %d", len(logs))
	}

	// 8. No-op update (adding existing case-insensitively and removing "Other") returns changed=false
	// and writes NO duplicate activity log entry.
	noopRes, noopBody := h.callTool(t, h.alexToken, "update_group_categories", map[string]any{
		"group_id": groupID,
		"add":      []string{"GROCERIES"},
		"remove":   []string{"other"},
	})
	if noopRes.IsError {
		t.Fatalf("noop update failed: %+v", noopBody)
	}
	if noopBody["changed"] != false {
		t.Fatalf("noop changed = %v, want false", noopBody["changed"])
	}
	if got := toStringSlice(t, noopBody["categories"]); !slices.Equal(got, wantAfterInc) {
		t.Fatalf("noop categories = %v, want %v", got, wantAfterInc)
	}
	if logs = countGroupUpdates(); len(logs) != 2 {
		t.Fatalf("expected no duplicate activity log for changed=false, got %d", len(logs))
	}

	// 9. get_group_summary reflects the updated categories.
	sumRes2, sumBody2 := h.callTool(t, h.alexToken, "get_group_summary", map[string]any{
		"group_id": groupID,
	})
	if sumRes2.IsError {
		t.Fatalf("get_group_summary (after update) failed: %+v", sumBody2)
	}
	if got := toStringSlice(t, sumBody2["categories"]); !slices.Equal(got, wantAfterInc) {
		t.Fatalf("get_group_summary updated categories = %v, want %v", got, wantAfterInc)
	}
}
