package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/nathanperkins/splitledger/internal/auth"
	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
)

func setupConvertRefundTestEnv(t *testing.T) (*httptest.Server, *sql.DB, *auth.SessionManager, *sqlc.Queries, sqlc.User, sqlc.User, sqlc.User, sqlc.User, string, string) {
	t.Helper()
	ctx := context.Background()
	sqlDB := openTestDB(t)
	q := sqlc.New(sqlDB)
	sessions, err := auth.NewSessionManager([]byte("convert-refund-test-secret-32by!"), false)
	if err != nil {
		t.Fatalf("session manager: %v", err)
	}
	router, _ := NewRouter(Deps{
		DB:       sqlDB,
		Queries:  q,
		Sessions: sessions,
		Env:      "test",
		DevAuth:  true,
	})
	ts := httptest.NewServer(router)
	t.Cleanup(ts.Close)

	now := db.NowRFC3339()
	mkUser := func(id, email, name string) sqlc.User {
		u, err := q.CreateUser(ctx, sqlc.CreateUserParams{
			ID: id, Email: email, Name: name, VenmoHandle: id, CreatedAt: now,
		})
		if err != nil {
			t.Fatalf("create user %s: %v", name, err)
		}
		return u
	}
	alex := mkUser("u-alex", "alex@example.com", "Alex")
	sam := mkUser("u-sam", "sam@example.com", "Sam")
	pat := mkUser("u-pat", "pat@example.com", "Pat")
	eve := mkUser("u-eve", "eve@example.com", "Eve")

	var gA, gB GroupDetailDTO
	resp, raw := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups", map[string]any{
		"name":           "Household Convert",
		"member_ids":     []string{sam.ID, pat.ID},
		"simplify_debts": false,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create group A: %d %s", resp.StatusCode, raw)
	}
	if err := json.Unmarshal(raw, &gA); err != nil {
		t.Fatalf("decode group A: %v", err)
	}

	resp, raw = doRefundReq(t, ts, sessions, eve.ID, http.MethodPost, "/api/groups", map[string]any{
		"name":           "Other Group",
		"member_ids":     []string{},
		"simplify_debts": false,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create group B: %d %s", resp.StatusCode, raw)
	}
	if err := json.Unmarshal(raw, &gB); err != nil {
		t.Fatalf("decode group B: %v", err)
	}

	return ts, sqlDB, sessions, q, alex, sam, pat, eve, gA.ID, gB.ID
}

func createTestExpense(t *testing.T, ts *httptest.Server, sessions *auth.SessionManager, userID, groupID string, body map[string]any) ExpenseDetailDTO {
	t.Helper()
	resp, raw := doRefundReq(t, ts, sessions, userID, http.MethodPost, "/api/groups/"+groupID+"/expenses", body)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create expense status=%d body=%s", resp.StatusCode, raw)
	}
	var out ExpenseDetailDTO
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("decode expense: %v", err)
	}
	return out
}

func getTestLedgerBalances(t *testing.T, ts *httptest.Server, sessions *auth.SessionManager, userID, groupID string) map[string]int64 {
	t.Helper()
	resp, raw := doRefundReq(t, ts, sessions, userID, http.MethodGet, "/api/groups/"+groupID+"/ledger", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("get ledger status=%d body=%s", resp.StatusCode, raw)
	}
	var lr LedgerResponse
	if err := json.Unmarshal(raw, &lr); err != nil {
		t.Fatalf("decode ledger: %v", err)
	}
	out := make(map[string]int64, len(lr.Balances))
	for _, b := range lr.Balances {
		out[b.UserID] = b.BalanceMinor
	}
	return out
}

func TestConvertToRefundUnsettledAndRestoreGuard(t *testing.T) {
	ts, sqlDB, sessions, _, alex, sam, pat, _, gID, _ := setupConvertRefundTestEnv(t)
	ctx := context.Background()

	parent := createTestExpense(t, ts, sessions, alex.ID, gID, map[string]any{
		"payee":           "REI",
		"description":     "Camping tent",
		"expense_date":    "2026-03-01",
		"amount_minor":    10000,
		"paid_by_user_id": alex.ID,
		"split_mode":      "exact",
		"exact_minor":     map[string]int64{alex.ID: 5000, sam.ID: 5000, pat.ID: 0},
	})
	rev := createTestExpense(t, ts, sessions, sam.ID, gID, map[string]any{
		"payee":           "REI",
		"description":     "Camping tent refund",
		"expense_date":    "2026-03-05",
		"amount_minor":    10000,
		"paid_by_user_id": sam.ID,
		"split_mode":      "exact",
		"exact_minor":     map[string]int64{alex.ID: 5000, sam.ID: 5000, pat.ID: 0},
		"metadata":        map[string]string{"splitwise_id": "987654"},
	})
	// Attach a comment and a long comment body to test auto-note preservation & safe <=500 truncation.
	resp, raw := doRefundReq(t, ts, sessions, sam.ID, http.MethodPost,
		fmt.Sprintf("/api/groups/%s/expenses/%s/comments", gID, rev.ID),
		map[string]any{"body": "Returned unused tent to store"},
	)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create comment: %d %s", resp.StatusCode, raw)
	}
	// Backdate created_at/updated_at/FX metadata directly in SQLite to assert exact timestamp preservation & FX note.
	if _, err := sqlDB.ExecContext(ctx, `
		UPDATE expenses
		SET created_at = ?, updated_at = ?, original_amount_minor = 15000, original_currency = 'JPY',
		    fx_rate = '0.00667', fx_rate_date = '2026-03-05', fx_source = 'frankfurter_v2'
		WHERE id = ?`,
		"2026-03-05T10:11:12Z", "2026-03-05T13:14:15Z", rev.ID,
	); err != nil {
		t.Fatalf("update rev metadata: %v", err)
	}

	beforeBal := getTestLedgerBalances(t, ts, sessions, alex.ID, gID)

	// Dry run must leave DB completely untouched.
	resp, raw = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost,
		fmt.Sprintf("/api/groups/%s/expenses/%s/convert-to-refund", gID, rev.ID),
		map[string]any{"parent_expense_id": parent.ID, "dry_run": true},
	)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("dry run status=%d body=%s", resp.StatusCode, raw)
	}
	var dry ConvertExpenseToRefundResponse
	if err := json.Unmarshal(raw, &dry); err != nil {
		t.Fatalf("decode dry run: %v", err)
	}
	if !dry.DryRun || dry.RefundID != "" || dry.Mode != "full" || dry.AmountMinor != 10000 || dry.ReceivedByUserID != alex.ID || dry.IsSettled {
		t.Fatalf("unexpected dry run response: %+v", dry)
	}
	if !strings.Contains(dry.Note, "987654") || !strings.Contains(dry.Note, "FX:") || !strings.Contains(dry.Note, "Returned unused tent") {
		t.Fatalf("expected splitwise_id + FX + comment in note, got %q", dry.Note)
	}
	var refundCnt int
	if err := sqlDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM refunds WHERE group_id = ?`, gID).Scan(&refundCnt); err != nil {
		t.Fatalf("count refunds after dry run: %v", err)
	}
	if refundCnt != 0 {
		t.Fatalf("expected 0 refunds after dry run, got %d", refundCnt)
	}
	var revDeleted sql.NullString
	if err := sqlDB.QueryRowContext(ctx, `SELECT deleted_at FROM expenses WHERE id = ?`, rev.ID).Scan(&revDeleted); err != nil {
		t.Fatalf("check rev deleted_at: %v", err)
	}
	if revDeleted.Valid {
		t.Fatalf("expected rev still active after dry run, got deleted_at=%s", revDeleted.String)
	}
	var dryActCnt int
	if err := sqlDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM activity_logs WHERE group_id = ? AND action = 'refund_converted'`, gID).Scan(&dryActCnt); err != nil {
		t.Fatalf("count activity_logs after dry run: %v", err)
	}
	if dryActCnt != 0 {
		t.Fatalf("expected 0 refund_converted activity logs after dry run, got %d", dryActCnt)
	}

	// Real conversion.
	resp, raw = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost,
		fmt.Sprintf("/api/groups/%s/expenses/%s/convert-to-refund", gID, rev.ID),
		map[string]any{"parent_expense_id": parent.ID},
	)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("convert status=%d body=%s", resp.StatusCode, raw)
	}
	var conv ConvertExpenseToRefundResponse
	if err := json.Unmarshal(raw, &conv); err != nil {
		t.Fatalf("decode convert: %v", err)
	}
	if conv.DryRun || conv.RefundID == "" || conv.Refund == nil || conv.ParentExpenseID != parent.ID || conv.ConvertedExpenseID != rev.ID {
		t.Fatalf("unexpected convert response: %+v", conv)
	}
	if conv.Refund.CreatedAt != "2026-03-05T10:11:12Z" || conv.Refund.UpdatedAt != "2026-03-05T13:14:15Z" || conv.Refund.CreatedBy != sam.ID || conv.Refund.RefundDate != "2026-03-05" {
		t.Fatalf("expected original timestamps/creator/date preserved, got %+v", conv.Refund)
	}
	if !strings.Contains(conv.Refund.Note, "987654") || !strings.Contains(conv.Refund.Note, "FX:") || !strings.Contains(conv.Refund.Note, "JPY") || !strings.Contains(conv.Refund.Note, "frankfurter_v2") || !strings.Contains(conv.Refund.Note, "Returned unused tent") {
		t.Fatalf("expected committed refund note to preserve splitwise_id + FX + comment, got %q", conv.Refund.Note)
	}

	afterBal := getTestLedgerBalances(t, ts, sessions, alex.ID, gID)
	for _, uid := range []string{alex.ID, sam.ID, pat.ID} {
		if beforeBal[uid] != afterBal[uid] {
			t.Fatalf("balance changed for %s: before=%d after=%d", uid, beforeBal[uid], afterBal[uid])
		}
	}

	// Verify converted_to_refund_id & converted_to_parent_expense_id stamped into rev metadata and splitwise_id preserved.
	var metaRaw string
	if err := sqlDB.QueryRowContext(ctx, `SELECT metadata_json, deleted_at FROM expenses WHERE id = ?`, rev.ID).Scan(&metaRaw, &revDeleted); err != nil {
		t.Fatalf("read rev after convert: %v", err)
	}
	if !revDeleted.Valid {
		t.Fatal("expected rev soft-deleted after convert")
	}
	if got := convertedToRefundID(metaRaw); got != conv.RefundID {
		t.Fatalf("metadata converted_to_refund_id = %q, want %q (raw=%s)", got, conv.RefundID, metaRaw)
	}
	if got := extractMetadataStringValue(metaRaw, convertedToParentExpenseMetadataKey); got != parent.ID {
		t.Fatalf("metadata converted_to_parent_expense_id = %q, want %q (raw=%s)", got, parent.ID, metaRaw)
	}
	if got := extractMetadataStringValue(metaRaw, "splitwise_id"); got != "987654" {
		t.Fatalf("expected splitwise_id preserved, got %q", got)
	}

	// Verify activity_logs row and parent history (no duplicate synthesized imported-refund entry).
	var actEntityType, actEntityID, actAction, actAfter string
	if err := sqlDB.QueryRowContext(ctx, `
		SELECT entity_type, entity_id, action, after_json
		FROM activity_logs
		WHERE group_id = ? AND action = 'refund_converted'`, gID).
		Scan(&actEntityType, &actEntityID, &actAction, &actAfter); err != nil {
		t.Fatalf("query activity_logs: %v", err)
	}
	if actEntityType != "expense" || actEntityID != parent.ID || actAction != "refund_converted" {
		t.Fatalf("unexpected activity log: %s %s %s", actEntityType, actEntityID, actAction)
	}
	var audit map[string]any
	if err := json.Unmarshal([]byte(actAfter), &audit); err != nil {
		t.Fatalf("unmarshal after_json: %v", err)
	}
	if audit["refund_id"] != conv.RefundID || audit["source_expense_id"] != rev.ID || audit["mode"] != "full" || audit["is_settled"] != false {
		t.Fatalf("unexpected after_json: %+v", audit)
	}

	resp, raw = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet,
		fmt.Sprintf("/api/groups/%s/expenses/%s", gID, parent.ID), nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("get parent detail: %d %s", resp.StatusCode, raw)
	}
	var parentDetail ExpenseDetailDTO
	if err := json.Unmarshal(raw, &parentDetail); err != nil {
		t.Fatalf("decode parent detail: %v", err)
	}
	convertedEvents, synthEvents := 0, 0
	for _, h := range parentDetail.History {
		if h.Event == "refund_converted" {
			convertedEvents++
		}
		if h.ID == "imported-refund-"+conv.RefundID {
			synthEvents++
		}
	}
	if convertedEvents != 1 || synthEvents != 0 {
		t.Fatalf("expected 1 refund_converted and 0 synthesized imported-refund entries, got converted=%d synth=%d", convertedEvents, synthEvents)
	}

	// Restore safety guard must reject restoring converted expense with 409.
	resp, raw = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost,
		fmt.Sprintf("/api/groups/%s/expenses/%s/restore", gID, rev.ID), nil)
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("restore converted expense status=%d want=409 body=%s", resp.StatusCode, raw)
	}
	if !strings.Contains(string(raw), "converted into a linked refund") {
		t.Fatalf("expected clear restore error message, got %s", raw)
	}
}

