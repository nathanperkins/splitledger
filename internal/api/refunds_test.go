package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/nathanperkins/splitledger/internal/auth"
	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
)

func setupRefundAPITest(t *testing.T) (*httptest.Server, *auth.SessionManager, *sqlc.Queries, sqlc.User, sqlc.User, sqlc.User, string, string) {
	t.Helper()
	ctx := context.Background()
	ts, _, q, sessions := newInternalTestServer(t)

	alex := seedInternalTestUser(t, ctx, q, "u-alex", "alex@example.com", "Alex", "alex-v")
	sam := seedInternalTestUser(t, ctx, q, "u-sam", "sam@example.com", "Sam", "sam-v")
	eve := seedInternalTestUser(t, ctx, q, "u-eve", "eve@example.com", "Eve", "eve-v")

	doJSON := func(userID, method, path string, body any, want int, out any) {
		t.Helper()
		resp, raw := doInternalServerJSON(t, ts.URL, sessions, userID, method, path, body)
		if resp.StatusCode != want {
			t.Fatalf("%s %s status=%d want=%d body=%s", method, path, resp.StatusCode, want, string(raw))
		}
		if out != nil {
			if err := json.Unmarshal(raw, out); err != nil {
				t.Fatalf("decode %s %s: %v", method, path, err)
			}
		}
	}

	var gA, gB GroupDetailDTO
	doJSON(alex.ID, http.MethodPost, "/api/groups", map[string]any{
		"name":           "Household A",
		"member_ids":     []string{sam.ID},
		"simplify_debts": false,
	}, http.StatusCreated, &gA)
	doJSON(eve.ID, http.MethodPost, "/api/groups", map[string]any{
		"name":           "Group B",
		"member_ids":     []string{},
		"simplify_debts": true,
	}, http.StatusCreated, &gB)

	return ts, sessions, q, alex, sam, eve, gA.ID, gB.ID
}

func doRefundReq(t *testing.T, ts *httptest.Server, sessions *auth.SessionManager, userID, method, path string, body any) (*http.Response, []byte) {
	t.Helper()
	return doInternalServerJSON(t, ts.URL, sessions, userID, method, path, body)
}

