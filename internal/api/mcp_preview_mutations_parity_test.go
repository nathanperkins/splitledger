package api

import (
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/fx"
)

func TestMCPPreviewMutationsParityCombinedAndEdgeCases(t *testing.T) {
	var fxCalls atomic.Int32
	fxServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fxCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"base":"JPY","quote":"USD","date":"2026-12-20","rate":0.0065}`)
	}))
	t.Cleanup(fxServer.Close)

	h := newMCPTestHarnessWithConfigure(t, []string{"alex@example.com", "sam@example.com"}, nil, 40, func(_ *sql.DB, q *sqlc.Queries, deps *Deps) {
		deps.FXService = fx.NewService(q, fx.WithBaseURL(fxServer.URL), fx.WithHTTPClient(fxServer.Client()))
	})
	groupID := mustCreateGroup(t, h, h.alex.ID, "House", "USD", []string{h.sam.ID})
	today := time.Now().UTC().Format("2006-01-02")

	// Seed settled-in-window expense for parity update + adjustment check.
	settledID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee": "Dinner", "amount_minor": 6000, "expense_date": today,
		"paid_by_user_id": h.alex.ID, "split_mode": "equal",
		"tags": []string{"food", "friday"}, "metadata": map[string]string{"note": "a", "drop": "b"},
	})
	_ = mustSettle(t, h, h.sam.ID, groupID, h.sam.ID, h.alex.ID, 3000, today)

	// Seed FX expense to test FX update and clear diffs.
	fxExpID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee": "Tokyo Taxi", "amount_minor": 1000, "currency": "JPY",
		"fx_rate": "0.007", "fx_rate_date": "2026-12-20", "expense_date": "2026-12-20",
		"paid_by_user_id": h.alex.ID, "split_mode": "equal",
	})

	// Seed itemized expense with active items-mode refund (quantity 2 shirt, 1 refunded).
	itemExpID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee": "Apparel", "amount_minor": 8000, "expense_date": today,
		"paid_by_user_id": h.alex.ID, "split_mode": "itemized",
		"items": []map[string]any{
			{"name": "Shirt", "amount_minor": 6000, "quantity": 2, "assigned_user_ids": []string{h.alex.ID, h.sam.ID}},
			{"name": "Socks", "amount_minor": 2000, "quantity": 1, "assigned_user_ids": []string{h.sam.ID}},
		},
	})
	items := mustListExpenseItems(t, h, h.alex.ID, groupID, itemExpID)
	shirtID, socksID := items[0].ID, items[1].ID
	if items[0].Name != "Shirt" {
		shirtID, socksID = items[1].ID, items[0].ID
	}
	rRec := mcpReqAs(t, h, h.alex.ID, http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses/%s/refunds", groupID, itemExpID), map[string]any{
		"mode": "items", "refund_date": today,
		"items": []map[string]any{{"expense_item_id": shirtID, "quantity": 1}},
	})
	if rRec.Code != http.StatusCreated && rRec.Code != http.StatusOK {
		t.Fatalf("seed item refund: HTTP %d body=%s", rRec.Code, rRec.Body.String())
	}

	// Seed deleted expense for deleted-parent refund preview rejection.
	deletedID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee": "Voided", "amount_minor": 1500, "expense_date": today,
		"paid_by_user_id": h.alex.ID, "split_mode": "equal",
	})
	delRec := mcpReqAs(t, h, h.alex.ID, http.MethodDelete, fmt.Sprintf("/api/groups/%s/expenses/%s", groupID, deletedID), nil)
	if delRec.Code != http.StatusOK && delRec.Code != http.StatusNoContent {
		t.Fatalf("delete expense: HTTP %d body=%s", delRec.Code, delRec.Body.String())
	}

	// 1. Combined batch: verifies memoized FX (2 JPY adds on same date -> 1 HTTP call!),
	//    update edge cases, and refund edge cases with zero DB writes.
	before := snapshotMutationTables(t, h.srvDB)
	addPayload := map[string]any{
		"payee": "Cafe", "amount": "25.00", "paid_by": "me", "split_mode": "equal", "date": today, "category": "Dining",
	}
	updPayload := map[string]any{
		"expense_id":      settledID,
		"amount":          "80.00",
		"tags_remove":     []string{"friday"},
		"metadata_remove": []string{"drop"},
	}
	refPayload := map[string]any{
		"expense_id": itemExpID, "mode": "items", "items": []map[string]any{{"expense_item_id": socksID, "quantity": 1}},
	}

	res, body := h.callTool(t, h.alexToken, "preview_mutations", map[string]any{
		"group_id": groupID,
		"add_expenses": []map[string]any{
			addPayload,
			// Two uncached JPY entries on the same date must share 1 Frankfurter HTTP call!
			{"payee": "Ramen", "amount": "1500", "currency": "JPY", "paid_by": "me", "split_mode": "equal", "date": "2026-12-20"},
			{"payee": "Gyoza", "amount": "800", "currency": "JPY", "paid_by": "me", "split_mode": "equal", "date": "2026-12-20"},
		},
		"update_expenses": []map[string]any{
			updPayload,
			// FX update (new manual rate)
			{"expense_id": fxExpID, "fx_rate": "0.008"},
			// Valid itemized edit preserving item.id
			{
				"expense_id": itemExpID,
				"items": []map[string]any{
					{"id": shirtID, "name": "Shirt", "amount": "60.00", "quantity": 2, "assigned_to": []string{"alex", "sam"}},
					{"id": socksID, "name": "Socks", "amount": "25.00", "quantity": 1, "assigned_to": []string{"sam"}},
				},
			},
		},
		"add_refunds": []map[string]any{
			refPayload,
			// Deleted parent expense -> invalid
			{"expense_id": deletedID, "mode": "full"},
			// Over-quantity items refund (only 1 shirt left, asking for 2) -> invalid
			{"expense_id": itemExpID, "mode": "items", "items": []map[string]any{{"expense_item_id": shirtID, "quantity": 2}}},
		},
	})
	if res.IsError {
		t.Fatalf("combined preview expected isError=false, got %+v", body)
	}
	if fxCalls.Load() != 1 {
		t.Fatalf("expected per-batch FX memo to issue exactly 1 HTTP call for 2 JPY items, got %d", fxCalls.Load())
	}
	if after := snapshotMutationTables(t, h.srvDB); before != after {
		t.Fatalf("combined preview mutated DB: before=%+v after=%+v", before, after)
	}
	sum := body["summary"].(map[string]any)
	if int(sum["total"].(float64)) != 9 || int(sum["valid"].(float64)) != 7 || int(sum["invalid"].(float64)) != 2 {
		t.Fatalf("unexpected combined summary: %+v", sum)
	}

	updates := body["update_expenses"].([]any)
	fxDiff := updates[1].(map[string]any)["diff"].(map[string]any)
	if _, ok := fxDiff["fx_rate"]; !ok {
		t.Fatalf("expected fx_rate in FX update diff, got %+v", fxDiff)
	}
	if updates[2].(map[string]any)["status"] != "valid" {
		t.Fatalf("expected valid item.id-preserving edit, got %+v", updates[2])
	}
	refunds := body["add_refunds"].([]any)
	if refunds[1].(map[string]any)["status"] != "invalid" {
		t.Fatalf("expected invalid deleted parent refund, got %+v", refunds[1])
	}
	if refunds[2].(map[string]any)["status"] != "invalid" {
		t.Fatalf("expected invalid over-quantity items refund, got %+v", refunds[2])
	}

	// FX clear diff + switching away from itemized with active item refund rejected.
	clearRes, clearBody := h.callTool(t, h.alexToken, "preview_mutations", map[string]any{
		"group_id": groupID,
		"update_expenses": []map[string]any{
			{"expense_id": fxExpID, "amount": "12.00"},
			{"expense_id": itemExpID, "split_mode": "equal"},
		},
	})
	if clearRes.IsError {
		t.Fatalf("FX clear preview failed: %+v", clearBody)
	}
	clearUpdates := clearBody["update_expenses"].([]any)
	clearDiff := clearUpdates[0].(map[string]any)["diff"].(map[string]any)
	if clearDiff["original_currency"].(map[string]any)["after"] != nil {
		t.Fatalf("expected FX clear diff original_currency.after=nil, got %+v", clearDiff)
	}
	if clearUpdates[1].(map[string]any)["status"] != "invalid" || !strings.Contains(fmt.Sprint(clearUpdates[1].(map[string]any)["message"]), "itemized") {
		t.Fatalf("expected invalid switching off itemized, got %+v", clearUpdates[1])
	}

	// 2. Preview-vs-live-write parity for add_expenses, update_expenses, and add_refunds.
	pAdd := body["add_expenses"].([]any)[0].(map[string]any)["computed"].(map[string]any)
	addRes, addBody := h.callTool(t, h.alexToken, "add_expenses", map[string]any{
		"group_id": groupID, "expenses": []map[string]any{addPayload},
	})
	if addRes.IsError {
		t.Fatalf("live add_expenses failed: %+v", addBody)
	}
	liveAdd := addBody["results"].([]any)[0].(map[string]any)["expense"].(map[string]any)
	if int64(pAdd["amount_minor"].(float64)) != int64(liveAdd["amount_minor"].(float64)) || pAdd["category"] != liveAdd["category"] {
		t.Fatalf("add parity mismatch: preview=%+v live=%+v", pAdd, liveAdd)
	}

	pUpd := updates[0].(map[string]any)
	pUpdComp := pUpd["computed"].(map[string]any)
	updRes, updBody := h.callTool(t, h.alexToken, "update_expenses", map[string]any{
		"group_id": groupID, "updates": []map[string]any{updPayload},
	})
	if updRes.IsError {
		t.Fatalf("live update_expenses failed: %+v", updBody)
	}
	liveUpd := updBody["results"].([]any)[0].(map[string]any)["expense"].(map[string]any)
	if int64(pUpdComp["amount_minor"].(float64)) != int64(liveUpd["amount_minor"].(float64)) {
		t.Fatalf("update amount parity mismatch: preview=%v live=%v", pUpdComp["amount_minor"], liveUpd["amount_minor"])
	}
	if pUpd["will_create_adjustment"] != true || liveUpd["open_adjustment"] == nil {
		t.Fatalf("update adjustment parity mismatch: preview=%v live open_adjustment=%v", pUpd["will_create_adjustment"], liveUpd["open_adjustment"])
	}
	if len(liveUpd["tags"].([]any)) != 1 || len(liveUpd["metadata"].(map[string]any)) != 1 {
		t.Fatalf("expected tags_remove/metadata_remove parity, live tags=%v metadata=%v", liveUpd["tags"], liveUpd["metadata"])
	}

	pRef := refunds[0].(map[string]any)["computed"].(map[string]any)
	refRes, refBody := h.callTool(t, h.alexToken, "add_refunds", map[string]any{
		"group_id": groupID, "refunds": []map[string]any{refPayload},
	})
	if refRes.IsError {
		t.Fatalf("live add_refunds failed: %+v", refBody)
	}
	liveRef := refBody["results"].([]any)[0].(map[string]any)["refund"].(map[string]any)
	if int64(pRef["amount_minor"].(float64)) != int64(liveRef["amount_minor"].(float64)) {
		t.Fatalf("refund amount parity mismatch: preview=%v live=%v", pRef["amount_minor"], liveRef["amount_minor"])
	}
}