func TestConvertToRefundSettledSnapshotSwapAndAsymmetricCheckpoint(t *testing.T) {
	ts, sqlDB, sessions, q, alex, sam, pat, _, gID, _ := setupConvertRefundTestEnv(t)
	ctx := context.Background()

	// Parent involves Alex, Sam, Pat (3-way).
	parent := createTestExpense(t, ts, sessions, alex.ID, gID, map[string]any{
		"payee":           "Costco",
		"description":     "Group supplies",
		"expense_date":    "2026-04-01",
		"amount_minor":    9000,
		"paid_by_user_id": alex.ID,
		"split_mode":      "exact",
		"exact_minor":     map[string]int64{alex.ID: 3000, sam.ID: 3000, pat.ID: 3000},
	})
	// Reverse involves Alex & Sam (Sam paid $60, Alex owes $30, Sam owes $30 -> net: Alex -30, Sam +30, Pat 0).
	rev := createTestExpense(t, ts, sessions, sam.ID, gID, map[string]any{
		"payee":           "Costco",
		"description":     "Costco return",
		"expense_date":    "2026-04-04",
		"amount_minor":    6000,
		"paid_by_user_id": sam.ID,
		"split_mode":      "exact",
		"exact_minor":     map[string]int64{alex.ID: 3000, sam.ID: 3000, pat.ID: 0},
	})

	// Settle only Alex -> Sam (creates asymmetric checkpoints for Alex and Sam, NOT Pat).
	resp, raw := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gID+"/settlements", map[string]any{
		"from_user_id": sam.ID,
		"to_user_id":   alex.ID,
		"amount_minor": 3000,
		"settled_date": "2026-04-05",
		"method":       "venmo",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create settlement: %d %s", resp.StatusCode, raw)
	}
	var stResp struct {
		NewCheckpoints []UserCheckpointDTO `json:"new_checkpoints"`
	}
	if err := json.Unmarshal(raw, &stResp); err != nil {
		t.Fatalf("decode settlement: %v", err)
	}

	// Capture existing expense snapshots for rev before conversion.
	origSnaps, err := q.ListGroupExpenseSnapshots(ctx, gID)
	if err != nil {
		t.Fatalf("list group expense snapshots: %v", err)
	}
	var revSnapCPByUser = make(map[string]string)
	var revSnapCreatedByUser = make(map[string]string)
	for _, sn := range origSnaps {
		if sn.ExpenseID == rev.ID {
			revSnapCPByUser[sn.UserID] = sn.UserCheckpointID
			revSnapCreatedByUser[sn.UserID] = sn.CreatedAt
		}
	}
	if len(revSnapCPByUser) != 1 || revSnapCPByUser[alex.ID] == "" {
		t.Fatalf("expected 1 asymmetric snapshot on rev (Alex only), got %d: %+v", len(revSnapCPByUser), revSnapCPByUser)
	}

	beforeBal := getTestLedgerBalances(t, ts, sessions, alex.ID, gID)

	// Convert settled reverse expense.
	resp, raw = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost,
		fmt.Sprintf("/api/groups/%s/expenses/%s/convert-to-refund", gID, rev.ID),
		map[string]any{"parent_expense_id": parent.ID},
	)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("convert settled status=%d body=%s", resp.StatusCode, raw)
	}
	var conv ConvertExpenseToRefundResponse
	if err := json.Unmarshal(raw, &conv); err != nil {
		t.Fatalf("decode convert: %v", err)
	}
	if !conv.IsSettled || conv.SnapshotCount != 1 || conv.Mode != "custom" {
		t.Fatalf("unexpected settled conversion metadata: %+v", conv)
	}

	// Confirm expense_user_snapshots for rev were deleted.
	var oldSnapCnt int
	if err := sqlDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM expense_user_snapshots WHERE expense_id = ?`, rev.ID).Scan(&oldSnapCnt); err != nil {
		t.Fatalf("count old expense snapshots: %v", err)
	}
	if oldSnapCnt != 0 {
		t.Fatalf("expected 0 expense_user_snapshots for rev, got %d", oldSnapCnt)
	}

	// Confirm zero adjustments rows created.
	var adjCnt int
	if err := sqlDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM adjustments WHERE group_id = ?`, gID).Scan(&adjCnt); err != nil {
		t.Fatalf("count adjustments: %v", err)
	}
	if adjCnt != 0 {
		t.Fatalf("expected 0 adjustments, got %d", adjCnt)
	}

	// Confirm real sqlc snapshot queries return the swapped refund_user_snapshots with identical created_at & checkpoint IDs.
	alexCPID := revSnapCPByUser[alex.ID]
	refSnaps, err := q.ListRefundSnapshotsForCheckpoint(ctx, alexCPID)
	if err != nil {
		t.Fatalf("ListRefundSnapshotsForCheckpoint: %v", err)
	}
	if len(refSnaps) != 1 {
		t.Fatalf("expected 1 refund snapshot in Alex checkpoint %s, got %d", alexCPID, len(refSnaps))
	}
	if refSnaps[0].RefundID != conv.RefundID || refSnaps[0].ExpenseID != parent.ID || refSnaps[0].CreatedAt != revSnapCreatedByUser[alex.ID] {
		t.Fatalf("unexpected swapped refund snapshot: %+v", refSnaps[0])
	}
	if refSnaps[0].UserNetMinor != -3000 {
		t.Fatalf("expected Alex refund snapshot net=-3000, got %d", refSnaps[0].UserNetMinor)
	}

	latestAlex, err := q.ListLatestRefundSnapshotsForUser(ctx, sqlc.ListLatestRefundSnapshotsForUserParams{
		GroupID: gID,
		UserID:  alex.ID,
	})
	if err != nil {
		t.Fatalf("ListLatestRefundSnapshotsForUser: %v", err)
	}
	if len(latestAlex) != 1 || latestAlex[0].RefundID != conv.RefundID {
		t.Fatalf("unexpected latest refund snapshots for Alex: %+v", latestAlex)
	}

	// Confirm handleGetSettlementCheckpointDetail surfaces the swapped refund cleanly.
	resp, raw = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet,
		fmt.Sprintf("/api/groups/%s/settlements/checkpoints/%s", gID, alexCPID), nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("get settlement checkpoint detail status=%d body=%s", resp.StatusCode, raw)
	}
	var cpDetail SettlementCheckpointDetailResponse
	if err := json.Unmarshal(raw, &cpDetail); err != nil {
		t.Fatalf("decode checkpoint detail: %v", err)
	}
	foundRefund := false
	for _, r := range cpDetail.Refunds {
		if r.RefundID == conv.RefundID && r.ExpenseID == parent.ID {
			foundRefund = true
		}
	}
	if !foundRefund {
		t.Fatalf("expected converted refund %s in checkpoint detail refunds: %+v", conv.RefundID, cpDetail.Refunds)
	}

	// Lifetime balances must be unchanged.
	afterBal := getTestLedgerBalances(t, ts, sessions, alex.ID, gID)
	for _, uid := range []string{alex.ID, sam.ID, pat.ID} {
		if beforeBal[uid] != afterBal[uid] {
			t.Fatalf("balance changed for %s: before=%d after=%d", uid, beforeBal[uid], afterBal[uid])
		}
	}
}

