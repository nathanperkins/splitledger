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

func TestMCPUpdateExpensesCollectionSemantics(t *testing.T) {
	ctx := context.Background()
	h := newMCPTestHarness(t, []string{"alex@example.com", "sam@example.com"}, nil, 40)
	rwTok := h.alexToken
	groupID := mustCreateGroup(t, h, h.alex.ID, "Semantics Group", "USD", []string{h.sam.ID})
	today := time.Now().UTC().Format("2006-01-02")
	oldDate := time.Now().UTC().AddDate(0, 0, -60).Format("2006-01-02")
	settleDate := time.Now().UTC().AddDate(0, 0, -5).Format("2006-01-02")

	// Seed an out-of-window settled expense with tags and metadata to verify visibility guard.
	oldExpID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Old Hidden Vendor",
		"expense_date":    oldDate,
		"amount_minor":    4000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
		"tags":            []string{"secret-old-tag"},
		"metadata":        map[string]string{"secret_old_key": "secret-old-val"},
	})
	mustSettle(t, h, h.alex.ID, groupID, h.sam.ID, h.alex.ID, 2000, settleDate)

	expA := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Vendor A",
		"expense_date":    today,
		"amount_minor":    1500,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
		"tags":            []string{"groceries", "weekly", "keep"},
		"metadata": map[string]string{
			"imported_at": "2026-12-20T00:00:00Z",
			"order_id":    "A-1",
			"source":      "csv",
		},
	})
	expB := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Vendor B",
		"expense_date":    today,
		"amount_minor":    2000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
		"tags":            []string{"travel", "weekly"},
	})

	// 1. Batch tags_add + tags_remove merges independently against each expense's own existing tags.
	// Also verifies normalization (#, uppercase, spaces -> "-"), dedupe, remove-then-add overlap ordering,
	// and that expA's metadata survives a tag-only update untouched.
	batchRes, batchBody := h.callTool(t, rwTok, "update_expenses", map[string]any{
		"group_id": groupID,
		"updates": []map[string]any{
			{
				"expense_id":  expA,
				"tags_remove": []string{"#WEEKLY", "keep"},
				"tags_add":    []string{"  #Keep ", "Bulk Shop", "bulk-shop"},
			},
			{
				"expense_id":  expB,
				"tags_remove": []string{"weekly"},
				"tags_add":    []string{"flight"},
			},
		},
	})
	if batchRes.IsError {
		t.Fatalf("batch tags update failed: %+v", batchBody)
	}
	results := batchBody["results"].([]any)
	expAUpdated := results[0].(map[string]any)["expense"].(map[string]any)
	expATags := toStringSlice(t, expAUpdated["tags"])
	if !slices.Equal(expATags, []string{"groceries", "keep", "bulk-shop"}) {
		t.Fatalf("expA tags = %v, want [groceries keep bulk-shop]", expATags)
	}
	expAMeta := expAUpdated["metadata"].(map[string]any)
	if len(expAMeta) != 3 || expAMeta["imported_at"] != "2026-12-20T00:00:00Z" || expAMeta["order_id"] != "A-1" || expAMeta["source"] != "csv" {
		t.Fatalf("expected expA metadata preserved on tag-only update, got %+v", expAMeta)
	}
	expBTags := toStringSlice(t, results[1].(map[string]any)["expense"].(map[string]any)["tags"])
	if !slices.Equal(expBTags, []string{"travel", "flight"}) {
		t.Fatalf("expB tags = %v, want [travel flight]", expBTags)
	}

	// 2. Mutual exclusivity & validation errors (asserting exact message substrings on every case).
	for _, tc := range []struct {
		name    string
		upd     map[string]any
		wantMsg string
	}{
		{"tags + tags_add", map[string]any{"expense_id": expA, "tags": []string{"x"}, "tags_add": []string{"y"}}, "cannot be combined"},
		{"tags + tags_remove", map[string]any{"expense_id": expA, "tags": []string{"x"}, "tags_remove": []string{"y"}}, "cannot be combined"},
		{"empty tags + empty tags_add", map[string]any{"expense_id": expA, "tags": []string{}, "tags_add": []string{}}, "cannot be combined"},
		{"empty tags + empty tags_remove", map[string]any{"expense_id": expA, "tags": []string{}, "tags_remove": []string{}}, "cannot be combined"},
		{"control char tags replace", map[string]any{"expense_id": expA, "tags": []string{"bad\x00tag"}}, "control characters"},
		{"control char tags_add", map[string]any{"expense_id": expA, "tags_add": []string{"bad\x00tag"}}, "control characters"},
		{"control char tags_remove", map[string]any{"expense_id": expA, "tags_remove": []string{"bad\ntag"}}, "control characters"},
		{"oversized tags_add", map[string]any{"expense_id": expA, "tags_add": []string{strings.Repeat("a", maxTagLength+1)}}, "exceeds maximum length"},
		{"oversized tags_remove", map[string]any{"expense_id": expA, "tags_remove": []string{strings.Repeat("b", maxTagLength+1)}}, "exceeds maximum length"},
		{"metadata + metadata_set", map[string]any{"expense_id": expA, "metadata": map[string]string{"a": "1"}, "metadata_set": map[string]string{"b": "2"}}, "cannot be combined"},
		{"metadata + metadata_remove", map[string]any{"expense_id": expA, "metadata": map[string]string{"a": "1"}, "metadata_remove": []string{"b"}}, "cannot be combined"},
		{"empty metadata + empty metadata_set", map[string]any{"expense_id": expA, "metadata": map[string]string{}, "metadata_set": map[string]string{}}, "cannot be combined"},
		{"empty metadata + empty metadata_remove", map[string]any{"expense_id": expA, "metadata": map[string]string{}, "metadata_remove": []string{}}, "cannot be combined"},
		{"metadata duplicate trimmed key", map[string]any{"expense_id": expA, "metadata": map[string]string{"a": "1", " a ": "2"}}, "duplicate metadata key"},
		{"metadata control char key", map[string]any{"expense_id": expA, "metadata": map[string]string{"bad\x00key": "v"}}, "control characters"},
		{"metadata control char value", map[string]any{"expense_id": expA, "metadata": map[string]string{"k": "bad\x00v"}}, "control characters"},
		{"metadata empty whitespace key", map[string]any{"expense_id": expA, "metadata": map[string]string{"   ": "v"}}, "must not be empty"},
		{"metadata oversized key", map[string]any{"expense_id": expA, "metadata": map[string]string{strings.Repeat("k", maxMetadataKeyLength+1): "v"}}, "exceeds maximum length"},
		{"metadata oversized value", map[string]any{"expense_id": expA, "metadata": map[string]string{"k": strings.Repeat("v", maxMetadataValueLength+1)}}, "exceeds maximum length"},
	} {
		res, body := h.callTool(t, rwTok, "update_expenses", map[string]any{
			"group_id": groupID,
			"updates":  []map[string]any{tc.upd},
		})
		if !res.IsError || body["status"] != "failed" {
			t.Fatalf("%s: expected isError=true status=failed envelope, got isError=%v body=%+v", tc.name, res.IsError, body)
		}
		item := body["results"].([]any)[0].(map[string]any)
		if item["status"] != "failed" || item["error"] != "validation_error" {
			t.Fatalf("%s: expected validation_error, got %+v", tc.name, item)
		}
		msg, _ := item["message"].(string)
		if !strings.Contains(msg, tc.wantMsg) {
			t.Fatalf("%s: message = %q, want substring %q", tc.name, msg, tc.wantMsg)
		}
	}

	// 3. Max-tags boundary: adding a 21st tag fails without mutating existing tags; removing 1 + adding 1 succeeds atomically.
	twentyTags := make([]string, maxTagsPerExpense)
	for i := range twentyTags {
		twentyTags[i] = fmt.Sprintf("t%02d", i)
	}
	fullTagExp := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Full Tags",
		"expense_date":    today,
		"amount_minor":    1000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
		"tags":            twentyTags,
	})
	overRes, overBody := h.callTool(t, rwTok, "update_expenses", map[string]any{
		"group_id": groupID,
		"updates":  []map[string]any{{"expense_id": fullTagExp, "tags_add": []string{"t20"}}},
	})
	if !overRes.IsError || overBody["status"] != "failed" {
		t.Fatalf("over-limit tags_add unexpected tool error: %+v", overBody)
	}
	overItem := overBody["results"].([]any)[0].(map[string]any)
	if overItem["status"] != "failed" || overItem["error"] != "validation_error" || !strings.Contains(overItem["message"].(string), "at most 20 tags") {
		t.Fatalf("expected validation_error with 'at most 20 tags' on 21st tag, got %+v", overItem)
	}
	rowAfterFail, err := h.queries.GetExpenseInGroup(ctx, sqlc.GetExpenseInGroupParams{ID: fullTagExp, GroupID: groupID})
	if err != nil {
		t.Fatalf("get fullTagExp after failed add: %v", err)
	}
	if got := parseTagsJSON(rowAfterFail.TagsJson); !slices.Equal(got, twentyTags) {
		t.Fatalf("existing 20 tags mutated after failed 21st add: got %v, want %v", got, twentyTags)
	}
	swapRes, swapBody := h.callTool(t, rwTok, "update_expenses", map[string]any{
		"group_id": groupID,
		"updates":  []map[string]any{{"expense_id": fullTagExp, "tags_remove": []string{"t00"}, "tags_add": []string{"t20"}}},
	})
	if swapRes.IsError {
		t.Fatalf("swap tags failed: %+v", swapBody)
	}
	swTags := toStringSlice(t, swapBody["results"].([]any)[0].(map[string]any)["expense"].(map[string]any)["tags"])
	if len(swTags) != maxTagsPerExpense || slices.Contains(swTags, "t00") || !slices.Contains(swTags, "t20") {
		t.Fatalf("unexpected swapped tags (len=%d): %v", len(swTags), swTags)
	}

	// 4. Schema checks via tools/list plus bounds and null rejections.
	listRec := h.postMCP(t, rwTok, "2025-11-25", map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "tools/list",
	}, nil)
	if listRec.Code != http.StatusOK {
		t.Fatalf("tools/list HTTP %d body=%s", listRec.Code, listRec.Body.String())
	}
	var listRPC jsonRPCResp
	if err := json.Unmarshal(listRec.Body.Bytes(), &listRPC); err != nil {
		t.Fatalf("decode tools/list rpc: %v", err)
	}
	var listRes struct {
		Tools []struct {
			Name        string `json:"name"`
			InputSchema struct {
				Properties map[string]struct {
					Items struct {
						Properties map[string]json.RawMessage `json:"properties"`
					} `json:"items"`
				} `json:"properties"`
			} `json:"inputSchema"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(listRPC.Result, &listRes); err != nil {
		t.Fatalf("decode tools/list tools: %v", err)
	}
	checkProps := func(toolName string, want []string) {
		t.Helper()
		for _, tool := range listRes.Tools {
			if tool.Name != toolName {
				continue
			}
			props := tool.InputSchema.Properties["updates"].Items.Properties
			for _, p := range want {
				if _, ok := props[p]; !ok {
					t.Fatalf("%s schema missing property %q (have: %v)", toolName, p, props)
				}
			}
			return
		}
		t.Fatalf("tool %q not found in tools/list", toolName)
	}
	checkProps("update_expenses", []string{"tags", "tags_add", "tags_remove", "metadata", "metadata_set", "metadata_remove"})
	checkProps("update_recurring_bills", []string{"tags", "tags_add", "tags_remove"})

	twentyOneTags := make([]string, maxTagsPerExpense+1)
	for i := range twentyOneTags {
		twentyOneTags[i] = fmt.Sprintf("x%02d", i)
	}
	tooManyMeta := make(map[string]string, maxMetadataEntries+1)
	tooManyMetaRemove := make([]string, maxMetadataEntries+1)
	for i := range maxMetadataEntries + 1 {
		key := fmt.Sprintf("k%02d", i)
		tooManyMeta[key] = "v"
		tooManyMetaRemove[i] = key
	}
	h.callToolExpectRejected(t, rwTok, "update_expenses", map[string]any{
		"group_id": groupID,
		"updates":  []map[string]any{{"expense_id": expA, "tags": twentyOneTags}},
	}, "maxItems")
	h.callToolExpectRejected(t, rwTok, "update_expenses", map[string]any{
		"group_id": groupID,
		"updates":  []map[string]any{{"expense_id": expA, "tags_add": twentyOneTags}},
	}, "maxItems")
	h.callToolExpectRejected(t, rwTok, "update_expenses", map[string]any{
		"group_id": groupID,
		"updates":  []map[string]any{{"expense_id": expA, "tags_remove": twentyOneTags}},
	}, "maxItems")
	h.callToolExpectRejected(t, rwTok, "update_expenses", map[string]any{
		"group_id": groupID,
		"updates":  []map[string]any{{"expense_id": expA, "metadata": tooManyMeta}},
	}, "maxProperties")
	h.callToolExpectRejected(t, rwTok, "update_expenses", map[string]any{
		"group_id": groupID,
		"updates":  []map[string]any{{"expense_id": expA, "metadata_set": tooManyMeta}},
	}, "maxProperties")
	h.callToolExpectRejected(t, rwTok, "update_expenses", map[string]any{
		"group_id": groupID,
		"updates":  []map[string]any{{"expense_id": expA, "metadata_remove": tooManyMetaRemove}},
	}, "maxItems")
	h.callToolExpectRejected(t, rwTok, "update_expenses", map[string]any{
		"group_id": groupID,
		"updates":  []map[string]any{{"expense_id": expA, "metadata": nil}},
	}, `want "object"`)
	h.callToolExpectRejected(t, rwTok, "update_expenses", map[string]any{
		"group_id": groupID,
		"updates":  []map[string]any{{"expense_id": expA, "tags": nil}},
	}, `want "array"`)

	// 5. Full-replace metadata: {} clears ALL metadata directly including imported_at, then {"fresh": "yes"} sets it.
	clrMetaRes, clrMetaBody := h.callTool(t, rwTok, "update_expenses", map[string]any{
		"group_id": groupID,
		"updates":  []map[string]any{{"expense_id": expA, "metadata": map[string]string{}}},
	})
	if clrMetaRes.IsError {
		t.Fatalf("metadata clear failed: %+v", clrMetaBody)
	}
	clrMeta := clrMetaBody["results"].([]any)[0].(map[string]any)["expense"].(map[string]any)["metadata"].(map[string]any)
	if len(clrMeta) != 0 {
		t.Fatalf("expected empty metadata (incl. imported_at cleared) after {}, got %+v", clrMeta)
	}
	repRes, repBody := h.callTool(t, rwTok, "update_expenses", map[string]any{
		"group_id": groupID,
		"updates":  []map[string]any{{"expense_id": expA, "metadata": map[string]string{"fresh": "yes"}}},
	})
	if repRes.IsError {
		t.Fatalf("full metadata replace failed: %+v", repBody)
	}
	repMeta := repBody["results"].([]any)[0].(map[string]any)["expense"].(map[string]any)["metadata"].(map[string]any)
	if len(repMeta) != 1 || repMeta["fresh"] != "yes" {
		t.Fatalf("expected metadata replaced with {fresh:yes}, got %+v", repMeta)
	}
	// Clear again so expB / expA no-op tests start cleanly.
	clrMeta2Res, clrMeta2Body := h.callTool(t, rwTok, "update_expenses", map[string]any{
		"group_id": groupID,
		"updates":  []map[string]any{{"expense_id": expA, "metadata": map[string]string{}}},
	})
	if clrMeta2Res.IsError {
		t.Fatalf("second metadata clear failed: %+v", clrMeta2Body)
	}

	// 6. No-op checks: adding existing tag, removing nonexistent tag, empty tags_add/tags_remove,
	// and metadata: {} on already-empty metadata emit zero new edited activity_logs entries.
	countEdits := func(expID string) int {
		t.Helper()
		logs, err := h.queries.ListGroupActivityLogsByCreatedDescIDDesc(ctx, groupID)
		if err != nil {
			t.Fatalf("list activity logs: %v", err)
		}
		var n int
		for _, l := range logs {
			if l.EntityType == "expense" && l.EntityID == expID && l.Action == "edited" {
				n++
			}
		}
		return n
	}
	editsBefore := countEdits(expA)
	for _, tc := range []struct {
		name string
		upd  map[string]any
	}{
		{"re-add existing tag", map[string]any{"expense_id": expA, "tags_add": []string{"#GROCERIES"}}},
		{"remove nonexistent tag", map[string]any{"expense_id": expA, "tags_remove": []string{"does-not-exist"}}},
		{"empty tags_add and tags_remove", map[string]any{"expense_id": expA, "tags_add": []string{}, "tags_remove": []string{}}},
		{"metadata {} on already-empty", map[string]any{"expense_id": expA, "metadata": map[string]string{}}},
	} {
		r, b := h.callTool(t, rwTok, "update_expenses", map[string]any{
			"group_id": groupID,
			"updates":  []map[string]any{tc.upd},
		})
		if r.IsError {
			t.Fatalf("no-op %s failed: %+v", tc.name, b)
		}
		if item := b["results"].([]any)[0].(map[string]any); item["status"] != "updated" {
			t.Fatalf("no-op %s expected updated status, got %+v", tc.name, item)
		}
	}
	if editsAfter := countEdits(expA); editsAfter != editsBefore {
		t.Fatalf("expected no-op tag/metadata updates not to emit activity logs: before=%d after=%d", editsBefore, editsAfter)
	}

	// 7. Out-of-window settled expense rejected for tags_add/tags_remove and full-replace metadata without leaking or mutating.
	for _, tc := range []struct {
		name string
		upd  map[string]any
	}{
		{"ow tags_add/remove", map[string]any{"expense_id": oldExpID, "tags_add": []string{"hijack"}, "tags_remove": []string{"secret-old-tag"}}},
		{"ow metadata replace", map[string]any{"expense_id": oldExpID, "metadata": map[string]string{"hijack": "1"}}},
	} {
		owRes, owBody := h.callTool(t, rwTok, "update_expenses", map[string]any{
			"group_id": groupID,
			"updates":  []map[string]any{tc.upd},
		})
		if !owRes.IsError || owBody["status"] != "outside_mcp_window" {
			t.Fatalf("%s unexpected tool error: %+v", tc.name, owBody)
		}
		if strings.Contains(owRes.Content[0].Text, "secret-old-tag") || strings.Contains(owRes.Content[0].Text, "secret_old_key") || strings.Contains(owRes.Content[0].Text, "secret-old-val") {
			t.Fatalf("%s leaked out-of-window fields: %s", tc.name, owRes.Content[0].Text)
		}
		owItem := owBody["results"].([]any)[0].(map[string]any)
		if owItem["status"] != "outside_mcp_window" || owItem["error"] != "outside_mcp_window" {
			t.Fatalf("%s expected outside_mcp_window, got %+v", tc.name, owItem)
		}
	}
	oldRow, err := h.queries.GetExpenseInGroup(ctx, sqlc.GetExpenseInGroupParams{ID: oldExpID, GroupID: groupID})
	if err != nil {
		t.Fatalf("get old expense: %v", err)
	}
	if got := parseTagsJSON(oldRow.TagsJson); !slices.Equal(got, []string{"secret-old-tag"}) {
		t.Fatalf("out-of-window tags mutated: %v", got)
	}
	if got := parseMetadataJSON(oldRow.MetadataJson); got["secret_old_key"] != "secret-old-val" || len(got) != 1 {
		t.Fatalf("out-of-window metadata mutated: %+v", got)
	}

	// 8. Backward compatibility: tags: [] clears all tags.
	clrTagsRes, clrTagsBody := h.callTool(t, rwTok, "update_expenses", map[string]any{
		"group_id": groupID,
		"updates":  []map[string]any{{"expense_id": expA, "tags": []string{}}},
	})
	if clrTagsRes.IsError {
		t.Fatalf("tags clear failed: %+v", clrTagsBody)
	}
	clrTags := toStringSlice(t, clrTagsBody["results"].([]any)[0].(map[string]any)["expense"].(map[string]any)["tags"])
	if len(clrTags) != 0 {
		t.Fatalf("expected 0 tags after tags:[], got %v", clrTags)
	}

	// 9. Verify concise server instructions.
	if !strings.Contains(mcpServerInstructions, "field replaces") {
		t.Fatalf("expected concise collection convention in mcpServerInstructions, got %q", mcpServerInstructions)
	}
	if len(mcpServerInstructions) > 1000 {
		t.Fatalf("mcpServerInstructions bloated to %d chars: %q", len(mcpServerInstructions), mcpServerInstructions)
	}
}
