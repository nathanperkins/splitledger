package api

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/nathanperkins/splitledger/internal/db/sqlc"
)

func TestMCPExpenseMetadataReadWriteSearchAndSuggestions(t *testing.T) {
	ctx := context.Background()
	h := newMCPTestHarness(t, []string{"alex@example.com", "sam@example.com"}, nil, 40)
	rwTok := h.alexToken
	groupID := mustCreateGroup(t, h, h.alex.ID, "Household", "USD", []string{h.sam.ID})

	oldDate := time.Now().UTC().AddDate(0, 0, -60).Format("2006-01-02")
	settleDate := time.Now().UTC().AddDate(0, 0, -5).Format("2006-01-02")
	recentDate := time.Now().UTC().AddDate(0, 0, -2).Format("2006-01-02")

	// Seed an out-of-window settled expense with secret metadata.
	oldExpID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Old Secret Vendor",
		"description":     "Settled long ago",
		"category":        "Shopping",
		"metadata":        map[string]string{"secret_old_key": "secret-val-999", "order_id": "OLD-ORDER-999"},
		"expense_date":    oldDate,
		"amount_minor":    6000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
	})
	mustSettle(t, h, h.alex.ID, groupID, h.sam.ID, h.alex.ID, 3000, settleDate)

	// 1. add_expenses validates metadata limits and control characters cleanly.
	tooManyMeta := make(map[string]string, maxMetadataEntries+1)
	for i := range maxMetadataEntries + 1 {
		tooManyMeta[fmt.Sprintf("k%02d", i)] = "v"
	}
	// Verify MCP JSON schema rejects >30 properties.
	schemaRec := h.postMCP(t, rwTok, "2025-11-25", map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "add_expenses",
			"arguments": map[string]any{
				"group_id": groupID,
				"expenses": []map[string]any{{
					"payee":    "Invalid Meta Store",
					"amount":   "10.00",
					"date":     recentDate,
					"paid_by":  "Alex",
					"metadata": tooManyMeta,
				}},
			},
		},
	}, nil)
	if !strings.Contains(schemaRec.Body.String(), "maxProperties") {
		t.Fatalf("expected MCP schema maxProperties rejection for 31 metadata keys, got: %s", schemaRec.Body.String())
	}
	// Verify Go-level validateMetadata rejects >30 entries even if schema validation is bypassed.
	directSrv := &server{deps: Deps{DB: h.srvDB, Queries: h.queries}}
	directOutcome := directSrv.addMCPExpenseItem(ctx, mcpGroupCtx{}, mcpAddExpenseItemInput{
		Payee:    "Invalid Meta Store",
		Amount:   json.RawMessage(`"10.00"`),
		Date:     recentDate,
		PaidBy:   "Alex",
		Metadata: tooManyMeta,
	}, false, time.Now().UTC())
	if directOutcome.status != "failed" || directOutcome.errCode != "validation_error" {
		t.Fatalf("expected Go-level validation_error for 31 metadata entries, got %+v", directOutcome)
	}

	badCases := []struct {
		name string
		meta map[string]string
	}{
		{"oversized_key", map[string]string{strings.Repeat("k", maxMetadataKeyLength+1): "v"}},
		{"oversized_value", map[string]string{"k": strings.Repeat("v", maxMetadataValueLength+1)}},
		{"control_char_key", map[string]string{"bad\x00key": "v"}},
		{"control_char_value", map[string]string{"k": "bad\nval"}},
		{"empty_key", map[string]string{"   ": "v"}},
	}
	for _, tc := range badCases {
		res, body := h.callTool(t, rwTok, "add_expenses", map[string]any{
			"group_id": groupID,
			"expenses": []map[string]any{{
				"payee":    "Invalid Meta Store",
				"amount":   "10.00",
				"date":     recentDate,
				"paid_by":  "Alex",
				"metadata": tc.meta,
			}},
		})
		if !res.IsError || body["status"] != "failed" {
			t.Fatalf("%s: expected isError=true status=failed, got isError=%v body=%+v", tc.name, res.IsError, body)
		}
		r0 := body["results"].([]any)[0].(map[string]any)
		if r0["status"] != "failed" || r0["error"] != "validation_error" {
			t.Fatalf("%s: expected validation_error, got %+v", tc.name, r0)
		}
	}

	// 2. add_expenses sets metadata and returns it in the write response.
	addRes, addBody := h.callTool(t, rwTok, "add_expenses", map[string]any{
		"group_id": groupID,
		"expenses": []map[string]any{{
			"payee":   "Amazon",
			"amount":  "42.50",
			"date":    recentDate,
			"paid_by": "Alex",
			"metadata": map[string]string{
				"imported_at": "2026-12-20T00:00:00Z",
				"source":      "chase-csv",
				" order_id ":  "114-1234567-8901234",
			},
		}},
	})
	if addRes.IsError {
		t.Fatalf("add_expenses failed: %+v", addBody)
	}
	r0 := addBody["results"].([]any)[0].(map[string]any)
	if r0["status"] != "created" {
		t.Fatalf("expected created, got %+v", r0)
	}
	expID := r0["expense_id"].(string)
	createdMeta := r0["expense"].(map[string]any)["metadata"].(map[string]any)
	if createdMeta["imported_at"] != "2026-12-20T00:00:00Z" ||
		createdMeta["source"] != "chase-csv" ||
		createdMeta["order_id"] != "114-1234567-8901234" ||
		len(createdMeta) != 3 {
		t.Fatalf("unexpected created metadata: %+v", createdMeta)
	}

	// 3. Duplicate guard on add_expenses includes metadata on visible in-window match,
	//    and redacts out-of-window match without leaking secret metadata.
	dupRes, dupBody := h.callTool(t, rwTok, "add_expenses", map[string]any{
		"group_id": groupID,
		"expenses": []map[string]any{
			{
				"payee":   "Amazon",
				"amount":  "42.50",
				"date":    recentDate,
				"paid_by": "Alex",
			},
			{
				"payee":   "Old Secret Vendor",
				"amount":  "60.00",
				"date":    oldDate,
				"paid_by": "Alex",
			},
		},
	})
	if !dupRes.IsError || dupBody["status"] != "possible_duplicate" {
		t.Fatalf("add_expenses dup check failed: %+v", dupBody)
	}
	dupResults := dupBody["results"].([]any)
	inWinDup := dupResults[0].(map[string]any)
	if inWinDup["status"] != "possible_duplicate" {
		t.Fatalf("expected possible_duplicate for in-window item, got %+v", inWinDup)
	}
	inWinMatch := inWinDup["matches"].([]any)[0].(map[string]any)
	inWinMatchMeta := inWinMatch["metadata"].(map[string]any)
	if inWinMatchMeta["order_id"] != "114-1234567-8901234" {
		t.Fatalf("expected order_id on in-window duplicate guard match, got %+v", inWinMatchMeta)
	}
	outWinDup := dupResults[1].(map[string]any)
	if outWinDup["status"] != "possible_duplicate" {
		t.Fatalf("expected possible_duplicate for out-of-window item, got %+v", outWinDup)
	}
	outWinMatchText := dupRes.Content[0].Text
	if strings.Contains(outWinMatchText, "secret_old_key") || strings.Contains(outWinMatchText, "OLD-ORDER-999") {
		t.Fatalf("add_expenses duplicate guard leaked out-of-window metadata: %s", outWinMatchText)
	}
	outWinMatch := outWinDup["matches"].([]any)[0].(map[string]any)
	if outWinMatch["outside_mcp_window"] != true || len(outWinMatch) != 1 {
		t.Fatalf("expected redacted out-of-window match, got %+v", outWinMatch)
	}

	// 4. check_duplicate_expenses returns metadata on visible match and redacts out-of-window match.
	chkRes, chkBody := h.callTool(t, rwTok, "check_duplicate_expenses", map[string]any{
		"group_id": groupID,
		"candidates": []map[string]any{
			{"payee": "Amazon", "amount": "42.50", "date": recentDate},
			{"payee": "Old Secret Vendor", "amount": "60.00", "date": oldDate},
		},
	})
	if chkRes.IsError {
		t.Fatalf("check_duplicate_expenses failed: %+v", chkBody)
	}
	if strings.Contains(chkRes.Content[0].Text, "secret_old_key") || strings.Contains(chkRes.Content[0].Text, "OLD-ORDER-999") {
		t.Fatalf("check_duplicate_expenses leaked out-of-window metadata: %s", chkRes.Content[0].Text)
	}
	chkMatches := chkBody["results"].([]any)[0].(map[string]any)["matches"].([]any)
	if chkMatches[0].(map[string]any)["metadata"].(map[string]any)["order_id"] != "114-1234567-8901234" {
		t.Fatalf("expected metadata on check_duplicate_expenses match, got %+v", chkMatches[0])
	}
	chkOutMatches := chkBody["results"].([]any)[1].(map[string]any)["matches"].([]any)
	if chkOutMatches[0].(map[string]any)["outside_mcp_window"] != true || len(chkOutMatches[0].(map[string]any)) != 1 {
		t.Fatalf("expected redacted out-of-window candidate match, got %+v", chkOutMatches[0])
	}

	// 5. update_expenses merges metadata_set (preserving imported_at) and deletes only metadata_remove keys.
	updRes, updBody := h.callTool(t, rwTok, "update_expenses", map[string]any{
		"group_id": groupID,
		"updates": []map[string]any{{
			"expense_id":      expID,
			"metadata_set":    map[string]string{"tracking_no": "1Z999AA1", "order_id": "114-UPDATED"},
			"metadata_remove": []string{"source"},
		}},
	})
	if updRes.IsError {
		t.Fatalf("update_expenses failed: %+v", updBody)
	}
	updItem := updBody["results"].([]any)[0].(map[string]any)
	if updItem["status"] != "updated" {
		t.Fatalf("expected updated, got %+v", updItem)
	}
	updMeta := updItem["expense"].(map[string]any)["metadata"].(map[string]any)
	if updMeta["imported_at"] != "2026-12-20T00:00:00Z" ||
		updMeta["order_id"] != "114-UPDATED" ||
		updMeta["tracking_no"] != "1Z999AA1" ||
		len(updMeta) != 3 {
		t.Fatalf("unexpected merged metadata: %+v", updMeta)
	}
	if _, stillThere := updMeta["source"]; stillThere {
		t.Fatalf("expected source key to be removed, got %+v", updMeta)
	}

	// Verify activity_logs audit diff recorded before/after metadata.
	logs, err := h.queries.ListGroupActivityLogsByCreatedDescIDDesc(ctx, groupID)
	if err != nil {
		t.Fatalf("list activity logs: %v", err)
	}
	var editLogCount int
	var latestEdit sqlc.ActivityLog
	for _, l := range logs {
		if l.EntityType == "expense" && l.EntityID == expID && l.Action == "edited" {
			if editLogCount == 0 {
				latestEdit = l
			}
			editLogCount++
		}
	}
	if editLogCount != 1 {
		t.Fatalf("expected 1 edited activity log, got %d", editLogCount)
	}
	var beforeState, afterState expenseAuditState
	if err := json.Unmarshal([]byte(latestEdit.BeforeJson.String), &beforeState); err != nil {
		t.Fatalf("unmarshal before_json: %v", err)
	}
	if err := json.Unmarshal([]byte(latestEdit.AfterJson.String), &afterState); err != nil {
		t.Fatalf("unmarshal after_json: %v", err)
	}
	if beforeState.Metadata["source"] != "chase-csv" || afterState.Metadata["source"] != "" {
		t.Fatalf("unexpected audit diff metadata: before=%+v after=%+v", beforeState.Metadata, afterState.Metadata)
	}
	if afterState.Metadata["tracking_no"] != "1Z999AA1" || afterState.Metadata["imported_at"] != "2026-12-20T00:00:00Z" {
		t.Fatalf("expected tracking_no and imported_at in after_json, got %+v", afterState.Metadata)
	}

	// 6. No-op metadata update does NOT emit a bogus activity log entry.
	noopRes, noopBody := h.callTool(t, rwTok, "update_expenses", map[string]any{
		"group_id": groupID,
		"updates": []map[string]any{{
			"expense_id":      expID,
			"metadata_set":    map[string]string{"tracking_no": "1Z999AA1"},
			"metadata_remove": []string{"nonexistent_key"},
		}},
	})
	if noopRes.IsError {
		t.Fatalf("noop update_expenses failed: %+v", noopBody)
	}
	logsAfterNoop, err := h.queries.ListGroupActivityLogsByCreatedDescIDDesc(ctx, groupID)
	if err != nil {
		t.Fatalf("list activity logs after noop: %v", err)
	}
	var editLogCountAfterNoop int
	for _, l := range logsAfterNoop {
		if l.EntityType == "expense" && l.EntityID == expID && l.Action == "edited" {
			editLogCountAfterNoop++
		}
	}
	if editLogCountAfterNoop != 1 {
		t.Fatalf("expected no-op metadata update not to add activity log, got %d edits", editLogCountAfterNoop)
	}

	// 7. Validation errors on update_expenses: overlap (after trim), control chars, oversized key/value.
	for _, tc := range []struct {
		name   string
		set    map[string]string
		remove []string
	}{
		{"overlap_exact", map[string]string{"order_id": "x"}, []string{"order_id"}},
		{"overlap_trimmed", map[string]string{" order_id ": "x"}, []string{"order_id"}},
		{"control_char_remove", nil, []string{"bad\x00key"}},
		{"control_char_set_val", map[string]string{"k": "bad\x1fval"}, nil},
		{"oversized_remove_key", nil, []string{strings.Repeat("x", maxMetadataKeyLength+1)}},
	} {
		updArgs := map[string]any{"expense_id": expID}
		if tc.set != nil {
			updArgs["metadata_set"] = tc.set
		}
		if tc.remove != nil {
			updArgs["metadata_remove"] = tc.remove
		}
		res, body := h.callTool(t, rwTok, "update_expenses", map[string]any{
			"group_id": groupID,
			"updates":  []map[string]any{updArgs},
		})
		if !res.IsError || body["status"] != "failed" {
			t.Fatalf("%s: expected per-item failure, got isError=true body=%+v", tc.name, body)
		}
		ur := body["results"].([]any)[0].(map[string]any)
		if ur["status"] != "failed" || ur["error"] != "validation_error" {
			t.Fatalf("%s: expected validation_error, got %+v", tc.name, ur)
		}
	}

	// 8. Out-of-window expense update is rejected with outside_mcp_window without leaking metadata.
	owRes, owBody := h.callTool(t, rwTok, "update_expenses", map[string]any{
		"group_id": groupID,
		"updates": []map[string]any{{
			"expense_id":   oldExpID,
			"metadata_set": map[string]string{"hijacked": "true"},
		}},
	})
	if !owRes.IsError || owBody["status"] != "outside_mcp_window" {
		t.Fatalf("out-of-window update_expenses expected isError=true status=outside_mcp_window, got isError=%v body=%+v", owRes.IsError, owBody)
	}
	if strings.Contains(owRes.Content[0].Text, "secret_old_key") || strings.Contains(owRes.Content[0].Text, "OLD-ORDER-999") {
		t.Fatalf("out-of-window update_expenses leaked metadata: %s", owRes.Content[0].Text)
	}
	owItem := owBody["results"].([]any)[0].(map[string]any)
	if owItem["status"] != "outside_mcp_window" {
		t.Fatalf("expected outside_mcp_window, got %+v", owItem)
	}
	oldRow, err := h.queries.GetExpenseInGroup(ctx, sqlc.GetExpenseInGroupParams{ID: oldExpID, GroupID: groupID})
	if err != nil {
		t.Fatalf("get old expense: %v", err)
	}
	if _, mutated := parseMetadataJSON(oldRow.MetadataJson)["hijacked"]; mutated {
		t.Fatalf("out-of-window expense metadata was mutated: %s", oldRow.MetadataJson)
	}

	// 9. Boundary test at 30 metadata entries: adding 31st fails cleanly; removing 1 + adding 1 succeeds atomically.
	fullMeta := make(map[string]string, maxMetadataEntries)
	for i := range maxMetadataEntries {
		fullMeta[fmt.Sprintf("k%02d", i)] = fmt.Sprintf("v%02d", i)
	}
	fullExpID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Full Meta Store",
		"category":        "Shopping",
		"metadata":        fullMeta,
		"expense_date":    recentDate,
		"amount_minor":    2000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
	})
	exceedRes, exceedBody := h.callTool(t, rwTok, "update_expenses", map[string]any{
		"group_id": groupID,
		"updates": []map[string]any{{
			"expense_id":   fullExpID,
			"metadata_set": map[string]string{"k30": "overflow"},
		}},
	})
	if !exceedRes.IsError || exceedBody["status"] != "failed" {
		t.Fatalf("exceed update_expenses expected isError=true status=failed, got isError=%v body=%+v", exceedRes.IsError, exceedBody)
	}
	exItem := exceedBody["results"].([]any)[0].(map[string]any)
	if exItem["status"] != "failed" || exItem["error"] != "validation_error" {
		t.Fatalf("expected validation_error when exceeding 30 metadata entries, got %+v", exItem)
	}
	swapRes, swapBody := h.callTool(t, rwTok, "update_expenses", map[string]any{
		"group_id": groupID,
		"updates": []map[string]any{{
			"expense_id":      fullExpID,
			"metadata_remove": []string{"k00"},
			"metadata_set":    map[string]string{"k30": "fits"},
		}},
	})
	if swapRes.IsError {
		t.Fatalf("swap update_expenses failed: %+v", swapBody)
	}
	swItem := swapBody["results"].([]any)[0].(map[string]any)
	if swItem["status"] != "updated" {
		t.Fatalf("expected updated when removing 1 and adding 1 at 30 entries, got %+v", swItem)
	}
	swMeta := swItem["expense"].(map[string]any)["metadata"].(map[string]any)
	if len(swMeta) != maxMetadataEntries || swMeta["k30"] != "fits" {
		t.Fatalf("unexpected swapped metadata (len=%d): k30=%v", len(swMeta), swMeta["k30"])
	}
	if _, exists := swMeta["k00"]; exists {
		t.Fatalf("expected k00 to be removed during swap")
	}

	// 10. get_expense_detail returns metadata.
	detRes, detBody := h.callTool(t, rwTok, "get_expense_detail", map[string]any{
		"group_id":   groupID,
		"expense_id": expID,
	})
	if detRes.IsError {
		t.Fatalf("get_expense_detail failed: %+v", detBody)
	}
	detMeta := detBody["metadata"].(map[string]any)
	if detMeta["order_id"] != "114-UPDATED" || detMeta["imported_at"] != "2026-12-20T00:00:00Z" || detMeta["tracking_no"] != "1Z999AA1" {
		t.Fatalf("unexpected get_expense_detail metadata: %+v", detMeta)
	}

	// 11. search_expenses returns metadata and matches query against metadata values/keys ONLY in-window.
	srchRes, srchBody := h.callTool(t, rwTok, "search_expenses", map[string]any{
		"group_id": groupID,
		"query":    "114-UPDATED",
	})
	if srchRes.IsError {
		t.Fatalf("search_expenses failed: %+v", srchBody)
	}
	srchItems := srchBody["items"].([]any)
	if len(srchItems) != 1 || srchItems[0].(map[string]any)["id"] != expID {
		t.Fatalf("expected 1 match for metadata value query, got %+v", srchItems)
	}
	if srchItems[0].(map[string]any)["metadata"].(map[string]any)["tracking_no"] != "1Z999AA1" {
		t.Fatalf("expected metadata on search_expenses item, got %+v", srchItems[0])
	}
	srchKeyRes, srchKeyBody := h.callTool(t, rwTok, "search_expenses", map[string]any{
		"group_id": groupID,
		"query":    "tracking_no",
	})
	if srchKeyRes.IsError || len(srchKeyBody["items"].([]any)) != 1 {
		t.Fatalf("expected 1 match for metadata key query, got isError=%v body=%+v", srchKeyRes.IsError, srchKeyBody)
	}
	srchOldRes, srchOldBody := h.callTool(t, rwTok, "search_expenses", map[string]any{
		"group_id": groupID,
		"query":    "OLD-ORDER-999",
	})
	if srchOldRes.IsError || len(srchOldBody["items"].([]any)) != 0 {
		t.Fatalf("expected 0 matches for out-of-window metadata query, got isError=%v body=%+v", srchOldRes.IsError, srchOldBody)
	}

	// 12. delete_expenses and restore_expenses preserve and return metadata.
	delRes, delBody := h.callTool(t, rwTok, "delete_expenses", map[string]any{
		"group_id":    groupID,
		"expense_ids": []string{expID},
	})
	if delRes.IsError {
		t.Fatalf("delete_expenses failed: %+v", delBody)
	}
	delMeta := delBody["results"].([]any)[0].(map[string]any)["expense"].(map[string]any)["metadata"].(map[string]any)
	if delMeta["order_id"] != "114-UPDATED" {
		t.Fatalf("expected metadata on delete_expenses response, got %+v", delMeta)
	}
	rstRes, rstBody := h.callTool(t, rwTok, "restore_expenses", map[string]any{
		"group_id":    groupID,
		"expense_ids": []string{expID},
	})
	if rstRes.IsError {
		t.Fatalf("restore_expenses failed: %+v", rstBody)
	}
	rstMeta := rstBody["results"].([]any)[0].(map[string]any)["expense"].(map[string]any)["metadata"].(map[string]any)
	if rstMeta["order_id"] != "114-UPDATED" {
		t.Fatalf("expected metadata on restore_expenses response, got %+v", rstMeta)
	}

	// 13. list_suggestions returns metadata_keys strictly scoped to in-window expenses.
	sugRes, sugBody := h.callTool(t, rwTok, "list_suggestions", map[string]any{
		"group_id": groupID,
	})
	if sugRes.IsError {
		t.Fatalf("list_suggestions failed: %+v", sugBody)
	}
	if strings.Contains(sugRes.Content[0].Text, "secret_old_key") {
		t.Fatalf("list_suggestions leaked out-of-window metadata key: %s", sugRes.Content[0].Text)
	}
	metaKeysAny, ok := sugBody["metadata_keys"].([]any)
	if !ok {
		t.Fatalf("expected metadata_keys array in list_suggestions, got %+v", sugBody)
	}
	metaKeySet := make(map[string]bool, len(metaKeysAny))
	for _, k := range metaKeysAny {
		metaKeySet[k.(string)] = true
	}
	if !metaKeySet["order_id"] || !metaKeySet["imported_at"] || !metaKeySet["tracking_no"] {
		t.Fatalf("expected in-window metadata keys in list_suggestions, got %+v", metaKeysAny)
	}
}