func TestConvertToRefundMinimalFormAndNoteTruncation(t *testing.T) {
	ts, sqlDB, sessions, _, alex, sam, pat, _, gID, _ := setupConvertRefundTestEnv(t)
	ctx := context.Background()

	parent := createTestExpense(t, ts, sessions, alex.ID, gID, map[string]any{
		"payee":           "Target",
		"description":     "Blenders",
		"expense_date":    "2026-05-01",
		"amount_minor":    6000,
		"paid_by_user_id": alex.ID,
		"split_mode":      "exact",
		"exact_minor":     map[string]int64{alex.ID: 3000, sam.ID: 3000, pat.ID: 0},
	})
	// Gross $80 split $40/$40 -> Sam net +$40, Alex net -$40.
	// Exceeds parent $60 gross, so minimal form ($40) MUST auto-select.
	revAutoMin := createTestExpense(t, ts, sessions, sam.ID, gID, map[string]any{
		"payee":           "Target",
		"description":     "Target return",
		"expense_date":    "2026-05-02",
		"amount_minor":    8000,
		"paid_by_user_id": sam.ID,
		"split_mode":      "exact",
		"exact_minor":     map[string]int64{alex.ID: 4000, sam.ID: 4000, pat.ID: 0},
	})
	// Add a >500 rune comment so auto-built note is safely truncated <= 500 runes.
	longComment := strings.Repeat("é", 600)
	resp, raw := doRefundReq(t, ts, sessions, sam.ID, http.MethodPost,
		fmt.Sprintf("/api/groups/%s/expenses/%s/comments", gID, revAutoMin.ID),
		map[string]any{"body": longComment},
	)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create long comment: %d %s", resp.StatusCode, raw)
	}
	// Explicit note > 500 runes must be rejected with 422.
	resp, raw = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost,
		fmt.Sprintf("/api/groups/%s/expenses/%s/convert-to-refund", gID, revAutoMin.ID),
		map[string]any{"parent_expense_id": parent.ID, "note": strings.Repeat("x", 501)},
	)
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("note >500 status=%d want=422 body=%s", resp.StatusCode, raw)
	}

	// Dry run auto-switches to minimal form and truncates note safely <= 500 runes.
	resp, raw = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost,
		fmt.Sprintf("/api/groups/%s/expenses/%s/convert-to-refund", gID, revAutoMin.ID),
		map[string]any{"parent_expense_id": parent.ID, "dry_run": true},
	)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("minimal dry run status=%d body=%s", resp.StatusCode, raw)
	}
	var dry ConvertExpenseToRefundResponse
	if err := json.Unmarshal(raw, &dry); err != nil {
		t.Fatalf("decode dry run: %v", err)
	}
	if !dry.UsedMinimalForm || !dry.MinimalFormRequired || dry.AmountMinor != 4000 {
		t.Fatalf("expected auto minimal form ($40), got %+v", dry)
	}
	if utf8.RuneCountInString(dry.Note) > 500 {
		t.Fatalf("expected note <= 500 runes, got %d", utf8.RuneCountInString(dry.Note))
	}

	// Convert explicit minimal form when standard form also fits.
	parent2 := createTestExpense(t, ts, sessions, alex.ID, gID, map[string]any{
		"payee":           "Best Buy",
		"description":     "Headphones",
		"expense_date":    "2026-05-03",
		"amount_minor":    10000,
		"paid_by_user_id": alex.ID,
		"split_mode":      "exact",
		"exact_minor":     map[string]int64{alex.ID: 5000, sam.ID: 5000, pat.ID: 0},
	})
	rev2 := createTestExpense(t, ts, sessions, sam.ID, gID, map[string]any{
		"payee":           "Best Buy",
		"description":     "Partial refund",
		"expense_date":    "2026-05-04",
		"amount_minor":    6000,
		"paid_by_user_id": sam.ID,
		"split_mode":      "exact",
		"exact_minor":     map[string]int64{alex.ID: 3000, sam.ID: 3000, pat.ID: 0},
	})
	beforeBal := getTestLedgerBalances(t, ts, sessions, alex.ID, gID)
	resp, raw = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost,
		fmt.Sprintf("/api/groups/%s/expenses/%s/convert-to-refund", gID, rev2.ID),
		map[string]any{"parent_expense_id": parent2.ID, "use_minimal_form": true, "note": "Manual note"},
	)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("explicit minimal convert status=%d body=%s", resp.StatusCode, raw)
	}
	var conv ConvertExpenseToRefundResponse
	if err := json.Unmarshal(raw, &conv); err != nil {
		t.Fatalf("decode convert: %v", err)
	}
	if !conv.UsedMinimalForm || conv.MinimalFormRequired || conv.AmountMinor != 3000 || conv.Note != "Manual note" {
		t.Fatalf("unexpected explicit minimal result: %+v", conv)
	}
	afterBal := getTestLedgerBalances(t, ts, sessions, alex.ID, gID)
	for _, uid := range []string{alex.ID, sam.ID, pat.ID} {
		if beforeBal[uid] != afterBal[uid] {
			t.Fatalf("balance changed for %s: before=%d after=%d", uid, beforeBal[uid], afterBal[uid])
		}
	}
	// Verify numeric JSON splitwise_id extraction helper handles json.Number cleanly.
	if _, err := sqlDB.ExecContext(ctx, `UPDATE expenses SET metadata_json = '{"splitwise_id":123456789}' WHERE id = ?`, revAutoMin.ID); err != nil {
		t.Fatalf("set numeric splitwise_id: %v", err)
	}
	resp, raw = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet,
		fmt.Sprintf("/api/groups/%s/expenses/%s/convert-to-refund/candidates", gID, revAutoMin.ID), nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("candidates numeric splitwise_id status=%d body=%s", resp.StatusCode, raw)
	}
	var cands ConvertRefundCandidatesResponse
	if err := json.Unmarshal(raw, &cands); err != nil {
		t.Fatalf("decode cands: %v", err)
	}
	if !strings.Contains(cands.DefaultNote, "123456789") {
		t.Fatalf("expected numeric splitwise_id in default_note, got %q", cands.DefaultNote)
	}
}

