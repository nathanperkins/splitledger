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

func TestImports_BatchActivityLogGroupingAndPerItemHistory(t *testing.T) {
	e := newImportTestEnv(t, false)
	ctx := context.Background()

	// 1. Multi-row import (54 expenses + 1 settlement = 55 rows across Jun 2023 – Dec 2026).
	draft, err := e.q.CreateImportDraft(ctx, sqlc.CreateImportDraftParams{
		ID:            db.NewID(),
		OwnerUserID:   e.alex.ID,
		TargetGroupID: e.group.ID,
		Source:        "splitwise",
		ParserMode:    "splitwise_json",
		FilenameHint:  "splitwise-export.json",
		WarningsJson:  "[]",
		CreatedAt:     "2026-12-25T00:00:00Z",
		UpdatedAt:     "2026-12-25T00:00:00Z",
	})
	if err != nil {
		t.Fatalf("create batch draft: %v", err)
	}
	var wantExpenseTotal int64
	for i := 0; i < 54; i++ {
		date, amt, desc := "2024-05-10", int64(2500), fmt.Sprintf("Coffee Run %02d", i)
		switch i {
		case 0:
			date = "2023-06-15"
			amt = 123456 // $1,234.56 to verify comma grouping in synthesized history
			desc = "Big Grocery Haul"
		case 53:
			date = "2026-12-01"
		}
		wantExpenseTotal += amt
		if _, err := e.q.CreateImportDraftRow(ctx, sqlc.CreateImportDraftRowParams{
			ID:              db.NewID(),
			DraftID:         draft.ID,
			RowIndex:        int64(i),
			RowDate:         date,
			Payee:           "Store",
			Description:     desc,
			AmountMinor:     amt,
			Category:        "Groceries",
			TagsJson:        "[]",
			MetadataJson:    "{}",
			PaidByUserID:    e.alex.ID,
			SplitMode:       "default",
			SplitConfigJson: "{}",
			Fingerprint:     fmt.Sprintf("fp_batch_%d", i),
			Selected:        1,
		}); err != nil {
			t.Fatalf("create batch expense row %d: %v", i, err)
		}
	}
	if _, err := e.q.CreateImportDraftRow(ctx, sqlc.CreateImportDraftRowParams{
		ID:                 db.NewID(),
		DraftID:            draft.ID,
		RowIndex:           54,
		RowDate:            "2025-01-15",
		Description:        "Venmo payoff",
		AmountMinor:        5000,
		IsSettlement:       1,
		SettlementToUserID: sql.NullString{String: e.alex.ID, Valid: true},
		SettlementMethod:   "venmo",
		TagsJson:           "[]",
		MetadataJson:       "{}",
		PaidByUserID:       e.sam.ID,
		SplitMode:          "default",
		SplitConfigJson:    "{}",
		Fingerprint:        "fp_batch_settlement",
		Selected:           1,
	}); err != nil {
		t.Fatalf("create batch settlement row: %v", err)
	}

	commitResp, commitBody := e.doJSON(t, http.MethodPost, "/api/import-drafts/"+draft.ID+"/commit", e.alex.ID, nil)
	if commitResp.StatusCode != http.StatusOK {
		t.Fatalf("batch commit = %d: %s", commitResp.StatusCode, string(commitBody))
	}
	var commitOut api.CommitImportDraftResponse
	if err := json.Unmarshal(commitBody, &commitOut); err != nil {
		t.Fatalf("decode batch commit: %v", err)
	}
	if len(commitOut.CommittedExpenses) != 54 || len(commitOut.CommittedSettlements) != 1 {
		t.Fatalf("expected 54 expenses and 1 settlement, got %d / %d", len(commitOut.CommittedExpenses), len(commitOut.CommittedSettlements))
	}

	// Verify GET /activity returns exactly 1 import_batch entry (not 55 individual entries).
	actResp, actBody := e.doJSON(t, http.MethodGet, "/api/groups/"+e.group.ID+"/activity", e.alex.ID, nil)
	if actResp.StatusCode != http.StatusOK {
		t.Fatalf("GET activity = %d: %s", actResp.StatusCode, string(actBody))
	}
	var actOut struct {
		Activities []api.ActivityLogDTO `json:"activities"`
	}
	if err := json.Unmarshal(actBody, &actOut); err != nil {
		t.Fatalf("decode activity: %v", err)
	}
	if len(actOut.Activities) != 1 {
		t.Fatalf("expected 1 activity log entry after 55-row import, got %d: %+v", len(actOut.Activities), actOut.Activities)
	}
	batchLog := actOut.Activities[0]
	if batchLog.EntityType != "import_batch" || batchLog.EntityID != draft.ID || batchLog.Action != "imported" {
		t.Fatalf("unexpected batch activity log metadata: %+v", batchLog)
	}
	wantSummary := "Alex imported 54 expenses and 1 settlement from Splitwise JSON (Jun 2023 – Dec 2026)"
	if batchLog.Summary != wantSummary {
		t.Fatalf("batch summary = %q, want %q", batchLog.Summary, wantSummary)
	}
	var batchMeta struct {
		DraftID          string `json:"draft_id"`
		Source           string `json:"source"`
		FilenameHint     string `json:"filename_hint"`
		ExpenseCount     int    `json:"expense_count"`
		SettlementCount  int    `json:"settlement_count"`
		RefundCount      int    `json:"refund_count"`
		ReplacedCount    int    `json:"replaced_count"`
		TotalItems       int    `json:"total_items"`
		TotalAmountMinor int64  `json:"total_amount_minor"`
		Currency         string `json:"currency"`
		DateMin          string `json:"date_min"`
		DateMax          string `json:"date_max"`
		ItemsTruncated   bool   `json:"items_truncated"`
		Items            []struct {
			EntityType  string `json:"entity_type"`
			ID          string `json:"id"`
			Title       string `json:"title"`
			Date        string `json:"date"`
			AmountMinor int64  `json:"amount_minor"`
			Currency    string `json:"currency"`
		} `json:"items"`
	}
	if err := json.Unmarshal([]byte(batchLog.AfterJSON), &batchMeta); err != nil {
		t.Fatalf("decode batch after_json: %v (raw=%s)", err, batchLog.AfterJSON)
	}
	if batchMeta.DraftID != draft.ID || batchMeta.Source != "splitwise" || batchMeta.FilenameHint != "splitwise-export.json" {
		t.Fatalf("unexpected batch draft/source metadata: %+v", batchMeta)
	}
	if batchMeta.ExpenseCount != 54 || batchMeta.SettlementCount != 1 || batchMeta.RefundCount != 0 || batchMeta.ReplacedCount != 0 {
		t.Fatalf("unexpected batch counts: %+v", batchMeta)
	}
	if batchMeta.TotalItems != 55 || len(batchMeta.Items) != 50 || !batchMeta.ItemsTruncated {
		t.Fatalf("expected capped preview len=50 total=55 truncated=true, got len=%d total=%d truncated=%t", len(batchMeta.Items), batchMeta.TotalItems, batchMeta.ItemsTruncated)
	}
	if batchMeta.TotalAmountMinor != wantExpenseTotal || batchMeta.Currency != "USD" {
		t.Fatalf("unexpected batch total: %d %s, want %d USD", batchMeta.TotalAmountMinor, batchMeta.Currency, wantExpenseTotal)
	}
	if batchMeta.DateMin != "2023-06-15" || batchMeta.DateMax != "2026-12-01" {
		t.Fatalf("unexpected batch date range: %s – %s", batchMeta.DateMin, batchMeta.DateMax)
	}

	// Opening the imported $1,234.56 expense still shows its imported history entry with comma grouping.
	var bigExpID string
	for _, exp := range commitOut.CommittedExpenses {
		if exp.Description == "Big Grocery Haul" {
			bigExpID = exp.ID
			break
		}
	}
	if bigExpID == "" {
		t.Fatal("missing Big Grocery Haul in committed expenses")
	}
	detailResp, detailBody := e.doJSON(t, http.MethodGet, "/api/groups/"+e.group.ID+"/expenses/"+bigExpID, e.alex.ID, nil)
	if detailResp.StatusCode != http.StatusOK {
		t.Fatalf("GET imported expense detail = %d: %s", detailResp.StatusCode, string(detailBody))
	}
	var bigDetail api.ExpenseDetailDTO
	if err := json.Unmarshal(detailBody, &bigDetail); err != nil {
		t.Fatalf("decode big expense detail: %v", err)
	}
	foundBigHistory := false
	for _, h := range bigDetail.History {
		if h.Event == "created" && strings.Contains(h.Summary, "Alex imported") && strings.Contains(h.Summary, "$1,234.56") && strings.Contains(h.Detail, "Imported on 2023-06-15 at $1,234.56") {
			foundBigHistory = true
			break
		}
	}
	if !foundBigHistory {
		t.Fatalf("expected synthesized imported history entry with $1,234.56, got %+v", bigDetail.History)
	}

	// 2. Single-row import still emits a single normal item activity log row with comma grouping.
	singleDraft, err := e.q.CreateImportDraft(ctx, sqlc.CreateImportDraftParams{
		ID:            db.NewID(),
		OwnerUserID:   e.alex.ID,
		TargetGroupID: e.group.ID,
		Source:        "citi",
		ParserMode:    "local_csv",
		FilenameHint:  "citi.csv",
		WarningsJson:  "[]",
		CreatedAt:     "2026-12-25T01:00:00Z",
		UpdatedAt:     "2026-12-25T01:00:00Z",
	})
	if err != nil {
		t.Fatalf("create single draft: %v", err)
	}
	if _, err := e.q.CreateImportDraftRow(ctx, sqlc.CreateImportDraftRowParams{
		ID:              db.NewID(),
		DraftID:         singleDraft.ID,
		RowIndex:        0,
		RowDate:         "2026-12-20",
		Payee:           "Hotel",
		Description:     "Weekend Stay",
		AmountMinor:     150075,
		Category:        "Travel",
		TagsJson:        "[]",
		MetadataJson:    "{}",
		PaidByUserID:    e.alex.ID,
		SplitMode:       "default",
		SplitConfigJson: "{}",
		Fingerprint:     "fp_single_hotel",
		Selected:        1,
	}); err != nil {
		t.Fatalf("create single row: %v", err)
	}
	singleResp, singleBody := e.doJSON(t, http.MethodPost, "/api/import-drafts/"+singleDraft.ID+"/commit", e.alex.ID, nil)
	if singleResp.StatusCode != http.StatusOK {
		t.Fatalf("single commit = %d: %s", singleResp.StatusCode, string(singleBody))
	}
	var singleOut api.CommitImportDraftResponse
	if err := json.Unmarshal(singleBody, &singleOut); err != nil {
		t.Fatalf("decode single commit: %v", err)
	}
	singleExpID := singleOut.CommittedExpenses[0].ID

	actResp2, actBody2 := e.doJSON(t, http.MethodGet, "/api/groups/"+e.group.ID+"/activity", e.alex.ID, nil)
	if actResp2.StatusCode != http.StatusOK {
		t.Fatalf("GET activity after single commit = %d: %s", actResp2.StatusCode, string(actBody2))
	}
	var actOut2 struct {
		Activities []api.ActivityLogDTO `json:"activities"`
	}
	if err := json.Unmarshal(actBody2, &actOut2); err != nil {
		t.Fatalf("decode activity 2: %v", err)
	}
	if len(actOut2.Activities) != 2 {
		t.Fatalf("expected 2 total activity log entries (1 batch + 1 single), got %d", len(actOut2.Activities))
	}
	var singleLog *api.ActivityLogDTO
	for i := range actOut2.Activities {
		if actOut2.Activities[i].EntityID == singleExpID {
			singleLog = &actOut2.Activities[i]
			break
		}
	}
	if singleLog == nil {
		t.Fatalf("expected single-row expense activity log for %s, got %+v", singleExpID, actOut2.Activities)
	}
	if singleLog.EntityType != "expense" || singleLog.Action != "created" || !strings.Contains(singleLog.Summary, "$1,500.75") {
		t.Fatalf("unexpected single-row import activity log: %+v", singleLog)
	}
}