func TestRefundAPI_AuthIDORAndSettledImmutability(t *testing.T) {
	ts, sessions, _, alex, sam, eve, gA, gB := setupRefundAPITest(t)

	// Create an expense in group A.
	resp, body := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/expenses", map[string]any{
		"description":     "Groceries",
		"expense_date":    "2026-12-05",
		"amount_minor":    10000,
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"tags":            []string{"groceries", "costco"},
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create expense status=%d body=%s", resp.StatusCode, string(body))
	}
	var exp ExpenseDetailDTO
	_ = json.Unmarshal(body, &exp)

	// 401 unauthenticated.
	resp, _ = doRefundReq(t, ts, sessions, "", http.MethodGet, "/api/groups/"+gA+"/spending?month=2026-12", nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauth spending status=%d want 401", resp.StatusCode)
	}
	resp, _ = doRefundReq(t, ts, sessions, "", http.MethodPost, "/api/groups/"+gA+"/expenses/"+exp.ID+"/refunds", map[string]any{
		"refund_date": "2026-12-06", "mode": "full",
	})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauth create refund status=%d want 401", resp.StatusCode)
	}

	// 403 non-member Eve.
	resp, _ = doRefundReq(t, ts, sessions, eve.ID, http.MethodPost, "/api/groups/"+gA+"/expenses/"+exp.ID+"/refunds", map[string]any{
		"refund_date": "2026-12-06", "mode": "full",
	})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("non-member create refund status=%d want 403", resp.StatusCode)
	}
	resp, _ = doRefundReq(t, ts, sessions, eve.ID, http.MethodGet, "/api/groups/"+gA+"/spending?month=2026-12", nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("non-member spending status=%d want 403", resp.StatusCode)
	}

	// Cross-group IDOR: Eve tries referencing group A's expense ID under her own group B -> 404.
	resp, _ = doRefundReq(t, ts, sessions, eve.ID, http.MethodPost, "/api/groups/"+gB+"/expenses/"+exp.ID+"/refunds", map[string]any{
		"refund_date": "2026-12-06", "mode": "full",
	})
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("cross-group create refund status=%d want 404", resp.StatusCode)
	}

	// Create confirmed refund in group A received by Sam (non-payer) -> Alex +$10, Sam -$10, total Sam owes Alex $60.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/expenses/"+exp.ID+"/refunds", map[string]any{
		"refund_date":         "2026-12-06",
		"mode":                "proportional",
		"status":              "confirmed",
		"received_by_user_id": sam.ID,
		"amount_minor":        2000,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create refund status=%d body=%s", resp.StatusCode, string(body))
	}
	var ref RefundDTO
	_ = json.Unmarshal(body, &ref)

	// Cross-group IDOR on PATCH/DELETE/restore refund.
	for _, tc := range []struct{ method, path string }{
		{http.MethodPatch, "/api/groups/" + gB + "/refunds/" + ref.ID},
		{http.MethodDelete, "/api/groups/" + gB + "/refunds/" + ref.ID},
		{http.MethodPost, "/api/groups/" + gB + "/refunds/" + ref.ID + "/restore"},
	} {
		var payload any
		if tc.method == http.MethodPatch {
			payload = map[string]any{"status": "pending"}
		}
		resp, _ = doRefundReq(t, ts, sessions, eve.ID, tc.method, tc.path, payload)
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("cross-group %s %s status=%d want 404", tc.method, tc.path, resp.StatusCode)
		}
	}

	// Venmo link with simplify_debts=false must reflect non-payer refund ($50 + $10 = $60.00).
	resp, body = doRefundReq(t, ts, sessions, sam.ID, http.MethodGet, "/api/groups/"+gA+"/venmo-link?to_user_id="+alex.ID, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("venmo link status=%d body=%s", resp.StatusCode, string(body))
	}
	var venmo struct {
		AmountMinor int64 `json:"amount_minor"`
	}
	_ = json.Unmarshal(body, &venmo)
	if venmo.AmountMinor != 6000 {
		t.Fatalf("venmo amount_minor = %d, want 6000", venmo.AmountMinor)
	}

	// Settle $60.00 -> snapshots the confirmed refund!
	resp, body = doRefundReq(t, ts, sessions, sam.ID, http.MethodPost, "/api/groups/"+gA+"/settlements", map[string]any{
		"from_user_id": sam.ID,
		"to_user_id":   alex.ID,
		"amount_minor": 6000,
		"method":       "venmo",
		"settled_date": "2026-12-10",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("settlement status=%d body=%s", resp.StatusCode, string(body))
	}

	// Settled refund appears in settled_refunds and increments settled_count.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gA+"/ledger?include_settled=true", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("ledger status=%d body=%s", resp.StatusCode, string(body))
	}
	var ledgerResp LedgerResponse
	_ = json.Unmarshal(body, &ledgerResp)
	if len(ledgerResp.SettledRefunds) != 1 || ledgerResp.SettledCount != 2 {
		t.Fatalf("expected 1 settled refund and settled_count=2, got refunds=%d count=%d", len(ledgerResp.SettledRefunds), ledgerResp.SettledCount)
	}

	// Reject deleting or changing status of settled refund with 409.
	resp, _ = doRefundReq(t, ts, sessions, alex.ID, http.MethodDelete, "/api/groups/"+gA+"/refunds/"+ref.ID, nil)
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("delete settled refund status=%d want 409", resp.StatusCode)
	}
	resp, _ = doRefundReq(t, ts, sessions, alex.ID, http.MethodPatch, "/api/groups/"+gA+"/refunds/"+ref.ID, map[string]any{
		"status": "pending",
	})
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("change settled refund status status=%d want 409", resp.StatusCode)
	}
}