func TestConvertToRefundRejectionsAndCandidatesFiltering(t *testing.T) {
	ts, sqlDB, sessions, q, alex, sam, pat, eve, gID, otherGID := setupConvertRefundTestEnv(t)
	ctx := context.Background()

	parent := createTestExpense(t, ts, sessions, alex.ID, gID, map[string]any{
		"payee":           "Apple Store",
		"description":     "iPad case",
		"expense_date":    "2026-06-01",
		"amount_minor":    7900,
		"paid_by_user_id": alex.ID,
		"category":        "Shopping",
		"split_mode":      "exact",
		"exact_minor":     map[string]int64{alex.ID: 3950, sam.ID: 3950, pat.ID: 0},
	})
	samePayer := createTestExpense(t, ts, sessions, sam.ID, gID, map[string]any{
		"payee":           "Coffee Shop",
		"description":     "Latte",
		"expense_date":    "2026-06-02",
		"amount_minor":    1200,
		"paid_by_user_id": sam.ID,
		"split_mode":      "exact",
		"exact_minor":     map[string]int64{alex.ID: 600, sam.ID: 600, pat.ID: 0},
	})
	rev := createTestExpense(t, ts, sessions, sam.ID, gID, map[string]any{
		"payee":           "Apple Store",
		"description":     "iPad case refund",
		"expense_date":    "2026-06-03",
		"amount_minor":    7900,
		"paid_by_user_id": sam.ID,
		"split_mode":      "exact",
		"exact_minor":     map[string]int64{alex.ID: 3950, sam.ID: 3950, pat.ID: 0},
	})
	otherExp := createTestExpense(t, ts, sessions, eve.ID, otherGID, map[string]any{
		"payee":           "Apple Store",
		"description":     "Other group expense",
		"expense_date":    "2026-06-01",
		"amount_minor":    7900,
		"paid_by_user_id": eve.ID,
		"split_mode":      "personal",
	})
	deletedParent := createTestExpense(t, ts, sessions, alex.ID, gID, map[string]any{
		"payee":           "Deleted Co",
		"description":     "Gone",
		"expense_date":    "2026-06-01",
		"amount_minor":    7900,
		"paid_by_user_id": alex.ID,
		"split_mode":      "exact",
		"exact_minor":     map[string]int64{alex.ID: 3950, sam.ID: 3950, pat.ID: 0},
	})
	resp, _ := doRefundReq(t, ts, sessions, alex.ID, http.MethodDelete, fmt.Sprintf("/api/groups/%s/expenses/%s", gID, deletedParent.ID), nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("delete parent status=%d", resp.StatusCode)
	}

	// Candidates default opposite_payer=true excludes samePayer, self, and deletedParent; ranks Apple Store high.
	resp, raw := doRefundReq(t, ts, sessions, alex.ID, http.MethodGet,
		fmt.Sprintf("/api/groups/%s/expenses/%s/convert-to-refund/candidates", gID, rev.ID), nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("candidates status=%d body=%s", resp.StatusCode, raw)
	}
	var cands ConvertRefundCandidatesResponse
	if err := json.Unmarshal(raw, &cands); err != nil {
		t.Fatalf("decode candidates: %v", err)
	}
	if !cands.ReverseExpenseEligible || len(cands.Candidates) != 1 || cands.Candidates[0].ExpenseID != parent.ID {
		t.Fatalf("expected only Apple Store candidate with default opposite_payer=true, got %+v", cands)
	}
	if cands.Candidates[0].Confidence != "high" {
		t.Fatalf("expected high confidence, got %q", cands.Candidates[0].Confidence)
	}

	// opposite_payer=false includes samePayer.
	resp, raw = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet,
		fmt.Sprintf("/api/groups/%s/expenses/%s/convert-to-refund/candidates?opposite_payer=false", gID, rev.ID), nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("candidates opposite_payer=false status=%d body=%s", resp.StatusCode, raw)
	}
	if err := json.Unmarshal(raw, &cands); err != nil {
		t.Fatalf("decode candidates: %v", err)
	}
	foundSame := false
	for _, c := range cands.Candidates {
		if c.ExpenseID == samePayer.ID {
			foundSame = true
		}
	}
	if !foundSame {
		t.Fatalf("expected samePayer in candidates when opposite_payer=false, got %+v", cands.Candidates)
	}

	// q matches amount (79.00) and category (shopping) and date.
	for _, qStr := range []string{"79.00", "shopping", "2026-06-01", "apple"} {
		resp, raw = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet,
			fmt.Sprintf("/api/groups/%s/expenses/%s/convert-to-refund/candidates?opposite_payer=false&q=%s", gID, rev.ID, qStr), nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("candidates q=%s status=%d body=%s", qStr, resp.StatusCode, raw)
		}
		if err := json.Unmarshal(raw, &cands); err != nil {
			t.Fatalf("decode candidates q=%s: %v", qStr, err)
		}
		if len(cands.Candidates) != 1 || cands.Candidates[0].ExpenseID != parent.ID {
			t.Fatalf("expected Apple Store for q=%s, got %+v", qStr, cands.Candidates)
		}
	}

	// Non-member -> 403 on both endpoints.
	resp, _ = doRefundReq(t, ts, sessions, eve.ID, http.MethodGet,
		fmt.Sprintf("/api/groups/%s/expenses/%s/convert-to-refund/candidates", gID, rev.ID), nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("non-member GET candidates status=%d want=403", resp.StatusCode)
	}
	resp, _ = doRefundReq(t, ts, sessions, eve.ID, http.MethodPost,
		fmt.Sprintf("/api/groups/%s/expenses/%s/convert-to-refund", gID, rev.ID),
		map[string]any{"parent_expense_id": parent.ID})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("non-member POST convert status=%d want=403", resp.StatusCode)
	}

	// Self-parent -> 422; wrong-group -> 404; deleted parent -> 409.
	resp, _ = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost,
		fmt.Sprintf("/api/groups/%s/expenses/%s/convert-to-refund", gID, rev.ID),
		map[string]any{"parent_expense_id": rev.ID})
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("self-parent status=%d want=422", resp.StatusCode)
	}
	resp, _ = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost,
		fmt.Sprintf("/api/groups/%s/expenses/%s/convert-to-refund", gID, rev.ID),
		map[string]any{"parent_expense_id": otherExp.ID})
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("wrong-group parent status=%d want=404", resp.StatusCode)
	}
	resp, _ = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost,
		fmt.Sprintf("/api/groups/%s/expenses/%s/convert-to-refund", gID, rev.ID),
		map[string]any{"parent_expense_id": deletedParent.ID})
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("deleted parent status=%d want=409", resp.StatusCode)
	}

	// Multi-debtor reverse expense -> 422 + ineligible in candidates.
	multiRev := createTestExpense(t, ts, sessions, sam.ID, gID, map[string]any{
		"payee":           "Apple Store",
		"description":     "Multi-debtor refund",
		"expense_date":    "2026-06-03",
		"amount_minor":    6000,
		"paid_by_user_id": sam.ID,
		"split_mode":      "exact",
		"exact_minor":     map[string]int64{alex.ID: 2000, sam.ID: 2000, pat.ID: 2000},
	})
	resp, raw = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet,
		fmt.Sprintf("/api/groups/%s/expenses/%s/convert-to-refund/candidates", gID, multiRev.ID), nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("multi-debtor candidates status=%d body=%s", resp.StatusCode, raw)
	}
	if err := json.Unmarshal(raw, &cands); err != nil {
		t.Fatalf("decode multi-debtor candidates: %v", err)
	}
	if cands.ReverseExpenseEligible {
		t.Fatalf("expected multi-debtor reverse_expense_eligible=false, got %+v", cands)
	}
	joinedReasons := strings.Join(cands.ReverseIneligibleReasons, "; ")
	if !strings.Contains(joinedReasons, "Alex") || !strings.Contains(joinedReasons, "Pat") || strings.Contains(joinedReasons, "#133") || strings.Contains(joinedReasons, "u-alex") {
		t.Fatalf("expected multi_debtor reason with display names and no #133/raw IDs, got %q", joinedReasons)
	}
	resp, _ = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost,
		fmt.Sprintf("/api/groups/%s/expenses/%s/convert-to-refund", gID, multiRev.ID),
		map[string]any{"parent_expense_id": parent.ID})
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("multi-debtor convert status=%d want=422", resp.StatusCode)
	}

	// Zero-net reverse expense -> 422.
	zeroNetRev := createTestExpense(t, ts, sessions, sam.ID, gID, map[string]any{
		"payee":           "Personal",
		"description":     "Zero net",
		"expense_date":    "2026-06-03",
		"amount_minor":    1000,
		"paid_by_user_id": sam.ID,
		"split_mode":      "personal",
	})
	resp, _ = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost,
		fmt.Sprintf("/api/groups/%s/expenses/%s/convert-to-refund", gID, zeroNetRev.ID),
		map[string]any{"parent_expense_id": parent.ID})
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("zero-net convert status=%d want=422", resp.StatusCode)
	}

	// Reverse expense with active linked refund -> 409.
	revWithRef := createTestExpense(t, ts, sessions, sam.ID, gID, map[string]any{
		"payee":           "Target",
		"description":     "Already refunded",
		"expense_date":    "2026-06-03",
		"amount_minor":    2000,
		"paid_by_user_id": sam.ID,
		"split_mode":      "exact",
		"exact_minor":     map[string]int64{alex.ID: 1000, sam.ID: 1000, pat.ID: 0},
	})
	resp, raw = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost,
		fmt.Sprintf("/api/groups/%s/expenses/%s/refunds", gID, revWithRef.ID),
		map[string]any{"mode": "full", "refund_date": "2026-06-04"},
	)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create linked refund on revWithRef: %d %s", resp.StatusCode, raw)
	}
	resp, _ = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost,
		fmt.Sprintf("/api/groups/%s/expenses/%s/convert-to-refund", gID, revWithRef.ID),
		map[string]any{"parent_expense_id": parent.ID})
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("rev with linked refund convert status=%d want=409", resp.StatusCode)
	}

	// Reverse expense with an adjustment row -> 409.
	if _, err := sqlDB.ExecContext(ctx, `
		INSERT INTO settlements (id, group_id, from_user_id, to_user_id, amount_minor, method, note, settled_date, created_by, created_at)
		VALUES ('st-adj-1', ?, ?, ?, 100, 'venmo', 'test', '2026-06-03', ?, '2026-06-03T00:00:00Z')
	`, gID, sam.ID, alex.ID, alex.ID); err != nil {
		t.Fatalf("insert settlement for adj test: %v", err)
	}
	if _, err := sqlDB.ExecContext(ctx, `
		INSERT INTO user_checkpoints (id, group_id, user_id, settlement_id, seq, settled_date, created_at)
		VALUES ('cp-adj-1', ?, ?, 'st-adj-1', 1, '2026-06-03', '2026-06-03T00:00:00Z')
	`, gID, alex.ID); err != nil {
		t.Fatalf("insert checkpoint for adj test: %v", err)
	}
	if _, err := sqlDB.ExecContext(ctx, `
		INSERT INTO adjustments (
			id, group_id, expense_id, affected_user_id, kind,
			baseline_checkpoint_id, baseline_total_minor, baseline_user_net_minor, baseline_splits_json,
			updated_total_minor, updated_user_net_minor, updated_splits_json, delta_minor, summary,
			created_by, created_at, updated_at
		) VALUES ('adj-test-1', ?, ?, ?, 'edit', 'cp-adj-1', 1000, 500, '{}', 1200, 600, '{}', 100, 'test', ?, '2026-06-03T00:00:00Z', '2026-06-03T00:00:00Z')
	`, gID, rev.ID, alex.ID, alex.ID); err != nil {
		t.Fatalf("insert test adjustment: %v", err)
	}
	resp, _ = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost,
		fmt.Sprintf("/api/groups/%s/expenses/%s/convert-to-refund", gID, rev.ID),
		map[string]any{"parent_expense_id": parent.ID})
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("rev with adjustment convert status=%d want=409", resp.StatusCode)
	}

	// Corrupted snapshot on rev -> 409.
	corruptRev := createTestExpense(t, ts, sessions, sam.ID, gID, map[string]any{
		"payee":           "Apple Store",
		"description":     "Corrupt snap rev",
		"expense_date":    "2026-06-04",
		"amount_minor":    2000,
		"paid_by_user_id": sam.ID,
		"split_mode":      "exact",
		"exact_minor":     map[string]int64{alex.ID: 1000, sam.ID: 1000, pat.ID: 0},
	})
	var existingCP string
	if err := sqlDB.QueryRowContext(ctx, `SELECT id FROM user_checkpoints WHERE group_id = ? AND user_id = ? LIMIT 1`, gID, alex.ID).Scan(&existingCP); err != nil {
		t.Fatalf("expected existing checkpoint for corrupt snapshot test: %v", err)
	}
	if _, err := q.CreateExpenseUserSnapshot(ctx, sqlc.CreateExpenseUserSnapshotParams{
		ID: "snap-corrupt", ExpenseID: corruptRev.ID, UserCheckpointID: existingCP, UserID: alex.ID,
		Payee: corruptRev.Payee, Description: corruptRev.Description, ExpenseDate: corruptRev.ExpenseDate,
		TotalMinor: 2000, PaidByUserID: sam.ID, OwedMinor: 1000, UserNetMinor: -999, SplitsJson: "{}", CreatedAt: db.NowRFC3339(),
	}); err != nil {
		t.Fatalf("insert corrupt snapshot: %v", err)
	}
	resp, _ = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost,
		fmt.Sprintf("/api/groups/%s/expenses/%s/convert-to-refund", gID, corruptRev.ID),
		map[string]any{"parent_expense_id": parent.ID})
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("corrupt snapshot convert status=%d want=409", resp.StatusCode)
	}

	// Maintenance mode active -> 503.
	now := db.NowRFC3339()
	if _, err := q.UpsertMaintenanceMode(ctx, sqlc.UpsertMaintenanceModeParams{
		Enabled:                 1,
		Message:                 "Scheduled upgrade",
		StartedAt:               sql.NullString{String: now, Valid: true},
		ExpectedDurationMinutes: sql.NullInt64{Int64: 15, Valid: true},
		UpdatedByUserID:         sql.NullString{String: alex.ID, Valid: true},
		UpdatedAt:               now,
	}); err != nil {
		t.Fatalf("enable maintenance mode: %v", err)
	}
	// Maintenance mode active -> 503 for non-admin member (alex@example.com is default demo admin).
	resp, raw = doRefundReq(t, ts, sessions, sam.ID, http.MethodPost,
		fmt.Sprintf("/api/groups/%s/expenses/%s/convert-to-refund", gID, rev.ID),
		map[string]any{"parent_expense_id": parent.ID})
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("maintenance mode POST convert status=%d want=503 body=%s", resp.StatusCode, raw)
	}
}