func TestImports_BatchHistoryEdgeCases(t *testing.T) {
	e := newImportTestEnv(t, false)
	ctx := context.Background()

	// Seed an existing expense to be replaced inside a multi-row import batch.
	orig := e.seedExpense(t, "Existing Grocery", "2026-12-01", 8000, []string{"groceries"})

	draft, err := e.q.CreateImportDraft(ctx, sqlc.CreateImportDraftParams{
		ID:            db.NewID(),
		OwnerUserID:   e.alex.ID,
		TargetGroupID: e.group.ID,
		Source:        "splitwise",
		ParserMode:    "splitwise_json",
		FilenameHint:  "edge-cases.json",
		WarningsJson:  "[]",
		CreatedAt:     "2026-12-25T00:00:00Z",
		UpdatedAt:     "2026-12-25T00:00:00Z",
	})
	if err != nil {
		t.Fatalf("create draft: %v", err)
	}

	// Row 0: replace_existing = true targeting orig.
	if _, err := e.q.CreateImportDraftRow(ctx, sqlc.CreateImportDraftRowParams{
		ID:               db.NewID(),
		DraftID:          draft.ID,
		RowIndex:         0,
		RowDate:          "2026-12-01",
		Payee:            "Existing Grocery",
		Description:      "Existing Grocery Updated",
		AmountMinor:      9200,
		Category:         "Groceries",
		TagsJson:         "[]",
		MetadataJson:     "{}",
		PaidByUserID:     e.alex.ID,
		SplitMode:        "default",
		SplitConfigJson:  "{}",
		Fingerprint:      "fp_edge_replace",
		ReplaceExisting:  1,
		ReplaceExpenseID: sql.NullString{String: orig.ID, Valid: true},
		Selected:         1,
	}); err != nil {
		t.Fatalf("create replace row: %v", err)
	}

	// Row 1: new foreign-currency (JPY in USD group) expense.
	fxRow, err := e.q.CreateImportDraftRow(ctx, sqlc.CreateImportDraftRowParams{
		ID:              db.NewID(),
		DraftID:         draft.ID,
		RowIndex:        1,
		RowDate:         "2026-12-10",
		Payee:           "Tokyo Ramen",
		Description:     "Dinner in Shinjuku",
		AmountMinor:     3200, // $32.00 canonical USD
		Category:        "Dining",
		TagsJson:        "[]",
		MetadataJson:    "{}",
		PaidByUserID:    e.alex.ID,
		SplitMode:       "default",
		SplitConfigJson: "{}",
		Fingerprint:     "fp_edge_fx",
		Selected:        1,
	})
	if err != nil {
		t.Fatalf("create FX row: %v", err)
	}
	if _, err := e.q.SetImportDraftRowFX(ctx, sqlc.SetImportDraftRowFXParams{
		Currency:            "USD",
		OriginalAmountMinor: sql.NullInt64{Int64: 5000, Valid: true},
		OriginalCurrency:    sql.NullString{String: "JPY", Valid: true},
		FxRate:              sql.NullString{String: "0.0064", Valid: true},
		FxRateDate:          sql.NullString{String: "2026-12-10", Valid: true},
		FxSource:            "manual",
		ID:                  fxRow.ID,
		DraftID:             draft.ID,
	}); err != nil {
		t.Fatalf("set FX on draft row: %v", err)
	}

	// Row 2: refund on orig (will be soft-deleted after commit).
	if _, err := e.q.CreateImportDraftRow(ctx, sqlc.CreateImportDraftRowParams{
		ID:                       db.NewID(),
		DraftID:                  draft.ID,
		RowIndex:                 2,
		RowDate:                  "2026-12-03",
		Payee:                    "Existing Grocery",
		Description:              "Spoiled produce credit",
		AmountMinor:              1000,
		IsRefund:                 1,
		TagsJson:                 "[]",
		MetadataJson:             "{}",
		PaidByUserID:             e.alex.ID,
		SplitMode:                "default",
		SplitConfigJson:          "{}",
		Fingerprint:              "fp_edge_refund",
		SuggestedParentExpenseID: sql.NullString{String: orig.ID, Valid: true},
		Selected:                 1,
	}); err != nil {
		t.Fatalf("create refund row: %v", err)
	}

	commitResp, commitBody := e.doJSON(t, http.MethodPost, "/api/import-drafts/"+draft.ID+"/commit", e.alex.ID, nil)
	if commitResp.StatusCode != http.StatusOK {
		t.Fatalf("commit edge draft = %d: %s", commitResp.StatusCode, string(commitBody))
	}
	var commitOut api.CommitImportDraftResponse
	if err := json.Unmarshal(commitBody, &commitOut); err != nil {
		t.Fatalf("decode edge commit: %v", err)
	}
	if len(commitOut.ReplacedExpenses) != 1 || len(commitOut.CommittedExpenses) != 1 || len(commitOut.CommittedRefunds) != 1 {
		t.Fatalf("unexpected commit counts: replaced=%d exp=%d ref=%d", len(commitOut.ReplacedExpenses), len(commitOut.CommittedExpenses), len(commitOut.CommittedRefunds))
	}

	// 1. Replaced expense inside a batch must still retain its "edited" history entry.
	foundReplacedEdited := false
	for _, h := range commitOut.ReplacedExpenses[0].History {
		if h.Event == "edited" && strings.Contains(h.Summary, "via statement import") {
			foundReplacedEdited = true
			break
		}
	}
	if !foundReplacedEdited {
		t.Fatalf("expected replaced expense in batch to keep edited history entry, got %+v", commitOut.ReplacedExpenses[0].History)
	}

	// 2. Edit the batch-imported FX expense and verify its synthesized "imported" history entry
	// still reflects the original imported amount/date/title/FX values.
	fxExpID := commitOut.CommittedExpenses[0].ID
	patchResp, patchBody := e.doJSON(t, http.MethodPatch, "/api/groups/"+e.group.ID+"/expenses/"+fxExpID, e.alex.ID, map[string]any{
		"description":  "Renamed After Edit",
		"amount_minor": 4500,
		"expense_date": "2026-12-12",
	})
	if patchResp.StatusCode != http.StatusOK {
		t.Fatalf("PATCH fx expense = %d: %s", patchResp.StatusCode, string(patchBody))
	}
	var patchedDetail api.ExpenseDetailDTO
	if err := json.Unmarshal(patchBody, &patchedDetail); err != nil {
		t.Fatalf("decode patched fx expense: %v", err)
	}
	var importedEntry *api.HistoryEntryDTO
	for i := range patchedDetail.History {
		if patchedDetail.History[i].Event == "created" {
			importedEntry = &patchedDetail.History[i]
			break
		}
	}
	if importedEntry == nil {
		t.Fatalf("missing synthesized imported entry after edit: %+v", patchedDetail.History)
	}
	if !strings.Contains(importedEntry.Summary, "Dinner in Shinjuku") || !strings.Contains(importedEntry.Summary, "$32.00") {
		t.Fatalf("synthesized imported summary mutated after edit: %q", importedEntry.Summary)
	}
	if !strings.Contains(importedEntry.Detail, "Imported on 2026-12-10 at $32.00") {
		t.Fatalf("synthesized imported detail mutated after edit: %q", importedEntry.Detail)
	}
	var auditState struct {
		Description         string `json:"description"`
		ExpenseDate         string `json:"expense_date"`
		AmountMinor         int64  `json:"amount_minor"`
		OriginalAmountMinor *int64 `json:"original_amount_minor"`
		OriginalCurrency    string `json:"original_currency"`
		FXRate              string `json:"fx_rate"`
		FXRateDate          string `json:"fx_rate_date"`
		FXSource            string `json:"fx_source"`
	}
	if err := json.Unmarshal([]byte(importedEntry.AfterJSON), &auditState); err != nil {
		t.Fatalf("decode imported after_json: %v", err)
	}
	if auditState.AmountMinor != 3200 || auditState.ExpenseDate != "2026-12-10" || auditState.Description != "Dinner in Shinjuku" {
		t.Fatalf("synthesized imported state mutated after edit: %+v", auditState)
	}
	if auditState.OriginalAmountMinor == nil || *auditState.OriginalAmountMinor != 5000 ||
		auditState.OriginalCurrency != "JPY" || auditState.FXRate != "0.0064" ||
		auditState.FXRateDate != "2026-12-10" || auditState.FXSource != "manual" {
		t.Fatalf("expected original JPY FX fields preserved in synthesized after_json, got %+v", auditState)
	}

	// 3. Soft-delete the batch-imported refund and verify its synthesized refund_created entry
	// still has deleted: false in after_json.
	refundID := commitOut.CommittedRefunds[0].ID
	delResp, delBody := e.doJSON(t, http.MethodDelete, "/api/groups/"+e.group.ID+"/refunds/"+refundID, e.alex.ID, nil)
	if delResp.StatusCode != http.StatusOK {
		t.Fatalf("DELETE refund = %d: %s", delResp.StatusCode, string(delBody))
	}
	origResp, origBody := e.doJSON(t, http.MethodGet, "/api/groups/"+e.group.ID+"/expenses/"+orig.ID, e.alex.ID, nil)
	if origResp.StatusCode != http.StatusOK {
		t.Fatalf("GET orig expense = %d: %s", origResp.StatusCode, string(origBody))
	}
	var origDetail api.ExpenseDetailDTO
	if err := json.Unmarshal(origBody, &origDetail); err != nil {
		t.Fatalf("decode orig expense: %v", err)
	}
	var refundCreatedEntry *api.HistoryEntryDTO
	for i := range origDetail.History {
		if origDetail.History[i].Event == "refund_created" && origDetail.History[i].ID == "imported-refund-"+refundID {
			refundCreatedEntry = &origDetail.History[i]
			break
		}
	}
	if refundCreatedEntry == nil {
		t.Fatalf("missing synthesized refund_created entry after soft-delete: %+v", origDetail.History)
	}
	var refundAudit struct {
		RefundID string `json:"refund_id"`
		Deleted  bool   `json:"deleted"`
	}
	if err := json.Unmarshal([]byte(refundCreatedEntry.AfterJSON), &refundAudit); err != nil {
		t.Fatalf("decode synthesized refund after_json: %v", err)
	}
	if refundAudit.RefundID != refundID || refundAudit.Deleted {
		t.Fatalf("expected synthesized refund_created after_json deleted=false, got %+v", refundAudit)
	}
}