func TestRefundAPI_SettledPrefersLiveMetadata(t *testing.T) {
	ts, sessions, _, alex, sam, eve, _, _ := setupRefundAPITest(t)

	// 3-member group so Eve is a non-participant viewer for the Alex/Sam expense and refund.
	resp, body := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups", map[string]any{
		"name":           "Refund Live Meta",
		"member_ids":     []string{sam.ID, eve.ID},
		"simplify_debts": false,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create group status=%d body=%s", resp.StatusCode, string(body))
	}
	var grp GroupDetailDTO
	if err := json.Unmarshal(body, &grp); err != nil {
		t.Fatalf("decode group: %v", err)
	}

	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+grp.ID+"/expenses", map[string]any{
		"payee":           "GearShop",
		"description":     "JacketPurchase",
		"expense_date":    "2026-12-01",
		"amount_minor":    10000,
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create expense status=%d body=%s", resp.StatusCode, string(body))
	}
	var exp ExpenseDetailDTO
	if err := json.Unmarshal(body, &exp); err != nil {
		t.Fatalf("decode expense: %v", err)
	}

	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+grp.ID+"/expenses/"+exp.ID+"/refunds", map[string]any{
		"description":         "InitialRefundMemo",
		"note":                "InitialRefundNote",
		"refund_date":         "2026-12-04",
		"mode":                "proportional",
		"status":              "confirmed",
		"received_by_user_id": alex.ID,
		"amount_minor":        2000,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create refund status=%d body=%s", resp.StatusCode, string(body))
	}
	var ref RefundDTO
	if err := json.Unmarshal(body, &ref); err != nil {
		t.Fatalf("decode refund: %v", err)
	}

	// Settle $40.00 (Alex paid $100 split 50/50 = $50 owed by Sam, minus $10 refund credit).
	resp, body = doRefundReq(t, ts, sessions, sam.ID, http.MethodPost, "/api/groups/"+grp.ID+"/settlements", map[string]any{
		"from_user_id": sam.ID,
		"to_user_id":   alex.ID,
		"amount_minor": 4000,
		"method":       "venmo",
		"settled_date": "2026-12-10",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("settlement status=%d body=%s", resp.StatusCode, string(body))
	}
	var settleResp struct {
		NewCheckpoints []UserCheckpointDTO `json:"new_checkpoints"`
	}
	if err := json.Unmarshal(body, &settleResp); err != nil {
		t.Fatalf("decode settlement: %v", err)
	}
	var alexCPID string
	for _, cp := range settleResp.NewCheckpoints {
		if cp.UserID == alex.ID {
			alexCPID = cp.ID
		}
	}
	if alexCPID == "" {
		t.Fatalf("expected Alex checkpoint in %+v", settleResp.NewCheckpoints)
	}

	// Update metadata on the settled refund via PATCH.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPatch, "/api/groups/"+grp.ID+"/refunds/"+ref.ID, map[string]any{
		"description": "UpdatedRefundMemo",
		"refund_date": "2026-12-08",
		"note":        "UpdatedRefundNote",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PATCH settled refund status=%d body=%s", resp.StatusCode, string(body))
	}

	for _, tc := range []struct {
		name           string
		userID         string
		callerInvolved bool
		wantCredited   int64
		wantNet        int64
	}{
		{name: "caller_involved", userID: alex.ID, callerInvolved: true, wantCredited: 1000, wantNet: -1000},
		{name: "non_participant", userID: eve.ID, callerInvolved: false, wantCredited: 0, wantNet: 0},
	} {
		t.Run("ledger_"+tc.name, func(t *testing.T) {
			r, b := doRefundReq(t, ts, sessions, tc.userID, http.MethodGet, "/api/groups/"+grp.ID+"/ledger?include_settled=true", nil)
			if r.StatusCode != http.StatusOK {
				t.Fatalf("GET ledger status=%d body=%s", r.StatusCode, string(b))
			}
			var led LedgerResponse
			if err := json.Unmarshal(b, &led); err != nil {
				t.Fatalf("decode ledger: %v", err)
			}
			if len(led.SettledRefunds) != 1 {
				t.Fatalf("settled refunds len = %d, want 1 (%+v)", len(led.SettledRefunds), led.SettledRefunds)
			}
			got := led.SettledRefunds[0]
			if got.RefundID != ref.ID || got.Description != "UpdatedRefundMemo" || got.RefundDate != "2026-12-08" {
				t.Fatalf("settled refund meta = %+v, want UpdatedRefundMemo / 2026-12-08", got)
			}
			if got.CallerInvolved != tc.callerInvolved || got.AmountMinor != 2000 || got.ReceivedByUserID != alex.ID ||
				got.CreditedMinor != tc.wantCredited || got.UserNetMinor != tc.wantNet || len(got.CreditedByUser) != 2 {
				t.Fatalf("settled refund financials = %+v, want amount=2000 receivedBy=%s credited=%d net=%d splits=2",
					got, alex.ID, tc.wantCredited, tc.wantNet)
			}

			for _, qMatch := range []string{"UpdatedRefundMemo", "UpdatedRefundNote"} {
				qr, qb := doRefundReq(t, ts, sessions, tc.userID, http.MethodGet, "/api/groups/"+grp.ID+"/ledger?include_settled=true&q="+qMatch, nil)
				if qr.StatusCode != http.StatusOK {
					t.Fatalf("GET ledger?q=%s status=%d", qMatch, qr.StatusCode)
				}
				var ql LedgerResponse
				if err := json.Unmarshal(qb, &ql); err != nil {
					t.Fatalf("decode ledger?q=%s: %v", qMatch, err)
				}
				if len(ql.SettledRefunds) != 1 || ql.SettledRefunds[0].RefundID != ref.ID {
					t.Fatalf("ledger?q=%s settled refunds = %+v, want [%s]", qMatch, ql.SettledRefunds, ref.ID)
				}
			}
			for _, qMiss := range []string{"InitialRefundMemo", "InitialRefundNote"} {
				qr, qb := doRefundReq(t, ts, sessions, tc.userID, http.MethodGet, "/api/groups/"+grp.ID+"/ledger?include_settled=true&q="+qMiss, nil)
				if qr.StatusCode != http.StatusOK {
					t.Fatalf("GET ledger?q=%s status=%d", qMiss, qr.StatusCode)
				}
				var ql LedgerResponse
				if err := json.Unmarshal(qb, &ql); err != nil {
					t.Fatalf("decode ledger?q=%s: %v", qMiss, err)
				}
				if len(ql.SettledRefunds) != 0 {
					t.Fatalf("ledger?q=%s settled refunds = %+v, want empty", qMiss, ql.SettledRefunds)
				}
			}
		})
	}

	// Checkpoint detail returns live refund description/date and snapshot financials.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+grp.ID+"/settlements/checkpoints/"+alexCPID, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET checkpoint detail status=%d body=%s", resp.StatusCode, string(body))
	}
	var sd SettlementCheckpointDetailResponse
	if err := json.Unmarshal(body, &sd); err != nil {
		t.Fatalf("decode checkpoint detail: %v", err)
	}
	if len(sd.Refunds) != 1 {
		t.Fatalf("checkpoint refunds len = %d, want 1 (%+v)", len(sd.Refunds), sd.Refunds)
	}
	gotR := sd.Refunds[0]
	if gotR.RefundID != ref.ID || gotR.Description != "UpdatedRefundMemo" || gotR.RefundDate != "2026-12-08" {
		t.Fatalf("checkpoint refund meta = %+v, want UpdatedRefundMemo / 2026-12-08", gotR)
	}
	if gotR.AmountMinor != 2000 || gotR.ReceivedByUserID != alex.ID || gotR.CreditedMinor != 1000 || gotR.UserNetMinor != -1000 {
		t.Fatalf("checkpoint refund financials = %+v, want snapshot values", gotR)
	}
}