func TestConvertToRefundMidTxRollback(t *testing.T) {
	ts, sqlDB, sessions, _, alex, sam, pat, _, gID, _ := setupConvertRefundTestEnv(t)
	ctx := context.Background()

	parent := createTestExpense(t, ts, sessions, alex.ID, gID, map[string]any{
		"payee":           "Target",
		"description":     "Lamp",
		"expense_date":    "2026-07-01",
		"amount_minor":    6000,
		"paid_by_user_id": alex.ID,
		"split_mode":      "exact",
		"exact_minor":     map[string]int64{alex.ID: 3000, sam.ID: 3000, pat.ID: 0},
	})
	rev := createTestExpense(t, ts, sessions, sam.ID, gID, map[string]any{
		"payee":           "Target",
		"description":     "Lamp refund",
		"expense_date":    "2026-07-02",
		"amount_minor":    6000,
		"paid_by_user_id": sam.ID,
		"split_mode":      "exact",
		"exact_minor":     map[string]int64{alex.ID: 3000, sam.ID: 3000, pat.ID: 0},
	})
	// Settle so snapshot swap runs before the failing UPDATE.
	resp, raw := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gID+"/settlements", map[string]any{
		"from_user_id": sam.ID, "to_user_id": alex.ID, "amount_minor": 0, "settled_date": "2026-07-03", "method": "venmo",
	})
	// Direct settlement with 0 isn't allowed; create a small imbalance or trigger directly.
	_ = resp
	_ = raw
	// Seed settlement, checkpoint, snapshot, and abort trigger in separate statements so SQL parameters bind cleanly.
	if _, err := sqlDB.ExecContext(ctx, `
		INSERT INTO settlements (id, group_id, from_user_id, to_user_id, amount_minor, method, note, settled_date, created_by, created_at)
		VALUES ('st-rb-1', ?, ?, ?, 100, 'venmo', 'rb', '2026-07-03', ?, '2026-07-03T00:00:00Z')
	`, gID, sam.ID, alex.ID, alex.ID); err != nil {
		t.Fatalf("insert rollback settlement: %v", err)
	}
	if _, err := sqlDB.ExecContext(ctx, `
		INSERT INTO user_checkpoints (id, group_id, user_id, settlement_id, seq, settled_date, created_at)
		VALUES ('cp-rb-1', ?, ?, 'st-rb-1', 1, '2026-07-03', '2026-07-03T00:00:00Z')
	`, gID, alex.ID); err != nil {
		t.Fatalf("insert rollback checkpoint: %v", err)
	}
	if _, err := sqlDB.ExecContext(ctx, `
		INSERT INTO expense_user_snapshots (
			id, expense_id, user_checkpoint_id, user_id, payee, description, icon, category,
			expense_date, total_minor, paid_by_user_id, owed_minor, user_net_minor, splits_json, created_at
		) VALUES (
			'es-rb-1', ?, 'cp-rb-1', ?, 'Target', 'Lamp refund', '', 'Other',
			'2026-07-02', 6000, ?, 3000, -3000, '{}', '2026-07-03T00:00:00Z'
		)
	`, rev.ID, alex.ID, sam.ID); err != nil {
		t.Fatalf("insert rollback snapshot: %v", err)
	}
	if _, err := sqlDB.ExecContext(ctx, `
		CREATE TRIGGER fail_rev_soft_delete BEFORE UPDATE ON expenses
		WHEN NEW.id = '`+rev.ID+`' AND NEW.deleted_at IS NOT NULL
		BEGIN
			SELECT RAISE(ABORT, 'simulated mid-tx failure');
		END
	`); err != nil {
		t.Fatalf("install rollback trigger: %v", err)
	}

	resp, _ = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost,
		fmt.Sprintf("/api/groups/%s/expenses/%s/convert-to-refund", gID, rev.ID),
		map[string]any{"parent_expense_id": parent.ID})
	if resp.StatusCode != http.StatusInternalServerError {
		t.Fatalf("expected 500 on simulated mid-tx failure, got %d", resp.StatusCode)
	}

	var refCnt, refSnapCnt, expSnapCnt, actCnt int
	var revDel sql.NullString
	_ = sqlDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM refunds WHERE group_id = ?`, gID).Scan(&refCnt)
	_ = sqlDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM refund_user_snapshots`).Scan(&refSnapCnt)
	_ = sqlDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM expense_user_snapshots WHERE expense_id = ?`, rev.ID).Scan(&expSnapCnt)
	_ = sqlDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM activity_logs WHERE group_id = ? AND action = 'refund_converted'`, gID).Scan(&actCnt)
	_ = sqlDB.QueryRowContext(ctx, `SELECT deleted_at FROM expenses WHERE id = ?`, rev.ID).Scan(&revDel)
	if refCnt != 0 || refSnapCnt != 0 || expSnapCnt != 1 || actCnt != 0 || revDel.Valid {
		t.Fatalf("expected clean rollback: refunds=%d refSnaps=%d expSnaps=%d actLogs=%d revDeleted=%v",
			refCnt, refSnapCnt, expSnapCnt, actCnt, revDel.Valid)
	}
}

