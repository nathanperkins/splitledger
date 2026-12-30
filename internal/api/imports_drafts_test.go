package api_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/nathanperkins/splitledger/internal/api"
	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
)

func TestImports_PrivacyIsolationEditPartialCommitAndRollback(t *testing.T) {
	env := newImportTestEnv(t, true)
	tj := env.seedExpense(t, "Trader Joe's Groceries", "2026-12-05", 12000, []string{"groceries"})
	env.pushSpy.reset()

	csvData := "date,description,debit,credit\n" +
		"2026-12-22,BLUE BOTTLE COFFEE,14.75,\n" +
		"2026-12-19,TRADER JOE'S #122,,18.00\n" +
		"2026-12-23,WHOLE FOODS MKT,55.00,\n"
	resp, body := env.uploadStatement(t, env.alex.ID, "citi-dec.csv", []byte(csvData), "", true, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("parse failed (%d): %s", resp.StatusCode, string(body))
	}
	var draft api.ImportDraftDTO
	if err := json.Unmarshal(body, &draft); err != nil {
		t.Fatalf("decode draft: %v", err)
	}

	// Partner (Sam) isolation: GET/PATCH/DELETE/commit all 403, list is empty.
	listResp, listBody := env.doJSON(t, http.MethodGet, "/api/import-drafts?group_id="+env.group.ID, env.sam.ID, nil)
	env.assertPrivateNoStore(t, listResp)
	if listResp.StatusCode != http.StatusOK || !strings.Contains(string(listBody), `"drafts":[]`) {
		t.Fatalf("sam list drafts unexpected (%d): %s", listResp.StatusCode, string(listBody))
	}
	for _, tc := range []struct {
		method string
		path   string
		body   any
	}{
		{http.MethodGet, "/api/import-drafts/" + draft.ID, nil},
		{http.MethodPatch, "/api/import-drafts/" + draft.ID + "/rows/" + draft.Rows[0].ID, map[string]any{"description": "Hack"}},
		{http.MethodDelete, "/api/import-drafts/" + draft.ID + "/rows/" + draft.Rows[0].ID, nil},
		{http.MethodPost, "/api/import-drafts/" + draft.ID + "/commit", nil},
		{http.MethodDelete, "/api/import-drafts/" + draft.ID, nil},
	} {
		r, _ := env.doJSON(t, tc.method, tc.path, env.sam.ID, tc.body)
		env.assertPrivateNoStore(t, r)
		if r.StatusCode != http.StatusForbidden {
			t.Fatalf("sam %s %s = %d, want 403", tc.method, tc.path, r.StatusCode)
		}
	}

	// Unknown draft returns 404.
	r404, _ := env.doJSON(t, http.MethodGet, "/api/import-drafts/nonexistent", env.alex.ID, nil)
	if r404.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown draft = %d, want 404", r404.StatusCode)
	}

	// PATCH validation edge cases: attaching parent to non-refund rejected (422), exact split mismatch on amount_minor change (422).
	rBadParent, _ := env.doJSON(t, http.MethodPatch, "/api/import-drafts/"+draft.ID+"/rows/"+draft.Rows[0].ID, env.alex.ID, map[string]any{
		"suggested_parent_expense_id": tj.ID,
	})
	if rBadParent.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("parent on non-refund row = %d, want 422", rBadParent.StatusCode)
	}
	rNonMember, _ := env.doJSON(t, http.MethodPatch, "/api/import-drafts/"+draft.ID+"/rows/"+draft.Rows[0].ID, env.alex.ID, map[string]any{
		"paid_by_user_id": "u_outsider",
	})
	if rNonMember.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("non-member payer = %d, want 422", rNonMember.StatusCode)
	}
	rExact, _ := env.doJSON(t, http.MethodPatch, "/api/import-drafts/"+draft.ID+"/rows/"+draft.Rows[2].ID, env.alex.ID, map[string]any{
		"split_mode":   "exact",
		"split_config": map[string]any{"exact_minor": map[string]int64{env.alex.ID: 3000, env.sam.ID: 2500}},
	})
	if rExact.StatusCode != http.StatusOK {
		t.Fatalf("set valid exact split = %d, want 200", rExact.StatusCode)
	}
	rExactMismatch, _ := env.doJSON(t, http.MethodPatch, "/api/import-drafts/"+draft.ID+"/rows/"+draft.Rows[2].ID, env.alex.ID, map[string]any{
		"amount_minor": 6000,
	})
	if rExactMismatch.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("amount_minor change invalidating exact split = %d, want 422", rExactMismatch.StatusCode)
	}
	// Reset row 2 back to default split and uncheck it for partial commit.
	if rReset, bReset := env.doJSON(t, http.MethodPatch, "/api/import-drafts/"+draft.ID+"/rows/"+draft.Rows[2].ID, env.alex.ID, map[string]any{
		"split_mode": "default",
		"selected":   false,
	}); rReset.StatusCode != http.StatusOK {
		t.Fatalf("reset row 2 failed (%d): %s", rReset.StatusCode, string(bReset))
	}

	// Edit row 0 (Blue Bottle).
	origFP := draft.Rows[0].Fingerprint
	patchResp, patchBody := env.doJSON(t, http.MethodPatch, "/api/import-drafts/"+draft.ID+"/rows/"+draft.Rows[0].ID, env.alex.ID, map[string]any{
		"description": "Blue Bottle Morning Latte",
		"tags":        []string{"coffee", "dining"},
	})
	if patchResp.StatusCode != http.StatusOK {
		t.Fatalf("patch row 0 failed (%d): %s", patchResp.StatusCode, string(patchBody))
	}
	if err := json.Unmarshal(patchBody, &draft); err != nil {
		t.Fatalf("decode patched draft: %v", err)
	}
	if draft.Rows[0].Fingerprint == origFP {
		t.Fatalf("expected fingerprint to recompute after description edit")
	}

	// Unlinking refund row and committing fails with 422 and rolls back atomically (0 expenses created).
	if rUnlink, bUnlink := env.doJSON(t, http.MethodPatch, "/api/import-drafts/"+draft.ID+"/rows/"+draft.Rows[1].ID, env.alex.ID, map[string]any{
		"suggested_parent_expense_id": "",
	}); rUnlink.StatusCode != http.StatusOK {
		t.Fatalf("unlink refund row failed (%d): %s", rUnlink.StatusCode, string(bUnlink))
	}
	failCommitResp, _ := env.doJSON(t, http.MethodPost, "/api/import-drafts/"+draft.ID+"/commit", env.alex.ID, nil)
	if failCommitResp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("unlinked refund commit = %d, want 422", failCommitResp.StatusCode)
	}
	var expCount int
	if err := env.sqlDB.QueryRow(`SELECT COUNT(*) FROM expenses WHERE description = 'Blue Bottle Morning Latte'`).Scan(&expCount); err != nil {
		t.Fatalf("count expenses: %v", err)
	}
	if expCount != 0 {
		t.Fatalf("expected rollback to prevent expense creation, found %d", expCount)
	}
	var rollbackBatchCount int
	if err := env.sqlDB.QueryRow(`SELECT COUNT(*) FROM activity_logs WHERE entity_type = 'import_batch' AND entity_id = ?`, draft.ID).Scan(&rollbackBatchCount); err != nil {
		t.Fatalf("count rollback import_batch logs: %v", err)
	}
	if rollbackBatchCount != 0 {
		t.Fatalf("expected rollback to leave 0 import_batch rows, found %d", rollbackBatchCount)
	}

	// Re-link refund row and commit selected (rows 0 and 1; row 2 remains uncommitted).
	if rRelink, bRelink := env.doJSON(t, http.MethodPatch, "/api/import-drafts/"+draft.ID+"/rows/"+draft.Rows[1].ID, env.alex.ID, map[string]any{
		"suggested_parent_expense_id": tj.ID,
	}); rRelink.StatusCode != http.StatusOK {
		t.Fatalf("relink refund row failed (%d): %s", rRelink.StatusCode, string(bRelink))
	}
	api.FlushPendingPushNotifications(context.Background(), env.sqlDB, env.pushSvc, true)
	env.pushSpy.reset()
	commitResp, commitBody := env.doJSON(t, http.MethodPost, "/api/import-drafts/"+draft.ID+"/commit", env.alex.ID, nil)
	if commitResp.StatusCode != http.StatusOK {
		t.Fatalf("commit failed (%d): %s", commitResp.StatusCode, string(commitBody))
	}
	var commitOut api.CommitImportDraftResponse
	if err := json.Unmarshal(commitBody, &commitOut); err != nil {
		t.Fatalf("decode commit response: %v", err)
	}
	if len(commitOut.CommittedExpenses) != 1 || len(commitOut.CommittedRefunds) != 1 {
		t.Fatalf("unexpected committed counts: exp=%d ref=%d", len(commitOut.CommittedExpenses), len(commitOut.CommittedRefunds))
	}
	if commitOut.RemainingUncommitted != 1 || commitOut.Cleared {
		t.Fatalf("expected 1 remaining uncommitted row, got remaining=%d cleared=%t", commitOut.RemainingUncommitted, commitOut.Cleared)
	}

	// Verify multi-row commit wrote ONE import_batch activity_logs row (not per-item rows).
	// Note: tj already has its own pre-existing "created" log from seedExpense.
	var perItemCount int
	if err := env.sqlDB.QueryRow(`SELECT COUNT(*) FROM activity_logs WHERE entity_id = ? OR (entity_id = ? AND action = 'refund_created')`, commitOut.CommittedExpenses[0].ID, tj.ID).Scan(&perItemCount); err != nil {
		t.Fatalf("count per-item activity logs: %v", err)
	}
	if perItemCount != 0 {
		t.Fatalf("expected 0 per-item activity_logs rows for multi-row import, got %d", perItemCount)
	}
	var batchCount int
	if err := env.sqlDB.QueryRow(`SELECT COUNT(*) FROM activity_logs WHERE entity_type = 'import_batch' AND entity_id = ? AND action = 'imported'`, draft.ID).Scan(&batchCount); err != nil {
		t.Fatalf("count import_batch activity logs: %v", err)
	}
	if batchCount != 1 {
		t.Fatalf("expected 1 import_batch activity_logs entry, got %d", batchCount)
	}

	// Per-item history must still show the imported entry on the expense detail view.
	detailResp, detailBody := env.doJSON(t, http.MethodGet, "/api/groups/"+env.group.ID+"/expenses/"+commitOut.CommittedExpenses[0].ID, env.alex.ID, nil)
	if detailResp.StatusCode != http.StatusOK {
		t.Fatalf("GET imported expense detail = %d: %s", detailResp.StatusCode, string(detailBody))
	}
	var detail api.ExpenseDetailDTO
	if err := json.Unmarshal(detailBody, &detail); err != nil {
		t.Fatalf("decode expense detail: %v", err)
	}
	foundImported := false
	for _, h := range detail.History {
		if h.Event == "created" && strings.Contains(h.Summary, "imported") {
			foundImported = true
			break
		}
	}
	if !foundImported {
		t.Fatalf("expected synthesized imported history entry on expense detail, got %+v", detail.History)
	}

	// Parent expense detail must also show the synthesized imported refund entry.
	tjResp, tjBody := env.doJSON(t, http.MethodGet, "/api/groups/"+env.group.ID+"/expenses/"+tj.ID, env.alex.ID, nil)
	if tjResp.StatusCode != http.StatusOK {
		t.Fatalf("GET parent expense detail = %d: %s", tjResp.StatusCode, string(tjBody))
	}
	var tjDetail api.ExpenseDetailDTO
	if err := json.Unmarshal(tjBody, &tjDetail); err != nil {
		t.Fatalf("decode parent expense detail: %v", err)
	}
	foundImportedRefund := false
	for _, h := range tjDetail.History {
		if h.Event == "refund_created" && strings.Contains(h.Summary, "imported") {
			foundImportedRefund = true
			break
		}
	}
	if !foundImportedRefund {
		t.Fatalf("expected synthesized imported refund history entry on parent expense detail, got %+v", tjDetail.History)
	}

	// Exactly ONE partner push notification sent to Sam and ZERO to actor Alex (after debounce flush).
	api.FlushPendingPushNotifications(context.Background(), env.sqlDB, env.pushSvc, true)
	events := env.pushSpy.events()
	if len(events) != 1 {
		t.Fatalf("expected 1 push event to partner, got %d", len(events))
	}
	if events[0].sub.Endpoint != "https://push.example.com/sam" {
		t.Fatalf("expected push to Sam only, got %q", events[0].sub.Endpoint)
	}
	if !strings.Contains(events[0].msg.Body, "1 expense and 1 refund") {
		t.Fatalf("unexpected push body: %q", events[0].msg.Body)
	}
	wantURL := "/groups/" + env.group.ID + "/activity"
	if events[0].msg.URL != wantURL {
		t.Fatalf("unexpected push url: got %q, want %q", events[0].msg.URL, wantURL)
	}

	// Editing or deleting an already-committed row returns 409 Conflict.
	r409Edit, _ := env.doJSON(t, http.MethodPatch, "/api/import-drafts/"+draft.ID+"/rows/"+draft.Rows[0].ID, env.alex.ID, map[string]any{"description": "Nope"})
	if r409Edit.StatusCode != http.StatusConflict {
		t.Fatalf("edit committed row = %d, want 409", r409Edit.StatusCode)
	}
	r409Del, _ := env.doJSON(t, http.MethodDelete, "/api/import-drafts/"+draft.ID+"/rows/"+draft.Rows[0].ID, env.alex.ID, nil)
	if r409Del.StatusCode != http.StatusConflict {
		t.Fatalf("delete committed row = %d, want 409", r409Del.StatusCode)
	}

	// Commit remaining row 2 -> cleared: true, omitted from active list, still readable via GET /{draftId} and ?include_cleared=true.
	if rSel, bSel := env.doJSON(t, http.MethodPatch, "/api/import-drafts/"+draft.ID+"/rows/"+draft.Rows[2].ID, env.alex.ID, map[string]any{"selected": true}); rSel.StatusCode != http.StatusOK {
		t.Fatalf("select row 2 failed (%d): %s", rSel.StatusCode, string(bSel))
	}
	fullResp, fullBody := env.doJSON(t, http.MethodPost, "/api/import-drafts/"+draft.ID+"/commit", env.alex.ID, nil)
	if fullResp.StatusCode != http.StatusOK {
		t.Fatalf("full commit failed (%d): %s", fullResp.StatusCode, string(fullBody))
	}
	var fullOut api.CommitImportDraftResponse
	if err := json.Unmarshal(fullBody, &fullOut); err != nil {
		t.Fatalf("decode full commit: %v", err)
	}
	if !fullOut.Cleared || fullOut.RemainingUncommitted != 0 {
		t.Fatalf("expected cleared=true remaining=0, got cleared=%t remaining=%d", fullOut.Cleared, fullOut.RemainingUncommitted)
	}
	// Double-commit returns 422.
	if rDouble, _ := env.doJSON(t, http.MethodPost, "/api/import-drafts/"+draft.ID+"/commit", env.alex.ID, nil); rDouble.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("double commit = %d, want 422", rDouble.StatusCode)
	}
	// Active list omits cleared draft; ?include_cleared=true includes it; GET /{draftId} returns 200.
	_, activeListBody := env.doJSON(t, http.MethodGet, "/api/import-drafts", env.alex.ID, nil)
	if strings.Contains(string(activeListBody), draft.ID) {
		t.Fatalf("expected cleared draft to be omitted from active list: %s", string(activeListBody))
	}
	_, allListBody := env.doJSON(t, http.MethodGet, "/api/import-drafts?include_cleared=true", env.alex.ID, nil)
	if !strings.Contains(string(allListBody), draft.ID) {
		t.Fatalf("expected cleared draft in ?include_cleared=true list: %s", string(allListBody))
	}
	if rGet, _ := env.doJSON(t, http.MethodGet, "/api/import-drafts/"+draft.ID, env.alex.ID, nil); rGet.StatusCode != http.StatusOK {
		t.Fatalf("GET cleared draft = %d, want 200", rGet.StatusCode)
	}

	// Re-uploading the committed expense detects exact_fingerprint duplicate; a second row offset
	// by 1 day with an unrelated description and the same amount detects same_amount_date;
	// editing only description downgrades to same_amount_date; changing amount clears the duplicate.
	reuploadCSV := "date,description,debit,credit\n" +
		"2026-12-22,Blue Bottle Morning Latte,14.75,\n" +
		"2026-12-23,Corner Hardware Store,14.75,\n"
	reResp, reBody := env.uploadStatement(t, env.alex.ID, "reupload.csv", []byte(reuploadCSV), "", true, nil)
	if reResp.StatusCode != http.StatusCreated {
		t.Fatalf("reupload failed (%d): %s", reResp.StatusCode, string(reBody))
	}
	var reDraft api.ImportDraftDTO
	if err := json.Unmarshal(reBody, &reDraft); err != nil {
		t.Fatalf("decode reupload draft: %v", err)
	}
	if len(reDraft.Rows) != 2 {
		t.Fatalf("expected 2 reupload rows, got %d", len(reDraft.Rows))
	}
	if reDraft.Rows[0].DuplicateReason != "exact_fingerprint" || reDraft.Rows[0].DuplicateReasonLabel != "Exact match" || reDraft.Rows[0].Selected {
		t.Fatalf("expected exact_fingerprint duplicate unchecked, got %+v", reDraft.Rows[0])
	}
	if reDraft.Rows[1].DuplicateReason != "same_amount_date" || reDraft.Rows[1].DuplicateReasonLabel != "Same amount, 1 day apart" || reDraft.Rows[1].Selected {
		t.Fatalf("expected same_amount_date duplicate (1 day apart) unchecked, got %+v", reDraft.Rows[1])
	}
	rDescEdit, bDescEdit := env.doJSON(t, http.MethodPatch, "/api/import-drafts/"+reDraft.ID+"/rows/"+reDraft.Rows[0].ID, env.alex.ID, map[string]any{
		"description": "Unrelated Book Store",
	})
	if rDescEdit.StatusCode != http.StatusOK {
		t.Fatalf("patch description failed (%d): %s", rDescEdit.StatusCode, string(bDescEdit))
	}
	var descEditedDraft api.ImportDraftDTO
	_ = json.Unmarshal(bDescEdit, &descEditedDraft)
	if descEditedDraft.Rows[0].DuplicateReason != "same_amount_date" || descEditedDraft.Rows[0].DuplicateReasonLabel != "Same amount & date" {
		t.Fatalf("expected same_amount_date after editing only description, got %+v", descEditedDraft.Rows[0])
	}
	rClearDup, bClearDup := env.doJSON(t, http.MethodPatch, "/api/import-drafts/"+reDraft.ID+"/rows/"+reDraft.Rows[0].ID, env.alex.ID, map[string]any{
		"amount_minor": 1999,
	})
	if rClearDup.StatusCode != http.StatusOK {
		t.Fatalf("patch clear dup failed (%d): %s", rClearDup.StatusCode, string(bClearDup))
	}
	var clearedDupDraft api.ImportDraftDTO
	_ = json.Unmarshal(bClearDup, &clearedDupDraft)
	if clearedDupDraft.Rows[0].DuplicateOfExpenseID != "" {
		t.Fatalf("expected stale duplicate cleared after changing amount, got %+v", clearedDupDraft.Rows[0])
	}

	// Multiple refunds in one batch exceeding remaining balance ($102 left on $120 - $18) rolls back entire batch (including expense).
	batchOverCSV := "date,description,debit,credit\n" +
		"2026-12-23,ATOMIC CHECK EXPENSE,25.00,\n" +
		"2026-12-22,TRADER JOE'S #122,,60.00\n" +
		"2026-12-23,TRADER JOE'S #122,,60.00\n"
	oResp, oBody := env.uploadStatement(t, env.alex.ID, "batch-over.csv", []byte(batchOverCSV), "", true, nil)
	var oDraft api.ImportDraftDTO
	_ = json.Unmarshal(oBody, &oDraft)
	if oResp.StatusCode != http.StatusCreated || oDraft.Rows[1].SuggestedParentExpenseID != tj.ID || oDraft.Rows[2].SuggestedParentExpenseID != tj.ID {
		t.Fatalf("batch over-refund setup unexpected (%d): %+v", oResp.StatusCode, oDraft)
	}
	ocResp, _ := env.doJSON(t, http.MethodPost, "/api/import-drafts/"+oDraft.ID+"/commit", env.alex.ID, nil)
	if ocResp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("batch over-refund commit = %d, want 422", ocResp.StatusCode)
	}
	var atomicExpCount, atomicRefCount int
	_ = env.sqlDB.QueryRow(`SELECT COUNT(*) FROM expenses WHERE description = 'ATOMIC CHECK EXPENSE'`).Scan(&atomicExpCount)
	_ = env.sqlDB.QueryRow(`SELECT COUNT(*) FROM refunds WHERE expense_id = ?`, tj.ID).Scan(&atomicRefCount)
	if atomicExpCount != 0 || atomicRefCount != 1 {
		t.Fatalf("expected full rollback (0 new exp, 1 prior ref), got exp=%d ref=%d", atomicExpCount, atomicRefCount)
	}

	// Soft-deleted parent fails at commit with 422 (use a fresh parent with no prior refunds so soft-delete succeeds).
	targetExp := env.seedExpense(t, "Target Returns Test", "2026-12-10", 5000, []string{"shopping"})
	delParentCSV := "date,description,debit,credit\n2026-12-22,Target Returns Test,,20.00\n"
	dpResp, dpBody := env.uploadStatement(t, env.alex.ID, "del-parent.csv", []byte(delParentCSV), "", true, nil)
	if dpResp.StatusCode != http.StatusCreated {
		t.Fatalf("upload del-parent failed (%d): %s", dpResp.StatusCode, string(dpBody))
	}
	var dpDraft api.ImportDraftDTO
	_ = json.Unmarshal(dpBody, &dpDraft)
	if dpDraft.Rows[0].SuggestedParentExpenseID != targetExp.ID {
		t.Fatalf("expected suggested parent %s, got %+v", targetExp.ID, dpDraft.Rows[0])
	}
	if rDel, bDel := env.doJSON(t, http.MethodDelete, "/api/groups/"+env.group.ID+"/expenses/"+targetExp.ID, env.alex.ID, nil); rDel.StatusCode != http.StatusOK {
		t.Fatalf("soft-delete parent failed (%d): %s", rDel.StatusCode, string(bDel))
	}
	if rDelCommit, _ := env.doJSON(t, http.MethodPost, "/api/import-drafts/"+dpDraft.ID+"/commit", env.alex.ID, nil); rDelCommit.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("commit against soft-deleted parent = %d, want 422", rDelCommit.StatusCode)
	}

	// Discard draft deletes it and cascades rows.
	delResp, _ := env.doJSON(t, http.MethodDelete, "/api/import-drafts/"+oDraft.ID, env.alex.ID, nil)
	if delResp.StatusCode != http.StatusOK {
		t.Fatalf("delete draft = %d, want 200", delResp.StatusCode)
	}
	afterDel, _ := env.doJSON(t, http.MethodGet, "/api/import-drafts/"+oDraft.ID, env.alex.ID, nil)
	if afterDel.StatusCode != http.StatusNotFound {
		t.Fatalf("get deleted draft = %d, want 404", afterDel.StatusCode)
	}

	env.assertNoStoredFiles(t)
}

