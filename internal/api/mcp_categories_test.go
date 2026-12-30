package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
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

	apiDo := func(method, path string, body any) *httptest.ResponseRecorder {
		t.Helper()
		var buf *bytes.Reader
		if body != nil {
			raw, err := json.Marshal(body)
			if err != nil {
				t.Fatalf("marshal %s %s body: %v", method, path, err)
			}
			buf = bytes.NewReader(raw)
		} else {
			buf = bytes.NewReader(nil)
		}
		req := httptest.NewRequest(method, path, buf)
		req.Host = "ledger.example.com"
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		req.AddCookie(h.sessionCookie(t, h.alex.ID))
		rec := httptest.NewRecorder()
		h.router.ServeHTTP(rec, req)
		return rec
	}

	// 1. list_groups and get_group_summary include default categories and category_icons.
	listRes, listBody := h.callTool(t, h.alexToken, "list_groups", map[string]any{})
	if listRes.IsError {
		t.Fatalf("list_groups failed: %+v", listBody)
	}
	listedGroups, ok := listBody["groups"].([]any)
	if !ok || len(listedGroups) != 1 {
		t.Fatalf("list_groups groups = %+v, want 1 group", listBody["groups"])
	}
	listedGroup := listedGroups[0].(map[string]any)
	if got := toStringSlice(t, listedGroup["categories"]); !slices.Equal(got, defaultCats) {
		t.Fatalf("list_groups categories = %v, want %v", got, defaultCats)
	}
	gotListIcons, ok := listedGroup["category_icons"].(map[string]any)
	if !ok || gotListIcons["Groceries"] != "🛒" || gotListIcons["Other"] != "🧾" {
		t.Fatalf("list_groups category_icons = %+v, want starter defaults", listedGroup["category_icons"])
	}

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
	gotSumIcons, ok := sumBody["category_icons"].(map[string]any)
	if !ok || gotSumIcons["Groceries"] != "🛒" || gotSumIcons["Other"] != "🧾" {
		t.Fatalf("get_group_summary category_icons = %+v, want starter defaults", sumBody["category_icons"])
	}

	// 2. read-only token is rejected with insufficient_scope.
	_, roTok := seedOAuthGrant(t, h.queries, h.clientID, h.alex.ID, "ledger:read", time.Now().UTC().Add(time.Hour))
	roRes, roBody := h.callTool(t, roTok, "update_group_categories", map[string]any{
		"group_id":       groupID,
		"add":            []string{"Pets"},
		"category_icons": map[string]string{"Pets": "🐾"},
	})
	if !roRes.IsError || roBody["error"] != "insufficient_scope" {
		t.Fatalf("read-only update_group_categories expected insufficient_scope, got isError=%v body=%+v", roRes.IsError, roBody)
	}

	// 3. non-member group is rejected (forbidden, matching all other MCP tools via requireGroupMemberTx);
	// nonexistent group is rejected (not_found).
	nmRes, nmBody := h.callTool(t, h.alexToken, "update_group_categories", map[string]any{
		"group_id":       privateGroupID,
		"add":            []string{"Pets"},
		"category_icons": map[string]string{"Pets": "🐾"},
	})
	if !nmRes.IsError || nmBody["error"] != "forbidden" {
		t.Fatalf("non-member update_group_categories expected forbidden, got isError=%v body=%+v", nmRes.IsError, nmBody)
	}
	missRes, missBody := h.callTool(t, h.alexToken, "update_group_categories", map[string]any{
		"group_id":       "g_does_not_exist",
		"add":            []string{"Pets"},
		"category_icons": map[string]string{"Pets": "🐾"},
	})
	if !missRes.IsError || missBody["error"] != "not_found" {
		t.Fatalf("missing group update_group_categories expected not_found, got isError=%v body=%+v", missRes.IsError, missBody)
	}

	// 4. Validation errors: mutually exclusive, missing/empty, missing emoji on add/replace, invalid emoji, control chars, whitespace-only, >40 runes, >50 items.
	over40 := strings.Repeat("é", ledger.MaxCategoryRunes+1)
	badCases := []struct {
		label string
		args  map[string]any
	}{
		{"neither provided", map[string]any{"group_id": groupID}},
		{"empty category_icons alone", map[string]any{"group_id": groupID, "category_icons": map[string]string{}}},
		{"categories + add", map[string]any{"group_id": groupID, "categories": []string{"Food"}, "add": []string{"Pets"}}},
		{"categories + remove", map[string]any{"group_id": groupID, "categories": []string{"Food"}, "remove": []string{"Dining"}}},
		{"categories + empty add", map[string]any{"group_id": groupID, "categories": []string{"Food"}, "add": []string{}}},
		{"empty categories", map[string]any{"group_id": groupID, "categories": []string{}}},
		{"empty add and remove", map[string]any{"group_id": groupID, "add": []string{}, "remove": []string{}}},
		{"add new category without icon", map[string]any{"group_id": groupID, "add": []string{"Pets"}}},
		{"add new category with empty icon", map[string]any{"group_id": groupID, "add": []string{"Pets"}, "category_icons": map[string]string{"Pets": "   "}}},
		{"replace omitting Other icon", map[string]any{"group_id": groupID, "categories": []string{"Groceries", "Other"}, "category_icons": map[string]string{"Groceries": "🛒"}}},
		{"replace with new category missing icon", map[string]any{"group_id": groupID, "categories": []string{"Groceries", "Pets", "Other"}}},
		{"unknown category in category_icons", map[string]any{"group_id": groupID, "category_icons": map[string]string{"Nope": "🐾"}}},
		{"empty icon update on built-in", map[string]any{"group_id": groupID, "category_icons": map[string]string{"Dining": ""}}},
		{"control char in icon", map[string]any{"group_id": groupID, "category_icons": map[string]string{"Dining": "🍕\x00"}}},
		{"overlong icon", map[string]any{"group_id": groupID, "category_icons": map[string]string{"Dining": strings.Repeat("🍕", 33)}}},
		{"whitespace category", map[string]any{"group_id": groupID, "categories": []string{"   "}}},
		{"whitespace in add", map[string]any{"group_id": groupID, "add": []string{"   "}}},
		{"whitespace in remove", map[string]any{"group_id": groupID, "remove": []string{"   "}}},
		{"control char in categories", map[string]any{"group_id": groupID, "categories": []string{"Bad\nCat"}}},
		{"control char in add", map[string]any{"group_id": groupID, "add": []string{"Pets\x00"}}},
		{"control char in remove", map[string]any{"group_id": groupID, "remove": []string{"Dining\t"}}},
		{"41-rune category in categories", map[string]any{"group_id": groupID, "categories": []string{over40}}},
		{"41-rune category in add", map[string]any{"group_id": groupID, "add": []string{over40}}},
	}
	for _, tc := range badCases {
		res, body := h.callTool(t, h.alexToken, "update_group_categories", tc.args)
		if !res.IsError || body["error"] != "validation_error" {
			t.Fatalf("%s: expected validation_error, got isError=%v body=%+v", tc.label, res.IsError, body)
		}
	}

	// Full replacement categories with 51 items is rejected by schema maxItems.
	fiftyOne := make([]string, ledger.MaxGroupCategories+1)
	for i := range fiftyOne {
		fiftyOne[i] = fmt.Sprintf("Cat%d", i)
	}
	h.callToolExpectRejected(t, h.alexToken, "update_group_categories", map[string]any{
		"group_id":   groupID,
		"categories": fiftyOne,
	}, "maxItems")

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
		"category_icons": map[string]string{
			"Groceries": "🛒",
			"Utilities": "⚡",
			"Pets":      "🐾",
			"Other":     "🧾",
		},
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
	if repBody["url"] != wantURL {
		t.Fatalf("url = %v, want %v", repBody["url"], wantURL)
	}
	if _, hasWebURL := repBody["web_url"]; hasWebURL {
		t.Fatalf("expected url instead of web_url, got payload: %+v", repBody)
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
		"group_id":       groupID,
		"add":            []string{"utilities", "Kids"},
		"remove":         []string{"Pets", "Other"},
		"category_icons": map[string]string{"Kids": "👨‍👩‍👧‍👦"},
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

	// 8. Duplicate names inside add preserve first-seen casing.
	dupAddRes, dupAddBody := h.callTool(t, h.alexToken, "update_group_categories", map[string]any{
		"group_id":       groupID,
		"add":            []string{"Pets", "pets"},
		"category_icons": map[string]string{"Pets": "🐶"},
	})
	if dupAddRes.IsError {
		t.Fatalf("duplicate add failed: %+v", dupAddBody)
	}
	wantAfterDupAdd := []string{"Groceries", "Utilities", "Other", "Kids", "Pets"}
	if dupAddBody["changed"] != true {
		t.Fatalf("duplicate add changed = %v, want true", dupAddBody["changed"])
	}
	if got := toStringSlice(t, dupAddBody["categories"]); !slices.Equal(got, wantAfterDupAdd) {
		t.Fatalf("duplicate add categories = %v, want %v", got, wantAfterDupAdd)
	}
	if logs = countGroupUpdates(); len(logs) != 3 {
		t.Fatalf("expected 3 group_updated activity logs after dup add, got %d", len(logs))
	}

	// 8b. Icon-only update works on built-in and Other categories.
	iconOnlyRes, iconOnlyBody := h.callTool(t, h.alexToken, "update_group_categories", map[string]any{
		"group_id":       groupID,
		"category_icons": map[string]string{"Groceries": "🥕", "Other": "📦"},
	})
	if iconOnlyRes.IsError {
		t.Fatalf("icon-only update failed: %+v", iconOnlyBody)
	}
	if iconOnlyBody["changed"] != true {
		t.Fatalf("icon-only changed = %v, want true", iconOnlyBody["changed"])
	}
	updatedIcons := iconOnlyBody["category_icons"].(map[string]any)
	if updatedIcons["Groceries"] != "🥕" || updatedIcons["Other"] != "📦" {
		t.Fatalf("unexpected category_icons after icon-only update: %+v", updatedIcons)
	}
	if logs = countGroupUpdates(); len(logs) != 4 {
		t.Fatalf("expected 4 group_updated activity logs after icon-only update, got %d", len(logs))
	}

	// 9. No-op updates (redundant add + remove Other, unknown remove, equivalent full replacement)
	// return changed=false and write NO duplicate activity log entries.
	noopCases := []struct {
		label string
		args  map[string]any
	}{
		{"redundant add + remove Other", map[string]any{"group_id": groupID, "add": []string{"GROCERIES"}, "remove": []string{"other"}}},
		{"remove nonexistent category", map[string]any{"group_id": groupID, "remove": []string{"DoesNotExist"}}},
		{"equivalent full replacement", map[string]any{"group_id": groupID, "categories": wantAfterDupAdd}},
	}
	for _, tc := range noopCases {
		res, body := h.callTool(t, h.alexToken, "update_group_categories", tc.args)
		if res.IsError {
			t.Fatalf("%s failed: %+v", tc.label, body)
		}
		if body["changed"] != false {
			t.Fatalf("%s changed = %v, want false", tc.label, body["changed"])
		}
		if got := toStringSlice(t, body["categories"]); !slices.Equal(got, wantAfterDupAdd) {
			t.Fatalf("%s categories = %v, want %v", tc.label, got, wantAfterDupAdd)
		}
		if logs = countGroupUpdates(); len(logs) != 4 {
			t.Fatalf("%s wrote duplicate activity log: got %d, want 4", tc.label, len(logs))
		}
	}

	// 10. REST parity check: update via MCP reflected in GET /api/groups/{groupId}.
	getRec := apiDo(http.MethodGet, "/api/groups/"+groupID, nil)
	if getRec.Code != http.StatusOK {
		t.Fatalf("GET /api/groups/%s = %d, body=%s", groupID, getRec.Code, getRec.Body.String())
	}
	var restGroup GroupDetailDTO
	if err := json.Unmarshal(getRec.Body.Bytes(), &restGroup); err != nil {
		t.Fatalf("decode GET group: %v", err)
	}
	if !slices.Equal(restGroup.Categories, wantAfterDupAdd) {
		t.Fatalf("GET /api/groups categories = %v, want %v", restGroup.Categories, wantAfterDupAdd)
	}
	if restGroup.CategoryIcons["Groceries"] != "🥕" || restGroup.CategoryIcons["Other"] != "📦" {
		t.Fatalf("GET /api/groups category_icons = %+v, want Groceries=🥕 Other=📦", restGroup.CategoryIcons)
	}

	// 10b. list_groups reflects updated categories and custom category_icons.
	listRes2, listBody2 := h.callTool(t, h.alexToken, "list_groups", map[string]any{})
	if listRes2.IsError {
		t.Fatalf("list_groups (after icon update) failed: %+v", listBody2)
	}
	listedGroup2 := listBody2["groups"].([]any)[0].(map[string]any)
	if got := toStringSlice(t, listedGroup2["categories"]); !slices.Equal(got, wantAfterDupAdd) {
		t.Fatalf("list_groups updated categories = %v, want %v", got, wantAfterDupAdd)
	}
	gotListIcons2, ok := listedGroup2["category_icons"].(map[string]any)
	if !ok ||
		gotListIcons2["Groceries"] != "🥕" ||
		gotListIcons2["Utilities"] != "⚡" ||
		gotListIcons2["Other"] != "📦" ||
		gotListIcons2["Kids"] != "👨‍👩‍👧‍👦" ||
		gotListIcons2["Pets"] != "🐶" {
		t.Fatalf("list_groups updated category_icons = %+v, want custom icons", listedGroup2["category_icons"])
	}

	// 11. Full-replacement omitting "Other" when "Other" is already last is a no-op.
	restCatsNoOther := []string{"Groceries", "Utilities", "Kids"}
	patchRec := apiDo(http.MethodPatch, "/api/groups/"+groupID, map[string]any{
		"categories": restCatsNoOther,
	})
	if patchRec.Code != http.StatusOK {
		t.Fatalf("PATCH /api/groups/%s = %d, body=%s", groupID, patchRec.Code, patchRec.Body.String())
	}
	wantAfterREST := []string{"Groceries", "Utilities", "Kids", "Other"}
	// Reverse REST parity check: PATCH via REST reflected in get_group_summary.
	sumRes2, sumBody2 := h.callTool(t, h.alexToken, "get_group_summary", map[string]any{
		"group_id": groupID,
	})
	if sumRes2.IsError {
		t.Fatalf("get_group_summary (after REST patch) failed: %+v", sumBody2)
	}
	if got := toStringSlice(t, sumBody2["categories"]); !slices.Equal(got, wantAfterREST) {
		t.Fatalf("get_group_summary updated categories = %v, want %v", got, wantAfterREST)
	}
	logsBeforeNoopOther := len(countGroupUpdates())
	noopOtherRes, noopOtherBody := h.callTool(t, h.alexToken, "update_group_categories", map[string]any{
		"group_id":   groupID,
		"categories": restCatsNoOther,
	})
	if noopOtherRes.IsError {
		t.Fatalf("full-replacement omitting trailing Other failed: %+v", noopOtherBody)
	}
	if noopOtherBody["changed"] != false {
		t.Fatalf("full-replacement omitting trailing Other changed = %v, want false", noopOtherBody["changed"])
	}
	if got := toStringSlice(t, noopOtherBody["categories"]); !slices.Equal(got, wantAfterREST) {
		t.Fatalf("full-replacement omitting trailing Other categories = %v, want %v", got, wantAfterREST)
	}
	if gotLogs := len(countGroupUpdates()); gotLogs != logsBeforeNoopOther {
		t.Fatalf("full-replacement omitting trailing Other wrote activity log: got %d, want %d", gotLogs, logsBeforeNoopOther)
	}

	// 12. Incremental add pushing total past ledger.MaxGroupCategories (50) returns validation_error.
	fortyNine := make([]string, ledger.MaxGroupCategories-1)
	fortyNineIcons := map[string]string{"Other": "📦"}
	for i := range fortyNine {
		fortyNine[i] = fmt.Sprintf("LimitCat%d", i)
		fortyNineIcons[fortyNine[i]] = "🏷️"
	}
	fillRes, fillBody := h.callTool(t, h.alexToken, "update_group_categories", map[string]any{
		"group_id":       groupID,
		"categories":     fortyNine,
		"category_icons": fortyNineIcons,
	})
	if fillRes.IsError {
		t.Fatalf("filling to 50 categories (49 + Other) failed: %+v", fillBody)
	}
	if got := toStringSlice(t, fillBody["categories"]); len(got) != ledger.MaxGroupCategories {
		t.Fatalf("expected %d categories after fill, got %d", ledger.MaxGroupCategories, len(got))
	}
	overflowRes, overflowBody := h.callTool(t, h.alexToken, "update_group_categories", map[string]any{
		"group_id":       groupID,
		"add":            []string{"OneTooMany"},
		"category_icons": map[string]string{"OneTooMany": "➕"},
	})
	if !overflowRes.IsError || overflowBody["error"] != "validation_error" {
		t.Fatalf("incremental add past 50: expected validation_error, got isError=%v body=%+v", overflowRes.IsError, overflowBody)
	}
}