func TestConvertToRefundDoubleSubmitConflict(t *testing.T) {
	ts, sqlDB, sessions, _, alex, sam, pat, _, gID, _ := setupConvertRefundTestEnv(t)
	ctx := context.Background()

	parent := createTestExpense(t, ts, sessions, alex.ID, gID, map[string]any{
		"payee": "REI", "description": "Stove", "expense_date": "2026-07-01",
		"amount_minor": 5000, "paid_by_user_id": alex.ID, "split_mode": "exact",
		"exact_minor": map[string]int64{alex.ID: 2500, sam.ID: 2500, pat.ID: 0},
	})
	rev := createTestExpense(t, ts, sessions, sam.ID, gID, map[string]any{
		"payee": "REI", "description": "Stove refund", "expense_date": "2026-07-02",
		"amount_minor": 5000, "paid_by_user_id": sam.ID, "split_mode": "exact",
		"exact_minor": map[string]int64{alex.ID: 2500, sam.ID: 2500, pat.ID: 0},
	})

	resp1, raw1 := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost,
		fmt.Sprintf("/api/groups/%s/expenses/%s/convert-to-refund", gID, rev.ID),
		map[string]any{"parent_expense_id": parent.ID})
	if resp1.StatusCode != http.StatusOK {
		t.Fatalf("first convert status=%d body=%s", resp1.StatusCode, raw1)
	}
	resp2, _ := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost,
		fmt.Sprintf("/api/groups/%s/expenses/%s/convert-to-refund", gID, rev.ID),
		map[string]any{"parent_expense_id": parent.ID})
	if resp2.StatusCode != http.StatusConflict {
		t.Fatalf("second convert status=%d want=409", resp2.StatusCode)
	}
	var refCnt, actCnt int
	_ = sqlDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM refunds WHERE group_id = ?`, gID).Scan(&refCnt)
	_ = sqlDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM activity_logs WHERE group_id = ? AND action = 'refund_converted'`, gID).Scan(&actCnt)
	if refCnt != 1 || actCnt != 1 {
		t.Fatalf("expected 1 refund and 1 refund_converted log, got refunds=%d logs=%d", refCnt, actCnt)
	}
}