func TestRefundAPI_SpendingRollupsAndQuantityConflicts(t *testing.T) {
	ts, sessions, _, alex, sam, _, gA, _ := setupRefundAPITest(t)

	// Multi-tag expense in Nov 2026 + cross-month refund in Dec 2026.
	resp, body := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/expenses", map[string]any{
		"description":     "Costco Bulk",
		"expense_date":    "2026-11-28",
		"amount_minor":    10000,
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"tags":            []string{"groceries", "costco"},
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create Nov expense status=%d body=%s", resp.StatusCode, string(body))
	}
	var novExp ExpenseDetailDTO
	_ = json.Unmarshal(body, &novExp)

	// Itemized expense in Dec 2026 with qty 1 solo item.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/expenses", map[string]any{
		"description":     "Amazon Box",
		"expense_date":    "2026-12-02",
		"paid_by_user_id": alex.ID,
		"split_mode":      "itemized",
		"tax_minor":       0,
		"items": []map[string]any{
			{"name": "Kettle", "amount_minor": 5000, "quantity": 1, "assigned_user_ids": []string{sam.ID}},
		},
		"tags": []string{"household", "kitchen"},
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create itemized status=%d body=%s", resp.StatusCode, string(body))
	}
	var decExp ExpenseDetailDTO
	_ = json.Unmarshal(body, &decExp)
	kettleID := decExp.Items[0].ID

	// Soft-deleted expense refund rejected with 409.
	_, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/expenses", map[string]any{
		"description": "Deleted", "expense_date": "2026-12-03", "amount_minor": 500, "paid_by_user_id": alex.ID,
	})
	var delExp ExpenseDetailDTO
	_ = json.Unmarshal(body, &delExp)
	_, _ = doRefundReq(t, ts, sessions, alex.ID, http.MethodDelete, "/api/groups/"+gA+"/expenses/"+delExp.ID, nil)
	resp, _ = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/expenses/"+delExp.ID+"/refunds", map[string]any{
		"refund_date": "2026-12-04", "mode": "full",
	})
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("refund deleted expense status=%d want 409", resp.StatusCode)
	}

	// Confirmed cross-month refund in Dec against Nov Costco Bulk ($20 -> inherits groceries + costco).
	resp, _ = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/expenses/"+novExp.ID+"/refunds", map[string]any{
		"refund_date": "2026-12-05", "mode": "proportional", "status": "confirmed", "amount_minor": 2000,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201 for cross-month refund, got %d", resp.StatusCode)
	}

	// Pending refund in Dec against Amazon Box ($50 kettle).
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/expenses/"+decExp.ID+"/refunds", map[string]any{
		"refund_date": "2026-12-06", "mode": "items", "status": "pending",
		"items": []map[string]any{{"expense_item_id": kettleID, "quantity": 1}},
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201 for pending kettle refund, got %d body=%s", resp.StatusCode, string(body))
	}
	var pendingKettle RefundDTO
	_ = json.Unmarshal(body, &pendingKettle)

	// Invalid month -> 422.
	resp, _ = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gA+"/spending?month=2026-13", nil)
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("invalid month status=%d want 422", resp.StatusCode)
	}

	// Verify Nov spending counts multi-tag Costco Bulk once in headline gross/net ($100), and under both tags.
	_, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gA+"/spending?month=2026-11", nil)
	var novSpend SpendingSummaryDTO
	_ = json.Unmarshal(body, &novSpend)
	if novSpend.GrossSpendMinor != 10000 || novSpend.NetSpendMinor != 10000 || len(novSpend.ByTag) != 2 {
		t.Fatalf("unexpected Nov spending: %+v", novSpend)
	}

	// Verify Dec spending: gross $50, confirmed refund $20, net $30, pending $50.
	_, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gA+"/spending?month=2026-12", nil)
	var decSpend SpendingSummaryDTO
	_ = json.Unmarshal(body, &decSpend)
	if decSpend.GrossSpendMinor != 5000 || decSpend.ConfirmedRefundsMinor != 2000 || decSpend.NetSpendMinor != 3000 || decSpend.PendingRefundsMinor != 5000 {
		t.Fatalf("unexpected Dec spending: %+v", decSpend)
	}
	byTag := map[string]TagSpendingDTO{}
	for _, tg := range decSpend.ByTag {
		byTag[tg.Tag] = tg
	}
	if byTag["costco"].NetSpendMinor != -2000 || byTag["groceries"].NetSpendMinor != -2000 || byTag["kitchen"].PendingRefundsMinor != 5000 {
		t.Fatalf("unexpected Dec tag rollups: %+v", byTag)
	}

	// Soft-delete pending kettle refund -> activity can_restore=true, quantity becomes refundable again!
	resp, _ = doRefundReq(t, ts, sessions, alex.ID, http.MethodDelete, "/api/groups/"+gA+"/refunds/"+pendingKettle.ID, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("delete pending refund status=%d want 200", resp.StatusCode)
	}
	// Concurrent create of 2 refunds for the single remaining kettle: strictly 1 succeeds, 1 fails 422!
	var wg sync.WaitGroup
	codes := make([]int, 2)
	for i := range 2 {
		wg.Go(func() {
			r, _ := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/expenses/"+decExp.ID+"/refunds", map[string]any{
				"refund_date": "2026-12-07", "mode": "items", "status": "confirmed",
				"items": []map[string]any{{"expense_item_id": kettleID, "quantity": 1}},
			})
			codes[i] = r.StatusCode
		})
	}
	wg.Wait()
	created, rejected := 0, 0
	for _, c := range codes {
		switch c {
		case http.StatusCreated:
			created++
		case http.StatusUnprocessableEntity:
			rejected++
		}
	}
	if created != 1 || rejected != 1 {
		t.Fatalf("expected 1 created and 1 rejected under concurrent over-refund race, got codes=%v", codes)
	}

	// Attempting to restore deleted kettle refund now conflicts (409) because quantity is exhausted!
	resp, _ = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/refunds/"+pendingKettle.ID+"/restore", nil)
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("restore exhausted refund status=%d want 409", resp.StatusCode)
	}
}