func TestImports_PunctuationOnlyFingerprintNullAndPostRemovalGuard(t *testing.T) {
	env := newImportTestEnv(t, false)
	env.seedExpense(t, "Costco Wholesale Run", "2026-12-20", 14200, []string{"groceries"})

	// Punctuation-only description stores SQL NULL import_fingerprint on commit.
	csvData := "Date,Description,Amount\n" +
		"2026-12-21,***,-9.99\n" +
		"2026-12-21,COSTCO WHSE #0421,-142.00\n"
	resp, body := env.uploadStatement(t, env.alex.ID, "punct.csv", []byte(csvData), "", true, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("parse failed (%d): %s", resp.StatusCode, string(body))
	}
	var draft api.ImportDraftDTO
	_ = json.Unmarshal(body, &draft)
	if draft.Rows[0].Fingerprint != "" {
		t.Fatalf("expected empty fingerprint for punctuation-only description, got %q", draft.Rows[0].Fingerprint)
	}
	cResp, cBody := env.doJSON(t, http.MethodPost, "/api/import-drafts/"+draft.ID+"/commit", env.alex.ID, nil)
	if cResp.StatusCode != http.StatusOK {
		t.Fatalf("commit punct failed (%d): %s", cResp.StatusCode, string(cBody))
	}
	var cOut api.CommitImportDraftResponse
	_ = json.Unmarshal(cBody, &cOut)
	var fp sql.NullString
	if err := env.sqlDB.QueryRow(`SELECT import_fingerprint FROM expenses WHERE id = ?`, cOut.CommittedExpenses[0].ID).Scan(&fp); err != nil {
		t.Fatalf("query fingerprint: %v", err)
	}
	if fp.Valid {
		t.Fatalf("expected SQL NULL import_fingerprint, got %q", fp.String)
	}

	// Simulate removing Alex from the group: PATCH/DELETE row return 403, GET omits live descriptions, DELETE draft succeeds.
	if _, err := env.sqlDB.Exec(`DELETE FROM group_members WHERE group_id = ? AND user_id = ?`, env.group.ID, env.alex.ID); err != nil {
		t.Fatalf("remove member: %v", err)
	}
	if r, _ := env.doJSON(t, http.MethodPatch, "/api/import-drafts/"+draft.ID+"/rows/"+draft.Rows[1].ID, env.alex.ID, map[string]any{"description": "X"}); r.StatusCode != http.StatusForbidden {
		t.Fatalf("removed member PATCH row = %d, want 403", r.StatusCode)
	}
	if r, _ := env.doJSON(t, http.MethodDelete, "/api/import-drafts/"+draft.ID+"/rows/"+draft.Rows[1].ID, env.alex.ID, nil); r.StatusCode != http.StatusForbidden {
		t.Fatalf("removed member DELETE row = %d, want 403", r.StatusCode)
	}
	gResp, gBody := env.doJSON(t, http.MethodGet, "/api/import-drafts/"+draft.ID, env.alex.ID, nil)
	if gResp.StatusCode != http.StatusOK {
		t.Fatalf("removed member GET draft = %d, want 200", gResp.StatusCode)
	}
	if strings.Contains(string(gBody), "Costco Wholesale Run") {
		t.Fatalf("removed member GET leaked live group expense description: %s", string(gBody))
	}
	if r, _ := env.doJSON(t, http.MethodDelete, "/api/import-drafts/"+draft.ID, env.alex.ID, nil); r.StatusCode != http.StatusOK {
		t.Fatalf("removed member DELETE draft = %d, want 200", r.StatusCode)
	}
}