func TestConvertToRefundSettledParentAndMinimalSnapshotSwap(t *testing.T) {
	ts, sqlDB, sessions, _, alex, sam, pat, _, gID, _ := setupConvertRefundTestEnv(t)
	ctx := context.Background()

	// Settled parent ($90 3-way).
	parent := createTestExpense(t, ts, sessions, alex.ID, gID, map[string]any{
		"payee": "Costco", "description": "Camp food", "expense_date": "2026-08-01",
		"amount_minor": 9000, "paid_by_user_id": alex.ID, "split_mode": "exact",
		"exact_minor": map[string]int64{alex.ID: 3000, sam.ID: 3000, pat.ID: 3000},
	})
	// Reverse A: qCredit == 0 (Sam paid $30 entirely for Alex -> Alex owes $30, Sam owes $0, Pat owes $0).
	revZeroQ := createTestExpense(t, ts, sessions, sam.ID, gID, map[string]any{
		"payee": "Costco", "description": "Return full credit", "expense_date": "2026-08-02",
		"amount_minor": 3000, "paid_by_user_id": sam.ID, "split_mode": "exact",
		"exact_minor": map[string]int64{alex.ID: 3000, sam.ID: 0, pat.ID: 0},
	})
	// Reverse B: minimal form while settled (Sam paid $40 split 20/20 -> net debt $20).
	revMin := createTestExpense(t, ts, sessions, sam.ID, gID, map[string]any{
		"payee": "Costco", "description": "Return minimal", "expense_date": "2026-08-03",
		"amount_minor": 4000, "paid_by_user_id": sam.ID, "split_mode": "exact",
		"exact_minor": map[string]int64{alex.ID: 2000, sam.ID: 2000, pat.ID: 0},
	})

	// Seed checkpoints for Alex, Sam, Pat (including a 0-net snapshot for Pat on revZeroQ that must be deleted without creating a refund snapshot).
	if _, err := sqlDB.ExecContext(ctx, `
		INSERT INTO settlements (id, group_id, from_user_id, to_user_id, amount_minor, method, note, settled_date, created_by, created_at)
		VALUES ('st-sp-1', ?, ?, ?, 100, 'venmo', 'sp', '2026-08-04', ?, '2026-08-04T00:00:00Z')
	`, gID, sam.ID, alex.ID, alex.ID); err != nil {
		t.Fatalf("seed settled parent settlement: %v", err)
	}
	if _, err := sqlDB.ExecContext(ctx, `
		INSERT INTO user_checkpoints (id, group_id, user_id, settlement_id, seq, settled_date, created_at) VALUES
			('cp-sp-alex', ?, ?, 'st-sp-1', 1, '2026-08-04', '2026-08-04T00:00:00Z'),
			('cp-sp-sam',  ?, ?, 'st-sp-1', 1, '2026-08-04', '2026-08-04T00:00:00Z'),
			('cp-sp-pat',  ?, ?, 'st-sp-1', 1, '2026-08-04', '2026-08-04T00:00:00Z')
	`, gID, alex.ID, gID, sam.ID, gID, pat.ID); err != nil {
		t.Fatalf("seed settled parent checkpoints: %v", err)
	}
	if _, err := sqlDB.ExecContext(ctx, `
		INSERT INTO expense_user_snapshots (
			id, expense_id, user_checkpoint_id, user_id, payee, description, icon, category,
			expense_date, total_minor, paid_by_user_id, owed_minor, user_net_minor, splits_json, created_at
		) VALUES
			('es-parent-alex', ?, 'cp-sp-alex', ?, 'Costco', 'Camp food', '', 'Other', '2026-08-01', 9000, ?, 3000, 6000, '{}', '2026-08-04T00:00:00Z'),
			('es-zq-alex',     ?, 'cp-sp-alex', ?, 'Costco', 'Return full credit', '', 'Other', '2026-08-02', 3000, ?, 3000, -3000, '{}', '2026-08-04T00:00:00Z'),
			('es-zq-sam',      ?, 'cp-sp-sam',  ?, 'Costco', 'Return full credit', '', 'Other', '2026-08-02', 3000, ?, 0, 3000, '{}', '2026-08-04T00:00:00Z'),
			('es-zq-pat',      ?, 'cp-sp-pat',  ?, 'Costco', 'Return full credit', '', 'Other', '2026-08-02', 3000, ?, 0, 0, '{}', '2026-08-04T00:00:00Z'),
			('es-min-alex',    ?, 'cp-sp-alex', ?, 'Costco', 'Return minimal', '', 'Other', '2026-08-03', 4000, ?, 2000, -2000, '{}', '2026-08-04T00:00:00Z'),
			('es-min-sam',     ?, 'cp-sp-sam',  ?, 'Costco', 'Return minimal', '', 'Other', '2026-08-03', 4000, ?, 2000, 2000, '{}', '2026-08-04T00:00:00Z')
	`, parent.ID, alex.ID, alex.ID,
		revZeroQ.ID, alex.ID, sam.ID,
		revZeroQ.ID, sam.ID, sam.ID,
		revZeroQ.ID, pat.ID, sam.ID,
		revMin.ID, alex.ID, sam.ID,
		revMin.ID, sam.ID, sam.ID); err != nil {
		t.Fatalf("seed settled parent snapshots: %v", err)
	}

	beforeBal := getTestLedgerBalances(t, ts, sessions, alex.ID, gID)

	// Convert qCredit == 0 reverse expense: Alex snapshot kept (ReceivedBy), Sam snapshot kept (Credited), Pat 0-credit snapshot deleted cleanly!
	resp, raw := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost,
		fmt.Sprintf("/api/groups/%s/expenses/%s/convert-to-refund", gID, revZeroQ.ID),
		map[string]any{"parent_expense_id": parent.ID})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("convert revZeroQ status=%d body=%s", resp.StatusCode, raw)
	}
	var convA ConvertExpenseToRefundResponse
	_ = json.Unmarshal(raw, &convA)
	var patRefSnaps, zqRefSnaps, parentSnapCnt int
	_ = sqlDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM refund_user_snapshots WHERE refund_id = ? AND user_id = ?`, convA.RefundID, pat.ID).Scan(&patRefSnaps)
	_ = sqlDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM refund_user_snapshots WHERE refund_id = ?`, convA.RefundID).Scan(&zqRefSnaps)
	_ = sqlDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM expense_user_snapshots WHERE expense_id = ?`, parent.ID).Scan(&parentSnapCnt)
	if patRefSnaps != 0 || zqRefSnaps != 2 || parentSnapCnt != 1 {
		t.Fatalf("expected Pat 0-credit deleted, 2 refund snaps kept, and parent snap unchanged; got pat=%d total=%d parent=%d",
			patRefSnaps, zqRefSnaps, parentSnapCnt)
	}

	// Convert settled reverse expense with explicit use_minimal_form: true.
	resp, raw = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost,
		fmt.Sprintf("/api/groups/%s/expenses/%s/convert-to-refund", gID, revMin.ID),
		map[string]any{"parent_expense_id": parent.ID, "use_minimal_form": true})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("convert settled minimal status=%d body=%s", resp.StatusCode, raw)
	}
	var convB ConvertExpenseToRefundResponse
	_ = json.Unmarshal(raw, &convB)
	if !convB.UsedMinimalForm || !convB.IsSettled || convB.AmountMinor != 2000 {
		t.Fatalf("expected settled minimal conversion ($20), got %+v", convB)
	}

	afterBal := getTestLedgerBalances(t, ts, sessions, alex.ID, gID)
	for _, uid := range []string{alex.ID, sam.ID, pat.ID} {
		if beforeBal[uid] != afterBal[uid] {
			t.Fatalf("balance changed for %s: before=%d after=%d", uid, beforeBal[uid], afterBal[uid])
		}
	}
}

func TestConvertToRefundSecurityAndEdgeCases(t *testing.T) {
	ts, sqlDB, sessions, _, alex, sam, pat, _, gA, _ := setupConvertRefundTestEnv(t)
	ctx := context.Background()

	// Create Group B where Alex IS a member (tests true cross-group attack even for a dual-member caller).
	resp, raw := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups", map[string]any{
		"name": "Group Dual", "member_ids": []string{sam.ID}, "simplify_debts": false,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create dual group B: %d %s", resp.StatusCode, raw)
	}
	var gB GroupDetailDTO
	_ = json.Unmarshal(raw, &gB)

	parentA := createTestExpense(t, ts, sessions, alex.ID, gA, map[string]any{
		"payee": "Store A", "description": "Purchase A", "expense_date": "2026-09-01",
		"amount_minor": 10000, "paid_by_user_id": alex.ID, "split_mode": "exact",
		"exact_minor": map[string]int64{alex.ID: 5000, sam.ID: 5000, pat.ID: 0},
	})
	parentA2 := createTestExpense(t, ts, sessions, alex.ID, gA, map[string]any{
		"payee": "Store A", "description": "Purchase A2", "expense_date": "2026-09-01",
		"amount_minor": 10000, "paid_by_user_id": alex.ID, "split_mode": "exact",
		"exact_minor": map[string]int64{alex.ID: 5000, sam.ID: 5000, pat.ID: 0},
	})
	expB := createTestExpense(t, ts, sessions, alex.ID, gB.ID, map[string]any{
		"payee": "Store B", "description": "Purchase B", "expense_date": "2026-09-01",
		"amount_minor": 10000, "paid_by_user_id": alex.ID, "split_mode": "exact",
		"exact_minor": map[string]int64{alex.ID: 5000, sam.ID: 5000},
	})
	revA := createTestExpense(t, ts, sessions, sam.ID, gA, map[string]any{
		"payee": "Store A", "description": "Partial refund", "expense_date": "2026-09-02",
		"amount_minor": 4000, "paid_by_user_id": sam.ID, "split_mode": "exact",
		"exact_minor": map[string]int64{alex.ID: 2000, sam.ID: 2000, pat.ID: 0},
	})

	// 401 unauthenticated.
	resp, _ = doRefundReq(t, ts, sessions, "", http.MethodGet,
		fmt.Sprintf("/api/groups/%s/expenses/%s/convert-to-refund/candidates", gA, revA.ID), nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauth GET candidates status=%d want=401", resp.StatusCode)
	}
	resp, _ = doRefundReq(t, ts, sessions, "", http.MethodPost,
		fmt.Sprintf("/api/groups/%s/expenses/%s/convert-to-refund", gA, revA.ID),
		map[string]any{"parent_expense_id": parentA.ID})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauth POST convert status=%d want=401", resp.StatusCode)
	}

	// Cross-group attack: dual-member passing B's expense as parent or path ID in group A -> 404.
	resp, _ = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost,
		fmt.Sprintf("/api/groups/%s/expenses/%s/convert-to-refund", gA, revA.ID),
		map[string]any{"parent_expense_id": expB.ID})
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("cross-group parent status=%d want=404", resp.StatusCode)
	}
	resp, _ = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost,
		fmt.Sprintf("/api/groups/%s/expenses/%s/convert-to-refund", gA, expB.ID),
		map[string]any{"parent_expense_id": parentA.ID})
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("cross-group path rev status=%d want=404", resp.StatusCode)
	}

	// Reserved metadata keys rejected on POST /expenses.
	for _, key := range []string{convertedToRefundMetadataKey, convertedToParentExpenseMetadataKey} {
		resp, raw = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/expenses", map[string]any{
			"payee": "Spoof", "description": "Meta spoof", "expense_date": "2026-09-02",
			"amount_minor": 1000, "paid_by_user_id": alex.ID, "split_mode": "personal",
			"metadata": map[string]string{key: "fake-id"},
		})
		if resp.StatusCode != http.StatusUnprocessableEntity {
			t.Fatalf("spoofed metadata key %s status=%d want=422 body=%s", key, resp.StatusCode, raw)
		}
	}

	// candidates limit cap respected (2 eligible parents exist, limit=1 returns 1).
	resp, raw = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet,
		fmt.Sprintf("/api/groups/%s/expenses/%s/convert-to-refund/candidates?limit=1", gA, revA.ID), nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("candidates limit=1 status=%d body=%s", resp.StatusCode, raw)
	}
	var cands ConvertRefundCandidatesResponse
	_ = json.Unmarshal(raw, &cands)
	if len(cands.Candidates) != 1 {
		t.Fatalf("expected limit=1 candidate, got %d", len(cands.Candidates))
	}

	// True currency_mismatch -> 422.
	jpyRev := createTestExpense(t, ts, sessions, sam.ID, gA, map[string]any{
		"payee": "Tokyo", "description": "JPY refund", "expense_date": "2026-09-02",
		"amount_minor": 4000, "paid_by_user_id": sam.ID, "split_mode": "exact",
		"exact_minor": map[string]int64{alex.ID: 2000, sam.ID: 2000, pat.ID: 0},
	})
	if _, err := sqlDB.ExecContext(ctx, `UPDATE expenses SET currency = 'JPY' WHERE id = ?`, jpyRev.ID); err != nil {
		t.Fatalf("set JPY currency: %v", err)
	}
	resp, raw = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost,
		fmt.Sprintf("/api/groups/%s/expenses/%s/convert-to-refund", gA, jpyRev.ID),
		map[string]any{"parent_expense_id": parentA.ID})
	if resp.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(string(raw), "currency_mismatch") {
		t.Fatalf("currency_mismatch status=%d body=%s", resp.StatusCode, raw)
	}

	// Status-code precedence: soft-deleted parent with remaining == 0 still returns 409 Conflict (not 422 exceeds_remaining).
	emptyDeletedParent := createTestExpense(t, ts, sessions, alex.ID, gA, map[string]any{
		"payee": "Gone", "description": "Small deleted", "expense_date": "2026-09-01",
		"amount_minor": 1000, "paid_by_user_id": alex.ID, "split_mode": "exact",
		"exact_minor": map[string]int64{alex.ID: 500, sam.ID: 500, pat.ID: 0},
	})
	_, _ = doRefundReq(t, ts, sessions, alex.ID, http.MethodDelete, fmt.Sprintf("/api/groups/%s/expenses/%s", gA, emptyDeletedParent.ID), nil)
	resp, _ = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost,
		fmt.Sprintf("/api/groups/%s/expenses/%s/convert-to-refund", gA, revA.ID),
		map[string]any{"parent_expense_id": emptyDeletedParent.ID})
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("deleted small parent status=%d want=409", resp.StatusCode)
	}

	// exceeds_remaining -> 422 (net debt $50 > parent $20).
	tinyParent := createTestExpense(t, ts, sessions, alex.ID, gA, map[string]any{
		"payee": "Tiny", "description": "Small buy", "expense_date": "2026-09-01",
		"amount_minor": 2000, "paid_by_user_id": alex.ID, "split_mode": "exact",
		"exact_minor": map[string]int64{alex.ID: 1000, sam.ID: 1000, pat.ID: 0},
	})
	bigRev := createTestExpense(t, ts, sessions, sam.ID, gA, map[string]any{
		"payee": "Tiny", "description": "Too big", "expense_date": "2026-09-02",
		"amount_minor": 5000, "paid_by_user_id": sam.ID, "split_mode": "exact",
		"exact_minor": map[string]int64{alex.ID: 5000, sam.ID: 0, pat.ID: 0},
	})
	resp, raw = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost,
		fmt.Sprintf("/api/groups/%s/expenses/%s/convert-to-refund", gA, bigRev.ID),
		map[string]any{"parent_expense_id": tinyParent.ID})
	if resp.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(string(raw), "exceeds_remaining") {
		t.Fatalf("exceeds_remaining status=%d body=%s", resp.StatusCode, raw)
	}

	// Proportional mode conversion ($40 50/50 against $100 50/50).
	resp, raw = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost,
		fmt.Sprintf("/api/groups/%s/expenses/%s/convert-to-refund", gA, revA.ID),
		map[string]any{"parent_expense_id": parentA2.ID})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("proportional convert status=%d body=%s", resp.StatusCode, raw)
	}
	var propConv ConvertExpenseToRefundResponse
	_ = json.Unmarshal(raw, &propConv)
	if propConv.Mode != "proportional" || propConv.AmountMinor != 4000 {
		t.Fatalf("expected proportional $40 refund, got %+v", propConv)
	}
}

func TestMCPRestoreConvertedExpenseConflict(t *testing.T) {
	h := newMCPTestHarness(t, []string{"alex@example.com", "sam@example.com"}, nil, 40)
	ts := httptest.NewServer(h.router)
	t.Cleanup(ts.Close)
	ctx := context.Background()

	resp, raw := doRefundReq(t, ts, h.sessions, h.alex.ID, http.MethodPost, "/api/groups", map[string]any{
		"name": "MCP Household", "member_ids": []string{h.sam.ID}, "simplify_debts": false,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create MCP group status=%d body=%s", resp.StatusCode, raw)
	}
	var grp GroupDetailDTO
	_ = json.Unmarshal(raw, &grp)

	today := db.NowRFC3339()[:10]
	parent := createTestExpense(t, ts, h.sessions, h.alex.ID, grp.ID, map[string]any{
		"payee": "REI", "description": "Jacket", "expense_date": today,
		"amount_minor": 8000, "paid_by_user_id": h.alex.ID, "split_mode": "equal",
		"participants": []string{h.alex.ID, h.sam.ID},
	})
	rev := createTestExpense(t, ts, h.sessions, h.sam.ID, grp.ID, map[string]any{
		"payee": "REI", "description": "Jacket refund", "expense_date": today,
		"amount_minor": 8000, "paid_by_user_id": h.sam.ID, "split_mode": "equal",
		"participants": []string{h.alex.ID, h.sam.ID},
	})
	// Stamp converted metadata and soft-delete via REST convert endpoint.
	resp, raw = doRefundReq(t, ts, h.sessions, h.alex.ID, http.MethodPost,
		fmt.Sprintf("/api/groups/%s/expenses/%s/convert-to-refund", grp.ID, rev.ID),
		map[string]any{"parent_expense_id": parent.ID})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("convert via REST status=%d body=%s", resp.StatusCode, raw)
	}

	_, body := h.callTool(t, h.alexToken, "restore_expenses", map[string]any{
		"group_id":    grp.ID,
		"expense_ids": []string{rev.ID},
	})
	results := body["results"].([]any)
	entry := results[0].(map[string]any)
	if entry["status"] != "failed" || entry["error"] != "conflict" {
		t.Fatalf("expected MCP restore_expenses status=failed error=conflict on converted expense, got %+v", entry)
	}
	msg, _ := entry["message"].(string)
	if !strings.Contains(msg, "converted into a linked refund") {
		t.Fatalf("expected clear restore-guard message, got %q", msg)
	}
	// Verify expense remains soft-deleted in DB.
	row, err := h.queries.GetExpenseInGroup(ctx, sqlc.GetExpenseInGroupParams{ID: rev.ID, GroupID: grp.ID})
	if err != nil || !row.DeletedAt.Valid {
		t.Fatalf("expected converted expense still soft-deleted, got row=%+v err=%v", row, err)
	}
}