func TestRefundAPI_FullAndCrossModeGuards(t *testing.T) {
	ts, sessions, _, alex, sam, _, gA, _ := setupRefundAPITest(t)

	// Expense A: full refund blocks duplicate full and subsequent items refunds, sets remaining_quantity = 0.
	_, body := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/expenses", map[string]any{
		"description":     "Full First",
		"expense_date":    "2026-12-05",
		"paid_by_user_id": alex.ID,
		"split_mode":      "itemized",
		"tax_minor":       0,
		"items": []map[string]any{
			{"name": "Toaster", "amount_minor": 3000, "quantity": 2, "assigned_user_ids": []string{sam.ID}},
		},
	})
	var expA ExpenseDetailDTO
	_ = json.Unmarshal(body, &expA)
	toasterID := expA.Items[0].ID

	resp, body := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/expenses/"+expA.ID+"/refunds", map[string]any{
		"refund_date": "2026-12-06", "mode": "full", "status": "confirmed",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("first full refund status=%d body=%s", resp.StatusCode, string(body))
	}
	var fullRef RefundDTO
	_ = json.Unmarshal(body, &fullRef)

	// Duplicate full -> 409.
	resp, _ = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/expenses/"+expA.ID+"/refunds", map[string]any{
		"refund_date": "2026-12-07", "mode": "full", "status": "confirmed",
	})
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("duplicate full refund status=%d want 409", resp.StatusCode)
	}

	// refundable_items must show remaining_quantity == 0.
	_, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gA+"/expenses/"+expA.ID, nil)
	var expADetail ExpenseDetailDTO
	_ = json.Unmarshal(body, &expADetail)
	if expADetail.RefundableItems[0].RemainingQuantity != 0 {
		t.Fatalf("expected remaining_quantity=0 after full refund, got %+v", expADetail.RefundableItems[0])
	}

	// Subsequent items refund -> 422 ("only 0 remains refundable").
	resp, _ = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/expenses/"+expA.ID+"/refunds", map[string]any{
		"refund_date": "2026-12-07", "mode": "items", "status": "confirmed",
		"items": []map[string]any{{"expense_item_id": toasterID, "quantity": 1}},
	})
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("items refund after full refund status=%d want 422", resp.StatusCode)
	}

	// Delete full refund -> add items refund -> attempt to restore full refund -> 409.
	resp, _ = doRefundReq(t, ts, sessions, alex.ID, http.MethodDelete, "/api/groups/"+gA+"/refunds/"+fullRef.ID, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("delete full refund status=%d want 200", resp.StatusCode)
	}
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/expenses/"+expA.ID+"/refunds", map[string]any{
		"refund_date": "2026-12-07", "mode": "items", "status": "confirmed",
		"items": []map[string]any{{"expense_item_id": toasterID, "quantity": 1}},
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("items refund after deleting full status=%d body=%s", resp.StatusCode, string(body))
	}
	var itemRef RefundDTO
	_ = json.Unmarshal(body, &itemRef)

	// New full refund while items refund is active -> 409.
	resp, _ = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/expenses/"+expA.ID+"/refunds", map[string]any{
		"refund_date": "2026-12-08", "mode": "full", "status": "confirmed",
	})
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("full refund after items refund status=%d want 409", resp.StatusCode)
	}
	// Restoring deleted full refund while items refund is active -> 409.
	resp, _ = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/refunds/"+fullRef.ID+"/restore", nil)
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("restore full refund with active items refund status=%d want 409", resp.StatusCode)
	}

	// Reverse order: delete items refund, restore full refund, attempt restoring items refund -> 409.
	resp, _ = doRefundReq(t, ts, sessions, alex.ID, http.MethodDelete, "/api/groups/"+gA+"/refunds/"+itemRef.ID, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("delete items refund status=%d want 200", resp.StatusCode)
	}
	resp, _ = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/refunds/"+fullRef.ID+"/restore", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("restore full refund status=%d want 200", resp.StatusCode)
	}
	resp, _ = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/refunds/"+itemRef.ID+"/restore", nil)
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("restore items refund while full active status=%d want 409", resp.StatusCode)
	}
}

