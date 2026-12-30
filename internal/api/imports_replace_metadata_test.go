package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/nathanperkins/splitledger/internal/api"
)

func TestImports_ReplaceExistingDuplicateAndValidationErrors(t *testing.T) {
	e := newImportTestEnv(t, false)
	orig := e.seedExpense(t, "Trader Joe's Weekly", "2026-12-10", 10000, []string{"weekly"})

	// Attach metadata, comment, and reaction to the original expense.
	resp, body := e.doJSON(t, http.MethodPatch, "/api/groups/"+e.group.ID+"/expenses/"+orig.ID, e.alex.ID, map[string]any{
		"category": "Groceries",
		"metadata": map[string]string{"receipt_ref": "ORD-42"},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("patch orig metadata = %d: %s", resp.StatusCode, body)
	}
	resp, body = e.doJSON(t, http.MethodPost, "/api/groups/"+e.group.ID+"/expenses/"+orig.ID+"/comments", e.sam.ID, map[string]any{
		"body": "Original comment preserved",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("add comment = %d: %s", resp.StatusCode, body)
	}
	resp, body = e.doJSON(t, http.MethodPost, "/api/groups/"+e.group.ID+"/reactions", e.sam.ID, map[string]any{
		"entity_type": "expense",
		"entity_id":   orig.ID,
		"emoji":       "🙌",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("add reaction = %d: %s", resp.StatusCode, body)
	}

	// Settle up so replacing orig also verifies post-settlement adjustment creation.
	resp, body = e.doJSON(t, http.MethodPost, "/api/groups/"+e.group.ID+"/settlements", e.sam.ID, map[string]any{
		"from_user_id": e.sam.ID,
		"to_user_id":   e.alex.ID,
		"amount_minor": 5000,
		"method":       "venmo",
		"settled_date": "2026-12-11",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("settle up = %d: %s", resp.StatusCode, body)
	}

	// Create a second group and expense for cross-group validation check.
	resp, body = e.doJSON(t, http.MethodPost, "/api/groups", e.alex.ID, map[string]any{
		"name": "Other Group",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create other group = %d: %s", resp.StatusCode, body)
	}
	var otherGroup struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(body, &otherGroup); err != nil {
		t.Fatalf("decode other group: %v", err)
	}
	resp, body = e.doJSON(t, http.MethodPost, "/api/groups/"+otherGroup.ID+"/expenses", e.alex.ID, map[string]any{
		"description":     "Other group expense",
		"expense_date":    "2026-12-10",
		"amount_minor":    2500,
		"paid_by_user_id": e.alex.ID,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create other expense = %d: %s", resp.StatusCode, body)
	}
	var otherExp api.ExpenseDetailDTO
	if err := json.Unmarshal(body, &otherExp); err != nil {
		t.Fatalf("decode other expense: %v", err)
	}

	// Upload CSV with matching duplicate row, a second same-amount row, a non-dup row, and a refund row.
	csvData := strings.Join([]string{
		"Date,Description,Amount",
		"2026-12-10,TRADER JOES #042,-100.00",
		"2026-12-10,TRADER JOES #042,-100.00",
		"2026-12-12,Blue Bottle,-12.50",
		"2026-12-12,TRADER JOES RETURN,10.00",
	}, "\n")
	resp, body = e.uploadStatement(t, e.alex.ID, "stmt.csv", []byte(csvData), "", true, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("upload csv = %d: %s", resp.StatusCode, body)
	}
	var draft api.ImportDraftDTO
	if err := json.Unmarshal(body, &draft); err != nil {
		t.Fatalf("decode draft: %v", err)
	}
	if len(draft.Rows) != 4 {
		t.Fatalf("expected 4 rows, got %d", len(draft.Rows))
	}
	dupRow1, dupRow2, newRow, refundRow := draft.Rows[0], draft.Rows[1], draft.Rows[2], draft.Rows[3]
	if dupRow1.ReplaceExisting || dupRow1.Selected {
		t.Fatalf("expected duplicate row unchecked and replace_existing=false by default: %+v", dupRow1)
	}

	// Refund row rejects replace_existing: true with 422.
	resp, body = e.doJSON(t, http.MethodPatch, "/api/import-drafts/"+draft.ID+"/rows/"+refundRow.ID, e.alex.ID, map[string]any{
		"replace_existing":   true,
		"replace_expense_id": orig.ID,
	})
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("refund replace_existing = %d, want 422 (%s)", resp.StatusCode, body)
	}

	// Cross-group replace_expense_id rejected with 422.
	resp, body = e.doJSON(t, http.MethodPatch, "/api/import-drafts/"+draft.ID+"/rows/"+dupRow1.ID, e.alex.ID, map[string]any{
		"replace_existing":   true,
		"replace_expense_id": otherExp.ID,
	})
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("cross-group replace_expense_id = %d, want 422 (%s)", resp.StatusCode, body)
	}

	// Enable replace_existing on dupRow1 with updated amount ($108.00) and select it.
	resp, body = e.doJSON(t, http.MethodPatch, "/api/import-drafts/"+draft.ID+"/rows/"+dupRow1.ID, e.alex.ID, map[string]any{
		"amount_minor":       10800,
		"replace_existing":   true,
		"replace_expense_id": orig.ID,
		"selected":           true,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("enable replace_existing on dupRow1 = %d: %s", resp.StatusCode, body)
	}

	// Also mark dupRow2 targeting the SAME expense: commit must reject with 422.
	resp, body = e.doJSON(t, http.MethodPatch, "/api/import-drafts/"+draft.ID+"/rows/"+dupRow2.ID, e.alex.ID, map[string]any{
		"replace_existing":   true,
		"replace_expense_id": orig.ID,
		"selected":           true,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("enable replace_existing on dupRow2 = %d: %s", resp.StatusCode, body)
	}
	resp, body = e.doJSON(t, http.MethodPost, "/api/import-drafts/"+draft.ID+"/commit", e.alex.ID, nil)
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("double replacement commit = %d, want 422 (%s)", resp.StatusCode, body)
	}

	// Turn off replace_existing on dupRow2 and leave it unselected; keep newRow unselected.
	resp, body = e.doJSON(t, http.MethodPatch, "/api/import-drafts/"+draft.ID+"/rows/"+dupRow2.ID, e.alex.ID, map[string]any{
		"replace_existing": false,
		"selected":         false,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("disable dupRow2 = %d: %s", resp.StatusCode, body)
	}
	resp, body = e.doJSON(t, http.MethodPatch, "/api/import-drafts/"+draft.ID+"/rows/"+newRow.ID, e.alex.ID, map[string]any{
		"selected": false,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("unselect newRow = %d: %s", resp.StatusCode, body)
	}

	// Commit dupRow1 as an in-place replacement.
	resp, body = e.doJSON(t, http.MethodPost, "/api/import-drafts/"+draft.ID+"/commit", e.alex.ID, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("commit replacement = %d: %s", resp.StatusCode, body)
	}
	var commitResp api.CommitImportDraftResponse
	if err := json.Unmarshal(body, &commitResp); err != nil {
		t.Fatalf("decode commit response: %v", err)
	}
	if len(commitResp.CommittedExpenses) != 0 || len(commitResp.ReplacedExpenses) != 1 {
		t.Fatalf("expected 0 new, 1 replaced; got %d new, %d replaced", len(commitResp.CommittedExpenses), len(commitResp.ReplacedExpenses))
	}
	replaced := commitResp.ReplacedExpenses[0]
	if replaced.ID != orig.ID {
		t.Fatalf("replaced expense id = %s, want %s", replaced.ID, orig.ID)
	}
	if replaced.AmountMinor != 10800 {
		t.Fatalf("replaced amount_minor = %d, want 10800", replaced.AmountMinor)
	}
	if replaced.Category != "Groceries" {
		t.Fatalf("expected curated category Groceries preserved, got %q", replaced.Category)
	}
	if replaced.Metadata["receipt_ref"] != "ORD-42" {
		t.Fatalf("expected metadata preserved, got %+v", replaced.Metadata)
	}
	if len(replaced.Comments) != 1 || replaced.Comments[0].Body != "Original comment preserved" {
		t.Fatalf("expected comment preserved, got %+v", replaced.Comments)
	}
	if len(replaced.Reactions) != 1 || replaced.Reactions[0].Emoji != "🙌" {
		t.Fatalf("expected reaction preserved, got %+v", replaced.Reactions)
	}
	if len(replaced.Adjustments) == 0 || replaced.Adjustments[0].DeltaMinor != 400 {
		t.Fatalf("expected post-settlement adjustment delta 400, got %+v", replaced.Adjustments)
	}

	// Now verify default replace_existing: false creates a new expense instead of replacing.
	resp, body = e.doJSON(t, http.MethodPatch, "/api/import-drafts/"+draft.ID+"/rows/"+dupRow2.ID, e.alex.ID, map[string]any{
		"selected": true,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("select dupRow2 = %d: %s", resp.StatusCode, body)
	}
	resp, body = e.doJSON(t, http.MethodPost, "/api/import-drafts/"+draft.ID+"/commit", e.alex.ID, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("commit dupRow2 as new = %d: %s", resp.StatusCode, body)
	}
	var commit2 api.CommitImportDraftResponse
	if err := json.Unmarshal(body, &commit2); err != nil {
		t.Fatalf("decode commit2: %v", err)
	}
	if len(commit2.CommittedExpenses) != 1 || len(commit2.ReplacedExpenses) != 0 {
		t.Fatalf("expected 1 new, 0 replaced; got %d new, %d replaced", len(commit2.CommittedExpenses), len(commit2.ReplacedExpenses))
	}
	if commit2.CommittedExpenses[0].ID == orig.ID {
		t.Fatalf("expected separate new expense ID when replace_existing=false")
	}

	// Verify deleted target at commit time returns 409 Conflict AND rolls back any paired new expense.
	target2 := e.seedExpense(t, "Target Store", "2026-12-15", 3300, nil)
	csv2 := strings.Join([]string{
		"Date,Description,Amount",
		"2026-12-15,TARGET STORE,-33.00",
		"2026-12-16,Atomic Rollback Coffee,-9.50",
		"2026-12-17,Brand New Non Dup,-14.00",
	}, "\n")
	resp, body = e.uploadStatement(t, e.alex.ID, "stmt2.csv", []byte(csv2), "", true, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("upload csv2 = %d: %s", resp.StatusCode, body)
	}
	var draft2 api.ImportDraftDTO
	if err := json.Unmarshal(body, &draft2); err != nil {
		t.Fatalf("decode draft2: %v", err)
	}

	// replace_existing: true with no target (and no duplicate_of_expense_id) returns 422.
	resp, body = e.doJSON(t, http.MethodPatch, "/api/import-drafts/"+draft2.ID+"/rows/"+draft2.Rows[2].ID, e.alex.ID, map[string]any{
		"replace_existing":   true,
		"replace_expense_id": "",
	})
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("replace_existing without target = %d, want 422 (%s)", resp.StatusCode, body)
	}

	// Explicitly clearing replace_expense_id: "" on a duplicate row with replace_existing: true returns 422 (does not snap back).
	resp, body = e.doJSON(t, http.MethodPatch, "/api/import-drafts/"+draft2.ID+"/rows/"+draft2.Rows[0].ID, e.alex.ID, map[string]any{
		"replace_existing":   true,
		"replace_expense_id": "",
	})
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("explicit clear replace_expense_id with replace_existing=true = %d, want 422 (%s)", resp.StatusCode, body)
	}

	// Stale replace_expense_id must NOT persist when replace_existing is false.
	resp, body = e.doJSON(t, http.MethodPatch, "/api/import-drafts/"+draft2.ID+"/rows/"+draft2.Rows[0].ID, e.alex.ID, map[string]any{
		"replace_existing":   false,
		"replace_expense_id": target2.ID,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("patch false+id = %d: %s", resp.StatusCode, body)
	}
	var afterFalse api.ImportDraftDTO
	if err := json.Unmarshal(body, &afterFalse); err != nil {
		t.Fatalf("decode afterFalse: %v", err)
	}
	if afterFalse.Rows[0].ReplaceExisting || afterFalse.Rows[0].ReplaceExpenseID != "" {
		t.Fatalf("expected replace_existing=false and empty replace_expense_id, got %+v", afterFalse.Rows[0])
	}

	// Switching a replace_existing: true row to is_refund: true clears both replace_existing and replace_expense_id.
	resp, body = e.doJSON(t, http.MethodPatch, "/api/import-drafts/"+draft2.ID+"/rows/"+draft2.Rows[0].ID, e.alex.ID, map[string]any{
		"replace_existing":   true,
		"replace_expense_id": target2.ID,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("enable replace on row 0 = %d: %s", resp.StatusCode, body)
	}
	resp, body = e.doJSON(t, http.MethodPatch, "/api/import-drafts/"+draft2.ID+"/rows/"+draft2.Rows[0].ID, e.alex.ID, map[string]any{
		"is_refund": true,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("flip row 0 to refund = %d: %s", resp.StatusCode, body)
	}
	var afterRefund api.ImportDraftDTO
	if err := json.Unmarshal(body, &afterRefund); err != nil {
		t.Fatalf("decode afterRefund: %v", err)
	}
	if !afterRefund.Rows[0].IsRefund || afterRefund.Rows[0].ReplaceExisting || afterRefund.Rows[0].ReplaceExpenseID != "" {
		t.Fatalf("expected refund flip to clear replace fields, got %+v", afterRefund.Rows[0])
	}

	// Flip row 0 back to expense, enable replace_existing targeting target2, keep row 1 (valid new expense) selected.
	resp, body = e.doJSON(t, http.MethodPatch, "/api/import-drafts/"+draft2.ID+"/rows/"+draft2.Rows[0].ID, e.alex.ID, map[string]any{
		"is_refund":          false,
		"replace_existing":   true,
		"replace_expense_id": target2.ID,
		"selected":           true,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("set replace target2 = %d: %s", resp.StatusCode, body)
	}
	resp, body = e.doJSON(t, http.MethodPatch, "/api/import-drafts/"+draft2.ID+"/rows/"+draft2.Rows[2].ID, e.alex.ID, map[string]any{
		"selected": false,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("unselect row 2 = %d: %s", resp.StatusCode, body)
	}
	resp, body = e.doJSON(t, http.MethodDelete, "/api/groups/"+e.group.ID+"/expenses/"+target2.ID, e.alex.ID, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("delete target2 = %d: %s", resp.StatusCode, body)
	}
	resp, body = e.doJSON(t, http.MethodPost, "/api/import-drafts/"+draft2.ID+"/commit", e.alex.ID, nil)
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("commit with deleted target = %d, want 409 (%s)", resp.StatusCode, body)
	}
	var errBody struct {
		Detail string `json:"detail"`
	}
	if err := json.Unmarshal(body, &errBody); err != nil {
		t.Fatalf("decode 409 body: %v (%s)", err, body)
	}
	if !strings.Contains(errBody.Detail, `expense row "TARGET STORE":`) {
		t.Fatalf("expected row-prefixed 409 error detail, got: %q", errBody.Detail)
	}
	// Confirm rollback atomicity: "Atomic Rollback Coffee" must NOT have been persisted.
	activeAfterRollback, err := e.q.ListGroupActiveExpenses(context.Background(), e.group.ID)
	if err != nil {
		t.Fatalf("list active expenses after rollback: %v", err)
	}
	for _, ex := range activeAfterRollback {
		if ex.Description == "Atomic Rollback Coffee" {
			t.Fatalf("expected batch commit rollback to persist 0 new expenses, found %+v", ex)
		}
	}

	// Non-member owner calling GET /api/import-drafts/{draftId} must NOT receive replace_expense_id.
	if _, err := e.sqlDB.Exec(`DELETE FROM group_members WHERE group_id = ? AND user_id = ?`, e.group.ID, e.alex.ID); err != nil {
		t.Fatalf("remove alex from group: %v", err)
	}
	resp, body = e.doJSON(t, http.MethodGet, "/api/import-drafts/"+draft2.ID, e.alex.ID, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("removed member GET draft = %d: %s", resp.StatusCode, body)
	}
	var exMemberDraft api.ImportDraftDTO
	if err := json.Unmarshal(body, &exMemberDraft); err != nil {
		t.Fatalf("decode exMemberDraft: %v", err)
	}
	if exMemberDraft.Rows[0].ReplaceExpenseID != "" || exMemberDraft.Rows[0].ReplaceExpenseDesc != "" {
		t.Fatalf("expected non-member GET to omit replace_expense_id/desc, got %+v", exMemberDraft.Rows[0])
	}
}

func TestImports_DraftRowMetadataValidationCommitAndReplace(t *testing.T) {
	e := newImportTestEnv(t, false)
	orig := e.seedExpense(t, "Costco Run", "2026-12-10", 12000, []string{"groceries"})
	resp, body := e.doJSON(t, http.MethodPatch, "/api/groups/"+e.group.ID+"/expenses/"+orig.ID, e.alex.ID, map[string]any{
		"metadata": map[string]string{
			"receipt_ref": "ORIG-REF",
			"store":       "SF #144",
		},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("seed orig metadata = %d: %s", resp.StatusCode, body)
	}

	csvData := strings.Join([]string{
		"Date,Description,Amount",
		"2026-12-10,COSTCO WHSE #0421,-120.00",
		"2026-12-12,Blue Bottle Hayes,-14.75",
		"2026-12-13,Clear Me Cafe,-9.50",
	}, "\n")
	resp, body = e.uploadStatement(t, e.alex.ID, "meta.csv", []byte(csvData), "", true, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("upload csv = %d: %s", resp.StatusCode, body)
	}

	// Verify metadata serializes as {} (never null) on freshly parsed rows.
	if !strings.Contains(string(body), `"metadata":{}`) {
		t.Fatalf("expected non-null empty metadata object in parse response, got: %s", string(body))
	}

	var draft api.ImportDraftDTO
	if err := json.Unmarshal(body, &draft); err != nil {
		t.Fatalf("decode draft: %v", err)
	}
	if len(draft.Rows) != 3 {
		t.Fatalf("expected 3 rows, got %d", len(draft.Rows))
	}
	dupRow, newRow, clearRow := draft.Rows[0], draft.Rows[1], draft.Rows[2]

	// Invalid metadata payloads must return 422.
	tooMany := make(map[string]string, 31)
	for i := 0; i < 31; i++ {
		tooMany[fmt.Sprintf("k%d", i)] = "v"
	}
	invalidCases := []struct {
		name string
		meta map[string]string
	}{
		{"too_many", tooMany},
		{"empty_key", map[string]string{"   ": "val"}},
		{"control_key", map[string]string{"bad\nkey": "val"}},
		{"control_val", map[string]string{"note": "bad\x00val"}},
		{"dup_trimmed_key", map[string]string{"order_id": "1", " order_id ": "2"}},
		{"key_too_long", map[string]string{strings.Repeat("k", 65): "v"}},
		{"val_too_long", map[string]string{"note": strings.Repeat("v", 501)}},
	}
	for _, tc := range invalidCases {
		resp, body = e.doJSON(t, http.MethodPatch, "/api/import-drafts/"+draft.ID+"/rows/"+newRow.ID, e.alex.ID, map[string]any{
			"metadata": tc.meta,
		})
		if resp.StatusCode != http.StatusUnprocessableEntity {
			t.Fatalf("invalid metadata %s: got %d, want 422 (%s)", tc.name, resp.StatusCode, body)
		}
	}

	// Patch valid multi-pair metadata (including trimmed key) on newRow.
	resp, body = e.doJSON(t, http.MethodPatch, "/api/import-drafts/"+draft.ID+"/rows/"+newRow.ID, e.alex.ID, map[string]any{
		"metadata": map[string]string{
			" order_id ": "BB-100",
			"store":      "Hayes Valley",
		},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("patch newRow metadata = %d: %s", resp.StatusCode, body)
	}

	// Patch unrelated field omitting metadata must preserve saved metadata.
	resp, body = e.doJSON(t, http.MethodPatch, "/api/import-drafts/"+draft.ID+"/rows/"+newRow.ID, e.alex.ID, map[string]any{
		"description": "Blue Bottle Morning Latte",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("patch newRow desc = %d: %s", resp.StatusCode, body)
	}
	var updatedDraft api.ImportDraftDTO
	if err := json.Unmarshal(body, &updatedDraft); err != nil {
		t.Fatalf("decode updated draft: %v", err)
	}
	gotNew := updatedDraft.Rows[1]
	if gotNew.Metadata["order_id"] != "BB-100" || gotNew.Metadata["store"] != "Hayes Valley" || len(gotNew.Metadata) != 2 {
		t.Fatalf("expected metadata preserved after unrelated patch, got %+v", gotNew.Metadata)
	}

	// Patch metadata then explicitly clear it with {} on clearRow.
	resp, body = e.doJSON(t, http.MethodPatch, "/api/import-drafts/"+draft.ID+"/rows/"+clearRow.ID, e.alex.ID, map[string]any{
		"metadata": map[string]string{"temp_key": "remove-me"},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("set clearRow metadata = %d: %s", resp.StatusCode, body)
	}
	resp, body = e.doJSON(t, http.MethodPatch, "/api/import-drafts/"+draft.ID+"/rows/"+clearRow.ID, e.alex.ID, map[string]any{
		"metadata": map[string]string{},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("clear clearRow metadata = %d: %s", resp.StatusCode, body)
	}
	var clearedDraft api.ImportDraftDTO
	if err := json.Unmarshal(body, &clearedDraft); err != nil {
		t.Fatalf("decode cleared draft: %v", err)
	}
	if len(clearedDraft.Rows[2].Metadata) != 0 {
		t.Fatalf("expected empty metadata after clear, got %+v", clearedDraft.Rows[2].Metadata)
	}

	// Enable replace_existing on dupRow with non-empty metadata merging into orig:
	// should update receipt_ref, add import_ref, and preserve untouched store="SF #144".
	resp, body = e.doJSON(t, http.MethodPatch, "/api/import-drafts/"+draft.ID+"/rows/"+dupRow.ID, e.alex.ID, map[string]any{
		"replace_existing":   true,
		"replace_expense_id": orig.ID,
		"selected":           true,
		"metadata": map[string]string{
			"receipt_ref": "IMP-REF",
			"import_ref":  "STMT-2026-12",
		},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("patch dupRow replace+metadata = %d: %s", resp.StatusCode, body)
	}

	// Commit all 3 rows (1 replacement + 2 new expenses).
	resp, body = e.doJSON(t, http.MethodPost, "/api/import-drafts/"+draft.ID+"/commit", e.alex.ID, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("commit draft = %d: %s", resp.StatusCode, body)
	}
	var commitResp api.CommitImportDraftResponse
	if err := json.Unmarshal(body, &commitResp); err != nil {
		t.Fatalf("decode commit response: %v", err)
	}
	if len(commitResp.ReplacedExpenses) != 1 || len(commitResp.CommittedExpenses) != 2 {
		t.Fatalf("expected 1 replaced and 2 new, got %d replaced / %d new", len(commitResp.ReplacedExpenses), len(commitResp.CommittedExpenses))
	}

	replaced := commitResp.ReplacedExpenses[0]
	if replaced.Metadata["receipt_ref"] != "IMP-REF" || replaced.Metadata["import_ref"] != "STMT-2026-12" || replaced.Metadata["store"] != "SF #144" {
		t.Fatalf("unexpected merged replace metadata: %+v", replaced.Metadata)
	}

	var bbExp api.ExpenseDetailDTO
	for _, ex := range commitResp.CommittedExpenses {
		if ex.Description == "Blue Bottle Morning Latte" {
			bbExp = ex
		}
	}
	if bbExp.ID == "" {
		t.Fatal("missing committed Blue Bottle Morning Latte expense")
	}
	if bbExp.Metadata["order_id"] != "BB-100" || bbExp.Metadata["store"] != "Hayes Valley" {
		t.Fatalf("expected committed metadata on Blue Bottle expense, got %+v", bbExp.Metadata)
	}
	foundCreatedMeta := false
	for _, h := range bbExp.History {
		if h.Event == "created" && strings.Contains(h.AfterJSON, "BB-100") {
			foundCreatedMeta = true
		}
	}
	if !foundCreatedMeta {
		t.Fatalf("expected created history audit state to include metadata, got %+v", bbExp.History)
	}

	// Verify newly committed metadata keys show up in group suggestions autocomplete.
	resp, body = e.doJSON(t, http.MethodGet, "/api/groups/"+e.group.ID+"/suggestions", e.alex.ID, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET suggestions = %d: %s", resp.StatusCode, body)
	}
	var sugg api.GroupSuggestionsResponse
	if err := json.Unmarshal(body, &sugg); err != nil {
		t.Fatalf("decode suggestions: %v", err)
	}
	for _, wantKey := range []string{"order_id", "store", "import_ref", "receipt_ref"} {
		if !slices.Contains(sugg.MetadataKeys, wantKey) {
			t.Fatalf("expected %q in suggestions metadata_keys %v", wantKey, sugg.MetadataKeys)
		}
	}

	// Verify merged metadata exceeding 30 entries on replace returns 422 and leaves target unchanged.
	fullMeta := make(map[string]string, 29)
	for i := 0; i < 29; i++ {
		fullMeta[fmt.Sprintf("orig_%02d", i)] = "v"
	}
	resp, body = e.doJSON(t, http.MethodPatch, "/api/groups/"+e.group.ID+"/expenses/"+orig.ID, e.alex.ID, map[string]any{
		"metadata": fullMeta,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("seed 29 metadata keys = %d: %s", resp.StatusCode, body)
	}
	overflowCSV := strings.Join([]string{
		"Date,Description,Amount",
		"2026-12-10,COSTCO WHSE #0421,-120.00",
		"2026-12-14,Atomic Sibling Coffee,-8.50",
	}, "\n")
	resp, body = e.uploadStatement(t, e.alex.ID, "overflow.csv", []byte(overflowCSV), "", true, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("upload overflow csv = %d: %s", resp.StatusCode, body)
	}
	var overflowDraft api.ImportDraftDTO
	if err := json.Unmarshal(body, &overflowDraft); err != nil {
		t.Fatalf("decode overflow draft: %v", err)
	}
	if len(overflowDraft.Rows) != 2 {
		t.Fatalf("expected 2 rows in overflow draft, got %d", len(overflowDraft.Rows))
	}
	resp, body = e.doJSON(t, http.MethodPatch, "/api/import-drafts/"+overflowDraft.ID+"/rows/"+overflowDraft.Rows[0].ID, e.alex.ID, map[string]any{
		"replace_existing":   true,
		"replace_expense_id": orig.ID,
		"selected":           true,
		"metadata": map[string]string{
			"extra_1": "a",
			"extra_2": "b",
		},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("patch overflow draft row = %d: %s", resp.StatusCode, body)
	}
	resp, body = e.doJSON(t, http.MethodPost, "/api/import-drafts/"+overflowDraft.ID+"/commit", e.alex.ID, nil)
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 when merged metadata exceeds 30 entries, got %d (%s)", resp.StatusCode, body)
	}

	// Verify atomic rollback: orig keeps its exact 29 keys, both draft rows stay uncommitted,
	// and the sibling row was NOT created in the group.
	resp, body = e.doJSON(t, http.MethodGet, "/api/groups/"+e.group.ID+"/expenses/"+orig.ID, e.alex.ID, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("refetch orig expense = %d: %s", resp.StatusCode, body)
	}
	var origAfter api.ExpenseDetailDTO
	if err := json.Unmarshal(body, &origAfter); err != nil {
		t.Fatalf("decode orig after rollback: %v", err)
	}
	if len(origAfter.Metadata) != 29 {
		t.Fatalf("expected orig metadata count 29 after rollback, got %d (%+v)", len(origAfter.Metadata), origAfter.Metadata)
	}
	for k, v := range fullMeta {
		if origAfter.Metadata[k] != v {
			t.Fatalf("expected orig metadata[%q]=%q after rollback, got %q", k, v, origAfter.Metadata[k])
		}
	}

	resp, body = e.doJSON(t, http.MethodGet, "/api/import-drafts/"+overflowDraft.ID, e.alex.ID, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("refetch overflow draft = %d: %s", resp.StatusCode, body)
	}
	var draftAfter api.ImportDraftDTO
	if err := json.Unmarshal(body, &draftAfter); err != nil {
		t.Fatalf("decode overflow draft after rollback: %v", err)
	}
	for _, r := range draftAfter.Rows {
		if r.CommittedAt != "" {
			t.Fatalf("expected draft row %q uncommitted after rollback, got committed_at=%q", r.Description, r.CommittedAt)
		}
	}

	activeExps, err := e.q.ListGroupActiveExpenses(context.Background(), e.group.ID)
	if err != nil {
		t.Fatalf("list group active expenses after rollback: %v", err)
	}
	for _, ex := range activeExps {
		if ex.Description == "Atomic Sibling Coffee" {
			t.Fatalf("expected sibling expense NOT created after rollback, found %+v", ex)
		}
	}
}