func TestImportLegacyExactCentsFallback(t *testing.T) {
	e := newImportTestEnv(t, false)
	ctx := context.Background()
	now := db.NowRFC3339()

	draft, err := e.q.CreateImportDraft(ctx, sqlc.CreateImportDraftParams{
		ID:            "d_legacy_exact",
		OwnerUserID:   e.alex.ID,
		TargetGroupID: e.group.ID,
		Source:        "generic",
		ParserMode:    "local_csv",
		CreatedAt:     now,
		UpdatedAt:     now,
	})
	if err != nil {
		t.Fatalf("create draft: %v", err)
	}
	legacyCfg := fmt.Sprintf(`{"exact_cents":{%q:500,%q:500}}`, e.alex.ID, e.sam.ID)
	row, err := e.q.CreateImportDraftRow(ctx, sqlc.CreateImportDraftRowParams{
		ID:              "dr_legacy_exact",
		DraftID:         draft.ID,
		RowIndex:        0,
		RowDate:         "2026-12-20",
		Payee:           "Corner Store",
		Description:     "Snacks",
		Category:        "Groceries",
		TagsJson:        "[]",
		AmountMinor:     1000,
		PaidByUserID:    e.alex.ID,
		SplitMode:       "exact",
		SplitConfigJson: legacyCfg,
		Fingerprint:     "fp_legacy_exact",
		Selected:        1,
	})
	if err != nil {
		t.Fatalf("create draft row: %v", err)
	}

	// GET reads legacy exact_cents and exposes exact_minor only.
	resp, body := e.doJSON(t, http.MethodGet, "/api/import-drafts/"+draft.ID, e.alex.ID, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET draft status=%d body=%s", resp.StatusCode, string(body))
	}
	if strings.Contains(string(body), "exact_cents") || !strings.Contains(string(body), `"exact_minor"`) {
		t.Fatalf("GET draft JSON should emit exact_minor only, got: %s", string(body))
	}
	var gotDraft api.ImportDraftDTO
	if err := json.Unmarshal(body, &gotDraft); err != nil {
		t.Fatalf("decode draft: %v", err)
	}
	if len(gotDraft.Rows) != 1 || gotDraft.Rows[0].SplitConfig.ExactMinor[e.alex.ID] != 500 || gotDraft.Rows[0].SplitConfig.ExactMinor[e.sam.ID] != 500 {
		t.Fatalf("unexpected ExactMinor from legacy draft row: %+v", gotDraft.Rows)
	}

	// Re-saving via PATCH writes exact_minor only to SQLite.
	resp, body = e.doJSON(t, http.MethodPatch, "/api/import-drafts/"+draft.ID+"/rows/"+row.ID, e.alex.ID, map[string]any{
		"description": "Snacks updated",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PATCH draft row status=%d body=%s", resp.StatusCode, string(body))
	}
	var storedCfg string
	if err := e.sqlDB.QueryRowContext(ctx, `SELECT split_config_json FROM import_draft_rows WHERE id = ?`, row.ID).Scan(&storedCfg); err != nil {
		t.Fatalf("read stored split_config_json: %v", err)
	}
	if strings.Contains(storedCfg, "exact_cents") || !strings.Contains(storedCfg, `"exact_minor"`) {
		t.Fatalf("re-saved split_config_json should contain exact_minor only, got: %s", storedCfg)
	}
}