func TestRefundAPI_DeletedParentGuards(t *testing.T) {
	ts, sessions, _, alex, sam, _, gA, _ := setupRefundAPITest(t)

	_, body := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/expenses", map[string]any{
		"description":     "Order",
		"expense_date":    "2026-12-05",
		"amount_minor":    5000,
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
	})
	var exp ExpenseDetailDTO
	_ = json.Unmarshal(body, &exp)

	resp, body := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/expenses/"+exp.ID+"/refunds", map[string]any{
		"refund_date": "2026-12-06", "mode": "proportional", "status": "pending", "amount_minor": 1000,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create pending refund status=%d body=%s", resp.StatusCode, string(body))
	}
	var ref RefundDTO
	_ = json.Unmarshal(body, &ref)

	// Deleting parent expense while active refund exists -> 409.
	resp, _ = doRefundReq(t, ts, sessions, alex.ID, http.MethodDelete, "/api/groups/"+gA+"/expenses/"+exp.ID, nil)
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("delete expense with active refund status=%d want 409", resp.StatusCode)
	}

	// Delete refund first, then deleting parent succeeds.
	resp, _ = doRefundReq(t, ts, sessions, alex.ID, http.MethodDelete, "/api/groups/"+gA+"/refunds/"+ref.ID, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("delete refund status=%d want 200", resp.StatusCode)
	}
	resp, _ = doRefundReq(t, ts, sessions, alex.ID, http.MethodDelete, "/api/groups/"+gA+"/expenses/"+exp.ID, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("delete expense after deleting refund status=%d want 200", resp.StatusCode)
	}

	// Restoring refund while parent is deleted -> 409.
	resp, _ = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/refunds/"+ref.ID+"/restore", nil)
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("restore refund on deleted parent status=%d want 409", resp.StatusCode)
	}
}

func TestRefundLegacyItemsAmountCentsFallback(t *testing.T) {
	// Legacy amount_cents populates AmountMinor.
	got := parseRefundItemsJSON(`[{"expense_item_id":"item_1","quantity":1,"amount_cents":1200}]`)
	if len(got) != 1 || got[0].ExpenseItemID != "item_1" || got[0].Quantity != 1 || got[0].AmountMinor != 1200 {
		t.Fatalf("legacy amount_cents parse = %+v, want AmountMinor=1200", got)
	}

	// Zero legacy amount_cents stays 0 safely.
	gotZero := parseRefundItemsJSON(`[{"expense_item_id":"item_zero","quantity":2,"amount_cents":0}]`)
	if len(gotZero) != 1 || gotZero[0].AmountMinor != 0 {
		t.Fatalf("zero legacy amount_cents parse = %+v, want AmountMinor=0", gotZero)
	}

	// Modern amount_minor takes precedence when both keys exist.
	gotBoth := parseRefundItemsJSON(`[{"expense_item_id":"item_both","quantity":1,"amount_minor":900,"amount_cents":1200}]`)
	if len(gotBoth) != 1 || gotBoth[0].AmountMinor != 900 {
		t.Fatalf("both keys parse = %+v, want AmountMinor=900", gotBoth)
	}

	// Re-serializing always writes amount_minor and never amount_cents.
	rawOut, err := json.Marshal(got)
	if err != nil {
		t.Fatalf("marshal parsed refund items: %v", err)
	}
	if !strings.Contains(string(rawOut), `"amount_minor":1200`) || strings.Contains(string(rawOut), "amount_cents") {
		t.Fatalf("re-serialized refund items = %s, want amount_minor only", string(rawOut))
	}
}

func TestRefundUsesPayeeFallbackWhenDescriptionBlank(t *testing.T) {
	ts, sessions, q, alex, sam, _, gA, _ := setupRefundAPITest(t)
	ctx := context.Background()

	// Create a payee-only expense (no description).
	resp, body := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/expenses", map[string]any{
		"payee":           "Target",
		"description":     "",
		"expense_date":    "2026-12-23",
		"amount_minor":    4500,
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create payee-only expense status=%d body=%s", resp.StatusCode, string(body))
	}
	var exp ExpenseDetailDTO
	if err := json.Unmarshal(body, &exp); err != nil {
		t.Fatalf("decode expense: %v", err)
	}

	// Create a proportional refund without a custom description.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/expenses/"+exp.ID+"/refunds", map[string]any{
		"refund_date":  "2026-12-24",
		"mode":         "proportional",
		"status":       "confirmed",
		"amount_minor": 4000,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create refund status=%d body=%s", resp.StatusCode, string(body))
	}
	var created RefundDTO
	if err := json.Unmarshal(body, &created); err != nil {
		t.Fatalf("decode refund: %v", err)
	}
	if created.Description != "Refund: Target" {
		t.Fatalf("created.Description = %q, want %q", created.Description, "Refund: Target")
	}
	if created.ExpenseDescription != "Target" {
		t.Fatalf("created.ExpenseDescription = %q, want %q", created.ExpenseDescription, "Target")
	}

	// Also insert a legacy malformed refund_created activity entry to verify read-time sanitization.
	if _, err := q.CreateActivityLog(ctx, sqlc.CreateActivityLogParams{
		ID:          db.NewID(),
		GroupID:     gA,
		EntityType:  "expense",
		EntityID:    exp.ID,
		Action:      "refund_created",
		ActorUserID: alex.ID,
		Summary:     "Alex logged a $1.00 refund on ",
		AfterJson:   sql.NullString{String: `{"amount_minor":100,"refund_date":"2026-12-24","description":"Refund: ","status":"confirmed"}`, Valid: true},
		CreatedAt:   db.NowRFC3339(),
	}); err != nil {
		t.Fatalf("insert legacy activity log: %v", err)
	}

	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gA+"/expenses/"+exp.ID, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("get expense detail status=%d body=%s", resp.StatusCode, string(body))
	}
	var detail ExpenseDetailDTO
	if err := json.Unmarshal(body, &detail); err != nil {
		t.Fatalf("decode detail: %v", err)
	}
	if len(detail.Refunds) != 1 || detail.Refunds[0].ExpenseDescription != "Target" {
		t.Fatalf("detail.Refunds = %+v, want 1 refund with ExpenseDescription=%q", detail.Refunds, "Target")
	}

	foundNew := false
	foundLegacy := false
	for _, h := range detail.History {
		if h.Event == "refund_created" && strings.Contains(h.Summary, "$40.00") {
			foundNew = true
			if !strings.HasSuffix(h.Summary, "refund on Target") {
				t.Errorf("new refund history summary = %q, want suffix %q", h.Summary, "refund on Target")
			}
			if !strings.Contains(h.Detail, "(Refund: Target)") {
				t.Errorf("new refund history detail = %q, want to contain %q", h.Detail, "(Refund: Target)")
			}
		}
		if h.Event == "refund_created" && strings.Contains(h.Summary, "$1.00") {
			foundLegacy = true
			if !strings.HasSuffix(h.Summary, "refund on Target") {
				t.Errorf("legacy refund history summary = %q, want suffix %q", h.Summary, "refund on Target")
			}
			if !strings.Contains(h.Detail, "(Refund: Target)") {
				t.Errorf("legacy refund history detail = %q, want to contain %q", h.Detail, "(Refund: Target)")
			}
		}
	}
	if !foundNew || !foundLegacy {
		t.Fatalf("expected both new (%v) and legacy (%v) refund_created history entries, got %+v", foundNew, foundLegacy, detail.History)
	}
}
