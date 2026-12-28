package api

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nathanperkins/splitledger/internal/auth"
	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
)

func setupRefundAPITest(t *testing.T) (*httptest.Server, *auth.SessionManager, *sqlc.Queries, sqlc.User, sqlc.User, sqlc.User, string, string) {
	t.Helper()
	ctx := context.Background()
	sqlDB := openTestDB(t)

	q := sqlc.New(sqlDB)
	sessions, err := auth.NewSessionManager([]byte("refund-api-test-secret-32-bytes!"), false)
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
	createUser := func(id, email, name, venmo string) sqlc.User {
		u, err := q.CreateUser(ctx, sqlc.CreateUserParams{
			ID: id, Email: email, Name: name, VenmoHandle: venmo, CreatedAt: now,
		})
		if err != nil {
			t.Fatalf("create user %s: %v", name, err)
		}
		return u
	}
	alex := createUser("u-alex", "alex@example.com", "Alex", "alex-v")
	sam := createUser("u-sam", "sam@example.com", "Sam", "sam-v")
	eve := createUser("u-eve", "eve@example.com", "Eve", "eve-v")

	doJSON := func(userID, method, path string, body any, want int, out any) {
		t.Helper()
		var buf bytes.Buffer
		if body != nil {
			if err := json.NewEncoder(&buf).Encode(body); err != nil {
				t.Fatalf("marshal: %v", err)
			}
		}
		req, _ := http.NewRequest(method, ts.URL+path, &buf)
		req.Header.Set("Content-Type", "application/json")
		tok, _ := sessions.Sign(userID)
		req.AddCookie(sessions.BuildCookie(tok))
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode != want {
			var raw bytes.Buffer
			_, _ = raw.ReadFrom(resp.Body)
			t.Fatalf("%s %s status=%d want=%d body=%s", method, path, resp.StatusCode, want, raw.String())
		}
		if out != nil {
			if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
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
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatalf("marshal: %v", err)
		}
	}
	req, err := http.NewRequest(method, ts.URL+path, &buf)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if userID != "" {
		tok, _ := sessions.Sign(userID)
		req.AddCookie(sessions.BuildCookie(tok))
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("do %s %s: %v", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	var out bytes.Buffer
	_, _ = out.ReadFrom(resp.Body)
	return resp, out.Bytes()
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
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/expenses", map[string]any{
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
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gA+"/spending?month=2026-11", nil)
	var novSpend SpendingSummaryDTO
	_ = json.Unmarshal(body, &novSpend)
	if novSpend.GrossSpendMinor != 10000 || novSpend.NetSpendMinor != 10000 || len(novSpend.ByTag) != 2 {
		t.Fatalf("unexpected Nov spending: %+v", novSpend)
	}

	// Verify Dec spending: gross $50, confirmed refund $20, net $30, pending $50.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gA+"/spending?month=2026-12", nil)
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
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			r, _ := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/expenses/"+decExp.ID+"/refunds", map[string]any{
				"refund_date": "2026-12-07", "mode": "items", "status": "confirmed",
				"items": []map[string]any{{"expense_item_id": kettleID, "quantity": 1}},
			})
			codes[idx] = r.StatusCode
		}(i)
	}
	wg.Wait()
	created, rejected := 0, 0
	for _, c := range codes {
		if c == http.StatusCreated {
			created++
		} else if c == http.StatusUnprocessableEntity {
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

func TestRefundAPI_ItemizedPatchProtectionAndIDPreservation(t *testing.T) {
	ts, sessions, _, alex, sam, _, gA, _ := setupRefundAPITest(t)

	// Create itemized expense with Soap qty 2 and Yoga Mat qty 1.
	resp, body := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/expenses", map[string]any{
		"description":     "Amazon Order",
		"expense_date":    "2026-12-02",
		"paid_by_user_id": alex.ID,
		"split_mode":      "itemized",
		"tax_minor":       0,
		"items": []map[string]any{
			{"id": "client-ignored-id", "name": "Soap", "amount_minor": 4000, "quantity": 2, "assigned_user_ids": []string{alex.ID, sam.ID}},
			{"name": "Yoga Mat", "amount_minor": 4000, "quantity": 1, "assigned_user_ids": []string{sam.ID}},
		},
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create itemized status=%d body=%s", resp.StatusCode, string(body))
	}
	var exp ExpenseDetailDTO
	_ = json.Unmarshal(body, &exp)
	soapID, yogaID := exp.Items[0].ID, exp.Items[1].ID
	if soapID == "client-ignored-id" {
		t.Fatal("create expense must strictly generate server IDs and ignore client item IDs")
	}

	// Refund 1 unit of Soap.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/expenses/"+exp.ID+"/refunds", map[string]any{
		"refund_date": "2026-12-03", "mode": "items", "status": "confirmed",
		"items": []map[string]any{{"expense_item_id": soapID, "quantity": 1}},
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create soap refund status=%d body=%s", resp.StatusCode, string(body))
	}

	// 1. Switching split_mode away from itemized -> 409.
	resp, _ = doRefundReq(t, ts, sessions, alex.ID, http.MethodPatch, "/api/groups/"+gA+"/expenses/"+exp.ID, map[string]any{
		"split_mode":   "equal",
		"amount_minor": 8000,
		"participants": []string{alex.ID, sam.ID},
	})
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("switch off itemized status=%d want 409", resp.StatusCode)
	}

	// 2. Deleting refunded item Soap -> 409.
	resp, _ = doRefundReq(t, ts, sessions, alex.ID, http.MethodPatch, "/api/groups/"+gA+"/expenses/"+exp.ID, map[string]any{
		"items": []map[string]any{
			{"id": yogaID, "name": "Yoga Mat", "amount_minor": 4000, "quantity": 1, "assigned_user_ids": []string{sam.ID}},
		},
	})
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("delete refunded item status=%d want 409", resp.StatusCode)
	}

	// 3. Reducing refunded item qty to 0 is rejected (422 schema), so bump refunded qty to 2 via valid second refund?
	// First check valid edit: increase Soap qty 2 -> 3 preserving soapID and yogaID, then confirm qty 2 < 2?
	// Let's preserve IDs while updating Yoga Mat price and Soap qty 2 -> 3.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPatch, "/api/groups/"+gA+"/expenses/"+exp.ID, map[string]any{
		"items": []map[string]any{
			{"id": soapID, "name": "Soap", "amount_minor": 6000, "quantity": 3, "assigned_user_ids": []string{alex.ID, sam.ID}},
			{"id": yogaID, "name": "Yoga Mat", "amount_minor": 4500, "quantity": 1, "assigned_user_ids": []string{sam.ID}},
		},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("valid itemized patch status=%d body=%s", resp.StatusCode, string(body))
	}
	var updated ExpenseDetailDTO
	_ = json.Unmarshal(body, &updated)
	if updated.Items[0].ID != soapID || updated.Items[1].ID != yogaID {
		t.Fatalf("expected item IDs preserved (%s, %s), got (%s, %s)", soapID, yogaID, updated.Items[0].ID, updated.Items[1].ID)
	}
	// Cumulative refunded quantity (1) must remain enforced -> remaining = 2.
	if updated.RefundableItems[0].RefundedQuantity != 1 || updated.RefundableItems[0].RemainingQuantity != 2 {
		t.Fatalf("expected soap refunded=1 remaining=2, got %+v", updated.RefundableItems[0])
	}

	// Refund 1 more Soap (cumulative 2), then attempting to lower Soap qty 3 -> 1 must fail 409.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/expenses/"+exp.ID+"/refunds", map[string]any{
		"refund_date": "2026-12-04", "mode": "items", "status": "confirmed",
		"items": []map[string]any{{"expense_item_id": soapID, "quantity": 1}},
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("second soap refund status=%d body=%s", resp.StatusCode, string(body))
	}
	resp, _ = doRefundReq(t, ts, sessions, alex.ID, http.MethodPatch, "/api/groups/"+gA+"/expenses/"+exp.ID, map[string]any{
		"items": []map[string]any{
			{"id": soapID, "name": "Soap", "amount_minor": 2000, "quantity": 1, "assigned_user_ids": []string{alex.ID, sam.ID}},
			{"id": yogaID, "name": "Yoga Mat", "amount_minor": 4500, "quantity": 1, "assigned_user_ids": []string{sam.ID}},
		},
	})
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("reduce qty below priorQty status=%d want 409", resp.StatusCode)
	}
}

func TestRefundAPI_FullAndCrossModeGuards(t *testing.T) {
	ts, sessions, _, alex, sam, _, gA, _ := setupRefundAPITest(t)

	// Expense A: full refund blocks duplicate full and subsequent items refunds, sets remaining_quantity = 0.
	resp, body := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/expenses", map[string]any{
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

	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/expenses/"+expA.ID+"/refunds", map[string]any{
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
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gA+"/expenses/"+expA.ID, nil)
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

	resp, body := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/expenses", map[string]any{
		"description":     "Order",
		"expense_date":    "2026-12-05",
		"amount_minor":    5000,
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
	})
	var exp ExpenseDetailDTO
	_ = json.Unmarshal(body, &exp)

	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/expenses/"+exp.ID+"/refunds", map[string]any{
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

func TestExpenseItemsDecoupledAndNonItemizedItemRefunds(t *testing.T) {
	ts, sessions, _, alex, sam, _, gA, _ := setupRefundAPITest(t)

	// 1. Equal split expense with stored items[] (empty/omitted assigned_user_ids)
	//    summing to items ($40.00) + tax ($4.00) = $44.00.
	resp, body := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/expenses", map[string]any{
		"payee":           "Target",
		"description":     "Household run with coupon",
		"expense_date":    "2026-12-05",
		"amount_minor":    4400,
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"tax_minor":       400,
		"tip_minor":       0,
		"items": []map[string]any{
			{"name": "Dish Soap", "amount_minor": 1000, "quantity": 1, "assigned_user_ids": []string{}},
			{"name": "Running Hat", "amount_minor": 3000, "quantity": 1},
		},
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create equal with items status=%d body=%s", resp.StatusCode, string(body))
	}
	var eqExp ExpenseDetailDTO
	if err := json.Unmarshal(body, &eqExp); err != nil {
		t.Fatalf("unmarshal equal expense: %v", err)
	}
	if len(eqExp.Items) != 2 || eqExp.TaxMinor != 400 || eqExp.AmountMinor != 4400 {
		t.Fatalf("unexpected equal expense items/tax/amount: items=%d tax=%d amount=%d", len(eqExp.Items), eqExp.TaxMinor, eqExp.AmountMinor)
	}
	if eqExp.Items[0].AssignedUserIDs == nil || len(eqExp.Items[0].AssignedUserIDs) != 0 {
		t.Fatalf("expected non-nil empty assigned_user_ids, got %#v", eqExp.Items[0].AssignedUserIDs)
	}

	// 2. Single-item refund on equal split expense splits 50/50 using parent owed_minor (incl. proportional tax: $10 + $1 = $11 -> $5.50 / $5.50).
	soapID := eqExp.Items[0].ID
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/expenses/"+eqExp.ID+"/refunds", map[string]any{
		"refund_date": "2026-12-06",
		"mode":        "items",
		"status":      "confirmed",
		"items":       []map[string]any{{"expense_item_id": soapID, "quantity": 1}},
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create item refund on equal status=%d body=%s", resp.StatusCode, string(body))
	}
	var eqRef RefundDTO
	_ = json.Unmarshal(body, &eqRef)
	if eqRef.AmountMinor != 1100 || eqRef.CreditedByUser[alex.ID] != 550 || eqRef.CreditedByUser[sam.ID] != 550 {
		t.Fatalf("unexpected equal item refund: amount=%d credited=%v", eqRef.AmountMinor, eqRef.CreditedByUser)
	}

	// 3. Clearing items: [] on equal expense with active item refund -> 409.
	resp, _ = doRefundReq(t, ts, sessions, alex.ID, http.MethodPatch, "/api/groups/"+gA+"/expenses/"+eqExp.ID, map[string]any{
		"items": []map[string]any{},
	})
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("clearing refunded items on equal status=%d want 409", resp.StatusCode)
	}

	// 3b. Lowering refunded item's amount_minor below already-refunded cents (1100) -> 409 (while keeping items + tax == 4400).
	resp, _ = doRefundReq(t, ts, sessions, alex.ID, http.MethodPatch, "/api/groups/"+gA+"/expenses/"+eqExp.ID, map[string]any{
		"items": []map[string]any{
			{"id": soapID, "name": "Dish Soap", "amount_minor": 500, "quantity": 1},
			{"id": eqExp.Items[1].ID, "name": "Running Hat", "amount_minor": 3500, "quantity": 1},
		},
	})
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("lowering refunded item amount_minor status=%d want 409", resp.StatusCode)
	}

	// 3c. Whitespace around assigned_user_ids is trimmed on non-itemized stored items.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/expenses", map[string]any{
		"payee":           "TrimTest",
		"expense_date":    "2026-12-06",
		"amount_minor":    1000,
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"items": []map[string]any{
			{"name": "Brush", "amount_minor": 1000, "quantity": 1, "assigned_user_ids": []string{" " + alex.ID + " "}},
		},
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create trim test expense status=%d body=%s", resp.StatusCode, string(body))
	}
	var trimExp ExpenseDetailDTO
	_ = json.Unmarshal(body, &trimExp)
	if len(trimExp.Items) != 1 || len(trimExp.Items[0].AssignedUserIDs) != 1 || trimExp.Items[0].AssignedUserIDs[0] != alex.ID {
		t.Fatalf("expected trimmed assigned_user_ids [%q], got %#v", alex.ID, trimExp.Items[0].AssignedUserIDs)
	}

	// 4. 60/40 percent split expense with stored items[] splits item refund 60/40.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/expenses", map[string]any{
		"payee":           "Costco",
		"expense_date":    "2026-12-07",
		"amount_minor":    10000,
		"paid_by_user_id": alex.ID,
		"split_mode":      "percent",
		"percents":        map[string]float64{alex.ID: 60, sam.ID: 40},
		"tax_minor":       0,
		"items": []map[string]any{
			{"name": "Bulk Paper Towels", "amount_minor": 2500, "quantity": 1},
			{"name": "Coffee Beans", "amount_minor": 7500, "quantity": 1},
		},
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create percent with items status=%d body=%s", resp.StatusCode, string(body))
	}
	var pctExp ExpenseDetailDTO
	_ = json.Unmarshal(body, &pctExp)
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/expenses/"+pctExp.ID+"/refunds", map[string]any{
		"refund_date": "2026-12-08",
		"mode":        "items",
		"status":      "confirmed",
		"items":       []map[string]any{{"expense_item_id": pctExp.Items[0].ID, "quantity": 1}},
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create item refund on percent status=%d body=%s", resp.StatusCode, string(body))
	}
	var pctRef RefundDTO
	_ = json.Unmarshal(body, &pctRef)
	if pctRef.AmountMinor != 2500 || pctRef.CreditedByUser[alex.ID] != 1500 || pctRef.CreditedByUser[sam.ID] != 1000 {
		t.Fatalf("unexpected 60/40 item refund: amount=%d credited=%v", pctRef.AmountMinor, pctRef.CreditedByUser)
	}

	// 5. Switching itemized -> equal (with no active item refunds) keeps stored items unless explicitly cleared.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/expenses", map[string]any{
		"payee":           "Grocery",
		"expense_date":    "2026-12-09",
		"paid_by_user_id": alex.ID,
		"split_mode":      "itemized",
		"tax_minor":       200,
		"items": []map[string]any{
			{"name": "Apples", "amount_minor": 800, "quantity": 1, "assigned_user_ids": []string{alex.ID}},
			{"name": "Bread", "amount_minor": 1000, "quantity": 1, "assigned_user_ids": []string{sam.ID}},
		},
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create itemized status=%d body=%s", resp.StatusCode, string(body))
	}
	var itemExp ExpenseDetailDTO
	_ = json.Unmarshal(body, &itemExp)
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPatch, "/api/groups/"+gA+"/expenses/"+itemExp.ID, map[string]any{
		"split_mode":   "equal",
		"amount_minor": 2000,
		"participants": []string{alex.ID, sam.ID},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("switch itemized -> equal status=%d body=%s", resp.StatusCode, string(body))
	}
	var switched ExpenseDetailDTO
	_ = json.Unmarshal(body, &switched)
	if len(switched.Items) != 2 || switched.TaxMinor != 200 {
		t.Fatalf("expected items and tax preserved on switch to equal, got items=%d tax=%d", len(switched.Items), switched.TaxMinor)
	}
	// Explicitly clearing items: [] removes them.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPatch, "/api/groups/"+gA+"/expenses/"+itemExp.ID, map[string]any{
		"items": []map[string]any{},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("explicit clear items status=%d body=%s", resp.StatusCode, string(body))
	}
	var cleared ExpenseDetailDTO
	_ = json.Unmarshal(body, &cleared)
	if len(cleared.Items) != 0 {
		t.Fatalf("expected items cleared when items: [] passed, got %d", len(cleared.Items))
	}
}

func TestRefundCumulativeCapAcrossModesRestoreAndPatch(t *testing.T) {
	ts, sessions, _, alex, sam, _, gA, _ := setupRefundAPITest(t)

	// 1. Non-itemized expense with items summing to total: $40 items + $4 tax = $44.00 paid.
	resp, body := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/expenses", map[string]any{
		"payee":           "Target",
		"description":     "Coupon Order",
		"expense_date":    "2026-12-05",
		"amount_minor":    4400,
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"tax_minor":       400,
		"items": []map[string]any{
			{"name": "Dish Soap", "amount_minor": 1000, "quantity": 1},
			{"name": "Running Hat", "amount_minor": 3000, "quantity": 1},
		},
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create equal expense with items status=%d body=%s", resp.StatusCode, string(body))
	}
	var discExp ExpenseDetailDTO
	_ = json.Unmarshal(body, &discExp)

	// 1a. Full set of items refunds cleanly at $44.00.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/expenses/"+discExp.ID+"/refunds", map[string]any{
		"refund_date": "2026-12-06",
		"mode":        "items",
		"status":      "confirmed",
		"items": []map[string]any{
			{"expense_item_id": discExp.Items[0].ID, "quantity": 1},
			{"expense_item_id": discExp.Items[1].ID, "quantity": 1},
		},
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create full-items refund status=%d body=%s", resp.StatusCode, string(body))
	}
	var cappedRef RefundDTO
	_ = json.Unmarshal(body, &cappedRef)
	if cappedRef.AmountMinor != 4400 || cappedRef.CreditedByUser[alex.ID] != 2200 || cappedRef.CreditedByUser[sam.ID] != 2200 {
		t.Fatalf("expected full refund $44.00 (2200/2200), got amount=%d credited=%v", cappedRef.AmountMinor, cappedRef.CreditedByUser)
	}

	// 1b. Any additional refund when $0.00 remains is rejected with 422.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/expenses/"+discExp.ID+"/refunds", map[string]any{
		"refund_date":  "2026-12-07",
		"mode":         "proportional",
		"status":       "confirmed",
		"amount_minor": 1,
	})
	if resp.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(string(body), "remaining refundable balance") {
		t.Fatalf("proportional over-refund status=%d want 422, body=%s", resp.StatusCode, string(body))
	}

	// 2. Sequential item refunds on a second $44.00 expense:
	//    first item ($11.00), second item ($33.00 remaining; explicit override above $33.00 rejected with 422).
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/expenses", map[string]any{
		"payee":           "Target",
		"description":     "Sequential Coupon Order",
		"expense_date":    "2026-12-05",
		"amount_minor":    4400,
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"tax_minor":       400,
		"items": []map[string]any{
			{"name": "Dish Soap", "amount_minor": 1000, "quantity": 1},
			{"name": "Running Hat", "amount_minor": 3000, "quantity": 1},
		},
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create sequential expense status=%d body=%s", resp.StatusCode, string(body))
	}
	var seqExp ExpenseDetailDTO
	_ = json.Unmarshal(body, &seqExp)

	// Refund Dish Soap -> $11.00.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/expenses/"+seqExp.ID+"/refunds", map[string]any{
		"refund_date": "2026-12-06",
		"mode":        "items",
		"status":      "confirmed",
		"items":       []map[string]any{{"expense_item_id": seqExp.Items[0].ID, "quantity": 1}},
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("refund soap status=%d body=%s", resp.StatusCode, string(body))
	}
	var soapRef RefundDTO
	_ = json.Unmarshal(body, &soapRef)
	if soapRef.AmountMinor != 1100 {
		t.Fatalf("soap refund = %d, want 1100", soapRef.AmountMinor)
	}

	// Explicit override on Running Hat exceeding remaining $33.00 -> 422.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/expenses/"+seqExp.ID+"/refunds", map[string]any{
		"refund_date":  "2026-12-06",
		"mode":         "items",
		"status":       "confirmed",
		"amount_minor": 3400,
		"items":        []map[string]any{{"expense_item_id": seqExp.Items[1].ID, "quantity": 1}},
	})
	if resp.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(string(body), "remaining refundable balance ($33.00)") {
		t.Fatalf("override exceeding cap status=%d want 422, body=%s", resp.StatusCode, string(body))
	}

	// Default Running Hat refund uses remaining $33.00.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/expenses/"+seqExp.ID+"/refunds", map[string]any{
		"refund_date": "2026-12-06",
		"mode":        "items",
		"status":      "confirmed",
		"items":       []map[string]any{{"expense_item_id": seqExp.Items[1].ID, "quantity": 1}},
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("refund hat status=%d body=%s", resp.StatusCode, string(body))
	}
	var hatRef RefundDTO
	_ = json.Unmarshal(body, &hatRef)
	if hatRef.AmountMinor != 3300 {
		t.Fatalf("hat refund = %d, want 3300", hatRef.AmountMinor)
	}

	// 3. Cumulative cap across proportional, custom, pending, and restore + parent PATCH.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/expenses", map[string]any{
		"payee":           "REI",
		"description":     "Camping Gear",
		"expense_date":    "2026-12-05",
		"amount_minor":    10000,
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create REI expense status=%d body=%s", resp.StatusCode, string(body))
	}
	var reiExp ExpenseDetailDTO
	_ = json.Unmarshal(body, &reiExp)

	// Create pending proportional refund $60.00.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/expenses/"+reiExp.ID+"/refunds", map[string]any{
		"refund_date":  "2026-12-06",
		"mode":         "proportional",
		"status":       "pending",
		"amount_minor": 6000,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create pending $60 refund status=%d body=%s", resp.StatusCode, string(body))
	}
	var r60 RefundDTO
	_ = json.Unmarshal(body, &r60)

	// Custom refund of $40.01 (exceeds $40.00 remaining) -> 422.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/expenses/"+reiExp.ID+"/refunds", map[string]any{
		"refund_date":    "2026-12-07",
		"mode":           "custom",
		"status":         "confirmed",
		"amount_minor":   4001,
		"custom_credits": map[string]int64{sam.ID: 4001},
	})
	if resp.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(string(body), "remaining refundable balance ($40.00)") {
		t.Fatalf("custom over-refund status=%d want 422, body=%s", resp.StatusCode, string(body))
	}

	// PATCH lowering parent amount below $60.00 active refunded total -> 409.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPatch, "/api/groups/"+gA+"/expenses/"+reiExp.ID, map[string]any{
		"amount_minor": 5999,
	})
	if resp.StatusCode != http.StatusConflict || !strings.Contains(string(body), "already refunded") {
		t.Fatalf("PATCH parent below refunded total status=%d want 409, body=%s", resp.StatusCode, string(body))
	}

	// PATCH lowering parent amount to exactly $60.00 succeeds.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPatch, "/api/groups/"+gA+"/expenses/"+reiExp.ID, map[string]any{
		"amount_minor": 6000,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PATCH parent to exact refunded total status=%d want 200, body=%s", resp.StatusCode, string(body))
	}

	// Soft-delete $60 refund, add $25 confirmed refund, then attempt to restore $60 refund -> 409.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodDelete, "/api/groups/"+gA+"/refunds/"+r60.ID, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("delete r60 status=%d body=%s", resp.StatusCode, string(body))
	}
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/expenses/"+reiExp.ID+"/refunds", map[string]any{
		"refund_date":  "2026-12-08",
		"mode":         "proportional",
		"status":       "confirmed",
		"amount_minor": 2500,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create $25 refund status=%d body=%s", resp.StatusCode, string(body))
	}
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/refunds/"+r60.ID+"/restore", nil)
	if resp.StatusCode != http.StatusConflict || !strings.Contains(string(body), "remaining refundable balance ($35.00)") {
		t.Fatalf("restore r60 exceeding cap status=%d want 409, body=%s", resp.StatusCode, string(body))
	}

	// 4. Restore soft-deleted items-mode refund whose item qty is still refundable,
	//    but an intervening proportional refund consumed the dollar balance -> 409.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/expenses", map[string]any{
		"payee":           "REI",
		"description":     "Itemized Restore Cap Test",
		"expense_date":    "2026-12-05",
		"paid_by_user_id": alex.ID,
		"split_mode":      "itemized",
		"tax_minor":       500,
		"items": []map[string]any{
			{"name": "Jacket", "amount_minor": 4000, "quantity": 1, "assigned_user_ids": []string{sam.ID}},
			{"name": "Socks", "amount_minor": 1000, "quantity": 1, "assigned_user_ids": []string{alex.ID}},
		},
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create itemized expense status=%d body=%s", resp.StatusCode, string(body))
	}
	var itExp ExpenseDetailDTO
	_ = json.Unmarshal(body, &itExp) // total $55.00 ($50 items + $5 tax)

	// Refund Jacket ($44.00) in items mode, then soft-delete it.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/expenses/"+itExp.ID+"/refunds", map[string]any{
		"refund_date": "2026-12-06",
		"mode":        "items",
		"status":      "confirmed",
		"items":       []map[string]any{{"expense_item_id": itExp.Items[0].ID, "quantity": 1}},
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create jacket item refund status=%d body=%s", resp.StatusCode, string(body))
	}
	var jacketRef RefundDTO
	_ = json.Unmarshal(body, &jacketRef)
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodDelete, "/api/groups/"+gA+"/refunds/"+jacketRef.ID, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("delete jacket item refund status=%d body=%s", resp.StatusCode, string(body))
	}

	// Intervening proportional refund of $20.00 leaves Jacket qty=1 intact, but only $35.00 remains.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/expenses/"+itExp.ID+"/refunds", map[string]any{
		"refund_date":  "2026-12-07",
		"mode":         "proportional",
		"status":       "confirmed",
		"amount_minor": 2000,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create intervening $20 proportional refund status=%d body=%s", resp.StatusCode, string(body))
	}

	// Restoring Jacket ($44.00) must fail with 409 because only $35.00 remains refundable.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gA+"/refunds/"+jacketRef.ID+"/restore", nil)
	if resp.StatusCode != http.StatusConflict || !strings.Contains(string(body), "remaining refundable balance ($35.00)") {
		t.Fatalf("restore items refund exceeding dollar cap status=%d want 409, body=%s", resp.StatusCode, string(body))
	}

	// 5. PATCH reducing itemized total below active refunded sum ($20.00) via tax_minor/items
	//    WITHOUT passing amount_minor -> 409 Conflict.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPatch, "/api/groups/"+gA+"/expenses/"+itExp.ID, map[string]any{
		"tax_minor": 0,
		"items": []map[string]any{
			{"id": itExp.Items[0].ID, "name": "Jacket", "amount_minor": 1000, "quantity": 1, "assigned_user_ids": []string{sam.ID}},
			{"id": itExp.Items[1].ID, "name": "Socks", "amount_minor": 500, "quantity": 1, "assigned_user_ids": []string{alex.ID}},
		},
	})
	if resp.StatusCode != http.StatusConflict || !strings.Contains(string(body), "already refunded") {
		t.Fatalf("PATCH itemized items/tax below refunded total status=%d want 409, body=%s", resp.StatusCode, string(body))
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

func TestSpendingInvolvementFilter(t *testing.T) {
	ts, sessions, _, alex, sam, eve, _, _ := setupRefundAPITest(t)

	// Create a 3-member group containing Alex, Sam, and Eve.
	resp, body := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups", map[string]any{
		"name":           "Roommates 3",
		"member_ids":     []string{sam.ID, eve.ID},
		"simplify_debts": false,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create 3-member group status=%d body=%s", resp.StatusCode, string(body))
	}
	var grp GroupDetailDTO
	if err := json.Unmarshal(body, &grp); err != nil {
		t.Fatalf("decode group: %v", err)
	}
	gid := grp.ID

	mustExp := func(actor string, payload map[string]any) ExpenseDetailDTO {
		t.Helper()
		r, b := doRefundReq(t, ts, sessions, actor, http.MethodPost, "/api/groups/"+gid+"/expenses", payload)
		if r.StatusCode != http.StatusCreated {
			t.Fatalf("create expense status=%d body=%s", r.StatusCode, string(b))
		}
		var out ExpenseDetailDTO
		if err := json.Unmarshal(b, &out); err != nil {
			t.Fatalf("decode expense: %v", err)
		}
		return out
	}
	mustRef := func(actor, expID string, payload map[string]any) RefundDTO {
		t.Helper()
		r, b := doRefundReq(t, ts, sessions, actor, http.MethodPost, "/api/groups/"+gid+"/expenses/"+expID+"/refunds", payload)
		if r.StatusCode != http.StatusCreated {
			t.Fatalf("create refund status=%d body=%s", r.StatusCode, string(b))
		}
		var out RefundDTO
		if err := json.Unmarshal(b, &out); err != nil {
			t.Fatalf("decode refund: %v", err)
		}
		return out
	}

	// 1. Alex's own personal expense ($20.00, Dining, #guitar) -> involves Alex only.
	_ = mustExp(alex.ID, map[string]any{
		"payee":           "Alex Strings",
		"expense_date":    "2026-12-01",
		"amount_minor":    2000,
		"paid_by_user_id": alex.ID,
		"split_mode":      "personal",
		"category":        "Dining",
		"tags":            []string{"guitar"},
	})

	// 2. Sam's personal expense ($30.00, Shopping, #sam-only) -> does NOT involve Alex.
	samPersonal := mustExp(sam.ID, map[string]any{
		"payee":           "Sam Jacket",
		"expense_date":    "2026-12-02",
		"amount_minor":    3000,
		"paid_by_user_id": sam.ID,
		"split_mode":      "personal",
		"category":        "Shopping",
		"tags":            []string{"sam-only"},
	})
	// Confirmed refund ($10.00) on Sam's personal expense (even if received_by Alex, follows parent!).
	_ = mustRef(sam.ID, samPersonal.ID, map[string]any{
		"refund_date":         "2026-12-03",
		"mode":                "proportional",
		"status":              "confirmed",
		"amount_minor":        1000,
		"received_by_user_id": alex.ID,
	})
	// Pending refund ($5.00) on Sam's personal expense.
	_ = mustRef(sam.ID, samPersonal.ID, map[string]any{
		"refund_date":  "2026-12-04",
		"mode":         "proportional",
		"status":       "pending",
		"amount_minor": 500,
	})

	// 3. Multi-user expense NOT involving Alex: Sam paid, split between Sam and Eve ($40.00, Travel, #sam-eve).
	samEve := mustExp(sam.ID, map[string]any{
		"payee":           "Sam Eve Train",
		"expense_date":    "2026-12-05",
		"amount_minor":    4000,
		"paid_by_user_id": sam.ID,
		"split_mode":      "equal",
		"participants":    []string{sam.ID, eve.ID},
		"category":        "Travel",
		"tags":            []string{"sam-eve"},
	})
	// Confirmed refund ($8.00) on Sam+Eve expense.
	_ = mustRef(sam.ID, samEve.ID, map[string]any{
		"refund_date":  "2026-12-06",
		"mode":         "proportional",
		"status":       "confirmed",
		"amount_minor": 800,
	})

	// 4. Multi-user expense where Alex is listed in exact_minor with 0 -> NOT involved ($50.00, Entertainment, #zero-alex).
	_ = mustExp(sam.ID, map[string]any{
		"payee":           "Concert For Two",
		"expense_date":    "2026-12-07",
		"amount_minor":    5000,
		"paid_by_user_id": sam.ID,
		"split_mode":      "exact",
		"exact_minor":     map[string]int64{alex.ID: 0, sam.ID: 2500, eve.ID: 2500},
		"category":        "Entertainment",
		"tags":            []string{"zero-alex"},
	})

	// 5. Alex as payer on a shared expense (paid by Alex, split 100% to Sam: $60.00, Utilities, #alex-paid).
	alexPaid := mustExp(alex.ID, map[string]any{
		"payee":           "Electric Deposit",
		"expense_date":    "2026-12-08",
		"amount_minor":    6000,
		"paid_by_user_id": alex.ID,
		"split_mode":      "exact",
		"exact_minor":     map[string]int64{sam.ID: 6000},
		"category":        "Utilities",
		"tags":            []string{"alex-paid"},
	})
	// Confirmed refund ($15.00) received by Sam on Alex-paid expense -> follows parent (Alex IS involved!).
	_ = mustRef(alex.ID, alexPaid.ID, map[string]any{
		"refund_date":         "2026-12-09",
		"mode":                "proportional",
		"status":              "confirmed",
		"amount_minor":        1500,
		"received_by_user_id": sam.ID,
	})

	// 6. Alex as participant (Eve paid, split between Eve and Alex: $80.00, Groceries, #shared).
	eveAlex := mustExp(eve.ID, map[string]any{
		"payee":           "Whole Foods",
		"expense_date":    "2026-12-10",
		"amount_minor":    8000,
		"paid_by_user_id": eve.ID,
		"split_mode":      "equal",
		"participants":    []string{eve.ID, alex.ID},
		"category":        "Groceries",
		"tags":            []string{"shared"},
	})
	// Pending refund ($12.00) on Eve+Alex expense -> included for Alex!
	_ = mustRef(eve.ID, eveAlex.ID, map[string]any{
		"refund_date":  "2026-12-11",
		"mode":         "proportional",
		"status":       "pending",
		"amount_minor": 1200,
	})

	// 7. Cross-month refund: parent expense in 2026-11 (Sam+Eve only), confirmed refund in 2026-12 -> excluded for Alex in 2026-12!
	novSamEve := mustExp(sam.ID, map[string]any{
		"payee":           "Nov Hotel",
		"expense_date":    "2026-11-20",
		"amount_minor":    10000,
		"paid_by_user_id": sam.ID,
		"split_mode":      "equal",
		"participants":    []string{sam.ID, eve.ID},
		"category":        "Housing",
		"tags":            []string{"nov-only"},
	})
	_ = mustRef(sam.ID, novSamEve.ID, map[string]any{
		"refund_date":  "2026-12-12",
		"mode":         "proportional",
		"status":       "confirmed",
		"amount_minor": 2000,
	})

	// Sanity check: confirm Alex's spending summary with default (all group spending, involved_only omitted).
	// Gross: 2000 + 3000 + 4000 + 5000 + 6000 + 8000 = 28000
	// Confirmed refunds: 1000 + 800 + 1500 + 2000 = 5300
	// Net: 22700
	// Pending refunds: 500 + 1200 = 1700
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gid+"/spending?month=2026-12", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("all spending status=%d body=%s", resp.StatusCode, string(body))
	}
	var allSum SpendingSummaryDTO
	if err := json.Unmarshal(body, &allSum); err != nil {
		t.Fatalf("decode allSum: %v", err)
	}
	if allSum.InvolvedOnly {
		t.Fatalf("default involved_only should be false, got true")
	}
	if allSum.GrossSpendMinor != 28000 || allSum.ConfirmedRefundsMinor != 5300 || allSum.NetSpendMinor != 22700 || allSum.PendingRefundsMinor != 1700 {
		t.Fatalf("unexpected all-group spending: %+v", allSum)
	}
	if len(allSum.AvailableCategories) != 7 || len(allSum.AvailableTags) != 7 {
		t.Fatalf("expected 7 categories and 7 tags for all-group, got cats=%v tags=%v", allSum.AvailableCategories, allSum.AvailableTags)
	}

	// Alex with involved_only=true:
	// Included expenses: Alex Strings (2000), Electric Deposit (6000), Whole Foods (8000) -> Gross 16000
	// Included confirmed refunds: Electric Deposit (1500) -> Confirmed 1500
	// Net: 14500
	// Included pending refunds: Whole Foods (1200) -> Pending 1200
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gid+"/spending?month=2026-12&involved_only=true", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("involved spending status=%d body=%s", resp.StatusCode, string(body))
	}
	var invSum SpendingSummaryDTO
	if err := json.Unmarshal(body, &invSum); err != nil {
		t.Fatalf("decode invSum: %v", err)
	}
	if !invSum.InvolvedOnly {
		t.Fatalf("expected involved_only=true in response")
	}
	if invSum.GrossSpendMinor != 16000 || invSum.ConfirmedRefundsMinor != 1500 || invSum.NetSpendMinor != 14500 || invSum.PendingRefundsMinor != 1200 {
		t.Fatalf("unexpected Alex involved spending: %+v", invSum)
	}
	wantCats := map[string]bool{"Groceries": true, "Utilities": true, "Dining": true}
	if len(invSum.AvailableCategories) != len(wantCats) || len(invSum.ByCategory) != len(wantCats) {
		t.Fatalf("unexpected Alex involved categories: avail=%v by=%+v", invSum.AvailableCategories, invSum.ByCategory)
	}
	for _, c := range invSum.AvailableCategories {
		if !wantCats[c] {
			t.Fatalf("unexpected category %q in Alex involved available_categories=%v", c, invSum.AvailableCategories)
		}
	}
	wantTags := map[string]bool{"alex-paid": true, "guitar": true, "shared": true}
	if len(invSum.AvailableTags) != len(wantTags) || len(invSum.ByTag) != len(wantTags) {
		t.Fatalf("unexpected Alex involved tags: avail=%v by=%+v", invSum.AvailableTags, invSum.ByTag)
	}
	for _, tg := range invSum.AvailableTags {
		if !wantTags[tg] {
			t.Fatalf("unexpected tag %q in Alex involved available_tags=%v", tg, invSum.AvailableTags)
		}
	}

	// Combining involved_only=true with a non-involved category yields zeros (not Sam's personal spend).
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gid+"/spending?month=2026-12&involved_only=true&category=Shopping", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("involved+category spending status=%d body=%s", resp.StatusCode, string(body))
	}
	var invShop SpendingSummaryDTO
	_ = json.Unmarshal(body, &invShop)
	if invShop.GrossSpendMinor != 0 || invShop.ConfirmedRefundsMinor != 0 || invShop.NetSpendMinor != 0 || invShop.PendingRefundsMinor != 0 {
		t.Fatalf("expected zeros for Alex involved Shopping, got %+v", invShop)
	}

	// Verify Sam sees his personal + Sam+Eve + zero-Alex + Electric Deposit (Sam owes 6000) + Nov Hotel refund, and NOT Alex's personal or Eve+Alex.
	// Sam expenses: 3000 + 4000 + 5000 + 6000 = 18000
	// Sam confirmed refunds: 1000 + 800 + 1500 + 2000 = 5300
	// Sam net: 12700, Sam pending: 500
	resp, body = doRefundReq(t, ts, sessions, sam.ID, http.MethodGet, "/api/groups/"+gid+"/spending?month=2026-12&involved_only=true", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("sam involved spending status=%d body=%s", resp.StatusCode, string(body))
	}
	var samSum SpendingSummaryDTO
	_ = json.Unmarshal(body, &samSum)
	if samSum.GrossSpendMinor != 18000 || samSum.ConfirmedRefundsMinor != 5300 || samSum.NetSpendMinor != 12700 || samSum.PendingRefundsMinor != 500 {
		t.Fatalf("unexpected Sam involved spending: %+v", samSum)
	}
}

func assertSpendingItemsReconcile(t *testing.T, label string, s SpendingSummaryDTO) {
	t.Helper()
	var gross, confirmed, pending int64
	for _, it := range s.Items {
		switch it.Kind {
		case "expense":
			gross += it.AmountMinor
		case "refund":
			switch it.RefundStatus {
			case "confirmed":
				confirmed += it.AmountMinor
			case "pending":
				pending += it.AmountMinor
			default:
				t.Fatalf("%s: unexpected refund_status %q on item %+v", label, it.RefundStatus, it)
			}
		default:
			t.Fatalf("%s: unexpected item kind %q on item %+v", label, it.Kind, it)
		}
	}
	if gross != s.GrossSpendMinor {
		t.Fatalf("%s: items gross=%d != summary gross=%d (items=%+v)", label, gross, s.GrossSpendMinor, s.Items)
	}
	if confirmed != s.ConfirmedRefundsMinor {
		t.Fatalf("%s: items confirmed=%d != summary confirmed=%d (items=%+v)", label, confirmed, s.ConfirmedRefundsMinor, s.Items)
	}
	if gross-confirmed != s.NetSpendMinor {
		t.Fatalf("%s: items net=%d != summary net=%d", label, gross-confirmed, s.NetSpendMinor)
	}
	if pending != s.PendingRefundsMinor {
		t.Fatalf("%s: items pending=%d != summary pending=%d (items=%+v)", label, pending, s.PendingRefundsMinor, s.Items)
	}
	// Verify deterministic sorting: date DESC, created_at DESC, id DESC.
	for i := 1; i < len(s.Items); i++ {
		prev, curr := s.Items[i-1], s.Items[i]
		if prev.Date < curr.Date {
			t.Fatalf("%s: items not sorted by date DESC at %d: %s < %s", label, i, prev.Date, curr.Date)
		}
		if prev.Date == curr.Date && prev.CreatedAt < curr.CreatedAt {
			t.Fatalf("%s: items not sorted by created_at DESC at %d: %s < %s", label, i, prev.CreatedAt, curr.CreatedAt)
		}
		if prev.Date == curr.Date && prev.CreatedAt == curr.CreatedAt && prev.ID < curr.ID {
			t.Fatalf("%s: items not sorted by id DESC at %d: %s < %s", label, i, prev.ID, curr.ID)
		}
	}
}

func TestSpendingIncludeItemsReconciliation(t *testing.T) {
	ctx := context.Background()
	sqlDB := openTestDB(t)
	q := sqlc.New(sqlDB)
	sessions, err := auth.NewSessionManager([]byte("spending-items-test-secret-32b!!"), false)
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
			ID: id, Email: email, Name: name, CreatedAt: now,
		})
		if err != nil {
			t.Fatalf("create user %s: %v", name, err)
		}
		return u
	}
	alex := mkUser("u_alex_si", "alex-si@example.com", "Alex")
	sam := mkUser("u_sam_si", "sam-si@example.com", "Sam")
	eve := mkUser("u_eve_si", "eve-si@example.com", "Eve")

	resp, body := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups", map[string]any{
		"name":           "Spending Items Group",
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
	gid := grp.ID

	mustExp := func(actor string, payload map[string]any) ExpenseDetailDTO {
		t.Helper()
		r, b := doRefundReq(t, ts, sessions, actor, http.MethodPost, "/api/groups/"+gid+"/expenses", payload)
		if r.StatusCode != http.StatusCreated {
			t.Fatalf("create expense status=%d body=%s", r.StatusCode, string(b))
		}
		var out ExpenseDetailDTO
		if err := json.Unmarshal(b, &out); err != nil {
			t.Fatalf("decode expense: %v", err)
		}
		return out
	}
	mustRef := func(actor, expID string, payload map[string]any) RefundDTO {
		t.Helper()
		r, b := doRefundReq(t, ts, sessions, actor, http.MethodPost, "/api/groups/"+gid+"/expenses/"+expID+"/refunds", payload)
		if r.StatusCode != http.StatusCreated {
			t.Fatalf("create refund status=%d body=%s", r.StatusCode, string(b))
		}
		var out RefundDTO
		if err := json.Unmarshal(b, &out); err != nil {
			t.Fatalf("decode refund: %v", err)
		}
		return out
	}

	// 1. Alex+Sam Groceries #weekly ($100.00) with in-month confirmed ($25.00) and pending ($10.00) refunds.
	grocExp := mustExp(alex.ID, map[string]any{
		"payee":           "Trader Joe's",
		"description":     "Weekly groceries",
		"icon":            "🛒",
		"expense_date":    "2026-12-05",
		"amount_minor":    10000,
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"category":        "Groceries",
		"tags":            []string{"weekly"},
	})
	_ = mustRef(alex.ID, grocExp.ID, map[string]any{
		"description":  "Refund: Returned apples",
		"refund_date":  "2026-12-10",
		"mode":         "proportional",
		"status":       "confirmed",
		"amount_minor": 2500,
	})
	_ = mustRef(alex.ID, grocExp.ID, map[string]any{
		"description":  "Refund: Pending milk credit",
		"refund_date":  "2026-12-11",
		"mode":         "proportional",
		"status":       "pending",
		"amount_minor": 1000,
	})

	// 2. FX-converted Groceries #weekly #travel expense paid by Sam, split Sam+Alex: ¥5,000 -> $32.50 USD canonical.
	fxExp := mustExp(sam.ID, map[string]any{
		"payee":           "Tokyo Mart",
		"description":     "Snacks",
		"icon":            "🍱",
		"expense_date":    "2026-12-08",
		"amount_minor":    3250,
		"paid_by_user_id": sam.ID,
		"split_mode":      "equal",
		"participants":    []string{sam.ID, alex.ID},
		"category":        "Groceries",
		"tags":            []string{"weekly", "travel"},
	})
	if _, err := sqlDB.ExecContext(ctx,
		`UPDATE expenses SET original_amount_minor = 5000, original_currency = 'JPY', fx_rate = '0.0065', fx_rate_date = '2026-12-08', fx_source = 'manual' WHERE id = ?`,
		fxExp.ID,
	); err != nil {
		t.Fatalf("annotate fx expense: %v", err)
	}

	// 3. Cross-month parent (2026-11) Groceries #weekly, paid by Alex+Sam, confirmed refund ($15.00) in 2026-12.
	novExp := mustExp(alex.ID, map[string]any{
		"payee":           "Costco Nov",
		"expense_date":    "2026-11-20",
		"amount_minor":    8000,
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"category":        "Groceries",
		"tags":            []string{"weekly"},
	})
	novRef := mustRef(alex.ID, novExp.ID, map[string]any{
		"description":  "Refund: Nov bulk return",
		"refund_date":  "2026-12-15",
		"mode":         "proportional",
		"status":       "confirmed",
		"amount_minor": 1500,
	})

	// 4. Soft-deleted parent in 2026-12 Groceries #weekly (Sam+Eve only, NOT involving Alex) with an active confirmed refund ($7.00).
	delExp := mustExp(sam.ID, map[string]any{
		"payee":           "Deleted Market",
		"expense_date":    "2026-12-03",
		"amount_minor":    4000,
		"paid_by_user_id": sam.ID,
		"split_mode":      "equal",
		"participants":    []string{sam.ID, eve.ID},
		"category":        "Groceries",
		"tags":            []string{"weekly"},
	})
	delRef := mustRef(sam.ID, delExp.ID, map[string]any{
		"description":  "Refund: Active on deleted parent",
		"refund_date":  "2026-12-16",
		"mode":         "proportional",
		"status":       "confirmed",
		"amount_minor": 700,
	})
	if _, err := sqlDB.ExecContext(ctx, `UPDATE expenses SET deleted_at = ? WHERE id = ?`, now, delExp.ID); err != nil {
		t.Fatalf("soft-delete parent expense: %v", err)
	}

	// 5. Sam-only Groceries #other ($20.00) -> should be excluded by tag=weekly and by involved_only=true for Alex.
	_ = mustExp(sam.ID, map[string]any{
		"payee":           "Sam Solo",
		"expense_date":    "2026-12-02",
		"amount_minor":    2000,
		"paid_by_user_id": sam.ID,
		"split_mode":      "personal",
		"category":        "Groceries",
		"tags":            []string{"other"},
	})

	// Default call (no include_items) must omit items to keep default/MCP payloads compact.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gid+"/spending?month=2026-12&category=Groceries", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("default spending status=%d body=%s", resp.StatusCode, string(body))
	}
	if strings.Contains(string(body), `"items"`) {
		t.Fatalf("expected default spending payload to omit items, got body=%s", string(body))
	}

	getSummary := func(actor, query string) SpendingSummaryDTO {
		t.Helper()
		r, b := doRefundReq(t, ts, sessions, actor, http.MethodGet, "/api/groups/"+gid+"/spending?"+query, nil)
		if r.StatusCode != http.StatusOK {
			t.Fatalf("spending %s status=%d body=%s", query, r.StatusCode, string(b))
		}
		var s SpendingSummaryDTO
		if err := json.Unmarshal(b, &s); err != nil {
			t.Fatalf("decode spending %s: %v", query, err)
		}
		return s
	}

	// Combined category + tag (case-insensitive category, normalized #tag) for all group members.
	// Gross: 10000 + 3250 = 13250
	// Confirmed: 2500 + 1500 + 700 = 4700
	// Net: 8550
	// Pending: 1000
	allCatTag := getSummary(alex.ID, "month=2026-12&category=groceries&tag=%23WEEKLY&include_items=true")
	assertSpendingItemsReconcile(t, "all groceries+#weekly", allCatTag)
	if allCatTag.GrossSpendMinor != 13250 || allCatTag.ConfirmedRefundsMinor != 4700 || allCatTag.NetSpendMinor != 8550 || allCatTag.PendingRefundsMinor != 1000 {
		t.Fatalf("unexpected all groceries+#weekly summary: %+v", allCatTag)
	}
	if len(allCatTag.Items) != 6 {
		t.Fatalf("expected 6 items (2 expenses + 4 refunds), got %d: %+v", len(allCatTag.Items), allCatTag.Items)
	}

	var sawFX, sawCrossMonth, sawDeletedParent, sawGrocImpact bool
	for _, it := range allCatTag.Items {
		if it.ID == fxExp.ID {
			sawFX = true
			if it.AmountMinor != 3250 || it.OriginalAmountMinor == nil || *it.OriginalAmountMinor != 5000 || it.OriginalCurrency != "JPY" || it.FXRate != "0.0065" {
				t.Fatalf("unexpected FX item: %+v", it)
			}
			if it.PaidByName != "Sam" {
				t.Fatalf("expected FX paid_by_name=Sam, got %q", it.PaidByName)
			}
		}
		if it.ID == novRef.ID {
			sawCrossMonth = true
			if it.Kind != "refund" || it.ParentDate != "2026-11-20" || it.ParentDescription != "Costco Nov" || it.ParentDeleted {
				t.Fatalf("unexpected cross-month refund item: %+v", it)
			}
		}
		if it.ID == delRef.ID {
			sawDeletedParent = true
			if it.Kind != "refund" || !it.ParentDeleted || it.ParentDescription != "Deleted Market" {
				t.Fatalf("unexpected deleted-parent refund item: %+v", it)
			}
		}
		if it.ID == grocExp.ID {
			sawGrocImpact = true
			if it.ConfirmedRefundsMinor != 2500 || it.PendingRefundsMinor != 1000 {
				t.Fatalf("unexpected expense refund impact fields: %+v", it)
			}
		}
	}
	if !sawFX || !sawCrossMonth || !sawDeletedParent || !sawGrocImpact {
		t.Fatalf("missing expected items: fx=%v crossMonth=%v deletedParent=%v grocImpact=%v", sawFX, sawCrossMonth, sawDeletedParent, sawGrocImpact)
	}

	// Unauthenticated and non-member requests with include_items=true must be rejected.
	resp, _ = doRefundReq(t, ts, sessions, "", http.MethodGet, "/api/groups/"+gid+"/spending?month=2026-12&include_items=true", nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated spending include_items status=%d, want 401", resp.StatusCode)
	}
	outsider := mkUser("u_outsider_si", "outsider-si@example.com", "Outsider")
	resp, _ = doRefundReq(t, ts, sessions, outsider.ID, http.MethodGet, "/api/groups/"+gid+"/spending?month=2026-12&include_items=true", nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("non-member spending include_items status=%d, want 403", resp.StatusCode)
	}

	// Active uninvolved cross-month parent (2026-11, Sam+Eve only) with confirmed refund in 2026-12.
	novUninvolved := mustExp(sam.ID, map[string]any{
		"payee":           "Sam Eve Nov Hotel",
		"expense_date":    "2026-11-22",
		"amount_minor":    6000,
		"paid_by_user_id": sam.ID,
		"split_mode":      "equal",
		"participants":    []string{sam.ID, eve.ID},
		"category":        "Groceries",
		"tags":            []string{"weekly"},
	})
	novUninvolvedRef := mustRef(sam.ID, novUninvolved.ID, map[string]any{
		"description":  "Refund: Sam Eve hotel credit",
		"refund_date":  "2026-12-18",
		"mode":         "proportional",
		"status":       "confirmed",
		"amount_minor": 900,
	})

	// Same filter with involved_only=true for Alex: excludes Deleted Market refund AND active uninvolved Sam+Eve cross-month refund AND Sam Solo.
	// Gross: 10000 + 3250 = 13250
	// Confirmed: 2500 + 1500 = 4000
	// Net: 9250
	// Pending: 1000
	invCatTag := getSummary(alex.ID, "month=2026-12&category=Groceries&tag=weekly&involved_only=true&include_items=true")
	assertSpendingItemsReconcile(t, "alex involved groceries+#weekly", invCatTag)
	if invCatTag.GrossSpendMinor != 13250 || invCatTag.ConfirmedRefundsMinor != 4000 || invCatTag.NetSpendMinor != 9250 || invCatTag.PendingRefundsMinor != 1000 {
		t.Fatalf("unexpected Alex involved groceries+#weekly summary: %+v", invCatTag)
	}
	for _, it := range invCatTag.Items {
		if it.ID == delRef.ID || it.ParentDescription == "Deleted Market" {
			t.Fatalf("expected deleted Sam+Eve parent refund to be excluded for Alex involved_only=true, got %+v", it)
		}
		if it.ID == novUninvolvedRef.ID || it.ParentDescription == "Sam Eve Nov Hotel" || it.Description == "Refund: Sam Eve hotel credit" {
			t.Fatalf("expected uninvolved cross-month parent refund to be excluded for Alex involved_only=true, got %+v", it)
		}
		if it.Payee == "Sam Solo" {
			t.Fatalf("expected uninvolved active personal expense to be excluded for Alex involved_only=true, got %+v", it)
		}
	}

	// Unfiltered involved_only=true for Alex must also omit active uninvolved Sam Solo and Sam Eve hotel refund.
	invUnfiltered := getSummary(alex.ID, "month=2026-12&involved_only=true&include_items=true")
	assertSpendingItemsReconcile(t, "alex involved unfiltered", invUnfiltered)
	for _, it := range invUnfiltered.Items {
		if it.Payee == "Sam Solo" || it.ParentDescription == "Sam Eve Nov Hotel" || it.ID == novUninvolvedRef.ID || it.ID == delRef.ID {
			t.Fatalf("unexpected uninvolved item leaked into involved_only=true&include_items=true: %+v", it)
		}
	}

	// Tag-only filter (#travel) matches only the FX-converted Tokyo Mart expense.
	travelOnly := getSummary(alex.ID, "month=2026-12&tag=travel&include_items=true")
	assertSpendingItemsReconcile(t, "travel tag only", travelOnly)
	if len(travelOnly.Items) != 1 || travelOnly.Items[0].ID != fxExp.ID {
		t.Fatalf("expected only fxExp for #travel, got %+v", travelOnly.Items)
	}

	// Unfiltered month with include_items=true includes Sam Solo too (13250 + 2000 = 15250) and Sam Eve hotel refund (4700 + 900 = 5600).
	unfiltered := getSummary(alex.ID, "month=2026-12&include_items=true")
	assertSpendingItemsReconcile(t, "unfiltered month", unfiltered)
	if unfiltered.GrossSpendMinor != 15250 || unfiltered.ConfirmedRefundsMinor != 5600 || len(unfiltered.Items) != 8 {
		t.Fatalf("unexpected unfiltered summary: gross=%d confirmed=%d items=%d", unfiltered.GrossSpendMinor, unfiltered.ConfirmedRefundsMinor, len(unfiltered.Items))
	}

	// Empty match reconciles to zero.
	empty := getSummary(alex.ID, "month=2026-12&category=Pets&include_items=true")
	assertSpendingItemsReconcile(t, "empty category", empty)
	if empty.GrossSpendMinor != 0 || empty.NetSpendMinor != 0 || len(empty.Items) != 0 {
		t.Fatalf("expected empty summary for Pets, got %+v", empty)
	}
}

func TestSpendingTrendsAPI(t *testing.T) {
	ts, sessions, _, alex, sam, eve, _, _ := setupRefundAPITest(t)

	resp, body := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups", map[string]any{
		"name":           "Trends Group",
		"member_ids":     []string{sam.ID},
		"simplify_debts": false,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create group status=%d body=%s", resp.StatusCode, string(body))
	}
	var grp GroupDetailDTO
	if err := json.Unmarshal(body, &grp); err != nil {
		t.Fatalf("decode group: %v", err)
	}
	gid := grp.ID

	mustExp := func(actor string, payload map[string]any) ExpenseDetailDTO {
		t.Helper()
		r, b := doRefundReq(t, ts, sessions, actor, http.MethodPost, "/api/groups/"+gid+"/expenses", payload)
		if r.StatusCode != http.StatusCreated {
			t.Fatalf("create expense status=%d body=%s", r.StatusCode, string(b))
		}
		var out ExpenseDetailDTO
		if err := json.Unmarshal(b, &out); err != nil {
			t.Fatalf("decode expense: %v", err)
		}
		return out
	}
	mustRef := func(actor, expID string, payload map[string]any) RefundDTO {
		t.Helper()
		r, b := doRefundReq(t, ts, sessions, actor, http.MethodPost, "/api/groups/"+gid+"/expenses/"+expID+"/refunds", payload)
		if r.StatusCode != http.StatusCreated {
			t.Fatalf("create refund status=%d body=%s", r.StatusCode, string(b))
		}
		var out RefundDTO
		if err := json.Unmarshal(b, &out); err != nil {
			t.Fatalf("decode refund: %v", err)
		}
		return out
	}
	getTrends := func(actor, qs string) SpendingTrendsDTO {
		t.Helper()
		r, b := doRefundReq(t, ts, sessions, actor, http.MethodGet, "/api/groups/"+gid+"/spending/trends"+qs, nil)
		if r.StatusCode != http.StatusOK {
			t.Fatalf("GET trends%s status=%d body=%s", qs, r.StatusCode, string(b))
		}
		var out SpendingTrendsDTO
		if err := json.Unmarshal(b, &out); err != nil {
			t.Fatalf("decode trends%s: %v", qs, err)
		}
		return out
	}

	// Auth & membership checks.
	resp, _ = doRefundReq(t, ts, sessions, "", http.MethodGet, "/api/groups/"+gid+"/spending/trends?month=2026-01", nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauth trends status=%d want 401", resp.StatusCode)
	}
	resp, _ = doRefundReq(t, ts, sessions, eve.ID, http.MethodGet, "/api/groups/"+gid+"/spending/trends?month=2026-01", nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("non-member trends status=%d want 403", resp.StatusCode)
	}

	// 422 validation errors for bad month and out-of-range/invalid months.
	badQueries := []string{
		"",
		"?month=2026-13",
		"?month=2026-00",
		"?month=bad",
		"?month=2026-01&months=0",
		"?month=2026-01&months=-3",
		"?month=2026-01&months=13",
		"?month=2026-01&months=abc",
	}
	for _, qs := range badQueries {
		resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gid+"/spending/trends"+qs, nil)
		if resp.StatusCode != http.StatusUnprocessableEntity {
			t.Fatalf("trends%s status=%d want 422 body=%s", qs, resp.StatusCode, string(body))
		}
	}

	// Empty / all-zero 3M window returns all 3 months with zeros and no delta pct.
	empty := getTrends(alex.ID, "?month=2026-01")
	if empty.Months != 3 || len(empty.Points) != 3 {
		t.Fatalf("empty default trends = %+v, want 3 points", empty)
	}
	if empty.Points[0].Month != "2025-11" || empty.Points[1].Month != "2025-12" || empty.Points[2].Month != "2026-01" {
		t.Fatalf("year rollover months = %+v, want 2025-11..2026-01", empty.Points)
	}
	if empty.AverageNetSpendMinor != 0 || empty.DeltaVsPriorMinor == nil || *empty.DeltaVsPriorMinor != 0 || empty.DeltaVsPriorPct != nil {
		t.Fatalf("unexpected empty summary: %+v", empty)
	}

	// Seed multi-month data spanning 2025-10 through 2026-01 (with 2025-09, 2025-10 empty except 2025-08).
	// 2025-08: Groceries $40.00 (Alex+Sam)
	_ = mustExp(alex.ID, map[string]any{
		"payee":           "Aug Market",
		"expense_date":    "2025-08-15",
		"amount_minor":    4000,
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"category":        "Groceries",
		"tags":            []string{"weekly"},
	})
	// 2025-11: Groceries $100.00 (Alex+Sam, #weekly) -> net 10000
	novExp := mustExp(alex.ID, map[string]any{
		"payee":           "Nov Market",
		"expense_date":    "2025-11-10",
		"amount_minor":    10000,
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"category":        "Groceries",
		"tags":            []string{"weekly"},
	})
	// Deleted expense in 2025-11 must be excluded.
	delExp := mustExp(alex.ID, map[string]any{
		"payee":           "Deleted Order",
		"expense_date":    "2025-11-12",
		"amount_minor":    9900,
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"category":        "Groceries",
		"tags":            []string{"weekly"},
	})
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodDelete, "/api/groups/"+gid+"/expenses/"+delExp.ID, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("delete expense status=%d body=%s", resp.StatusCode, string(body))
	}

	// 2025-12: Sam personal Dining $80.00 (#solo) -> excluded when involved_only=true for Alex.
	_ = mustExp(sam.ID, map[string]any{
		"payee":           "Sam Solo Dinner",
		"expense_date":    "2025-12-05",
		"amount_minor":    8000,
		"paid_by_user_id": sam.ID,
		"split_mode":      "personal",
		"category":        "Dining",
		"tags":            []string{"solo"},
	})
	// 2025-12: Confirmed refund $20.00 linked to Nov Groceries (reduces Dec net spend!).
	_ = mustRef(alex.ID, novExp.ID, map[string]any{
		"refund_date":  "2025-12-20",
		"mode":         "proportional",
		"status":       "confirmed",
		"amount_minor": 2000,
	})
	// 2026-01: Groceries $120.00 (Alex+Sam, #weekly) plus $15.00 pending refund (excluded from net) and $10.00 confirmed refund.
	janExp := mustExp(alex.ID, map[string]any{
		"payee":           "Jan Market",
		"expense_date":    "2026-01-04",
		"amount_minor":    12000,
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"category":        "Groceries",
		"tags":            []string{"weekly"},
	})
	_ = mustRef(alex.ID, janExp.ID, map[string]any{
		"refund_date":  "2026-01-06",
		"mode":         "proportional",
		"status":       "pending",
		"amount_minor": 1500,
	})
	_ = mustRef(alex.ID, janExp.ID, map[string]any{
		"refund_date":  "2026-01-07",
		"mode":         "proportional",
		"status":       "confirmed",
		"amount_minor": 1000,
	})

	// 3M ending 2026-01 (default all-group):
	// 2025-11: gross=10000 confirmed=0    net=10000 pending=0
	// 2025-12: gross=8000  confirmed=2000 net=6000  pending=0
	// 2026-01: gross=12000 confirmed=1000 net=11000 pending=1500
	// Average: (10000+6000+11000)/3 = 9000
	// Delta vs prior: 11000 - 6000 = +5000 (+83.3%)
	t3 := getTrends(alex.ID, "?month=2026-01&months=3")
	if t3.Months != 3 || len(t3.Points) != 3 {
		t.Fatalf("t3 unexpected len: %+v", t3)
	}
	want3 := []SpendingTrendPointDTO{
		{Month: "2025-11", GrossSpendMinor: 10000, ConfirmedRefundsMinor: 0, NetSpendMinor: 10000, PendingRefundsMinor: 0},
		{Month: "2025-12", GrossSpendMinor: 8000, ConfirmedRefundsMinor: 2000, NetSpendMinor: 6000, PendingRefundsMinor: 0},
		{Month: "2026-01", GrossSpendMinor: 12000, ConfirmedRefundsMinor: 1000, NetSpendMinor: 11000, PendingRefundsMinor: 1500},
	}
	for i, w := range want3 {
		if t3.Points[i] != w {
			t.Fatalf("t3 point[%d] = %+v, want %+v", i, t3.Points[i], w)
		}
	}
	if t3.AverageNetSpendMinor != 9000 {
		t.Fatalf("t3 avg = %d, want 9000", t3.AverageNetSpendMinor)
	}
	if t3.DeltaVsPriorMinor == nil || *t3.DeltaVsPriorMinor != 5000 {
		t.Fatalf("t3 delta minor = %v, want 5000", t3.DeltaVsPriorMinor)
	}
	if t3.DeltaVsPriorPct == nil || *t3.DeltaVsPriorPct != 83.3 {
		t.Fatalf("t3 delta pct = %v, want 83.3", t3.DeltaVsPriorPct)
	}

	// Category filter (case-insensitive) + tag filter:
	// 2025-11: net=10000, 2025-12: gross=0 confirmed=2000 net=-2000 (cross-month refund!), 2026-01: net=11000
	// Average: (10000 - 2000 + 11000)/3 = 19000/3 = 6333.33 -> 6333
	// Delta: 11000 - (-2000) = 13000; prior <= 0 so DeltaVsPriorPct must be nil!
	tCat := getTrends(alex.ID, "?month=2026-01&months=3&category=groceries&tag=WEEKLY")
	if tCat.ActiveCategory != "Groceries" || tCat.ActiveTag != "weekly" {
		t.Fatalf("tCat filters = cat:%q tag:%q, want Groceries/weekly", tCat.ActiveCategory, tCat.ActiveTag)
	}
	if tCat.Points[1].NetSpendMinor != -2000 {
		t.Fatalf("tCat 2025-12 net = %d, want -2000", tCat.Points[1].NetSpendMinor)
	}
	if tCat.AverageNetSpendMinor != 6333 {
		t.Fatalf("tCat avg = %d, want 6333", tCat.AverageNetSpendMinor)
	}
	if tCat.DeltaVsPriorMinor == nil || *tCat.DeltaVsPriorMinor != 13000 {
		t.Fatalf("tCat delta = %v, want 13000", tCat.DeltaVsPriorMinor)
	}
	if tCat.DeltaVsPriorPct != nil {
		t.Fatalf("tCat delta pct = %v, want nil when prior <= 0", *tCat.DeltaVsPriorPct)
	}

	// involved_only=true excludes Sam's solo $80 expense in 2025-12 for Alex.
	tInv := getTrends(alex.ID, "?month=2026-01&months=3&involved_only=true")
	if !tInv.InvolvedOnly || tInv.Points[1].GrossSpendMinor != 0 || tInv.Points[1].NetSpendMinor != -2000 {
		t.Fatalf("tInv unexpected: %+v", tInv)
	}

	// 6M ending 2026-01 includes sparse months 2025-09 & 2025-10 with zeros and 2025-08 with 4000.
	t6 := getTrends(alex.ID, "?month=2026-01&months=6")
	if len(t6.Points) != 6 || t6.Points[0].Month != "2025-08" || t6.Points[0].NetSpendMinor != 4000 ||
		t6.Points[1].Month != "2025-09" || t6.Points[1].NetSpendMinor != 0 ||
		t6.Points[2].Month != "2025-10" || t6.Points[2].NetSpendMinor != 0 {
		t.Fatalf("t6 unexpected points: %+v", t6.Points)
	}
	// Sum over 6M: 4000 + 0 + 0 + 10000 + 6000 + 11000 = 31000 / 6 = 5166.666 -> 5167 (half away from zero).
	if t6.AverageNetSpendMinor != 5167 {
		t.Fatalf("t6 avg = %d, want 5167", t6.AverageNetSpendMinor)
	}

	// 12M window returns 12 chronological months ending 2026-01 (starts 2025-02).
	t12 := getTrends(alex.ID, "?month=2026-01&months=12")
	if len(t12.Points) != 12 || t12.Points[0].Month != "2025-02" || t12.Points[11].Month != "2026-01" {
		t.Fatalf("t12 unexpected bounds: len=%d first=%s last=%s", len(t12.Points), t12.Points[0].Month, t12.Points[len(t12.Points)-1].Month)
	}

	// 1M window omits delta fields.
	t1 := getTrends(alex.ID, "?month=2026-01&months=1")
	if len(t1.Points) != 1 || t1.AverageNetSpendMinor != 11000 || t1.DeltaVsPriorMinor != nil || t1.DeltaVsPriorPct != nil {
		t.Fatalf("t1 unexpected: %+v", t1)
	}

	// Parity check: /spending/trends point for 2026-01 matches GET /spending?month=2026-01 identically.
	for _, extraQS := range []string{"", "&involved_only=true", "&category=groceries&tag=WEEKLY"} {
		resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gid+"/spending?month=2026-01"+extraQS, nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET spending%s status=%d body=%s", extraQS, resp.StatusCode, string(body))
		}
		var sum SpendingSummaryDTO
		if err := json.Unmarshal(body, &sum); err != nil {
			t.Fatalf("decode spending%s: %v", extraQS, err)
		}
		tr := getTrends(alex.ID, "?month=2026-01&months=3"+extraQS)
		last := tr.Points[len(tr.Points)-1]
		if last.GrossSpendMinor != sum.GrossSpendMinor ||
			last.ConfirmedRefundsMinor != sum.ConfirmedRefundsMinor ||
			last.NetSpendMinor != sum.NetSpendMinor ||
			last.PendingRefundsMinor != sum.PendingRefundsMinor ||
			tr.ActiveCategory != sum.ActiveCategory ||
			tr.ActiveTag != sum.ActiveTag ||
			tr.InvolvedOnly != sum.InvolvedOnly {
			t.Fatalf("parity mismatch for %q: trend=%+v summary=%+v", extraQS, tr, sum)
		}
	}

	// prior == 0 && curr > 0 omits delta_vs_prior_pct (no division by zero).
	// Using 2025-10 (0) -> 2025-11 (10000) in a 2M window ending 2025-11.
	tPriorZero := getTrends(alex.ID, "?month=2025-11&months=2")
	if tPriorZero.Points[0].NetSpendMinor != 0 || tPriorZero.Points[1].NetSpendMinor != 10000 {
		t.Fatalf("tPriorZero points = %+v, want [0, 10000]", tPriorZero.Points)
	}
	if tPriorZero.DeltaVsPriorMinor == nil || *tPriorZero.DeltaVsPriorMinor != 10000 {
		t.Fatalf("tPriorZero delta minor = %v, want 10000", tPriorZero.DeltaVsPriorMinor)
	}
	if tPriorZero.DeltaVsPriorPct != nil {
		t.Fatalf("tPriorZero delta pct = %v, want nil when prior == 0", *tPriorZero.DeltaVsPriorPct)
	}

	// Leap-year rollover: 2024-03 with months=3 returns 2024-01, 2024-02, 2024-03.
	tLeap := getTrends(alex.ID, "?month=2024-03&months=3")
	if len(tLeap.Points) != 3 ||
		tLeap.Points[0].Month != "2024-01" ||
		tLeap.Points[1].Month != "2024-02" ||
		tLeap.Points[2].Month != "2024-03" {
		t.Fatalf("leap-year rollover points = %+v, want 2024-01..2024-03", tLeap.Points)
	}

	// Negative half-away-from-zero average rounding:
	// 2025-10: 0, 2025-11: -1000, 2025-12: -1001 => sum=-2001, 2M window avg = -2001/2 = -1000.5 -> -1001.
	// Using a fresh group so earlier expenses do not affect the sum.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups", map[string]any{
		"name":           "Negative Avg Group",
		"member_ids":     []string{sam.ID},
		"simplify_debts": false,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create neg group status=%d body=%s", resp.StatusCode, string(body))
	}
	var negGrp GroupDetailDTO
	if err := json.Unmarshal(body, &negGrp); err != nil {
		t.Fatalf("decode negGrp: %v", err)
	}
	negExpResp, negExpBody := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+negGrp.ID+"/expenses", map[string]any{
		"payee":           "Old Purchase",
		"expense_date":    "2025-09-10",
		"amount_minor":    5000,
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"category":        "Shopping",
	})
	if negExpResp.StatusCode != http.StatusCreated {
		t.Fatalf("create negExp status=%d body=%s", negExpResp.StatusCode, string(negExpBody))
	}
	var negExp ExpenseDetailDTO
	if err := json.Unmarshal(negExpBody, &negExp); err != nil {
		t.Fatalf("decode negExp: %v", err)
	}
	for _, refPayload := range []map[string]any{
		{"refund_date": "2025-11-10", "mode": "proportional", "status": "confirmed", "amount_minor": 1000},
		{"refund_date": "2025-12-10", "mode": "proportional", "status": "confirmed", "amount_minor": 1001},
	} {
		rr, rb := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+negGrp.ID+"/expenses/"+negExp.ID+"/refunds", refPayload)
		if rr.StatusCode != http.StatusCreated {
			t.Fatalf("create neg refund status=%d body=%s", rr.StatusCode, string(rb))
		}
	}
	nr, nb := doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+negGrp.ID+"/spending/trends?month=2025-12&months=2", nil)
	if nr.StatusCode != http.StatusOK {
		t.Fatalf("GET neg trends status=%d body=%s", nr.StatusCode, string(nb))
	}
	var negTrends SpendingTrendsDTO
	if err := json.Unmarshal(nb, &negTrends); err != nil {
		t.Fatalf("decode negTrends: %v", err)
	}
	if negTrends.AverageNetSpendMinor != -1001 {
		t.Fatalf("negTrends avg = %d, want -1001 (half away from zero)", negTrends.AverageNetSpendMinor)
	}
}

func TestSpendingUntaggedBucketAndFilter(t *testing.T) {
	ts, sessions, _, alex, sam, _, gid, _ := setupRefundAPITest(t)

	mustExp := func(actor string, payload map[string]any) ExpenseDetailDTO {
		t.Helper()
		resp, body := doRefundReq(t, ts, sessions, actor, http.MethodPost, "/api/groups/"+gid+"/expenses", payload)
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("create expense status=%d body=%s", resp.StatusCode, string(body))
		}
		var out ExpenseDetailDTO
		if err := json.Unmarshal(body, &out); err != nil {
			t.Fatalf("decode expense: %v", err)
		}
		return out
	}
	mustRef := func(actor, expID string, payload map[string]any) {
		t.Helper()
		resp, body := doRefundReq(t, ts, sessions, actor, http.MethodPost, "/api/groups/"+gid+"/expenses/"+expID+"/refunds", payload)
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("create refund status=%d body=%s", resp.StatusCode, string(body))
		}
	}

	// Real user tag literally named "no tag" (normalizes to "no-tag") must never collide with untagged.
	_ = mustExp(alex.ID, map[string]any{
		"payee":           "No Tag Cafe",
		"expense_date":    "2026-12-01",
		"amount_minor":    3000,
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"category":        "Dining",
		"tags":            []string{"no tag"},
	})
	_ = mustExp(alex.ID, map[string]any{
		"payee":           "Weekly Market",
		"expense_date":    "2026-12-02",
		"amount_minor":    4000,
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"category":        "Groceries",
		"tags":            []string{"weekly"},
	})
	// Untagged expense in 2026-12 involving Alex & Sam ($50) with $10 confirmed + $5 pending refund.
	untaggedDec := mustExp(alex.ID, map[string]any{
		"payee":           "Untagged Grocery Run",
		"expense_date":    "2026-12-05",
		"amount_minor":    5000,
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"category":        "Groceries",
		"tags":            []string{},
	})
	mustRef(alex.ID, untaggedDec.ID, map[string]any{
		"refund_date":  "2026-12-06",
		"mode":         "proportional",
		"status":       "confirmed",
		"amount_minor": 1000,
	})
	mustRef(alex.ID, untaggedDec.ID, map[string]any{
		"refund_date":  "2026-12-07",
		"mode":         "proportional",
		"status":       "pending",
		"amount_minor": 500,
	})
	// Untagged personal expense by Sam only ($15, Shopping) in 2026-12.
	_ = mustExp(sam.ID, map[string]any{
		"payee":           "Sam Untagged Solo",
		"expense_date":    "2026-12-08",
		"amount_minor":    1500,
		"paid_by_user_id": sam.ID,
		"split_mode":      "personal",
		"category":        "Shopping",
	})
	// Untagged expense in 2026-11 ($20, Utilities) + cross-month confirmed refund in 2026-12 ($8).
	untaggedNov := mustExp(alex.ID, map[string]any{
		"payee":           "Nov Untag Utility",
		"expense_date":    "2026-11-10",
		"amount_minor":    2000,
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"category":        "Utilities",
	})
	mustRef(alex.ID, untaggedNov.ID, map[string]any{
		"refund_date":  "2026-12-10",
		"mode":         "proportional",
		"status":       "confirmed",
		"amount_minor": 800,
	})
	// Month with ONLY tagged expenses (2026-10).
	_ = mustExp(alex.ID, map[string]any{
		"payee":           "Oct Tagged Only",
		"expense_date":    "2026-10-15",
		"amount_minor":    2500,
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"category":        "Dining",
		"tags":            []string{"autumn"},
	})
	// Month where Alex only has tagged, Sam has untagged (2026-09).
	_ = mustExp(alex.ID, map[string]any{
		"payee":           "Sep Alex Tagged",
		"expense_date":    "2026-09-03",
		"amount_minor":    1000,
		"paid_by_user_id": alex.ID,
		"split_mode":      "personal",
		"category":        "Dining",
		"tags":            []string{"sep-tag"},
	})
	_ = mustExp(sam.ID, map[string]any{
		"payee":           "Sep Sam Untagged",
		"expense_date":    "2026-09-04",
		"amount_minor":    1200,
		"paid_by_user_id": sam.ID,
		"split_mode":      "personal",
		"category":        "Shopping",
	})

	// 1. Unfiltered 2026-12 summary: available_tags has only real tags; by_tag ends with untagged bucket.
	resp, body := doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gid+"/spending?month=2026-12", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET spending status=%d body=%s", resp.StatusCode, string(body))
	}
	var allSum SpendingSummaryDTO
	if err := json.Unmarshal(body, &allSum); err != nil {
		t.Fatalf("decode allSum: %v", err)
	}
	if !allSum.HasUntagged {
		t.Fatalf("expected has_untagged=true, got false")
	}
	if allSum.ActiveUntagged {
		t.Fatalf("expected active_untagged=false when unfiltered")
	}
	if !slices.Equal(allSum.AvailableTags, []string{"no-tag", "weekly"}) {
		t.Fatalf("available_tags = %v, want [no-tag weekly]", allSum.AvailableTags)
	}
	if len(allSum.ByTag) != 3 {
		t.Fatalf("by_tag len = %d, want 3: %+v", len(allSum.ByTag), allSum.ByTag)
	}
	if allSum.ByTag[0].Tag != "no-tag" || allSum.ByTag[0].Untagged || allSum.ByTag[0].NetSpendMinor != 3000 {
		t.Fatalf("unexpected by_tag[0]: %+v", allSum.ByTag[0])
	}
	if allSum.ByTag[1].Tag != "weekly" || allSum.ByTag[1].Untagged || allSum.ByTag[1].NetSpendMinor != 4000 {
		t.Fatalf("unexpected by_tag[1]: %+v", allSum.ByTag[1])
	}
	untaggedRow := allSum.ByTag[2]
	if !untaggedRow.Untagged || untaggedRow.Tag != "No tag" || untaggedRow.GrossSpendMinor != 6500 || untaggedRow.ConfirmedRefundsMinor != 1800 || untaggedRow.NetSpendMinor != 4700 || untaggedRow.PendingRefundsMinor != 500 {
		t.Fatalf("unexpected untagged by_tag[2]: %+v", untaggedRow)
	}

	// 2. Filtering ?untagged=true&include_items=true excludes real tags including "no-tag".
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gid+"/spending?month=2026-12&untagged=true&include_items=true", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET untagged spending status=%d body=%s", resp.StatusCode, string(body))
	}
	var untSum SpendingSummaryDTO
	if err := json.Unmarshal(body, &untSum); err != nil {
		t.Fatalf("decode untSum: %v", err)
	}
	if !untSum.ActiveUntagged || untSum.ActiveTag != "" || !untSum.HasUntagged {
		t.Fatalf("unexpected filter flags on untSum: %+v", untSum)
	}
	if !slices.Equal(untSum.AvailableTags, []string{"no-tag", "weekly"}) {
		t.Fatalf("available_tags mutated while filtered: %v", untSum.AvailableTags)
	}
	if untSum.GrossSpendMinor != 6500 || untSum.ConfirmedRefundsMinor != 1800 || untSum.NetSpendMinor != 4700 || untSum.PendingRefundsMinor != 500 {
		t.Fatalf("unexpected untagged totals: %+v", untSum)
	}
	if len(untSum.ByTag) != 1 || !untSum.ByTag[0].Untagged {
		t.Fatalf("expected only untagged row in by_tag, got %+v", untSum.ByTag)
	}
	if len(untSum.Items) != 5 {
		t.Fatalf("expected 5 untagged items (2 exp + 3 ref), got %d: %+v", len(untSum.Items), untSum.Items)
	}
	for _, it := range untSum.Items {
		if len(it.Tags) != 0 {
			t.Fatalf("found tagged item in untagged filter: %+v", it)
		}
	}

	// 3. Filtering ?tag=no-tag returns ONLY the real "no-tag" expense, NOT untagged items.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gid+"/spending?month=2026-12&tag=no-tag&include_items=true", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET tag=no-tag status=%d body=%s", resp.StatusCode, string(body))
	}
	var noTagReal SpendingSummaryDTO
	if err := json.Unmarshal(body, &noTagReal); err != nil {
		t.Fatalf("decode noTagReal: %v", err)
	}
	if noTagReal.ActiveUntagged || noTagReal.ActiveTag != "no-tag" || !noTagReal.HasUntagged {
		t.Fatalf("unexpected no-tag flags: %+v", noTagReal)
	}
	if noTagReal.GrossSpendMinor != 3000 || noTagReal.NetSpendMinor != 3000 || len(noTagReal.Items) != 1 || noTagReal.Items[0].Payee != "No Tag Cafe" {
		t.Fatalf("real tag no-tag collided with untagged: %+v", noTagReal)
	}

	// 4. Combining category + untagged=true intersects cleanly.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gid+"/spending?month=2026-12&category=Groceries&untagged=true&include_items=true", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET category+untagged status=%d body=%s", resp.StatusCode, string(body))
	}
	var grocUnt SpendingSummaryDTO
	_ = json.Unmarshal(body, &grocUnt)
	if grocUnt.GrossSpendMinor != 5000 || grocUnt.ConfirmedRefundsMinor != 1000 || grocUnt.NetSpendMinor != 4000 || grocUnt.PendingRefundsMinor != 500 {
		t.Fatalf("unexpected Groceries+untagged totals: %+v", grocUnt)
	}

	// 5. Mutual exclusion: tag + untagged=true returns 422 on both spending and trends.
	for _, path := range []string{
		"/api/groups/" + gid + "/spending?month=2026-12&tag=weekly&untagged=true",
		"/api/groups/" + gid + "/spending?month=2026-12&tag=no-tag&untagged=true",
		"/api/groups/" + gid + "/spending/trends?month=2026-12&months=2&tag=weekly&untagged=true",
	} {
		resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, path, nil)
		if resp.StatusCode != http.StatusUnprocessableEntity {
			t.Fatalf("%s status=%d want 422 body=%s", path, resp.StatusCode, string(body))
		}
	}

	// 6. Spending trends with ?untagged=true returns only untagged monthly net spend.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gid+"/spending/trends?month=2026-12&months=2&untagged=true", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET trends untagged status=%d body=%s", resp.StatusCode, string(body))
	}
	var untTrends SpendingTrendsDTO
	if err := json.Unmarshal(body, &untTrends); err != nil {
		t.Fatalf("decode untTrends: %v", err)
	}
	if !untTrends.ActiveUntagged || untTrends.ActiveTag != "" {
		t.Fatalf("unexpected trends flags: %+v", untTrends)
	}
	if len(untTrends.Points) != 2 || untTrends.Points[0].NetSpendMinor != 2000 || untTrends.Points[1].NetSpendMinor != 4700 {
		t.Fatalf("unexpected untagged trends points: %+v", untTrends.Points)
	}

	// 7. Tagged-only month has has_untagged=false and empty untagged filter result.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gid+"/spending?month=2026-10", nil)
	var octSum SpendingSummaryDTO
	_ = json.Unmarshal(body, &octSum)
	if octSum.HasUntagged || len(octSum.ByTag) != 1 || octSum.ByTag[0].Untagged {
		t.Fatalf("expected no untagged in Oct: %+v", octSum)
	}
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gid+"/spending?month=2026-10&untagged=true", nil)
	var octUnt SpendingSummaryDTO
	_ = json.Unmarshal(body, &octUnt)
	if octUnt.NetSpendMinor != 0 || len(octUnt.ByTag) != 0 || octUnt.HasUntagged {
		t.Fatalf("expected zeros for untagged Oct: %+v", octUnt)
	}

	// 8. involved_only=true scopes has_untagged to caller involvement.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gid+"/spending?month=2026-09&involved_only=true", nil)
	var sepInv SpendingSummaryDTO
	_ = json.Unmarshal(body, &sepInv)
	if sepInv.HasUntagged || len(sepInv.ByTag) != 1 || sepInv.ByTag[0].Tag != "sep-tag" {
		t.Fatalf("expected Alex Sep involved to have no untagged: %+v", sepInv)
	}
}

func TestSpendingPeriodBreakoutsAndScopeAPI(t *testing.T) {
	ts, sessions, _, alex, sam, _, _, _ := setupRefundAPITest(t)

	resp, body := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups", map[string]any{
		"name":           "Period Breakouts",
		"member_ids":     []string{sam.ID},
		"simplify_debts": false,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create group status=%d body=%s", resp.StatusCode, string(body))
	}
	var grp GroupDetailDTO
	if err := json.Unmarshal(body, &grp); err != nil {
		t.Fatalf("decode group: %v", err)
	}
	gid := grp.ID

	mustExp := func(actor string, payload map[string]any) ExpenseDetailDTO {
		t.Helper()
		r, b := doRefundReq(t, ts, sessions, actor, http.MethodPost, "/api/groups/"+gid+"/expenses", payload)
		if r.StatusCode != http.StatusCreated {
			t.Fatalf("create expense status=%d body=%s", r.StatusCode, string(b))
		}
		var out ExpenseDetailDTO
		if err := json.Unmarshal(b, &out); err != nil {
			t.Fatalf("decode expense: %v", err)
		}
		return out
	}
	mustRef := func(actor, expID string, payload map[string]any) RefundDTO {
		t.Helper()
		r, b := doRefundReq(t, ts, sessions, actor, http.MethodPost, "/api/groups/"+gid+"/expenses/"+expID+"/refunds", payload)
		if r.StatusCode != http.StatusCreated {
			t.Fatalf("create refund status=%d body=%s", r.StatusCode, string(b))
		}
		var out RefundDTO
		if err := json.Unmarshal(b, &out); err != nil {
			t.Fatalf("decode refund: %v", err)
		}
		return out
	}
	getSpending := func(actor, query string) SpendingSummaryDTO {
		t.Helper()
		r, b := doRefundReq(t, ts, sessions, actor, http.MethodGet, "/api/groups/"+gid+"/spending"+query, nil)
		if r.StatusCode != http.StatusOK {
			t.Fatalf("GET spending%s status=%d body=%s", query, r.StatusCode, string(b))
		}
		var out SpendingSummaryDTO
		if err := json.Unmarshal(b, &out); err != nil {
			t.Fatalf("decode spending%s: %v", query, err)
		}
		return out
	}

	// Validation: invalid period / quarter / year / scope / trend_months -> 400; invalid month -> 422.
	for _, bad := range []string{
		"?period=decade",
		"?period=quarter&quarter=2026-Q5",
		"?period=quarter&quarter=2026-12",
		"?period=quarter&quarter=0000-Q1",
		"?period=year&year=26",
		"?period=year&year=0000",
		"?period=month&month=2026-12&scope=personal",
		"?period=month&month=2026-12&trend_months=0",
		"?period=month&month=2026-12&trend_months=13",
		"?period=month&month=2026-12&trend_months=-1",
	} {
		r, b := doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gid+"/spending"+bad, nil)
		if r.StatusCode != http.StatusBadRequest {
			t.Fatalf("GET spending%s status=%d want 400 body=%s", bad, r.StatusCode, string(b))
		}
	}
	for _, n := range []int{1, 12} {
		s := getSpending(alex.ID, fmt.Sprintf("?period=month&month=2026-12&trend_months=%d", n))
		if len(s.Trends) != n {
			t.Fatalf("trend_months=%d got %d buckets", n, len(s.Trends))
		}
	}
	r, b := doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gid+"/spending?period=month&month=2026-13", nil)
	if r.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("invalid month status=%d want 422 body=%s", r.StatusCode, string(b))
	}

	// Seed multi-year ledger data:
	// 2024-06-15: Travel $200.00 (equal 50/50 -> Alex 10000, Sam 10000), tag "summer"
	mustExp(alex.ID, map[string]any{
		"description":     "2024 Flight",
		"amount_minor":    20000,
		"expense_date":    "2024-06-15",
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"category":        "Travel",
		"tags":            []string{"summer"},
	})
	// 2025-12-20: Shopping $80.00 (equal -> Alex 4000, Sam 4000), tag "winter"
	exp2025 := mustExp(alex.ID, map[string]any{
		"description":     "2025 Winter Coat",
		"amount_minor":    8000,
		"expense_date":    "2025-12-20",
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"category":        "Shopping",
		"tags":            []string{"winter"},
	})
	// Cross-period confirmed refund on 2026-01-10 for $20.00 (equal credit -> Alex 1000, Sam 1000)
	mustRef(alex.ID, exp2025.ID, map[string]any{
		"description":         "Coat partial refund",
		"refund_date":         "2026-01-10",
		"mode":                "custom",
		"status":              "confirmed",
		"received_by_user_id": alex.ID,
		"amount_minor":        2000,
		"custom_credits":      map[string]int64{alex.ID: 1000, sam.ID: 1000},
	})
	// 2026-10-05 (Q4): Groceries $100.00 (exact 60/40 -> Alex 6000, Sam 4000), tag "weekly"
	expOct := mustExp(alex.ID, map[string]any{
		"description":     "October Groceries",
		"amount_minor":    10000,
		"expense_date":    "2026-10-05",
		"paid_by_user_id": alex.ID,
		"split_mode":      "exact",
		"exact_minor":     map[string]int64{alex.ID: 6000, sam.ID: 4000},
		"category":        "Groceries",
		"tags":            []string{"weekly"},
	})
	// CRITICAL: Refund received by SAM (received_by_user_id: sam.ID), NOT Alex,
	// with custom credits {alex: 1500, sam: 1000}.
	// Alex's my_share MUST drop by CreditedByUser[alex] = 1500 (NOT RefundUserNet = -1500 or 0)!
	// Sam's my_share MUST drop by CreditedByUser[sam] = 1000 (NOT RefundUserNet = 1500)!
	mustRef(sam.ID, expOct.ID, map[string]any{
		"description":         "Damaged produce credit",
		"refund_date":         "2026-11-02",
		"mode":                "custom",
		"status":              "confirmed",
		"received_by_user_id": sam.ID,
		"amount_minor":        2500,
		"custom_credits":      map[string]int64{alex.ID: 1500, sam.ID: 1000},
	})
	// Pending refund in Q4 (2026-12-03): $10.00 (equal -> Alex 500, Sam 500)
	mustRef(alex.ID, expOct.ID, map[string]any{
		"description":         "Pending bottle return",
		"refund_date":         "2026-12-03",
		"mode":                "custom",
		"status":              "pending",
		"received_by_user_id": alex.ID,
		"amount_minor":        1000,
		"custom_credits":      map[string]int64{alex.ID: 500, sam.ID: 500},
	})
	// 2026-12-12 (Q4): Sam's personal expense $50.00 (Sam owes 5000, Alex owes 0)
	mustExp(sam.ID, map[string]any{
		"description":     "Sam Headphones",
		"amount_minor":    5000,
		"expense_date":    "2026-12-12",
		"paid_by_user_id": sam.ID,
		"split_mode":      "exact",
		"exact_minor":     map[string]int64{sam.ID: 5000},
		"category":        "Shopping",
		"tags":            []string{"personal"},
	})

	// 1. Month period (backward compatible ?month=2026-11 with trends).
	nov := getSpending(alex.ID, "?month=2026-11&trend_months=3")
	if nov.Period != "month" || nov.Scope != "group" || nov.Month != "2026-11" || nov.PeriodLabel != "November 2026" {
		t.Fatalf("unexpected nov metadata: %+v", nov)
	}
	if nov.FromDate != "2026-11-01" || nov.ToDate != "2026-11-30" {
		t.Fatalf("unexpected nov bounds: %s..%s", nov.FromDate, nov.ToDate)
	}
	if nov.GrossSpendMinor != 0 || nov.ConfirmedRefundsMinor != 2500 || nov.NetSpendMinor != -2500 {
		t.Fatalf("unexpected nov group totals: %+v", nov)
	}
	if len(nov.Trends) != 3 || nov.Trends[0].Key != "2026-09" || nov.Trends[1].Key != "2026-10" || nov.Trends[2].Key != "2026-11" || !nov.Trends[2].IsActive {
		t.Fatalf("unexpected nov trends: %+v", nov.Trends)
	}
	if nov.Trends[1].NetSpendMinor != 10000 || nov.Trends[2].NetSpendMinor != -2500 {
		t.Fatalf("unexpected nov trend values: %+v", nov.Trends)
	}

	// 2. Quarter period (2026-Q4): group vs my_share!
	// Group Q4: gross = 10000 + 5000 = 15000, confirmed = 2500, net = 12500, pending = 1000
	q4Group := getSpending(alex.ID, "?period=quarter&quarter=2026-Q4&scope=group&include_items=true")
	if q4Group.Period != "quarter" || q4Group.Month != "2026-Q4" || q4Group.PeriodLabel != "Q4 2026" || q4Group.FromDate != "2026-10-01" || q4Group.ToDate != "2026-12-31" {
		t.Fatalf("unexpected q4Group meta: %+v", q4Group)
	}
	if q4Group.GrossSpendMinor != 15000 || q4Group.ConfirmedRefundsMinor != 2500 || q4Group.NetSpendMinor != 12500 || q4Group.PendingRefundsMinor != 1000 {
		t.Fatalf("unexpected q4Group totals: %+v", q4Group)
	}
	if len(q4Group.Trends) != 3 || q4Group.Trends[0].Key != "2026-10" || q4Group.Trends[1].Key != "2026-11" || q4Group.Trends[2].Key != "2026-12" {
		t.Fatalf("unexpected q4Group trends: %+v", q4Group.Trends)
	}
	if q4Group.Trends[0].NetSpendMinor != 10000 || q4Group.Trends[1].NetSpendMinor != -2500 || q4Group.Trends[2].NetSpendMinor != 5000 {
		t.Fatalf("unexpected q4Group trend amounts: %+v", q4Group.Trends)
	}
	assertSpendingItemsReconcile(t, "q4Group", q4Group)

	// Alex my_share Q4 (refund received by SAM, credited 1500 to Alex!):
	// Gross = 6000 (Sam's personal 5000 excluded!), Confirmed = 1500, Net = 4500, Pending = 500.
	q4Alex := getSpending(alex.ID, "?period=quarter&quarter=2026-q4&scope=my_share&include_items=true")
	if q4Alex.Month != "2026-Q4" || q4Alex.Scope != "my_share" {
		t.Fatalf("unexpected q4Alex meta: %+v", q4Alex)
	}
	if q4Alex.GrossSpendMinor != 6000 || q4Alex.ConfirmedRefundsMinor != 1500 || q4Alex.NetSpendMinor != 4500 || q4Alex.PendingRefundsMinor != 500 {
		t.Fatalf("unexpected q4Alex my_share totals (must use CreditedByUser, not RefundUserNet): %+v", q4Alex)
	}
	if q4Alex.Trends[0].NetSpendMinor != 6000 || q4Alex.Trends[1].NetSpendMinor != -1500 || q4Alex.Trends[2].NetSpendMinor != 0 {
		t.Fatalf("unexpected q4Alex my_share trends: %+v", q4Alex.Trends)
	}
	assertSpendingItemsReconcile(t, "q4Alex", q4Alex)
	// Verify total_amount_minor is populated on split items in my_share mode.
	foundExpTotal := false
	foundRefTotal := false
	for _, it := range q4Alex.Items {
		if it.Kind == "expense" && it.AmountMinor == 6000 && it.TotalAmountMinor != nil && *it.TotalAmountMinor == 10000 {
			foundExpTotal = true
		}
		if it.Kind == "refund" && it.RefundStatus == "confirmed" && it.AmountMinor == 1500 && it.TotalAmountMinor != nil && *it.TotalAmountMinor == 2500 {
			foundRefTotal = true
		}
	}
	if !foundExpTotal || !foundRefTotal {
		t.Fatalf("expected total_amount_minor on split my_share items, got %+v", q4Alex.Items)
	}

	// Sam my_share Q4 (Sam received $25 refund, credited only 1000!):
	// Gross = 4000 + 5000 = 9000, Confirmed = 1000, Net = 8000, Pending = 500.
	q4Sam := getSpending(sam.ID, "?period=quarter&quarter=2026-Q4&scope=my_share&include_items=true")
	if q4Sam.GrossSpendMinor != 9000 || q4Sam.ConfirmedRefundsMinor != 1000 || q4Sam.NetSpendMinor != 8000 || q4Sam.PendingRefundsMinor != 500 {
		t.Fatalf("unexpected q4Sam my_share totals: %+v", q4Sam)
	}
	assertSpendingItemsReconcile(t, "q4Sam", q4Sam)

	// 3. Year period (2026): includes cross-period Jan 2026 refund (-2000 group, -1000 alex) + Q4 items.
	// 12 monthly trend bars Jan..Dec.
	y2026Group := getSpending(alex.ID, "?period=year&year=2026&scope=group")
	if y2026Group.Period != "year" || y2026Group.Month != "2026" || y2026Group.FromDate != "2026-01-01" || y2026Group.ToDate != "2026-12-31" {
		t.Fatalf("unexpected y2026Group meta: %+v", y2026Group)
	}
	if y2026Group.GrossSpendMinor != 15000 || y2026Group.ConfirmedRefundsMinor != 4500 || y2026Group.NetSpendMinor != 10500 || y2026Group.PendingRefundsMinor != 1000 {
		t.Fatalf("unexpected y2026Group totals: %+v", y2026Group)
	}
	if len(y2026Group.Trends) != 12 || y2026Group.Trends[0].Key != "2026-01" || y2026Group.Trends[11].Key != "2026-12" {
		t.Fatalf("expected 12 monthly trend buckets for year period, got %+v", y2026Group.Trends)
	}
	if y2026Group.Trends[0].NetSpendMinor != -2000 || y2026Group.Trends[9].NetSpendMinor != 10000 || y2026Group.Trends[10].NetSpendMinor != -2500 || y2026Group.Trends[11].NetSpendMinor != 5000 {
		t.Fatalf("unexpected y2026Group trend values: %+v", y2026Group.Trends)
	}

	// Category + Tag filter across year period and my_share scope.
	y2026AlexGroc := getSpending(alex.ID, "?period=year&year=2026&scope=my_share&category=Groceries&tag=weekly&include_items=true")
	if y2026AlexGroc.GrossSpendMinor != 6000 || y2026AlexGroc.ConfirmedRefundsMinor != 1500 || y2026AlexGroc.NetSpendMinor != 4500 || y2026AlexGroc.PendingRefundsMinor != 500 {
		t.Fatalf("unexpected y2026AlexGroc totals: %+v", y2026AlexGroc)
	}
	if y2026AlexGroc.Trends[0].NetSpendMinor != 0 || y2026AlexGroc.Trends[9].NetSpendMinor != 6000 || y2026AlexGroc.Trends[10].NetSpendMinor != -1500 {
		t.Fatalf("unexpected y2026AlexGroc filtered trends: %+v", y2026AlexGroc.Trends)
	}
	assertSpendingItemsReconcile(t, "y2026AlexGroc", y2026AlexGroc)

	// 4. All-time period: yearly bars spanning 2024 through max(2026, current UTC year).
	// Group all-time: gross = 20000 + 8000 + 10000 + 5000 = 43000; confirmed = 2000 + 2500 = 4500; net = 38500; pending = 1000
	expectedEndYear := 2026
	if cur := time.Now().UTC().Year(); cur > expectedEndYear {
		expectedEndYear = cur
	}
	expectedAllTimeLen := expectedEndYear - 2024 + 1

	allGroup := getSpending(alex.ID, "?period=all_time&scope=group&include_items=true")
	if allGroup.Period != "all_time" || allGroup.PeriodLabel != "All Time" || allGroup.FromDate != "2024-06-15" || allGroup.ToDate != "2026-12-12" {
		t.Fatalf("unexpected allGroup meta: %+v", allGroup)
	}
	if allGroup.GrossSpendMinor != 43000 || allGroup.ConfirmedRefundsMinor != 4500 || allGroup.NetSpendMinor != 38500 || allGroup.PendingRefundsMinor != 1000 {
		t.Fatalf("unexpected allGroup totals: %+v", allGroup)
	}
	if len(allGroup.Trends) != expectedAllTimeLen || allGroup.Trends[0].Key != "2024" || allGroup.Trends[1].Key != "2025" || allGroup.Trends[2].Key != "2026" {
		t.Fatalf("unexpected allGroup yearly trend buckets (want len=%d): %+v", expectedAllTimeLen, allGroup.Trends)
	}
	if allGroup.Trends[0].Granularity != "year" || allGroup.Trends[0].NetSpendMinor != 20000 || allGroup.Trends[1].NetSpendMinor != 8000 || allGroup.Trends[2].NetSpendMinor != 10500 {
		t.Fatalf("unexpected allGroup trend values: %+v", allGroup.Trends)
	}
	assertSpendingItemsReconcile(t, "allGroup", allGroup)

	// Alex my_share all-time filtered by tag=winter (cross-year expense + refund):
	// Gross = 4000 (2025), Confirmed = 1000 (2026), Net = 3000!
	allAlexWinter := getSpending(alex.ID, "?period=all_time&scope=my_share&tag=winter&include_items=true")
	if allAlexWinter.GrossSpendMinor != 4000 || allAlexWinter.ConfirmedRefundsMinor != 1000 || allAlexWinter.NetSpendMinor != 3000 {
		t.Fatalf("unexpected allAlexWinter totals: %+v", allAlexWinter)
	}
	if len(allAlexWinter.Trends) != expectedAllTimeLen || allAlexWinter.Trends[0].NetSpendMinor != 0 || allAlexWinter.Trends[1].NetSpendMinor != 4000 || allAlexWinter.Trends[2].NetSpendMinor != -1000 {
		t.Fatalf("unexpected allAlexWinter yearly trends (want len=%d): %+v", expectedAllTimeLen, allAlexWinter.Trends)
	}
	assertSpendingItemsReconcile(t, "allAlexWinter", allAlexWinter)

	// 5. All-time on a brand-new empty group returns empty trends and zero totals.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups", map[string]any{
		"name":           "Empty Spending Group",
		"member_ids":     []string{sam.ID},
		"simplify_debts": false,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create empty group status=%d body=%s", resp.StatusCode, string(body))
	}
	var emptyGrp GroupDetailDTO
	if err := json.Unmarshal(body, &emptyGrp); err != nil {
		t.Fatalf("decode emptyGrp: %v", err)
	}
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+emptyGrp.ID+"/spending?period=all_time&scope=my_share", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("empty all_time status=%d body=%s", resp.StatusCode, string(body))
	}
	var emptySum SpendingSummaryDTO
	if err := json.Unmarshal(body, &emptySum); err != nil {
		t.Fatalf("decode emptySum: %v", err)
	}
	if emptySum.NetSpendMinor != 0 || emptySum.FromDate != "" || emptySum.ToDate != "" || len(emptySum.Trends) != 0 {
		t.Fatalf("unexpected empty all_time summary: %+v", emptySum)
	}
}

func TestSpendingEdgeCasesBreakoutsAndMyShare(t *testing.T) {
	ts, sessions, _, alex, sam, _, _, _ := setupRefundAPITest(t)

	resp, body := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups", map[string]any{
		"name":           "Edge Cases Group",
		"member_ids":     []string{sam.ID},
		"simplify_debts": false,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create group status=%d body=%s", resp.StatusCode, string(body))
	}
	var grp GroupDetailDTO
	if err := json.Unmarshal(body, &grp); err != nil {
		t.Fatalf("decode group: %v", err)
	}
	gid := grp.ID

	mustExp := func(actor string, payload map[string]any) ExpenseDetailDTO {
		t.Helper()
		r, b := doRefundReq(t, ts, sessions, actor, http.MethodPost, "/api/groups/"+gid+"/expenses", payload)
		if r.StatusCode != http.StatusCreated {
			t.Fatalf("create expense status=%d body=%s", r.StatusCode, string(b))
		}
		var out ExpenseDetailDTO
		if err := json.Unmarshal(b, &out); err != nil {
			t.Fatalf("decode expense: %v", err)
		}
		return out
	}
	mustRef := func(actor, expID string, payload map[string]any) {
		t.Helper()
		r, b := doRefundReq(t, ts, sessions, actor, http.MethodPost, "/api/groups/"+gid+"/expenses/"+expID+"/refunds", payload)
		if r.StatusCode != http.StatusCreated {
			t.Fatalf("create refund status=%d body=%s", r.StatusCode, string(b))
		}
	}
	getSpending := func(actor, query string) SpendingSummaryDTO {
		t.Helper()
		r, b := doRefundReq(t, ts, sessions, actor, http.MethodGet, "/api/groups/"+gid+"/spending"+query, nil)
		if r.StatusCode != http.StatusOK {
			t.Fatalf("GET spending%s status=%d body=%s", query, r.StatusCode, string(b))
		}
		var out SpendingSummaryDTO
		if err := json.Unmarshal(b, &out); err != nil {
			t.Fatalf("decode spending%s: %v", query, err)
		}
		return out
	}

	// 1. Mixed-category itemized receipt + partial refund in my_share: sum(by_category) == net_spend_minor.
	mixed := mustExp(alex.ID, map[string]any{
		"description":     "Target Mixed Run",
		"amount_minor":    10000,
		"tax_minor":       0,
		"tip_minor":       0,
		"expense_date":    "2026-02-14",
		"paid_by_user_id": alex.ID,
		"split_mode":      "exact",
		"exact_minor":     map[string]int64{alex.ID: 6001, sam.ID: 3999},
		"category":        "Shopping",
		"items": []map[string]any{
			{"name": "Apples", "amount_minor": 3000, "quantity": 1, "category": "Groceries", "assigned_user_ids": []string{alex.ID, sam.ID}},
			{"name": "Lamp", "amount_minor": 7000, "quantity": 1, "category": "Household", "assigned_user_ids": []string{alex.ID, sam.ID}},
		},
	})
	mustRef(sam.ID, mixed.ID, map[string]any{
		"description":         "Partial mixed return",
		"refund_date":         "2026-02-20",
		"mode":                "custom",
		"status":              "confirmed",
		"received_by_user_id": sam.ID,
		"amount_minor":        1500,
		"custom_credits":      map[string]int64{alex.ID: 901, sam.ID: 599},
	})
	febAlex := getSpending(alex.ID, "?period=month&month=2026-02&scope=my_share&include_items=true")
	if febAlex.GrossSpendMinor != 6001 || febAlex.ConfirmedRefundsMinor != 901 || febAlex.NetSpendMinor != 5100 {
		t.Fatalf("unexpected febAlex mixed totals: %+v", febAlex)
	}
	var catSum int64
	for _, c := range febAlex.ByCategory {
		catSum += c.NetSpendMinor
	}
	if catSum != febAlex.NetSpendMinor {
		t.Fatalf("mixed my_share by_category sum=%d != net=%d (%+v)", catSum, febAlex.NetSpendMinor, febAlex.ByCategory)
	}
	assertSpendingItemsReconcile(t, "febAlexMixed", febAlex)

	// 2. scope=my_share&involved_only=true excludes caller-paid $0-owed expense (involved_only forced false in DTO).
	mustExp(alex.ID, map[string]any{
		"description":     "Paid for Sam only",
		"amount_minor":    4000,
		"expense_date":    "2026-02-25",
		"paid_by_user_id": alex.ID,
		"split_mode":      "exact",
		"exact_minor":     map[string]int64{sam.ID: 4000},
		"category":        "Dining",
	})
	febBoth := getSpending(alex.ID, "?period=month&month=2026-02&scope=my_share&involved_only=true")
	if febBoth.InvolvedOnly {
		t.Fatalf("expected involved_only=false when scope=my_share")
	}
	if febBoth.GrossSpendMinor != 6001 || febBoth.NetSpendMinor != 5100 {
		t.Fatalf("expected caller-paid $0-owed expense excluded in my_share: %+v", febBoth)
	}

	// 3. Exact quarter and year boundaries: 2025-12-31, 2026-01-01, 2026-03-31, 2026-04-01.
	mustExp(alex.ID, map[string]any{
		"description":     "NYE 2025",
		"amount_minor":    1000,
		"expense_date":    "2025-12-31",
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"category":        "Dining",
	})
	mustExp(alex.ID, map[string]any{
		"description":     "NYD 2026",
		"amount_minor":    2000,
		"expense_date":    "2026-01-01",
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"category":        "Dining",
	})
	mustExp(alex.ID, map[string]any{
		"description":     "Q1 end",
		"amount_minor":    3000,
		"expense_date":    "2026-03-31",
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"category":        "Dining",
	})
	mustExp(alex.ID, map[string]any{
		"description":     "Q2 start",
		"amount_minor":    4000,
		"expense_date":    "2026-04-01",
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"category":        "Dining",
	})
	q1 := getSpending(alex.ID, "?period=quarter&quarter=2026-Q1&scope=group")
	// Includes 2026-01-01 (2000), 2026-02-14 (10000 - 1500 = 8500), 2026-02-25 (4000), 2026-03-31 (3000) -> 17500.
	if q1.NetSpendMinor != 17500 {
		t.Fatalf("expected Q1 net=17500 excluding 2025-12-31 and 2026-04-01, got %+v", q1)
	}
	y2025 := getSpending(alex.ID, "?period=year&year=2025&scope=group")
	if y2025.NetSpendMinor != 1000 {
		t.Fatalf("expected 2025 net=1000 (2025-12-31 only), got %+v", y2025)
	}

	// 4. Sparse-year all_time cap: typo year 1900 + 2026 preserves sum(trends) == net_spend_minor.
	mustExp(alex.ID, map[string]any{
		"description":     "Typo year 1900",
		"amount_minor":    700,
		"expense_date":    "1900-05-01",
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"category":        "Other",
	})
	sparseAll := getSpending(alex.ID, "?period=all_time&scope=group")
	if len(sparseAll.Trends) != 3 {
		t.Fatalf("expected sparse 3 active years [1900, 2025, 2026], got %+v", sparseAll.Trends)
	}
	if sparseAll.Trends[0].Key != "1900" || sparseAll.Trends[1].Key != "2025" || sparseAll.Trends[2].Key != "2026" {
		t.Fatalf("unexpected sparse years: %+v", sparseAll.Trends)
	}
	var trendSum int64
	for _, b := range sparseAll.Trends {
		trendSum += b.NetSpendMinor
	}
	if trendSum != sparseAll.NetSpendMinor {
		t.Fatalf("sparse all_time trendSum=%d != net=%d", trendSum, sparseAll.NetSpendMinor)
	}
}

func TestSpendingTagsModeAPI(t *testing.T) {
	ts, sessions, _, alex, sam, eve, _, _ := setupRefundAPITest(t)

	resp, body := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups", map[string]any{
		"name":           "Tags Mode Group",
		"member_ids":     []string{sam.ID},
		"simplify_debts": false,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create group status=%d body=%s", resp.StatusCode, string(body))
	}
	var grp GroupDetailDTO
	if err := json.Unmarshal(body, &grp); err != nil {
		t.Fatalf("decode group: %v", err)
	}
	gid := grp.ID

	// Create an empty group for empty-tags assertion.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups", map[string]any{
		"name":           "Empty Tags Group",
		"member_ids":     []string{sam.ID},
		"simplify_debts": false,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create empty group status=%d body=%s", resp.StatusCode, string(body))
	}
	var emptyGrp GroupDetailDTO
	if err := json.Unmarshal(body, &emptyGrp); err != nil {
		t.Fatalf("decode empty group: %v", err)
	}

	mustExp := func(actor string, payload map[string]any) ExpenseDetailDTO {
		t.Helper()
		r, b := doRefundReq(t, ts, sessions, actor, http.MethodPost, "/api/groups/"+gid+"/expenses", payload)
		if r.StatusCode != http.StatusCreated {
			t.Fatalf("create expense status=%d body=%s", r.StatusCode, string(b))
		}
		var out ExpenseDetailDTO
		if err := json.Unmarshal(b, &out); err != nil {
			t.Fatalf("decode expense: %v", err)
		}
		return out
	}
	mustRef := func(actor, expID string, payload map[string]any) {
		t.Helper()
		r, b := doRefundReq(t, ts, sessions, actor, http.MethodPost, "/api/groups/"+gid+"/expenses/"+expID+"/refunds", payload)
		if r.StatusCode != http.StatusCreated {
			t.Fatalf("create refund status=%d body=%s", r.StatusCode, string(b))
		}
	}
	getTags := func(actor, query string) SpendingTagsResponseDTO {
		t.Helper()
		r, b := doRefundReq(t, ts, sessions, actor, http.MethodGet, "/api/groups/"+gid+"/spending/tags"+query, nil)
		if r.StatusCode != http.StatusOK {
			t.Fatalf("GET spending/tags%s status=%d body=%s", query, r.StatusCode, string(b))
		}
		var out SpendingTagsResponseDTO
		if err := json.Unmarshal(b, &out); err != nil {
			t.Fatalf("decode spending/tags%s: %v", query, err)
		}
		return out
	}
	assertInvariants := func(label string, res SpendingTagsResponseDTO, expectScope string, expectCallerID string) {
		t.Helper()
		if res.Scope != expectScope {
			t.Fatalf("%s: scope=%q want %q", label, res.Scope, expectScope)
		}
		if res.SharedVsPersonal == nil {
			t.Fatalf("%s: expected non-nil shared_vs_personal", label)
		}
		sp := *res.SharedVsPersonal
		if sp.SharedGrossMinor+sp.PersonalGrossMinor != res.GrossSpendMinor {
			t.Fatalf("%s: shared+personal gross=%d+%d != %d", label, sp.SharedGrossMinor, sp.PersonalGrossMinor, res.GrossSpendMinor)
		}
		if sp.SharedConfirmedRefundsMinor+sp.PersonalConfirmedRefundsMinor != res.ConfirmedRefundsMinor {
			t.Fatalf("%s: shared+personal confirmed=%d+%d != %d", label, sp.SharedConfirmedRefundsMinor, sp.PersonalConfirmedRefundsMinor, res.ConfirmedRefundsMinor)
		}
		if sp.SharedNetMinor+sp.PersonalNetMinor != res.NetSpendMinor {
			t.Fatalf("%s: shared+personal net=%d+%d != %d", label, sp.SharedNetMinor, sp.PersonalNetMinor, res.NetSpendMinor)
		}
		if sp.SharedPendingRefundsMinor+sp.PersonalPendingRefundsMinor != res.PendingRefundsMinor {
			t.Fatalf("%s: shared+personal pending=%d+%d != %d", label, sp.SharedPendingRefundsMinor, sp.PersonalPendingRefundsMinor, res.PendingRefundsMinor)
		}

		var memGross, memConf, memNet, memPend, memShared, memPersonal int64
		for _, m := range res.ByMember {
			if m.GrossSpendMinor-m.ConfirmedRefundsMinor != m.NetSpendMinor {
				t.Fatalf("%s: member %s net=%d != %d-%d", label, m.UserID, m.NetSpendMinor, m.GrossSpendMinor, m.ConfirmedRefundsMinor)
			}
			if m.SharedNetMinor+m.PersonalNetMinor != m.NetSpendMinor {
				t.Fatalf("%s: member %s shared+personal=%d+%d != net %d", label, m.UserID, m.SharedNetMinor, m.PersonalNetMinor, m.NetSpendMinor)
			}
			memGross += m.GrossSpendMinor
			memConf += m.ConfirmedRefundsMinor
			memNet += m.NetSpendMinor
			memPend += m.PendingRefundsMinor
			memShared += m.SharedNetMinor
			memPersonal += m.PersonalNetMinor
		}
		if memGross != res.GrossSpendMinor || memConf != res.ConfirmedRefundsMinor || memNet != res.NetSpendMinor || memPend != res.PendingRefundsMinor {
			t.Fatalf("%s: by_member totals (%d,%d,%d,%d) != headline (%d,%d,%d,%d)",
				label, memGross, memConf, memNet, memPend, res.GrossSpendMinor, res.ConfirmedRefundsMinor, res.NetSpendMinor, res.PendingRefundsMinor)
		}
		if memShared != sp.SharedNetMinor || memPersonal != sp.PersonalNetMinor {
			t.Fatalf("%s: by_member shared/personal (%d,%d) != (%d,%d)",
				label, memShared, memPersonal, sp.SharedNetMinor, sp.PersonalNetMinor)
		}
		if expectScope == "my_share" {
			if res.NetSpendMinor != 0 || res.GrossSpendMinor != 0 || res.ConfirmedRefundsMinor != 0 || res.PendingRefundsMinor != 0 {
				if len(res.ByMember) != 1 || res.ByMember[0].UserID != expectCallerID {
					t.Fatalf("%s: expected single caller %s in my_share by_member, got %+v", label, expectCallerID, res.ByMember)
				}
			}
		}

		var catNet int64
		for _, c := range res.ByCategory {
			if c.GrossSpendMinor-c.ConfirmedRefundsMinor != c.NetSpendMinor {
				t.Fatalf("%s: category %s net mismatch: %+v", label, c.Category, c)
			}
			catNet += c.NetSpendMinor
		}
		if catNet != res.NetSpendMinor {
			t.Fatalf("%s: category sum=%d != net=%d (%+v)", label, catNet, res.NetSpendMinor, res.ByCategory)
		}

		if res.Items != nil {
			var itGross, itConf, itPend int64
			for _, it := range res.Items {
				if it.Kind == "expense" {
					itGross += it.AmountMinor
				} else if it.RefundStatus == "confirmed" {
					itConf += it.AmountMinor
				} else if it.RefundStatus == "pending" {
					itPend += it.AmountMinor
				}
			}
			if itGross != res.GrossSpendMinor || itConf != res.ConfirmedRefundsMinor || itPend != res.PendingRefundsMinor {
				t.Fatalf("%s: items totals (%d,%d,%d) != headline (%d,%d,%d)",
					label, itGross, itConf, itPend, res.GrossSpendMinor, res.ConfirmedRefundsMinor, res.PendingRefundsMinor)
			}
		}
	}

	// Auth & validation checks.
	resp, _ = doRefundReq(t, ts, sessions, "", http.MethodGet, "/api/groups/"+gid+"/spending/tags", nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauth spending/tags status=%d want 401", resp.StatusCode)
	}
	resp, _ = doRefundReq(t, ts, sessions, eve.ID, http.MethodGet, "/api/groups/"+gid+"/spending/tags", nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("non-member spending/tags status=%d want 403", resp.StatusCode)
	}
	resp, _ = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gid+"/spending/tags?tag=japan-2026&untagged=true", nil)
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("tag+untagged status=%d want 422", resp.StatusCode)
	}
	resp, _ = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gid+"/spending/tags?scope=invalid", nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid scope status=%d want 400", resp.StatusCode)
	}

	// Empty group returns empty tags slice.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+emptyGrp.ID+"/spending/tags", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("empty group spending/tags status=%d body=%s", resp.StatusCode, string(body))
	}
	var emptyRes SpendingTagsResponseDTO
	if err := json.Unmarshal(body, &emptyRes); err != nil {
		t.Fatalf("decode empty tags: %v", err)
	}
	if emptyRes.Tags == nil || len(emptyRes.Tags) != 0 || emptyRes.SharedVsPersonal != nil || emptyRes.ByCategory == nil || emptyRes.ByMember == nil {
		t.Fatalf("unexpected empty group tags response: %+v", emptyRes)
	}

	// Seed multi-year tagged expenses under "japan-2026":
	// 1) Shared mixed-category itemized receipt (2025-11-20): $100.00 (Dining 4000, Travel 6000), exact 6001/3999
	expMixed := mustExp(alex.ID, map[string]any{
		"description":     "Tokyo Mixed Booking",
		"amount_minor":    10000,
		"tax_minor":       0,
		"tip_minor":       0,
		"expense_date":    "2025-11-20",
		"paid_by_user_id": alex.ID,
		"split_mode":      "exact",
		"exact_minor":     map[string]int64{alex.ID: 6001, sam.ID: 3999},
		"category":        "Travel",
		"tags":            []string{"japan-2026", "vacation"},
		"items": []map[string]any{
			{"name": "Rail pass", "amount_minor": 6000, "quantity": 1, "category": "Travel", "assigned_user_ids": []string{alex.ID, sam.ID}},
			{"name": "Ramen", "amount_minor": 4000, "quantity": 1, "category": "Dining", "assigned_user_ids": []string{alex.ID, sam.ID}},
		},
	})
	// Cross-year confirmed refund (2026-01-15) received by SAM with custom credits {alex: 1500, sam: 500}.
	mustRef(sam.ID, expMixed.ID, map[string]any{
		"description":         "Hotel fee rebate",
		"refund_date":         "2026-01-15",
		"mode":                "custom",
		"status":              "confirmed",
		"received_by_user_id": sam.ID,
		"amount_minor":        2000,
		"custom_credits":      map[string]int64{alex.ID: 1500, sam.ID: 500},
	})
	// Pending refund (2026-02-02) for $10.00 (equal -> Alex 500, Sam 500).
	mustRef(alex.ID, expMixed.ID, map[string]any{
		"description":         "Pending transit credit",
		"refund_date":         "2026-02-02",
		"mode":                "custom",
		"status":              "pending",
		"received_by_user_id": alex.ID,
		"amount_minor":        1000,
		"custom_credits":      map[string]int64{alex.ID: 500, sam.ID: 500},
	})
	// 2) Personal expense (2025-12-10) by Sam under same tag: $50.00 (split_mode == "personal")
	expPersonal := mustExp(sam.ID, map[string]any{
		"description":     "Sam Camera Lens",
		"amount_minor":    5000,
		"expense_date":    "2025-12-10",
		"paid_by_user_id": sam.ID,
		"split_mode":      "personal",
		"category":        "Shopping",
		"tags":            []string{"japan-2026"},
	})
	// Personal confirmed refund (2026-01-25): $10.00
	mustRef(sam.ID, expPersonal.ID, map[string]any{
		"description":         "Lens rebate",
		"refund_date":         "2026-01-25",
		"mode":                "proportional",
		"status":              "confirmed",
		"received_by_user_id": sam.ID,
		"amount_minor":        1000,
	})
	// 3) Untagged expense larger than tags ($500.00) -> MUST still appear LAST in tags picker!
	mustExp(alex.ID, map[string]any{
		"description":     "Monthly Rent",
		"amount_minor":    50000,
		"expense_date":    "2026-01-01",
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"category":        "Housing",
	})
	// 4) Smaller tag "alpha" (tied net with "beta" -> alphabetical tag ASC).
	mustExp(alex.ID, map[string]any{
		"description":     "Beta coffee",
		"amount_minor":    1000,
		"expense_date":    "2026-01-03",
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"category":        "Dining",
		"tags":            []string{"beta"},
	})
	mustExp(alex.ID, map[string]any{
		"description":     "Alpha tea",
		"amount_minor":    1000,
		"expense_date":    "2026-01-03",
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"category":        "Dining",
		"tags":            []string{"alpha"},
	})

	// Directory without selection: verify sort order (net DESC, tag ASC, untagged LAST).
	dir := getTags(alex.ID, "")
	if len(dir.Tags) != 5 {
		t.Fatalf("expected 5 tag rows (japan-2026, vacation, alpha, beta, untagged), got %+v", dir.Tags)
	}
	wantOrder := []string{"japan-2026", "vacation", "alpha", "beta", "No tag"}
	for i, want := range wantOrder {
		if dir.Tags[i].Tag != want {
			t.Fatalf("tag[%d]=%q want %q (all=%+v)", i, dir.Tags[i].Tag, want, dir.Tags)
		}
	}
	if !dir.Tags[4].Untagged {
		t.Fatalf("expected last tag to have untagged=true, got %+v", dir.Tags[4])
	}
	if dir.SharedVsPersonal != nil || dir.Items != nil {
		t.Fatalf("expected no detail fields when no tag selected, got %+v", dir)
	}

	// Selected tag "japan-2026" in group scope (default include_items omitted -> true!).
	// Shared: gross 10000, confirmed 2000, net 8000, pending 1000.
	// Personal: gross 5000, confirmed 1000, net 4000, pending 0.
	// Total: gross 15000, confirmed 3000, net 12000, pending 1000.
	// Span: 2025-11-20 .. 2026-02-02 (spans both expenses and refunds across years!).
	jpGroup := getTags(alex.ID, "?tag=%23Japan%202026")
	if jpGroup.SelectedTag != "japan-2026" || jpGroup.Untagged {
		t.Fatalf("unexpected selected_tag: %+v", jpGroup)
	}
	if jpGroup.FromDate != "2025-11-20" || jpGroup.ToDate != "2026-02-02" {
		t.Fatalf("unexpected japan-2026 span: %s..%s", jpGroup.FromDate, jpGroup.ToDate)
	}
	if jpGroup.GrossSpendMinor != 15000 || jpGroup.ConfirmedRefundsMinor != 3000 || jpGroup.NetSpendMinor != 12000 || jpGroup.PendingRefundsMinor != 1000 {
		t.Fatalf("unexpected japan-2026 group totals: %+v", jpGroup)
	}
	if jpGroup.SharedVsPersonal.SharedNetMinor != 8000 || jpGroup.SharedVsPersonal.PersonalNetMinor != 4000 {
		t.Fatalf("unexpected japan-2026 shared_vs_personal: %+v", jpGroup.SharedVsPersonal)
	}
	if len(jpGroup.Items) != 5 {
		t.Fatalf("expected default include_items=true to return 5 items (2 exp + 3 ref), got %d", len(jpGroup.Items))
	}
	if jpGroup.Items[0].Date != "2026-02-02" || jpGroup.Items[len(jpGroup.Items)-1].Date != "2025-11-20" {
		t.Fatalf("expected items sorted newest-first, got first=%s last=%s", jpGroup.Items[0].Date, jpGroup.Items[len(jpGroup.Items)-1].Date)
	}
	assertInvariants("jpGroup", jpGroup, "group", alex.ID)
	// Check exact per-member shares:
	// Alex: gross 6001, confirmed 1500, net 4501, pending 500, shared 4501, personal 0.
	// Sam: gross 3999+5000=8999, confirmed 500+1000=1500, net 7499, pending 500, shared 3499, personal 4000.
	if len(jpGroup.ByMember) != 2 || jpGroup.ByMember[0].UserID != sam.ID || jpGroup.ByMember[0].NetSpendMinor != 7499 || jpGroup.ByMember[0].PersonalNetMinor != 4000 || jpGroup.ByMember[1].UserID != alex.ID || jpGroup.ByMember[1].NetSpendMinor != 4501 {
		t.Fatalf("unexpected jpGroup by_member: %+v", jpGroup.ByMember)
	}

	// include_items=false omits items while keeping totals & breakdowns.
	jpNoItems := getTags(alex.ID, "?tag=japan-2026&include_items=false")
	if jpNoItems.Items != nil || jpNoItems.NetSpendMinor != 12000 {
		t.Fatalf("expected include_items=false to omit items, got %+v", jpNoItems)
	}

	// my_share scope for Alex: MUST credit Alex 1500 (from refund RECEIVED BY SAM!), excluding Sam's personal expense.
	jpAlex := getTags(alex.ID, "?tag=japan-2026&scope=my_share")
	if jpAlex.GrossSpendMinor != 6001 || jpAlex.ConfirmedRefundsMinor != 1500 || jpAlex.NetSpendMinor != 4501 || jpAlex.PendingRefundsMinor != 500 {
		t.Fatalf("unexpected jpAlex my_share totals: %+v", jpAlex)
	}
	if jpAlex.SharedVsPersonal.PersonalGrossMinor != 0 || jpAlex.SharedVsPersonal.SharedNetMinor != 4501 {
		t.Fatalf("unexpected jpAlex shared_vs_personal: %+v", jpAlex.SharedVsPersonal)
	}
	assertInvariants("jpAlex", jpAlex, "my_share", alex.ID)

	// my_share scope for Sam: includes shared share + Sam's personal expense and personal refund.
	jpSam := getTags(sam.ID, "?tag=japan-2026&scope=my_share")
	if jpSam.GrossSpendMinor != 8999 || jpSam.ConfirmedRefundsMinor != 1500 || jpSam.NetSpendMinor != 7499 || jpSam.PendingRefundsMinor != 500 {
		t.Fatalf("unexpected jpSam my_share totals: %+v", jpSam)
	}
	assertInvariants("jpSam", jpSam, "my_share", sam.ID)

	// untagged=true returns Monthly Rent ($500.00) only.
	unt := getTags(alex.ID, "?untagged=true")
	if !unt.Untagged || unt.SelectedTag != "" || unt.NetSpendMinor != 50000 || len(unt.Items) != 1 {
		t.Fatalf("unexpected untagged detail: %+v", unt)
	}
	assertInvariants("untagged", unt, "group", alex.ID)

	// Non-existent tag returns 200 with zero totals and empty slices.
	missing := getTags(alex.ID, "?tag=does-not-exist")
	if missing.SelectedTag != "does-not-exist" || missing.NetSpendMinor != 0 || len(missing.Items) != 0 || missing.SharedVsPersonal == nil {
		t.Fatalf("unexpected missing tag response: %+v", missing)
	}
	assertInvariants("missing", missing, "group", alex.ID)
}

func TestSpendingTagsModeAPI_EdgeCases(t *testing.T) {
	ctx := context.Background()
	sqlDB := openTestDB(t)
	q := sqlc.New(sqlDB)
	sessions, err := auth.NewSessionManager([]byte("tags-edge-test-secret-32-bytes!!"), false)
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
	createUser := func(id, email, name string) sqlc.User {
		u, err := q.CreateUser(ctx, sqlc.CreateUserParams{
			ID: id, Email: email, Name: name, CreatedAt: now,
		})
		if err != nil {
			t.Fatalf("create user %s: %v", name, err)
		}
		return u
	}
	alex := createUser("u-alex", "alex@example.com", "Alex")
	sam := createUser("u-sam", "sam@example.com", "Sam")
	pat := createUser("u-pat", "pat@example.com", "Pat")

	resp, body := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups", map[string]any{
		"name":           "Tags Edge Group",
		"member_ids":     []string{sam.ID, pat.ID},
		"simplify_debts": false,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create group status=%d body=%s", resp.StatusCode, string(body))
	}
	var grp GroupDetailDTO
	if err := json.Unmarshal(body, &grp); err != nil {
		t.Fatalf("decode group: %v", err)
	}
	gid := grp.ID

	mustExp := func(actor string, payload map[string]any) ExpenseDetailDTO {
		t.Helper()
		r, b := doRefundReq(t, ts, sessions, actor, http.MethodPost, "/api/groups/"+gid+"/expenses", payload)
		if r.StatusCode != http.StatusCreated {
			t.Fatalf("create expense status=%d body=%s", r.StatusCode, string(b))
		}
		var out ExpenseDetailDTO
		if err := json.Unmarshal(b, &out); err != nil {
			t.Fatalf("decode expense: %v", err)
		}
		return out
	}
	mustRef := func(actor, expID string, payload map[string]any) {
		t.Helper()
		r, b := doRefundReq(t, ts, sessions, actor, http.MethodPost, "/api/groups/"+gid+"/expenses/"+expID+"/refunds", payload)
		if r.StatusCode != http.StatusCreated {
			t.Fatalf("create refund status=%d body=%s", r.StatusCode, string(b))
		}
	}
	getTags := func(actor, query string) SpendingTagsResponseDTO {
		t.Helper()
		r, b := doRefundReq(t, ts, sessions, actor, http.MethodGet, "/api/groups/"+gid+"/spending/tags"+query, nil)
		if r.StatusCode != http.StatusOK {
			t.Fatalf("GET spending/tags%s status=%d body=%s", query, r.StatusCode, string(b))
		}
		var out SpendingTagsResponseDTO
		if err := json.Unmarshal(b, &out); err != nil {
			t.Fatalf("decode spending/tags%s: %v", query, err)
		}
		return out
	}

	// (a) Soft-deleted parent personal expense with an active confirmed refund -> still inherits parent tag & split_mode="personal", producing negative net spend!
	delParent := mustExp(alex.ID, map[string]any{
		"description":     "Canceled Solo Flight",
		"amount_minor":    10000,
		"expense_date":    "2025-12-01",
		"paid_by_user_id": alex.ID,
		"split_mode":      "personal",
		"category":        "Travel",
		"tags":            []string{"deleted-parent-tag"},
	})
	mustRef(alex.ID, delParent.ID, map[string]any{
		"description":         "Airline credit",
		"refund_date":         "2026-01-10",
		"mode":                "full",
		"status":              "confirmed",
		"received_by_user_id": alex.ID,
	})
	if _, err := q.SoftDeleteExpense(ctx, sqlc.SoftDeleteExpenseParams{
		DeletedAt: sql.NullString{String: now, Valid: true},
		UpdatedAt: now,
		ID:        delParent.ID,
		GroupID:   gid,
	}); err != nil {
		t.Fatalf("soft delete parent expense: %v", err)
	}

	// (b) & (c) Mixed-category itemized expense with Pat participating, itemized refund (mode="items"), and then remove Pat from group_members.
	mixedItemExp := mustExp(alex.ID, map[string]any{
		"description":     "Target Run",
		"amount_minor":    9000,
		"tax_minor":       0,
		"tip_minor":       0,
		"expense_date":    "2026-02-01",
		"paid_by_user_id": alex.ID,
		"split_mode":      "itemized",
		"category":        "Shopping",
		"tags":            []string{"mixed-edge"},
		"items": []map[string]any{
			{"name": "Jacket", "amount_minor": 6000, "quantity": 1, "category": "Shopping", "assigned_user_ids": []string{alex.ID, sam.ID, pat.ID}},
			{"name": "Snacks", "amount_minor": 3000, "quantity": 1, "category": "Dining", "assigned_user_ids": []string{alex.ID, sam.ID, pat.ID}},
		},
	})
	var snacksItemID string
	for _, it := range mixedItemExp.Items {
		if it.Name == "Snacks" {
			snacksItemID = it.ID
		}
	}
	if snacksItemID == "" {
		t.Fatalf("missing Snacks item ID in %+v", mixedItemExp.Items)
	}
	// Refund the full Dining line item (mode: "items", 3000 minor across Alex/Sam/Pat = 1000 each).
	mustRef(sam.ID, mixedItemExp.ID, map[string]any{
		"description":         "Returned snacks",
		"refund_date":         "2026-02-05",
		"mode":                "items",
		"status":              "confirmed",
		"received_by_user_id": sam.ID,
		"items":               []map[string]any{{"expense_item_id": snacksItemID, "quantity": 1}},
	})
	// (d) Member net credit: give Sam a custom refund exceeding Sam's owed share on this tag!
	// Sam currently owes 2000 (Jacket share) after Snacks refund; refund another 3000 credited wholly to Sam -> Sam net = -1000, Alex = 2000, Pat = 2000, tag net = 3000!
	mustRef(alex.ID, mixedItemExp.ID, map[string]any{
		"description":         "Price match for Sam",
		"refund_date":         "2026-02-08",
		"mode":                "custom",
		"status":              "confirmed",
		"received_by_user_id": alex.ID,
		"amount_minor":        3000,
		"custom_credits":      map[string]int64{sam.ID: 3000},
	})
	if _, err := sqlDB.ExecContext(ctx, `DELETE FROM group_members WHERE group_id = ? AND user_id = ?`, gid, pat.ID); err != nil {
		t.Fatalf("remove Pat from group_members: %v", err)
	}

	// Verify (a): soft-deleted parent still lends tag and split_mode="personal", resulting in negative net spend (-10000).
	delRes := getTags(alex.ID, "?tag=deleted-parent-tag")
	if delRes.GrossSpendMinor != 0 || delRes.ConfirmedRefundsMinor != 10000 || delRes.NetSpendMinor != -10000 {
		t.Fatalf("unexpected deleted-parent totals: %+v", delRes)
	}
	if delRes.SharedVsPersonal == nil || delRes.SharedVsPersonal.PersonalConfirmedRefundsMinor != 10000 || delRes.SharedVsPersonal.PersonalNetMinor != -10000 || delRes.SharedVsPersonal.SharedNetMinor != 0 {
		t.Fatalf("expected deleted parent refund to inherit split_mode=personal, got %+v", delRes.SharedVsPersonal)
	}
	if len(delRes.Items) != 1 || !delRes.Items[0].ParentDeleted {
		t.Fatalf("expected 1 refund item with parent_deleted=true, got %+v", delRes.Items)
	}
	if len(delRes.ByMember) != 1 || delRes.ByMember[0].NetSpendMinor != -10000 || delRes.ByMember[0].PersonalNetMinor != -10000 {
		t.Fatalf("unexpected deleted-parent by_member: %+v", delRes.ByMember)
	}

	// Verify (b), (c), (d): former member fallback, items-mode refund category netting, and member net credit!
	mixRes := getTags(alex.ID, "?tag=mixed-edge")
	if mixRes.GrossSpendMinor != 9000 || mixRes.ConfirmedRefundsMinor != 6000 || mixRes.NetSpendMinor != 3000 {
		t.Fatalf("unexpected mixed-edge totals: %+v", mixRes)
	}
	var catNet int64
	for _, c := range mixRes.ByCategory {
		catNet += c.NetSpendMinor
	}
	if catNet != mixRes.NetSpendMinor {
		t.Fatalf("mixed-edge category sum=%d != net=%d (%+v)", catNet, mixRes.NetSpendMinor, mixRes.ByCategory)
	}
	var memNet int64
	var foundFormer, foundSamNeg bool
	for _, m := range mixRes.ByMember {
		memNet += m.NetSpendMinor
		if m.UserID == pat.ID {
			if m.Name != "Former member" || m.NetSpendMinor != 2000 {
				t.Fatalf("expected Pat fallback 'Former member' with net 2000, got %+v", m)
			}
			foundFormer = true
		}
		if m.UserID == sam.ID {
			if m.NetSpendMinor != -1000 {
				t.Fatalf("expected Sam net credit -1000, got %+v", m)
			}
			foundSamNeg = true
		}
	}
	if memNet != mixRes.NetSpendMinor {
		t.Fatalf("mixed-edge by_member sum=%d != net=%d (%+v)", memNet, mixRes.NetSpendMinor, mixRes.ByMember)
	}
	if !foundFormer || !foundSamNeg {
		t.Fatalf("expected both former member and negative member share, got %+v", mixRes.ByMember)
	}
}

func assertSpendingSlicesConserved(t *testing.T, label string, s SpendingSummaryDTO) {
	t.Helper()
	if s.SharedVsPersonal == nil {
		t.Fatalf("%s: expected non-nil shared_vs_personal", label)
	}
	sp := s.SharedVsPersonal
	if sp.SharedGrossMinor+sp.PersonalGrossMinor != s.GrossSpendMinor {
		t.Fatalf("%s: shared+personal gross=%d+%d != %d", label, sp.SharedGrossMinor, sp.PersonalGrossMinor, s.GrossSpendMinor)
	}
	if sp.SharedConfirmedRefundsMinor+sp.PersonalConfirmedRefundsMinor != s.ConfirmedRefundsMinor {
		t.Fatalf("%s: shared+personal confirmed=%d+%d != %d", label, sp.SharedConfirmedRefundsMinor, sp.PersonalConfirmedRefundsMinor, s.ConfirmedRefundsMinor)
	}
	if sp.SharedNetMinor+sp.PersonalNetMinor != s.NetSpendMinor {
		t.Fatalf("%s: shared+personal net=%d+%d != %d", label, sp.SharedNetMinor, sp.PersonalNetMinor, s.NetSpendMinor)
	}
	if sp.SharedPendingRefundsMinor+sp.PersonalPendingRefundsMinor != s.PendingRefundsMinor {
		t.Fatalf("%s: shared+personal pending=%d+%d != %d", label, sp.SharedPendingRefundsMinor, sp.PersonalPendingRefundsMinor, s.PendingRefundsMinor)
	}

	if s.FixedVsVariable == nil {
		t.Fatalf("%s: expected non-nil fixed_vs_variable", label)
	}
	fv := s.FixedVsVariable
	if fv.FixedGrossMinor+fv.VariableGrossMinor != s.GrossSpendMinor {
		t.Fatalf("%s: fixed+variable gross=%d+%d != %d", label, fv.FixedGrossMinor, fv.VariableGrossMinor, s.GrossSpendMinor)
	}
	if fv.FixedConfirmedRefundsMinor+fv.VariableConfirmedRefundsMinor != s.ConfirmedRefundsMinor {
		t.Fatalf("%s: fixed+variable confirmed=%d+%d != %d", label, fv.FixedConfirmedRefundsMinor, fv.VariableConfirmedRefundsMinor, s.ConfirmedRefundsMinor)
	}
	if fv.FixedNetMinor+fv.VariableNetMinor != s.NetSpendMinor {
		t.Fatalf("%s: fixed+variable net=%d+%d != %d", label, fv.FixedNetMinor, fv.VariableNetMinor, s.NetSpendMinor)
	}
	if fv.FixedPendingRefundsMinor+fv.VariablePendingRefundsMinor != s.PendingRefundsMinor {
		t.Fatalf("%s: fixed+variable pending=%d+%d != %d", label, fv.FixedPendingRefundsMinor, fv.VariablePendingRefundsMinor, s.PendingRefundsMinor)
	}
	if len(s.TopMerchants) > maxTopMerchants {
		t.Fatalf("%s: expected at most %d top_merchants, got %d", label, maxTopMerchants, len(s.TopMerchants))
	}
}

func TestSpendingSlices_ConservationRecurringAndMerchants(t *testing.T) {
	ctx := context.Background()
	sqlDB := openTestDB(t)
	q := sqlc.New(sqlDB)
	sessions, err := auth.NewSessionManager([]byte("slices-test-secret-32-bytes!!!!!"), false)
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
	alex, err := q.CreateUser(ctx, sqlc.CreateUserParams{ID: "u-alex", Email: "alex@example.com", Name: "Alex", CreatedAt: now})
	if err != nil {
		t.Fatalf("create alex: %v", err)
	}
	sam, err := q.CreateUser(ctx, sqlc.CreateUserParams{ID: "u-sam", Email: "sam@example.com", Name: "Sam", CreatedAt: now})
	if err != nil {
		t.Fatalf("create sam: %v", err)
	}

	resp, body := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups", map[string]any{
		"name":           "Slices Group",
		"member_ids":     []string{sam.ID},
		"simplify_debts": false,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create group status=%d body=%s", resp.StatusCode, string(body))
	}
	var grp GroupDetailDTO
	if err := json.Unmarshal(body, &grp); err != nil {
		t.Fatalf("decode group: %v", err)
	}
	gid := grp.ID

	// Create a recurring rule so we can mark fixed expenses cleanly.
	rule, err := q.CreateRecurringRule(ctx, sqlc.CreateRecurringRuleParams{
		ID:              "rule-rent",
		GroupID:         gid,
		Payee:           "Oakwood Apartments",
		Description:     "Monthly Rent",
		Category:        "Housing",
		TagsJson:        "[]",
		AmountMinor:     200000,
		Currency:        "USD",
		PaidByUserID:    alex.ID,
		SplitMode:       "equal",
		SplitConfigJson: "{}",
		Frequency:       "monthly",
		DayOfMonth:      1,
		NextRunDate:     "2026-12-01",
		Active:          1,
		CreatedBy:       alex.ID,
		CreatedAt:       now,
		UpdatedAt:       now,
	})
	if err != nil {
		t.Fatalf("create recurring rule: %v", err)
	}

	mustExp := func(payload map[string]any) ExpenseDetailDTO {
		t.Helper()
		r, b := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gid+"/expenses", payload)
		if r.StatusCode != http.StatusCreated {
			t.Fatalf("create expense status=%d body=%s", r.StatusCode, string(b))
		}
		var out ExpenseDetailDTO
		if err := json.Unmarshal(b, &out); err != nil {
			t.Fatalf("decode expense: %v", err)
		}
		return out
	}
	mustRef := func(expID string, payload map[string]any) {
		t.Helper()
		r, b := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gid+"/expenses/"+expID+"/refunds", payload)
		if r.StatusCode != http.StatusCreated {
			t.Fatalf("create refund status=%d body=%s", r.StatusCode, string(b))
		}
	}
	getSpending := func(query string) SpendingSummaryDTO {
		t.Helper()
		r, b := doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gid+"/spending"+query, nil)
		if r.StatusCode != http.StatusOK {
			t.Fatalf("GET spending%s status=%d body=%s", query, r.StatusCode, string(b))
		}
		var out SpendingSummaryDTO
		if err := json.Unmarshal(b, &out); err != nil {
			t.Fatalf("decode spending%s: %v", query, err)
		}
		return out
	}

	// 1. Fixed shared expense (rent, $2000.00, 50/50) with confirmed refund ($200.00) and pending ($50.00).
	rent := mustExp(map[string]any{
		"payee":           "Oakwood Apartments",
		"description":     "December Rent",
		"amount_minor":    200000,
		"expense_date":    "2026-12-01",
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"category":        "Housing",
	})
	if _, err := q.SetExpenseRecurringRule(ctx, sqlc.SetExpenseRecurringRuleParams{
		RecurringRuleID: sql.NullString{String: rule.ID, Valid: true},
		UpdatedAt:       now,
		ID:              rent.ID,
		GroupID:         gid,
	}); err != nil {
		t.Fatalf("link rent to recurring rule: %v", err)
	}
	mustRef(rent.ID, map[string]any{
		"description":         "Utility rebate",
		"refund_date":         "2026-12-05",
		"mode":                "proportional",
		"status":              "confirmed",
		"received_by_user_id": alex.ID,
		"amount_minor":        20000,
	})
	mustRef(rent.ID, map[string]any{
		"description":         "Overpayment review",
		"refund_date":         "2026-12-06",
		"mode":                "proportional",
		"status":              "pending",
		"received_by_user_id": alex.ID,
		"amount_minor":        5000,
	})

	// 2. Variable personal mixed-category expense (Groceries $60, Dining $40) -> category filter tests exact slice conservation.
	mixed := mustExp(map[string]any{
		"payee":           "Trader Joe's #102",
		"description":     "Weekly groceries and lunch",
		"amount_minor":    10000,
		"tax_minor":       0,
		"tip_minor":       0,
		"expense_date":    "2026-12-07",
		"paid_by_user_id": alex.ID,
		"split_mode":      "itemized",
		"category":        "Groceries",
		"items": []map[string]any{
			{"name": "Produce", "amount_minor": 6000, "quantity": 1, "category": "Groceries", "assigned_user_ids": []string{alex.ID}},
			{"name": "Sushi box", "amount_minor": 4000, "quantity": 1, "category": "Dining", "assigned_user_ids": []string{alex.ID, sam.ID}},
		},
	})
	// Refund $10 proportionally across the mixed receipt (Groceries -$6, Dining -$4).
	mustRef(mixed.ID, map[string]any{
		"description":         "Spoiled items credit",
		"refund_date":         "2026-12-08",
		"mode":                "proportional",
		"status":              "confirmed",
		"received_by_user_id": alex.ID,
		"amount_minor":        1000,
	})

	// 3. Same normalized merchant key via empty-payee description and store-number variant.
	mustExp(map[string]any{
		"payee":           "Costco #0421",
		"description":     "Paper towels",
		"amount_minor":    1005,
		"expense_date":    "2026-12-09",
		"paid_by_user_id": alex.ID,
		"split_mode":      "personal",
		"category":        "Groceries",
	})
	mustExp(map[string]any{
		"payee":           "",
		"description":     "Costco",
		"amount_minor":    1000,
		"expense_date":    "2026-12-10",
		"paid_by_user_id": alex.ID,
		"split_mode":      "personal",
		"category":        "Groceries",
	})
	// Two separate WHSE visits verify exact NormalizeMerchantKey grouping ("costco whse").
	mustExp(map[string]any{
		"payee":           "COSTCO WHSE #0421",
		"description":     "Bulk run 1",
		"amount_minor":    5000,
		"expense_date":    "2026-12-11",
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"category":        "Groceries",
	})
	mustExp(map[string]any{
		"payee":           "COSTCO WHSE #0999",
		"description":     "Bulk run 2",
		"amount_minor":    3000,
		"expense_date":    "2026-12-12",
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"category":        "Groceries",
	})

	// 4. Soft-deleted fixed parent expense with active confirmed refund -> refund inherits recurring_rule_id & merchant!
	delFixed := mustExp(map[string]any{
		"payee":           "FiberNet ISP",
		"description":     "Old Internet Plan",
		"amount_minor":    7500,
		"expense_date":    "2026-11-15",
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"category":        "Utilities",
	})
	if _, err := q.SetExpenseRecurringRule(ctx, sqlc.SetExpenseRecurringRuleParams{
		RecurringRuleID: sql.NullString{String: rule.ID, Valid: true},
		UpdatedAt:       now,
		ID:              delFixed.ID,
		GroupID:         gid,
	}); err != nil {
		t.Fatalf("link deleted fixed expense: %v", err)
	}
	mustRef(delFixed.ID, map[string]any{
		"description":         "Canceled service refund",
		"refund_date":         "2026-12-14",
		"mode":                "full",
		"status":              "confirmed",
		"received_by_user_id": alex.ID,
	})
	if _, err := q.SoftDeleteExpense(ctx, sqlc.SoftDeleteExpenseParams{
		DeletedAt: sql.NullString{String: now, Valid: true},
		UpdatedAt: now,
		ID:        delFixed.ID,
		GroupID:   gid,
	}); err != nil {
		t.Fatalf("soft delete fixed parent: %v", err)
	}

	// Verify group scope conservation and exact fixed/variable + merchant numbers for 2026-12.
	decGroup := getSpending("?period=month&month=2026-12&scope=group&include_items=true")
	assertSpendingSlicesConserved(t, "dec-group", decGroup)

	// Fixed: Rent (200000 gross, 20000 confirmed, 5000 pending) + FiberNet deleted-parent refund (7500 confirmed).
	if decGroup.FixedVsVariable.FixedGrossMinor != 200000 ||
		decGroup.FixedVsVariable.FixedConfirmedRefundsMinor != 27500 ||
		decGroup.FixedVsVariable.FixedNetMinor != 172500 ||
		decGroup.FixedVsVariable.FixedPendingRefundsMinor != 5000 {
		t.Fatalf("unexpected dec fixed totals: %+v", decGroup.FixedVsVariable)
	}
	// Personal: Costco #0421 (1005) + Costco desc (1000) = 2005.
	if decGroup.SharedVsPersonal.PersonalGrossMinor != 2005 ||
		decGroup.SharedVsPersonal.PersonalNetMinor != 2005 {
		t.Fatalf("unexpected dec personal totals: %+v", decGroup.SharedVsPersonal)
	}

	// Verify merchant grouping, display_name preference (payee over description), avg rounding, and refund-only FiberNet.
	byKey := make(map[string]SpendingMerchantDTO, len(decGroup.TopMerchants))
	var mGross, mConfirmed, mNet, mPending int64
	for _, m := range decGroup.TopMerchants {
		byKey[m.MerchantKey] = m
		mGross += m.GrossSpendMinor
		mConfirmed += m.ConfirmedRefundsMinor
		mNet += m.NetSpendMinor
		mPending += m.PendingRefundsMinor
	}
	if len(decGroup.TopMerchants) != 5 {
		t.Fatalf("expected 5 distinct merchants in decGroup, got %d (%+v)", len(decGroup.TopMerchants), decGroup.TopMerchants)
	}
	if mGross != decGroup.GrossSpendMinor || mConfirmed != decGroup.ConfirmedRefundsMinor || mNet != decGroup.NetSpendMinor || mPending != decGroup.PendingRefundsMinor {
		t.Fatalf("top_merchants totals (%d/%d/%d/%d) != headline (%d/%d/%d/%d)",
			mGross, mConfirmed, mNet, mPending,
			decGroup.GrossSpendMinor, decGroup.ConfirmedRefundsMinor, decGroup.NetSpendMinor, decGroup.PendingRefundsMinor)
	}
	costco, ok := byKey["costco"]
	if !ok {
		t.Fatalf("expected merchant key 'costco' in %+v", decGroup.TopMerchants)
	}
	// (1005 + 1000) / 2 = 2005 / 2 = 1002.5 -> half-away-from-zero = 1003.
	if costco.DisplayName != "Costco #0421" || costco.VisitCount != 2 || costco.GrossSpendMinor != 2005 || costco.AvgExpenseMinor != 1003 {
		t.Fatalf("expected Costco payee preferred with avg 1003, got %+v", costco)
	}
	whse, ok := byKey["costco whse"]
	if !ok || whse.VisitCount != 2 || whse.NetSpendMinor != 8000 || whse.AvgExpenseMinor != 4000 {
		t.Fatalf("expected 'costco whse' grouped with 2 visits / 8000 net / 4000 avg, got ok=%v %+v", ok, whse)
	}
	fiber, ok := byKey["fibernet isp"]
	if !ok || fiber.DisplayName != "FiberNet ISP" || fiber.VisitCount != 0 || fiber.RefundCount != 1 || fiber.NetSpendMinor != -7500 || fiber.AvgExpenseMinor != 0 {
		t.Fatalf("expected refund-only soft-deleted parent FiberNet ISP, got ok=%v %+v", ok, fiber)
	}
	// Verify every SpendingItemDTO carries a matching non-empty merchant_key present in TopMerchants.
	for _, it := range decGroup.Items {
		if it.MerchantKey == "" {
			t.Fatalf("expected non-empty merchant_key on item %+v", it)
		}
		if _, exists := byKey[it.MerchantKey]; !exists {
			t.Fatalf("item merchant_key %q missing from top_merchants %+v", it.MerchantKey, decGroup.TopMerchants)
		}
		if it.ExpenseID == delFixed.ID && it.MerchantKey != "fibernet isp" {
			t.Fatalf("expected refund on deleted parent to inherit merchant_key 'fibernet isp', got %+v", it)
		}
	}

	// Verify my_share scope conservation.
	decMyShare := getSpending("?period=month&month=2026-12&scope=my_share&include_items=true")
	assertSpendingSlicesConserved(t, "dec-my-share", decMyShare)
	if decMyShare.FixedVsVariable.FixedGrossMinor != 100000 || decMyShare.FixedVsVariable.FixedConfirmedRefundsMinor != 13750 {
		t.Fatalf("unexpected my_share fixed totals: %+v", decMyShare.FixedVsVariable)
	}

	// Verify category filter on mixed-category receipt conserves filtered slice across all slices.
	decGroc := getSpending("?period=month&month=2026-12&scope=group&category=Groceries&include_items=true")
	assertSpendingSlicesConserved(t, "dec-groceries-group", decGroc)
	// Groceries gross: Trader Joe's slice (6000) + Costco (2005) + Costco WHSE (8000) = 16005.
	// Confirmed refunds: Trader Joe's Groceries slice (600).
	if decGroc.GrossSpendMinor != 16005 || decGroc.ConfirmedRefundsMinor != 600 || decGroc.NetSpendMinor != 15405 {
		t.Fatalf("unexpected dec groceries summary: %+v", decGroc)
	}
	if decGroc.FixedVsVariable.VariableNetMinor != 15405 || decGroc.FixedVsVariable.FixedNetMinor != 0 {
		t.Fatalf("unexpected dec groceries fixed/variable: %+v", decGroc.FixedVsVariable)
	}
	decGrocMyShare := getSpending("?period=month&month=2026-12&scope=my_share&category=Groceries")
	assertSpendingSlicesConserved(t, "dec-groceries-my-share", decGrocMyShare)

	// Verify quarter/year/all_time conservation too.
	for _, qs := range []string{
		"?period=quarter&quarter=2026-Q4&scope=group",
		"?period=year&year=2026&scope=my_share",
		"?period=all_time&scope=group",
	} {
		assertSpendingSlicesConserved(t, qs, getSpending(qs))
	}
}

func TestSpendingSlices_UnitMerchantEdgesAndRounding(t *testing.T) {
	// Direct unit test for half-away-from-zero rounding.
	roundCases := []struct {
		num, den, want int64
	}{
		{0, 0, 0},
		{1000, 0, 0},
		{1005, 2, 503},
		{1004, 2, 502},
		{-1005, 2, -503},
		{10, 3, 3},
		{5, 3, 2},
		{1, 2, 1},
		{-1, 2, -1},
	}
	for _, tc := range roundCases {
		if got := roundHalfAwayFromZeroDiv(tc.num, tc.den); got != tc.want {
			t.Fatalf("roundHalfAwayFromZeroDiv(%d, %d) = %d, want %d", tc.num, tc.den, got, tc.want)
		}
	}

	// Build 10 distinct merchants (plus blank, punctuation-only, frequency tie-break, and orphan refund).
	grp := sqlc.Group{ID: "g1", Currency: "USD"}
	exps := make([]sqlc.Expense, 0, 14)
	for i := 1; i <= 10; i++ {
		exps = append(exps, sqlc.Expense{
			ID:           fmt.Sprintf("m-%02d", i),
			GroupID:      "g1",
			Payee:        fmt.Sprintf("Merchant %02d", i),
			Description:  "purchase",
			ExpenseDate:  "2026-12-01",
			AmountMinor:  int64(i * 1000),
			Currency:     "USD",
			SplitMode:    "equal",
			Category:     "Shopping",
			TagsJson:     "[]",
			PaidByUserID: "u1",
		})
	}
	// Tie-break test on identical key "cafe rio" with equal net spend:
	// frequency wins over length, and length wins when frequency ties.
	exps = append(exps,
		sqlc.Expense{ID: "c1", GroupID: "g1", Payee: "Cafe Rio", Description: "Lunch", ExpenseDate: "2026-12-02", AmountMinor: 1000, Currency: "USD", SplitMode: "equal", Category: "Dining", TagsJson: "[]"},
		sqlc.Expense{ID: "c2", GroupID: "g1", Payee: "Cafe Rio", Description: "Lunch", ExpenseDate: "2026-12-03", AmountMinor: 1000, Currency: "USD", SplitMode: "equal", Category: "Dining", TagsJson: "[]"},
		sqlc.Expense{ID: "c3", GroupID: "g1", Payee: "CAFE RIO!!", Description: "Lunch", ExpenseDate: "2026-12-04", AmountMinor: 1000, Currency: "USD", SplitMode: "equal", Category: "Dining", TagsJson: "[]"},
		// Shorter wins on equal count:
		sqlc.Expense{ID: "s1", GroupID: "g1", Payee: "Alpha #1", Description: "Shop", ExpenseDate: "2026-12-05", AmountMinor: 500, Currency: "USD", SplitMode: "equal", Category: "Shopping", TagsJson: "[]"},
		sqlc.Expense{ID: "s2", GroupID: "g1", Payee: "Alpha", Description: "Shop", ExpenseDate: "2026-12-06", AmountMinor: 500, Currency: "USD", SplitMode: "equal", Category: "Shopping", TagsJson: "[]"},
		// Blank payee & description -> "unknown"
		sqlc.Expense{ID: "u1", GroupID: "g1", Payee: "  ", Description: "   ", ExpenseDate: "2026-12-07", AmountMinor: 25000, Currency: "USD", SplitMode: "personal", Category: "Other", TagsJson: "[]"},
		// Punctuation-only -> deterministic lower trimmed raw key
		sqlc.Expense{ID: "p1", GroupID: "g1", Payee: "!!!", Description: "Symbols", ExpenseDate: "2026-12-08", AmountMinor: 24000, Currency: "USD", SplitMode: "personal", Category: "Other", TagsJson: "[]"},
	)
	// Orphan refund (no matching parent expense) -> falls back to refund description.
	refunds := []sqlc.Refund{
		{
			ID:          "r-orphan",
			GroupID:     "g1",
			ExpenseID:   "missing-parent",
			Description: "Orphan Credit",
			RefundDate:  "2026-12-09",
			AmountMinor: 100,
			Currency:    "USD",
			Mode:        "custom",
			Status:      "confirmed",
			SplitsJson:  `{"u1":100}`,
		},
	}

	period, err := parseSpendingPeriod("month", "2026-12", "", "", time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("parse period: %v", err)
	}
	sum := aggregateSpendingFromRows(grp, exps, map[string][]sqlc.ExpenseItem{}, refunds, SpendingAggregationOptions{
		Period:       period,
		Scope:        SpendingScopeGroup,
		IncludeItems: true,
	})
	assertSpendingSlicesConserved(t, "unit-edges", sum)
	if len(sum.TopMerchants) != 8 {
		t.Fatalf("expected top_merchants capped at 8, got %d (%+v)", len(sum.TopMerchants), sum.TopMerchants)
	}
	// Top two are blank ("unknown", 25000) and punctuation-only ("!!!", 24000).
	if sum.TopMerchants[0].MerchantKey != "unknown" || sum.TopMerchants[0].DisplayName != "Unknown" {
		t.Fatalf("expected blank merchant bucket 'unknown'/'Unknown' at rank 0, got %+v", sum.TopMerchants[0])
	}
	if sum.TopMerchants[1].MerchantKey != "!!!" || sum.TopMerchants[1].DisplayName != "!!!" {
		t.Fatalf("expected punctuation-only merchant bucket '!!!' at rank 1, got %+v", sum.TopMerchants[1])
	}
	// Verify descending net spend order across all 8.
	for i := 1; i < len(sum.TopMerchants); i++ {
		if sum.TopMerchants[i].NetSpendMinor > sum.TopMerchants[i-1].NetSpendMinor {
			t.Fatalf("top_merchants not sorted DESC at %d: %+v", i, sum.TopMerchants)
		}
	}
	// Check frequency and length tie-breaks on the full un-capped helper.
	agg := make(map[string]*merchantAggEntry)
	for _, exp := range exps {
		k, d, fp := resolveMerchantIdentity(exp.Payee, exp.Description)
		e := ensureMerchantAgg(agg, k)
		e.gross += exp.AmountMinor
		e.visitCount++
		if fp {
			recordMerchantName(&e.expPayeeNames, d)
		} else {
			recordMerchantName(&e.expDescNames, d)
		}
	}
	if got := agg["cafe rio"].displayName(); got != "Cafe Rio" {
		t.Fatalf("expected frequency tie-break 'Cafe Rio', got %q", got)
	}
	if got := agg["alpha"].displayName(); got != "Alpha" {
		t.Fatalf("expected shorter-length tie-break 'Alpha', got %q", got)
	}
	// Verify orphan refund item fell back to refund description.
	var foundOrphan bool
	for _, it := range sum.Items {
		if it.ID == "r-orphan" {
			foundOrphan = true
			if it.MerchantKey != "orphan credit" {
				t.Fatalf("expected orphan refund merchant_key 'orphan credit', got %q", it.MerchantKey)
			}
		}
	}
	if !foundOrphan {
		t.Fatalf("expected orphan refund in items")
	}
}

func TestMCPGetMonthlySpending_NoTopMerchantsLeak(t *testing.T) {
	h := newMCPTestHarness(t, []string{"alex@example.com"}, nil, 30)
	ts := httptest.NewServer(h.router)
	t.Cleanup(ts.Close)

	resp, body := doRefundReq(t, ts, h.sessions, h.alex.ID, http.MethodPost, "/api/groups", map[string]any{
		"name":           "MCP Privacy Group",
		"member_ids":     []string{h.sam.ID},
		"simplify_debts": false,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create group status=%d body=%s", resp.StatusCode, string(body))
	}
	var grp GroupDetailDTO
	if err := json.Unmarshal(body, &grp); err != nil {
		t.Fatalf("decode group: %v", err)
	}

	expResp, expBody := doRefundReq(t, ts, h.sessions, h.alex.ID, http.MethodPost, "/api/groups/"+grp.ID+"/expenses", map[string]any{
		"payee":           "Secret Boutique #42",
		"description":     "Gift purchase",
		"amount_minor":    4200,
		"expense_date":    "2026-12-03",
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
		"participants":    []string{h.alex.ID, h.sam.ID},
		"category":        "Shopping",
	})
	if expResp.StatusCode != http.StatusCreated {
		t.Fatalf("create expense status=%d body=%s", expResp.StatusCode, string(expBody))
	}

	for _, tc := range []struct {
		name string
		args map[string]any
	}{
		{
			name: "single_month",
			args: map[string]any{"group_id": grp.ID, "month": "2026-12"},
		},
		{
			name: "multi_month_range",
			args: map[string]any{"group_id": grp.ID, "from_month": "2026-11", "to_month": "2026-12"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res, body := h.callTool(t, h.alexToken, "get_monthly_spending", tc.args)
			if res.IsError {
				t.Fatalf("get_monthly_spending %s failed: %+v", tc.name, body)
			}
			raw := res.Content[0].Text
			for _, forbidden := range []string{"top_merchants", "shared_vs_personal", "fixed_vs_variable", "insights", "category_movers", "prior_net_minor", "delta_minor", "prior_period_label", "pace", "daily_net", "wrapped", "by_category_net", "biggest_expense", "most_visited_merchant", "highest_spend_month", "total_refunds_recovered_minor", "Secret Boutique"} {
				if strings.Contains(raw, forbidden) {
					t.Fatalf("get_monthly_spending %s leaked %q: %s", tc.name, forbidden, raw)
				}
			}
		})
	}
}

func TestSpendingInsights_MoversAndCategoryDeltas(t *testing.T) {
	ctx := context.Background()
	sqlDB := openTestDB(t)
	q := sqlc.New(sqlDB)
	sessions, err := auth.NewSessionManager([]byte("insights-test-secret-32-bytes!!!"), false)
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
	alex, err := q.CreateUser(ctx, sqlc.CreateUserParams{ID: "u-alex", Email: "alex@example.com", Name: "Alex", CreatedAt: now})
	if err != nil {
		t.Fatalf("create alex: %v", err)
	}
	sam, err := q.CreateUser(ctx, sqlc.CreateUserParams{ID: "u-sam", Email: "sam@example.com", Name: "Sam", CreatedAt: now})
	if err != nil {
		t.Fatalf("create sam: %v", err)
	}

	resp, body := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups", map[string]any{
		"name":           "Insights Group",
		"member_ids":     []string{sam.ID},
		"simplify_debts": false,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create group status=%d body=%s", resp.StatusCode, string(body))
	}
	var grp GroupDetailDTO
	if err := json.Unmarshal(body, &grp); err != nil {
		t.Fatalf("decode group: %v", err)
	}

	postExp := func(payload map[string]any) string {
		r, b := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+grp.ID+"/expenses", payload)
		if r.StatusCode != http.StatusCreated {
			t.Fatalf("create expense status=%d body=%s", r.StatusCode, string(b))
		}
		var out ExpenseDetailDTO
		if err := json.Unmarshal(b, &out); err != nil {
			t.Fatalf("decode expense: %v", err)
		}
		return out.ID
	}
	postRefund := func(expID string, payload map[string]any) {
		r, b := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+grp.ID+"/expenses/"+expID+"/refunds", payload)
		if r.StatusCode != http.StatusCreated {
			t.Fatalf("create refund status=%d body=%s", r.StatusCode, string(b))
		}
	}
	getSpending := func(userID, qs string) SpendingSummaryDTO {
		r, b := doRefundReq(t, ts, sessions, userID, http.MethodGet, "/api/groups/"+grp.ID+"/spending?"+qs, nil)
		if r.StatusCode != http.StatusOK {
			t.Fatalf("get spending %q status=%d body=%s", qs, r.StatusCode, string(b))
		}
		var out SpendingSummaryDTO
		if err := json.Unmarshal(b, &out); err != nil {
			t.Fatalf("decode spending %q: %v", qs, err)
		}
		return out
	}

	// Prior year (2025) baseline for year-over-year check.
	postExp(map[string]any{
		"payee":           "Airline",
		"description":     "2025 Flight",
		"amount_minor":    50000,
		"expense_date":    "2025-05-10",
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"category":        "Travel",
	})

	// Q3 2026 (2026-08) baseline for quarter-over-quarter check ($250 so Q4 drop ranks in top 3).
	postExp(map[string]any{
		"payee":           "Clinic",
		"description":     "Summer checkup",
		"amount_minor":    25000,
		"expense_date":    "2026-08-12",
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"category":        "Health",
	})

	// October 2026 (prior month for November 2026):
	// Dining: $200.00 -> drops to $0.00 in Nov (delta -$200.00, -100.0%)
	postExp(map[string]any{
		"payee":           "Bistro",
		"description":     "Oct dinner",
		"amount_minor":    20000,
		"expense_date":    "2026-10-05",
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"category":        "Dining",
		"tags":            []string{"food"},
	})
	// Groceries: $100.00 -> rises to $180.00 in Nov (delta +$80.00, +80.0%)
	postExp(map[string]any{
		"payee":           "Market",
		"description":     "Oct groceries",
		"amount_minor":    10000,
		"expense_date":    "2026-10-08",
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"category":        "Groceries",
		"tags":            []string{"food"},
	})
	// Utilities: $50.00 -> unchanged at $50.00 in Nov (delta 0, must be excluded from movers)
	postExp(map[string]any{
		"payee":           "Power Co",
		"description":     "Oct power",
		"amount_minor":    5000,
		"expense_date":    "2026-10-10",
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"category":        "Utilities",
	})
	// Transport: $40.00 -> rises to $120.00 in Nov (delta +$80.00, +200.0%; ties Groceries abs delta!)
	postExp(map[string]any{
		"payee":           "Transit",
		"description":     "Oct pass",
		"amount_minor":    4000,
		"expense_date":    "2026-10-12",
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"category":        "Transport",
	})

	// November 2026 (non-current past month relative to Dec 2026):
	// Groceries: $200.00 gross, $20.00 confirmed refund, $99.00 pending refund -> $180.00 net (received by Sam, credited equally -> my_share delta uses CreditedByUser!)
	gNovID := postExp(map[string]any{
		"payee":           "Market",
		"description":     "Nov groceries",
		"amount_minor":    20000,
		"expense_date":    "2026-11-04",
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"category":        "Groceries",
		"tags":            []string{"food"},
	})
	postRefund(gNovID, map[string]any{
		"description":         "Spoiled produce",
		"refund_date":         "2026-11-05",
		"mode":                "proportional",
		"status":              "confirmed",
		"received_by_user_id": sam.ID,
		"amount_minor":        2000,
	})
	postRefund(gNovID, map[string]any{
		"description":         "Pending grocery adjustment",
		"refund_date":         "2026-11-06",
		"mode":                "proportional",
		"status":              "pending",
		"received_by_user_id": alex.ID,
		"amount_minor":        9900,
	})
	// Utilities unchanged ($50.00)
	postExp(map[string]any{
		"payee":           "Power Co",
		"description":     "Nov power",
		"amount_minor":    5000,
		"expense_date":    "2026-11-10",
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"category":        "Utilities",
	})
	// Transport: $120.00 (+$80.00 vs Oct)
	postExp(map[string]any{
		"payee":           "Transit",
		"description":     "Nov pass",
		"amount_minor":    12000,
		"expense_date":    "2026-11-12",
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"category":        "Transport",
	})
	// Entertainment (new category, $0 -> $60.00, personal to Sam so excluded from Alex's my_share and involved_only):
	postExp(map[string]any{
		"payee":           "Cinema",
		"description":     "Sam movie",
		"amount_minor":    6000,
		"expense_date":    "2026-11-15",
		"paid_by_user_id": sam.ID,
		"split_mode":      "personal",
		"category":        "Entertainment",
	})

	// 1. Month: 2026-11 vs October 2026.
	nov := getSpending(alex.ID, "period=month&month=2026-11")
	if nov.Insights == nil {
		t.Fatalf("expected insights for 2026-11")
	}
	if nov.Insights.PriorPeriodLabel != "October 2026" {
		t.Fatalf("prior_period_label = %q, want October 2026", nov.Insights.PriorPeriodLabel)
	}
	if nov.Insights.Pace != nil {
		t.Fatalf("expected pace omitted for non-current month 2026-11, got %+v", nov.Insights.Pace)
	}
	if len(nov.Insights.CategoryMovers) != 3 {
		t.Fatalf("expected top 3 movers, got %+v", nov.Insights.CategoryMovers)
	}
	// Order: Dining (-20000, -100.0%), Groceries (+8000, +80.0%), Transport (+8000, +200.0%) [ties sorted category ASC!]
	m0, m1, m2 := nov.Insights.CategoryMovers[0], nov.Insights.CategoryMovers[1], nov.Insights.CategoryMovers[2]
	if m0.Category != "Dining" || m0.CurrentNetMinor != 0 || m0.PriorNetMinor != 20000 || m0.DeltaMinor != -20000 || m0.DeltaPct == nil || *m0.DeltaPct != -100 {
		t.Fatalf("unexpected mover[0] (dropped category): %+v", m0)
	}
	if m1.Category != "Groceries" || m1.CurrentNetMinor != 18000 || m1.PriorNetMinor != 10000 || m1.DeltaMinor != 8000 || m1.DeltaPct == nil || *m1.DeltaPct != 80 {
		t.Fatalf("unexpected mover[1]: %+v", m1)
	}
	if m2.Category != "Transport" || m2.CurrentNetMinor != 12000 || m2.PriorNetMinor != 4000 || m2.DeltaMinor != 8000 || m2.DeltaPct == nil || *m2.DeltaPct != 200 {
		t.Fatalf("unexpected mover[2]: %+v", m2)
	}

	// Verify CategorySpendingDTO prior_net_minor and delta_minor match movers & handle new category ($0 prior).
	byCat := make(map[string]CategorySpendingDTO, len(nov.ByCategory))
	for _, c := range nov.ByCategory {
		byCat[c.Category] = c
	}
	if c := byCat["Groceries"]; c.PriorNetMinor == nil || *c.PriorNetMinor != 10000 || c.DeltaMinor == nil || *c.DeltaMinor != 8000 {
		t.Fatalf("Groceries prior/delta mismatch: %+v", c)
	}
	if c := byCat["Utilities"]; c.PriorNetMinor == nil || *c.PriorNetMinor != 5000 || c.DeltaMinor == nil || *c.DeltaMinor != 0 {
		t.Fatalf("Utilities prior/delta mismatch: %+v", c)
	}
	if c := byCat["Entertainment"]; c.PriorNetMinor == nil || *c.PriorNetMinor != 0 || c.DeltaMinor == nil || *c.DeltaMinor != 6000 {
		t.Fatalf("Entertainment new-category prior/delta mismatch: %+v", c)
	}

	// 2. Single-category filter omits category_movers (and insights on past month), keeps category prior/delta.
	novGroceries := getSpending(alex.ID, "period=month&month=2026-11&category=Groceries")
	if novGroceries.Insights != nil {
		t.Fatalf("expected nil insights for single-category past month filter, got %+v", novGroceries.Insights)
	}
	if len(novGroceries.ByCategory) != 1 || novGroceries.ByCategory[0].PriorNetMinor == nil || *novGroceries.ByCategory[0].PriorNetMinor != 10000 || *novGroceries.ByCategory[0].DeltaMinor != 8000 {
		t.Fatalf("filtered Groceries prior/delta mismatch: %+v", novGroceries.ByCategory)
	}

	// 3. Tag filter narrows movers to tagged rows only (food -> Dining -$200, Groceries +$80).
	novFood := getSpending(alex.ID, "period=month&month=2026-11&tag=food")
	if novFood.Insights == nil || len(novFood.Insights.CategoryMovers) != 2 {
		t.Fatalf("expected 2 food-tagged movers, got %+v", novFood.Insights)
	}
	if novFood.Insights.CategoryMovers[0].Category != "Dining" || novFood.Insights.CategoryMovers[1].Category != "Groceries" {
		t.Fatalf("unexpected food-tagged movers: %+v", novFood.Insights.CategoryMovers)
	}

	// 4. scope=my_share uses Alex's exact share (50% of shared; Sam's refund payout still credits Alex $10!).
	novMyShare := getSpending(alex.ID, "period=month&month=2026-11&scope=my_share")
	if novMyShare.Insights == nil || len(novMyShare.Insights.CategoryMovers) != 3 {
		t.Fatalf("expected 3 my_share movers, got %+v", novMyShare.Insights)
	}
	ms0, ms1 := novMyShare.Insights.CategoryMovers[0], novMyShare.Insights.CategoryMovers[1]
	if ms0.Category != "Dining" || ms0.CurrentNetMinor != 0 || ms0.PriorNetMinor != 10000 || ms0.DeltaMinor != -10000 {
		t.Fatalf("unexpected my_share mover[0]: %+v", ms0)
	}
	if ms1.Category != "Groceries" || ms1.CurrentNetMinor != 9000 || ms1.PriorNetMinor != 5000 || ms1.DeltaMinor != 4000 {
		t.Fatalf("unexpected my_share mover[1] (refund credited by user): %+v", ms1)
	}

	// 4b. involved_only=true excludes Sam's personal Entertainment expense.
	novInvolved := getSpending(alex.ID, "period=month&month=2026-11&involved_only=true")
	for _, m := range novInvolved.Insights.CategoryMovers {
		if m.Category == "Entertainment" {
			t.Fatalf("involved_only should exclude Sam's personal Entertainment, got %+v", novInvolved.Insights.CategoryMovers)
		}
	}
	for _, c := range novInvolved.ByCategory {
		if c.Category == "Entertainment" {
			t.Fatalf("involved_only by_category should exclude Sam's personal Entertainment, got %+v", novInvolved.ByCategory)
		}
	}

	// 5. Quarter: 2026-Q4 vs Q3 2026.
	q4 := getSpending(alex.ID, "period=quarter&quarter=2026-Q4")
	if q4.Insights == nil || q4.Insights.PriorPeriodLabel != "Q3 2026" {
		t.Fatalf("expected Q4 prior_period_label=Q3 2026, got %+v", q4.Insights)
	}
	var foundHealthDrop, foundGroceriesNew bool
	for _, m := range q4.Insights.CategoryMovers {
		if m.Category == "Health" && m.CurrentNetMinor == 0 && m.PriorNetMinor == 25000 && m.DeltaMinor == -25000 {
			foundHealthDrop = true
		}
		if m.Category == "Groceries" && m.PriorNetMinor == 0 && m.DeltaMinor == 28000 && m.DeltaPct == nil {
			foundGroceriesNew = true
		}
	}
	if !foundHealthDrop || !foundGroceriesNew {
		t.Fatalf("unexpected Q4 movers: %+v", q4.Insights.CategoryMovers)
	}
	// Confirm new category in Q4 has delta_pct == nil in JSON (omitted).
	for _, c := range q4.ByCategory {
		if c.Category == "Groceries" {
			if c.PriorNetMinor == nil || *c.PriorNetMinor != 0 || c.DeltaMinor == nil || *c.DeltaMinor != 28000 {
				t.Fatalf("unexpected Q4 Groceries prior/delta: %+v", c)
			}
		}
	}

	// 6. Year: 2026 vs 2025.
	y26 := getSpending(alex.ID, "period=year&year=2026")
	if y26.Insights == nil || y26.Insights.PriorPeriodLabel != "2025" {
		t.Fatalf("expected 2026 prior_period_label=2025, got %+v", y26.Insights)
	}
	if y26.Insights.CategoryMovers[0].Category != "Travel" || y26.Insights.CategoryMovers[0].DeltaMinor != -50000 {
		t.Fatalf("expected Travel -$500 top YoY mover, got %+v", y26.Insights.CategoryMovers)
	}

	// 7. all_time omits insights and all category prior/delta fields.
	allTime := getSpending(alex.ID, "period=all_time")
	if allTime.Insights != nil {
		t.Fatalf("expected nil insights for all_time, got %+v", allTime.Insights)
	}
	for _, c := range allTime.ByCategory {
		if c.PriorNetMinor != nil || c.DeltaMinor != nil {
			t.Fatalf("expected nil prior/delta on all_time category %+v", c)
		}
	}
}

func TestSpendingInsights_PaceAndProjection(t *testing.T) {
	if got := roundHalfAwayFromZeroMulDiv(1001, 31, 10); got != 3103 {
		t.Fatalf("roundHalfAwayFromZeroMulDiv(1001,31,10) = %d, want 3103", got)
	}
	if got := roundHalfAwayFromZeroMulDiv(1, 3, 2); got != 2 {
		t.Fatalf("roundHalfAwayFromZeroMulDiv(1,3,2) = %d, want 2", got)
	}
	if got := roundHalfAwayFromZeroMulDiv(-1, 3, 2); got != -2 {
		t.Fatalf("roundHalfAwayFromZeroMulDiv(-1,3,2) = %d, want -2", got)
	}

	grp := sqlc.Group{ID: "g1", Currency: "USD"}
	now := time.Date(2026, 12, 10, 14, 0, 0, 0, time.UTC)
	decPeriod, err := parseSpendingPeriod("month", "2026-12", "", "", now)
	if err != nil {
		t.Fatalf("parse dec period: %v", err)
	}
	novPeriod, err := parseSpendingPeriod("month", "2026-11", "", "", now)
	if err != nil {
		t.Fatalf("parse nov period: %v", err)
	}

	// Case A: Full 6+ months history (older 2026-04 expense must NOT widen window past 6 months).
	fullExps := []sqlc.Expense{
		{ID: "old", GroupID: "g1", ExpenseDate: "2026-04-01", AmountMinor: 999999, Category: "Housing", TagsJson: "[]", SplitMode: "equal"},
		{ID: "m1", GroupID: "g1", ExpenseDate: "2026-06-05", AmountMinor: 10000, Category: "Groceries", TagsJson: "[]", SplitMode: "equal"},
		{ID: "m2", GroupID: "g1", ExpenseDate: "2026-07-05", AmountMinor: 20000, Category: "Groceries", TagsJson: "[]", SplitMode: "equal"},
		{ID: "m3", GroupID: "g1", ExpenseDate: "2026-08-05", AmountMinor: 30000, Category: "Groceries", TagsJson: "[]", SplitMode: "equal"},
		{ID: "m4", GroupID: "g1", ExpenseDate: "2026-09-05", AmountMinor: 40000, Category: "Groceries", TagsJson: "[]", SplitMode: "equal"},
		{ID: "m5", GroupID: "g1", ExpenseDate: "2026-10-05", AmountMinor: 50000, Category: "Groceries", TagsJson: "[]", SplitMode: "equal"},
		{ID: "m6", GroupID: "g1", ExpenseDate: "2026-11-05", AmountMinor: 60000, Category: "Dining", TagsJson: "[]", SplitMode: "equal"},
		{ID: "cur", GroupID: "g1", ExpenseDate: "2026-12-03", AmountMinor: 15005, Category: "Groceries", TagsJson: "[]", SplitMode: "equal"},
	}
	fullRefunds := []sqlc.Refund{
		{ID: "r1", GroupID: "g1", ExpenseID: "m1", RefundDate: "2026-06-10", AmountMinor: 2000, Status: "confirmed", Mode: "proportional", SplitsJson: `{"u1":1000,"u2":1000}`},
		// Pending refund must not reduce pace or rolling average.
		{ID: "r2", GroupID: "g1", ExpenseID: "cur", RefundDate: "2026-12-04", AmountMinor: 5000, Status: "pending", Mode: "proportional", SplitsJson: `{"u1":2500,"u2":2500}`},
	}
	// Prior 6 months net: 8000 + 20000 + 30000 + 40000 + 50000 + 60000 = 208000; /6 = 34666.666... -> 34667.
	// Current month net: 15005; days 10/31 -> daily_avg = round(15005/10) = 1501; projected = round(15005*31/10) = 46516.
	// delta_vs_avg = 46516 - 34667 = 11849.
	sumA := aggregateSpendingFromRows(grp, fullExps, map[string][]sqlc.ExpenseItem{}, fullRefunds, SpendingAggregationOptions{
		Period: decPeriod,
		Scope:  SpendingScopeGroup,
		Now:    now,
	})
	if sumA.Insights == nil || sumA.Insights.Pace == nil {
		t.Fatalf("expected pace for current month, got %+v", sumA.Insights)
	}
	pA := sumA.Insights.Pace
	if pA.DaysElapsed != 10 || pA.DaysInMonth != 31 || pA.DailyAvgMinor != 1501 || pA.ProjectedNetMinor != 46516 || pA.RollingAvgMonths != 6 || pA.RollingAvgMinor != 34667 || pA.DeltaVsAvgMinor != 11849 {
		t.Fatalf("unexpected Case A pace: %+v", pA)
	}

	// Single-category filter on current month keeps pace & prior_period_label, omits category_movers,
	// and preserves rolling_avg_months=6 (not narrowed to only months with Dining!).
	sumDining := aggregateSpendingFromRows(grp, fullExps, map[string][]sqlc.ExpenseItem{}, fullRefunds, SpendingAggregationOptions{
		Period:         decPeriod,
		Scope:          SpendingScopeGroup,
		FilterCategory: "Dining",
		Now:            now,
	})
	if sumDining.Insights == nil || sumDining.Insights.Pace == nil || len(sumDining.Insights.CategoryMovers) != 0 || sumDining.Insights.PriorPeriodLabel != "November 2026" {
		t.Fatalf("unexpected Dining-filtered insights: %+v", sumDining.Insights)
	}
	if sumDining.Insights.Pace.RollingAvgMonths != 6 || sumDining.Insights.Pace.RollingAvgMinor != 10000 || sumDining.Insights.Pace.ProjectedNetMinor != 0 || sumDining.Insights.Pace.DeltaVsAvgMinor != -10000 {
		t.Fatalf("unexpected Dining-filtered pace: %+v", sumDining.Insights.Pace)
	}

	// Case B: Non-current month omits pace.
	sumNov := aggregateSpendingFromRows(grp, fullExps, map[string][]sqlc.ExpenseItem{}, fullRefunds, SpendingAggregationOptions{
		Period: novPeriod,
		Scope:  SpendingScopeGroup,
		Now:    now,
	})
	if sumNov.Insights == nil || sumNov.Insights.Pace != nil {
		t.Fatalf("expected nil pace for non-current month, got %+v", sumNov.Insights)
	}

	// Case C: Group started 3 months ago (2026-09), with $0 in 2026-10 -> rolling_avg_months == 3.
	shortExps := []sqlc.Expense{
		{ID: "s1", GroupID: "g1", ExpenseDate: "2026-09-12", AmountMinor: 9000, Category: "Groceries", TagsJson: "[]", SplitMode: "equal"},
		{ID: "s2", GroupID: "g1", ExpenseDate: "2026-11-12", AmountMinor: 12000, Category: "Groceries", TagsJson: "[]", SplitMode: "equal"},
		{ID: "s3", GroupID: "g1", ExpenseDate: "2026-12-01", AmountMinor: 5000, Category: "Groceries", TagsJson: "[]", SplitMode: "equal"},
	}
	sumShort := aggregateSpendingFromRows(grp, shortExps, map[string][]sqlc.ExpenseItem{}, nil, SpendingAggregationOptions{
		Period: decPeriod,
		Scope:  SpendingScopeGroup,
		Now:    now,
	})
	// Prior 3 months (Sep, Oct, Nov): (9000 + 0 + 12000) / 3 = 7000; Dec projected: 5000*31/10 = 15500.
	pS := sumShort.Insights.Pace
	if pS == nil || pS.RollingAvgMonths != 3 || pS.RollingAvgMinor != 7000 || pS.ProjectedNetMinor != 15500 || pS.DeltaVsAvgMinor != 8500 {
		t.Fatalf("unexpected Case C pace: %+v", pS)
	}

	// Case D: 0 closed prior months -> rolling_avg_months == 0, rolling_avg_minor == 0, delta_vs_avg_minor == 0.
	firstMonthExps := []sqlc.Expense{
		{ID: "f1", GroupID: "g1", ExpenseDate: "2026-12-02", AmountMinor: 3000, Category: "Dining", TagsJson: "[]", SplitMode: "equal"},
	}
	sumFirst := aggregateSpendingFromRows(grp, firstMonthExps, map[string][]sqlc.ExpenseItem{}, nil, SpendingAggregationOptions{
		Period: decPeriod,
		Scope:  SpendingScopeGroup,
		Now:    now,
	})
	pF := sumFirst.Insights.Pace
	if pF == nil || pF.RollingAvgMonths != 0 || pF.RollingAvgMinor != 0 || pF.DeltaVsAvgMinor != 0 || pF.DailyAvgMinor != 300 || pF.ProjectedNetMinor != 9300 {
		t.Fatalf("unexpected Case D pace: %+v", pF)
	}

	// Case E: Net <= 0 in current month -> daily_avg_minor == 0, projected_net_minor == 0, delta_vs_avg_minor == -rolling_avg_minor.
	negExps := []sqlc.Expense{
		{ID: "n0", GroupID: "g1", ExpenseDate: "2026-11-15", AmountMinor: 10000, Category: "Shopping", TagsJson: "[]", SplitMode: "equal"},
		{ID: "n1", GroupID: "g1", ExpenseDate: "2026-12-02", AmountMinor: 2000, Category: "Shopping", TagsJson: "[]", SplitMode: "equal"},
	}
	negRefunds := []sqlc.Refund{
		{ID: "nr1", GroupID: "g1", ExpenseID: "n0", RefundDate: "2026-12-05", AmountMinor: 8000, Status: "confirmed", Mode: "proportional", SplitsJson: `{"u1":8000}`},
	}
	sumNeg := aggregateSpendingFromRows(grp, negExps, map[string][]sqlc.ExpenseItem{}, negRefunds, SpendingAggregationOptions{
		Period: decPeriod,
		Scope:  SpendingScopeGroup,
		Now:    now,
	})
	pN := sumNeg.Insights.Pace
	if pN == nil || pN.DailyAvgMinor != 0 || pN.ProjectedNetMinor != 0 || pN.RollingAvgMonths != 1 || pN.RollingAvgMinor != 10000 || pN.DeltaVsAvgMinor != -10000 {
		t.Fatalf("unexpected Case E pace (net <= 0): %+v", pN)
	}

	// Case F: scope=my_share parity on pace (using OwedByExp & CreditedByUser).
	owed := map[string]map[string]int64{
		"n0": {"u1": 5000, "u2": 5000},
		"n1": {"u1": 2000},
	}
	sumMS := aggregateSpendingFromRows(grp, negExps, map[string][]sqlc.ExpenseItem{}, negRefunds, SpendingAggregationOptions{
		Period:    decPeriod,
		Scope:     SpendingScopeMyShare,
		CallerID:  "u1",
		OwedByExp: owed,
		Now:       now,
	})
	// u1 net in Dec = 2000 - 8000 = -6000 (clamped to 0); u1 net in Nov = 5000.
	pMS := sumMS.Insights.Pace
	if pMS == nil || pMS.DailyAvgMinor != 0 || pMS.ProjectedNetMinor != 0 || pMS.RollingAvgMonths != 1 || pMS.RollingAvgMinor != 5000 || pMS.DeltaVsAvgMinor != -5000 {
		t.Fatalf("unexpected Case F my_share pace: %+v", pMS)
	}

	// Case G: Prior-month pending refund MUST NOT widen rolling_avg_months (only confirmed refunds/expenses count).
	pendingPriorExps := []sqlc.Expense{
		{ID: "p-oct", GroupID: "g1", ExpenseDate: "2026-10-10", AmountMinor: 10000, Category: "Groceries", TagsJson: "[]", SplitMode: "equal"},
		{ID: "p-nov", GroupID: "g1", ExpenseDate: "2026-11-10", AmountMinor: 20000, Category: "Groceries", TagsJson: "[]", SplitMode: "equal"},
		{ID: "p-dec", GroupID: "g1", ExpenseDate: "2026-12-02", AmountMinor: 5000, Category: "Groceries", TagsJson: "[]", SplitMode: "equal"},
	}
	pendingPriorRefunds := []sqlc.Refund{
		{ID: "r-aug-pending", GroupID: "g1", ExpenseID: "p-oct", RefundDate: "2026-08-05", AmountMinor: 1500, Status: "pending", Mode: "proportional", SplitsJson: `{"u1":1500}`},
	}
	sumPend := aggregateSpendingFromRows(grp, pendingPriorExps, map[string][]sqlc.ExpenseItem{}, pendingPriorRefunds, SpendingAggregationOptions{
		Period: decPeriod,
		Scope:  SpendingScopeGroup,
		Now:    now,
	})
	pPend := sumPend.Insights.Pace
	if pPend == nil || pPend.RollingAvgMonths != 2 || pPend.RollingAvgMinor != 15000 {
		t.Fatalf("expected pending refund in 2026-08 not to widen rolling_avg_months beyond 2, got %+v", pPend)
	}
}

func TestResolvePriorSpendingPeriod(t *testing.T) {
	// Jan -> Dec previous year
	jan, err := parseSpendingPeriod("month", "2026-01", "", "", time.Date(2026, 1, 15, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("parse jan: %v", err)
	}
	prevJan, ok := resolvePriorSpendingPeriod(jan)
	if !ok || prevJan.Key != "2025-12" || prevJan.Label != "December 2025" || prevJan.FromDate != "2025-12-01" || prevJan.ToDate != "2025-12-31" {
		t.Fatalf("prior of 2026-01 = (%+v, %v), want 2025-12 / December 2025", prevJan, ok)
	}

	// Q1 -> Q4 previous year
	q1, err := parseSpendingPeriod("quarter", "", "2026-Q1", "", time.Date(2026, 1, 15, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("parse q1: %v", err)
	}
	prevQ1, ok := resolvePriorSpendingPeriod(q1)
	if !ok || prevQ1.Key != "2025-Q4" || prevQ1.Label != "Q4 2025" || prevQ1.FromDate != "2025-10-01" || prevQ1.ToDate != "2025-12-31" {
		t.Fatalf("prior of 2026-Q1 = (%+v, %v), want 2025-Q4 / Q4 2025", prevQ1, ok)
	}

	// Year 0001 boundaries return false (no year 0000).
	for _, tc := range []struct {
		name string
		p    ResolvedSpendingPeriod
	}{
		{"month_0001_01", ResolvedSpendingPeriod{Period: SpendingPeriodMonth, Year: 1, Month: 1, Key: "0001-01"}},
		{"quarter_0001_Q1", ResolvedSpendingPeriod{Period: SpendingPeriodQuarter, Year: 1, Quarter: 1, Key: "0001-Q1"}},
		{"year_0001", ResolvedSpendingPeriod{Period: SpendingPeriodYear, Year: 1, Key: "0001"}},
		{"all_time", ResolvedSpendingPeriod{Period: SpendingPeriodAllTime, Key: "all_time"}},
	} {
		if got, ok := resolvePriorSpendingPeriod(tc.p); ok {
			t.Fatalf("%s: expected ok=false, got (%+v, true)", tc.name, got)
		}
	}

	// MonthSet override omits PriorNetMinor, DeltaMinor, and Insights.
	grp := sqlc.Group{ID: "g1", Currency: "USD"}
	exps := []sqlc.Expense{
		{ID: "e1", GroupID: "g1", ExpenseDate: "2026-11-10", AmountMinor: 10000, Category: "Dining", TagsJson: "[]", SplitMode: "equal"},
		{ID: "e2", GroupID: "g1", ExpenseDate: "2026-12-10", AmountMinor: 20000, Category: "Dining", TagsJson: "[]", SplitMode: "equal"},
	}
	now := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
	dec, _ := parseSpendingPeriod("month", "2026-12", "", "", now)
	msSum := aggregateSpendingFromRows(grp, exps, map[string][]sqlc.ExpenseItem{}, nil, SpendingAggregationOptions{
		Period:   dec,
		MonthSet: map[string]struct{}{"2026-12": {}},
		Scope:    SpendingScopeGroup,
		Now:      now,
	})
	if msSum.Insights != nil {
		t.Fatalf("expected nil Insights with MonthSet override, got %+v", msSum.Insights)
	}
	if len(msSum.ByCategory) != 1 || msSum.ByCategory[0].PriorNetMinor != nil || msSum.ByCategory[0].DeltaMinor != nil {
		t.Fatalf("expected nil PriorNetMinor/DeltaMinor with MonthSet override, got %+v", msSum.ByCategory)
	}
	if len(msSum.DailyNet) != 0 {
		t.Fatalf("expected empty DailyNet with MonthSet override, got %+v", msSum.DailyNet)
	}
	yr26, _ := parseSpendingPeriod("year", "", "", "2026", now)
	msYearSum := aggregateSpendingFromRows(grp, exps, map[string][]sqlc.ExpenseItem{}, nil, SpendingAggregationOptions{
		Period:   yr26,
		MonthSet: map[string]struct{}{"2026-11": {}, "2026-12": {}},
		Scope:    SpendingScopeGroup,
		Now:      now,
	})
	if msYearSum.Wrapped != nil {
		t.Fatalf("expected nil Wrapped with MonthSet override on year period, got %+v", msYearSum.Wrapped)
	}
}

func TestSpendingVisuals_ByCategoryNetAndDailyNet(t *testing.T) {
	ctx := context.Background()
	sqlDB := openTestDB(t)
	q := sqlc.New(sqlDB)
	sessions, err := auth.NewSessionManager([]byte("visuals-test-secret-32-bytes!!!!"), false)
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
	alex, err := q.CreateUser(ctx, sqlc.CreateUserParams{ID: "u-alex", Email: "alex@example.com", Name: "Alex", CreatedAt: now})
	if err != nil {
		t.Fatalf("create alex: %v", err)
	}
	sam, err := q.CreateUser(ctx, sqlc.CreateUserParams{ID: "u-sam", Email: "sam@example.com", Name: "Sam", CreatedAt: now})
	if err != nil {
		t.Fatalf("create sam: %v", err)
	}

	resp, body := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups", map[string]any{
		"name":           "Visuals Group",
		"member_ids":     []string{sam.ID},
		"simplify_debts": false,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create group status=%d body=%s", resp.StatusCode, string(body))
	}
	var grp GroupDetailDTO
	if err := json.Unmarshal(body, &grp); err != nil {
		t.Fatalf("decode group: %v", err)
	}

	postExp := func(payload map[string]any) string {
		r, b := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+grp.ID+"/expenses", payload)
		if r.StatusCode != http.StatusCreated {
			t.Fatalf("create expense status=%d body=%s", r.StatusCode, string(b))
		}
		var out ExpenseDetailDTO
		if err := json.Unmarshal(b, &out); err != nil {
			t.Fatalf("decode expense: %v", err)
		}
		return out.ID
	}
	postRefund := func(expID string, payload map[string]any) {
		r, b := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+grp.ID+"/expenses/"+expID+"/refunds", payload)
		if r.StatusCode != http.StatusCreated {
			t.Fatalf("create refund status=%d body=%s", r.StatusCode, string(b))
		}
	}
	getSpending := func(userID, qs string) SpendingSummaryDTO {
		r, b := doRefundReq(t, ts, sessions, userID, http.MethodGet, "/api/groups/"+grp.ID+"/spending?"+qs, nil)
		if r.StatusCode != http.StatusOK {
			t.Fatalf("get spending %q status=%d body=%s", qs, r.StatusCode, string(b))
		}
		var out SpendingSummaryDTO
		if err := json.Unmarshal(b, &out); err != nil {
			t.Fatalf("decode spending %q: %v", qs, err)
		}
		return out
	}

	// October 2026 mixed-category receipt: Groceries $60 + Dining $40 = $100.
	mixID := postExp(map[string]any{
		"payee":           "Superstore",
		"description":     "Mixed run",
		"amount_minor":    10000,
		"expense_date":    "2026-10-05",
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"category":        "Groceries",
		"items": []map[string]any{
			{"name": "Produce", "amount_minor": 6000, "quantity": 1, "category": "Groceries", "assigned_user_ids": []string{alex.ID, sam.ID}},
			{"name": "Sushi", "amount_minor": 4000, "quantity": 1, "category": "Dining", "assigned_user_ids": []string{alex.ID, sam.ID}},
		},
	})
	// Refund $20 on Oct 10 (proportional: Groceries -$12, Dining -$8).
	postRefund(mixID, map[string]any{
		"description":         "Partial return",
		"refund_date":         "2026-10-10",
		"mode":                "proportional",
		"status":              "confirmed",
		"received_by_user_id": alex.ID,
		"amount_minor":        2000,
	})
	// Pending refund on Oct 11 (pending-only day: must NOT appear in DailyNet).
	postRefund(mixID, map[string]any{
		"description":         "Pending return",
		"refund_date":         "2026-10-11",
		"mode":                "proportional",
		"status":              "pending",
		"received_by_user_id": alex.ID,
		"amount_minor":        500,
	})
	// Pending refund on already-active Oct 05 (must NOT increment item_count or alter net_spend_minor).
	postRefund(mixID, map[string]any{
		"description":         "Pending same-day return",
		"refund_date":         "2026-10-05",
		"mode":                "proportional",
		"status":              "pending",
		"received_by_user_id": alex.ID,
		"amount_minor":        300,
	})
	// Expense + full confirmed refund on same day (Oct 15) netting to $0 (must remain active with item_count=2, zero category omitted from ByCategoryNet).
	zeroID := postExp(map[string]any{
		"payee":           "Bookshop",
		"description":     "Returned same day",
		"amount_minor":    2500,
		"expense_date":    "2026-10-15",
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"category":        "Shopping",
	})
	postRefund(zeroID, map[string]any{
		"description":         "Full return",
		"refund_date":         "2026-10-15",
		"mode":                "full",
		"status":              "confirmed",
		"received_by_user_id": alex.ID,
	})
	// Prior-month expense fully refunded in Nov 2026 to test negative-net bucket/day.
	novCarryID := postExp(map[string]any{
		"payee":           "Tech Shop",
		"description":     "Headphones",
		"amount_minor":    15000,
		"expense_date":    "2026-10-20",
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"category":        "Travel",
	})
	postRefund(novCarryID, map[string]any{
		"description":         "Returned headphones",
		"refund_date":         "2026-11-02",
		"mode":                "full",
		"status":              "confirmed",
		"received_by_user_id": alex.ID,
	})

	oct := getSpending(alex.ID, "period=month&month=2026-10&trend_months=3")
	if oct.Wrapped != nil {
		t.Fatalf("expected nil wrapped for month period, got %+v", oct.Wrapped)
	}
	if len(oct.DailyNet) != 4 {
		t.Fatalf("expected exactly 4 active daily_net points in Oct, got %+v", oct.DailyNet)
	}
	var dailySum int64
	for i, pt := range oct.DailyNet {
		if i > 0 && pt.Date <= oct.DailyNet[i-1].Date {
			t.Fatalf("daily_net not strictly sorted ascending: %+v", oct.DailyNet)
		}
		dailySum += pt.NetSpendMinor
	}
	if dailySum != oct.NetSpendMinor {
		t.Fatalf("sum(daily_net)=%d != net_spend_minor=%d (%+v)", dailySum, oct.NetSpendMinor, oct.DailyNet)
	}
	byDate := make(map[string]SpendingDailyPointDTO, len(oct.DailyNet))
	for _, pt := range oct.DailyNet {
		byDate[pt.Date] = pt
	}
	if oct.DailyNet[0].Date != "2026-10-05" || oct.DailyNet[1].Date != "2026-10-10" || oct.DailyNet[2].Date != "2026-10-15" || oct.DailyNet[3].Date != "2026-10-20" {
		t.Fatalf("unexpected Oct daily_net dates: %+v", oct.DailyNet)
	}
	if p := byDate["2026-10-05"]; p.NetSpendMinor != 10000 || p.ItemCount != 1 {
		t.Fatalf("pending refund on active Oct 05 must not affect net or count, got %+v", p)
	}
	if _, ok := byDate["2026-10-11"]; ok {
		t.Fatalf("pending-only date 2026-10-11 must not appear in daily_net: %+v", oct.DailyNet)
	}
	if _, ok := byDate["2026-11-02"]; ok {
		t.Fatalf("out-of-month date 2026-11-02 must not appear in Oct daily_net: %+v", oct.DailyNet)
	}
	if p := byDate["2026-10-10"]; p.NetSpendMinor != -2000 || p.ItemCount != 1 {
		t.Fatalf("expected Oct 10 refund-only day (-2000, count 1), got %+v", p)
	}
	if p := byDate["2026-10-15"]; p.NetSpendMinor != 0 || p.ItemCount != 2 {
		t.Fatalf("expected Oct 15 offset day (0, count 2), got %+v", p)
	}

	// DailyNet under scope=my_share uses exact owed minus credited share.
	octMS := getSpending(alex.ID, "period=month&month=2026-10&scope=my_share")
	if len(octMS.DailyNet) != 4 || octMS.DailyNet[0].NetSpendMinor != 5000 || octMS.DailyNet[1].NetSpendMinor != -1000 || octMS.DailyNet[2].NetSpendMinor != 0 || octMS.DailyNet[3].NetSpendMinor != 7500 {
		t.Fatalf("unexpected my_share Oct daily_net: %+v", octMS.DailyNet)
	}

	// Verify sum(bucket.ByCategoryNet) == bucket.NetSpendMinor across all trend buckets, and zero Shopping omitted.
	for _, b := range oct.Trends {
		var bSum int64
		for cat, v := range b.ByCategoryNet {
			if v == 0 {
				t.Fatalf("bucket %s leaked zero entry for %q: %+v", b.Key, cat, b.ByCategoryNet)
			}
			bSum += v
		}
		if bSum != b.NetSpendMinor {
			t.Fatalf("bucket %s sum(by_category_net)=%d != net_spend_minor=%d (%+v)", b.Key, bSum, b.NetSpendMinor, b.ByCategoryNet)
		}
		if b.Key == "2026-10" {
			if _, hasShop := b.ByCategoryNet["Shopping"]; hasShop {
				t.Fatalf("expected zero-net Shopping omitted from 2026-10 by_category_net, got %+v", b.ByCategoryNet)
			}
			if b.ByCategoryNet["Groceries"] != 4800 || b.ByCategoryNet["Dining"] != 3200 || b.ByCategoryNet["Travel"] != 15000 {
				t.Fatalf("unexpected 2026-10 by_category_net: %+v", b.ByCategoryNet)
			}
		}
	}

	// Negative-net month (Nov 2026: -$150 Travel refund).
	nov := getSpending(alex.ID, "period=month&month=2026-11&trend_months=3")
	if nov.NetSpendMinor != -15000 || len(nov.DailyNet) != 1 || nov.DailyNet[0].Date != "2026-11-02" || nov.DailyNet[0].NetSpendMinor != -15000 {
		t.Fatalf("unexpected negative-net Nov summary/daily: net=%d daily=%+v", nov.NetSpendMinor, nov.DailyNet)
	}
	for _, b := range nov.Trends {
		var bSum int64
		for _, v := range b.ByCategoryNet {
			bSum += v
		}
		if bSum != b.NetSpendMinor {
			t.Fatalf("nov trend bucket %s sum=%d != net=%d", b.Key, bSum, b.NetSpendMinor)
		}
	}

	// Quarter, Year, All-Time omit DailyNet.
	for _, qs := range []string{"period=quarter&quarter=2026-Q4", "period=year&year=2026", "period=all_time"} {
		s := getSpending(alex.ID, qs)
		if len(s.DailyNet) != 0 {
			t.Fatalf("expected daily_net omitted for %s, got %+v", qs, s.DailyNet)
		}
	}

	// Category filter on mixed receipt keeps Trends.ByCategoryNet and Wrapped.ByMember conserving exact net spend!
	q4Dining := getSpending(alex.ID, "period=quarter&quarter=2026-Q4&category=Dining")
	if q4Dining.NetSpendMinor != 3200 || q4Dining.Wrapped == nil {
		t.Fatalf("unexpected Q4 Dining summary: net=%d wrapped=%+v", q4Dining.NetSpendMinor, q4Dining.Wrapped)
	}
	for _, b := range q4Dining.Trends {
		var bSum int64
		for _, v := range b.ByCategoryNet {
			bSum += v
		}
		if bSum != b.NetSpendMinor {
			t.Fatalf("Q4 Dining trend %s sum(by_category_net)=%d != net=%d", b.Key, bSum, b.NetSpendMinor)
		}
	}
	if len(q4Dining.Wrapped.ByMember) != 2 {
		t.Fatalf("expected 2 members on Q4 Dining wrapped, got %+v", q4Dining.Wrapped.ByMember)
	}
	var mSum int64
	for _, m := range q4Dining.Wrapped.ByMember {
		if m.NetSpendMinor != 1600 {
			t.Fatalf("expected each member net=1600 on Q4 Dining, got %+v", q4Dining.Wrapped.ByMember)
		}
		mSum += m.NetSpendMinor
	}
	if mSum != q4Dining.NetSpendMinor {
		t.Fatalf("Q4 Dining sum(wrapped.by_member)=%d != net_spend_minor=%d (%+v)", mSum, q4Dining.NetSpendMinor, q4Dining.Wrapped.ByMember)
	}
	if q4Dining.Wrapped.BiggestExpense == nil || q4Dining.Wrapped.BiggestExpense.AmountMinor != 4000 || q4Dining.Wrapped.BiggestExpense.Category != "Dining" {
		t.Fatalf("unexpected Q4 Dining biggest_expense: %+v", q4Dining.Wrapped.BiggestExpense)
	}

	// scope=my_share&category=Dining scales both BiggestExpense and ByMember accurately.
	q4DiningMS := getSpending(alex.ID, "period=quarter&quarter=2026-Q4&scope=my_share&category=Dining")
	if q4DiningMS.NetSpendMinor != 1600 || q4DiningMS.Wrapped == nil || q4DiningMS.Wrapped.BiggestExpense.AmountMinor != 2000 || len(q4DiningMS.Wrapped.ByMember) != 1 || q4DiningMS.Wrapped.ByMember[0].NetSpendMinor != 1600 {
		t.Fatalf("unexpected my_share Q4 Dining wrapped: net=%d wrapped=%+v", q4DiningMS.NetSpendMinor, q4DiningMS.Wrapped)
	}

	// Direct aggregation checks: mixed-case category merging ("dining" vs "Dining"),
	// negative-net category inside a positive-net month, odd-penny AllocateExactWeights,
	// and negative matchedMinor in scaleMemberMapForFilter via AllocateSignedExactWeights.
	unitGrp := sqlc.Group{ID: "g-unit", Currency: "USD", CategoriesJson: `["Groceries","Dining","Travel"]`}
	unitNow := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
	unitDec, _ := parseSpendingPeriod("month", "2026-12", "", "", unitNow)
	unitExps := []sqlc.Expense{
		{ID: "u1", GroupID: "g-unit", ExpenseDate: "2026-12-01", AmountMinor: 1000, Category: "dining", TagsJson: "[]", SplitMode: "equal"},
		{ID: "u2", GroupID: "g-unit", ExpenseDate: "2026-12-02", AmountMinor: 500, Category: "Dining", TagsJson: "[]", SplitMode: "equal"},
		{ID: "u3", GroupID: "g-unit", ExpenseDate: "2026-12-03", AmountMinor: 5000, Category: "Groceries", TagsJson: "[]", SplitMode: "equal"},
		{ID: "u4", GroupID: "g-unit", ExpenseDate: "2026-11-20", AmountMinor: 2000, Category: "Travel", TagsJson: "[]", SplitMode: "equal"},
	}
	unitRefs := []sqlc.Refund{
		{ID: "ur1", GroupID: "g-unit", ExpenseID: "u4", RefundDate: "2026-12-04", AmountMinor: 2000, Status: "confirmed", Mode: "full", SplitsJson: `{"u-a":1000,"u-b":1000}`},
	}
	unitSum := aggregateSpendingFromRows(unitGrp, unitExps, map[string][]sqlc.ExpenseItem{}, unitRefs, SpendingAggregationOptions{
		Period:        unitDec,
		Scope:         SpendingScopeGroup,
		IncludeTrends: true,
		TrendMonths:   2,
		Now:           unitNow,
	})
	if unitSum.NetSpendMinor != 4500 {
		t.Fatalf("expected positive net month 4500, got %d", unitSum.NetSpendMinor)
	}
	var decBucket SpendingTrendBucketDTO
	for _, b := range unitSum.Trends {
		if b.Key == "2026-12" {
			decBucket = b
		}
	}
	if decBucket.ByCategoryNet["Dining"] != 1500 || decBucket.ByCategoryNet["Groceries"] != 5000 || decBucket.ByCategoryNet["Travel"] != -2000 {
		t.Fatalf("expected merged Dining=1500, Groceries=5000, negative Travel=-2000 inside positive month, got %+v", decBucket.ByCategoryNet)
	}

	// Odd-penny unequal mixed receipt (101 cents split 1:2 weights -> 34/67).
	oddScaled := scaleMemberMapForFilter(SpendingScopeGroup, "u-a", map[string]int64{"u-a": 1, "u-b": 2}, 300, 101, true)
	if oddScaled["u-a"]+oddScaled["u-b"] != 101 {
		t.Fatalf("odd-penny scaleMemberMapForFilter did not conserve 101: %+v", oddScaled)
	}
	// Negative matchedMinor with positive weights uses AllocateSignedExactWeights.
	negScaled := scaleMemberMapForFilter(SpendingScopeGroup, "u-a", map[string]int64{"u-a": 1, "u-b": 2}, 300, -101, true)
	if negScaled["u-a"]+negScaled["u-b"] != -101 || negScaled["u-a"] >= 0 || negScaled["u-b"] >= 0 {
		t.Fatalf("negative scaleMemberMapForFilter did not conserve -101 via signed allocation: %+v", negScaled)
	}
}

func TestSpendingWrapped_HighlightsAndTags(t *testing.T) {
	ctx := context.Background()
	sqlDB := openTestDB(t)
	q := sqlc.New(sqlDB)
	sessions, err := auth.NewSessionManager([]byte("wrapped-test-secret-32-bytes!!!!"), false)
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
	alex, err := q.CreateUser(ctx, sqlc.CreateUserParams{ID: "u-alex", Email: "alex@example.com", Name: "Alex", CreatedAt: now})
	if err != nil {
		t.Fatalf("create alex: %v", err)
	}
	sam, err := q.CreateUser(ctx, sqlc.CreateUserParams{ID: "u-sam", Email: "sam@example.com", Name: "Sam", CreatedAt: now})
	if err != nil {
		t.Fatalf("create sam: %v", err)
	}

	resp, body := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups", map[string]any{
		"name":           "Wrapped Group",
		"member_ids":     []string{sam.ID},
		"simplify_debts": false,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create group status=%d body=%s", resp.StatusCode, string(body))
	}
	var grp GroupDetailDTO
	if err := json.Unmarshal(body, &grp); err != nil {
		t.Fatalf("decode group: %v", err)
	}

	postExp := func(userID string, payload map[string]any) string {
		r, b := doRefundReq(t, ts, sessions, userID, http.MethodPost, "/api/groups/"+grp.ID+"/expenses", payload)
		if r.StatusCode != http.StatusCreated {
			t.Fatalf("create expense status=%d body=%s", r.StatusCode, string(b))
		}
		var out ExpenseDetailDTO
		if err := json.Unmarshal(b, &out); err != nil {
			t.Fatalf("decode expense: %v", err)
		}
		return out.ID
	}
	postRefund := func(expID string, payload map[string]any) {
		r, b := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+grp.ID+"/expenses/"+expID+"/refunds", payload)
		if r.StatusCode != http.StatusCreated {
			t.Fatalf("create refund status=%d body=%s", r.StatusCode, string(b))
		}
	}
	getSpending := func(userID, qs string) SpendingSummaryDTO {
		r, b := doRefundReq(t, ts, sessions, userID, http.MethodGet, "/api/groups/"+grp.ID+"/spending?"+qs, nil)
		if r.StatusCode != http.StatusOK {
			t.Fatalf("get spending %q status=%d body=%s", qs, r.StatusCode, string(b))
		}
		var out SpendingSummaryDTO
		if err := json.Unmarshal(b, &out); err != nil {
			t.Fatalf("decode spending %q: %v", qs, err)
		}
		return out
	}
	getTagsRaw := func(userID, qs string) (SpendingTagsResponseDTO, []byte) {
		r, b := doRefundReq(t, ts, sessions, userID, http.MethodGet, "/api/groups/"+grp.ID+"/spending/tags?"+qs, nil)
		if r.StatusCode != http.StatusOK {
			t.Fatalf("get tags %q status=%d body=%s", qs, r.StatusCode, string(b))
		}
		var out SpendingTagsResponseDTO
		if err := json.Unmarshal(b, &out); err != nil {
			t.Fatalf("decode tags %q: %v", qs, err)
		}
		return out, b
	}

	// Empty year omits Wrapped.
	emptyYear := getSpending(alex.ID, "period=year&year=2024")
	if emptyYear.Wrapped != nil {
		t.Fatalf("expected nil wrapped on empty year, got %+v", emptyYear.Wrapped)
	}

	// Single active month in 2025 omits HighestSpendMonth.
	solo25ID := postExp(alex.ID, map[string]any{
		"payee":           "Solo Cafe",
		"description":     "Coffee",
		"amount_minor":    1200,
		"expense_date":    "2025-03-10",
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"category":        "Dining",
		"tags":            []string{"solo-month"},
	})
	y25 := getSpending(alex.ID, "period=year&year=2025")
	if y25.Wrapped == nil || y25.Wrapped.HighestSpendMonth != nil || y25.Wrapped.ExpenseCount != 1 {
		t.Fatalf("expected single-month 2025 wrapped with nil HighestSpendMonth, got %+v", y25.Wrapped)
	}

	// Refund-only period (2025-Q2): 0 expenses, 1 confirmed refund -> Wrapped != nil with BiggestExpense/MostVisitedMerchant/HighestSpendMonth nil.
	postRefund(solo25ID, map[string]any{
		"description":         "Delayed refund",
		"refund_date":         "2025-04-05",
		"mode":                "full",
		"status":              "confirmed",
		"received_by_user_id": alex.ID,
	})
	q2_25 := getSpending(alex.ID, "period=quarter&quarter=2025-Q2")
	if q2_25.Wrapped == nil || q2_25.Wrapped.ExpenseCount != 0 || q2_25.Wrapped.RefundCount != 1 || q2_25.Wrapped.TotalRefundsRecoveredMinor != 1200 {
		t.Fatalf("unexpected refund-only wrapped: %+v", q2_25.Wrapped)
	}
	if q2_25.Wrapped.BiggestExpense != nil || q2_25.Wrapped.MostVisitedMerchant != nil || q2_25.Wrapped.HighestSpendMonth != nil {
		t.Fatalf("expected nil expense/merchant/month on refund-only wrapped, got %+v", q2_25.Wrapped)
	}

	// Year 2026: test tie-breaking on BiggestExpense (newer date wins), MostVisitedMerchant (visits desc, net desc), HighestSpendMonth.
	// Alpha Cafe: 2 visits, $30 total net. Beta Roasters: 2 visits, $50 total net (Beta wins tie!).
	postExp(alex.ID, map[string]any{
		"payee":           "Alpha Cafe",
		"description":     "Latte 1",
		"amount_minor":    1500,
		"expense_date":    "2026-01-05",
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"category":        "Dining",
		"tags":            []string{"trip"},
	})
	postExp(alex.ID, map[string]any{
		"payee":           "Alpha Cafe",
		"description":     "Latte 2",
		"amount_minor":    1500,
		"expense_date":    "2026-01-06",
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"category":        "Dining",
	})
	postExp(alex.ID, map[string]any{
		"payee":           "Beta Roasters",
		"description":     "Beans 1",
		"amount_minor":    2500,
		"expense_date":    "2026-02-10",
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"category":        "Groceries",
		"tags":            []string{"trip"},
	})
	postExp(alex.ID, map[string]any{
		"payee":           "Beta Roasters",
		"description":     "Beans 2",
		"amount_minor":    2500,
		"expense_date":    "2026-02-11",
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"category":        "Groceries",
		"tags":            []string{"trip"},
	})
	// Sam-only personal expense (caller Alex owes 0): huge $500 at Alpha Cafe in 2026-03.
	// In group scope it wins BiggestExpense and gives Alpha Cafe 3 visits; in Alex's my_share it is excluded!
	samPersonalID := postExp(sam.ID, map[string]any{
		"payee":           "Alpha Cafe",
		"description":     "Sam private event",
		"amount_minor":    50000,
		"expense_date":    "2026-03-01",
		"paid_by_user_id": sam.ID,
		"split_mode":      "personal",
		"category":        "Dining",
	})
	// Two tied $200 expenses: older on 2026-01-20, newer on 2026-04-12 -> newer wins when Sam's personal is excluded.
	postExp(alex.ID, map[string]any{
		"payee":           "Older Hotel",
		"description":     "Jan stay",
		"amount_minor":    20000,
		"expense_date":    "2026-01-20",
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"category":        "Travel",
		"tags":            []string{"trip"},
	})
	newerHotelID := postExp(alex.ID, map[string]any{
		"payee":           "Newer Hotel",
		"description":     "Apr stay",
		"amount_minor":    20000,
		"expense_date":    "2026-04-12",
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"category":        "Travel",
		"tags":            []string{"trip"},
	})
	// Confirmed refund on Newer Hotel ($40.00) received by Sam, credited equally.
	postRefund(newerHotelID, map[string]any{
		"description":         "Resort fee waived",
		"refund_date":         "2026-04-15",
		"mode":                "proportional",
		"status":              "confirmed",
		"received_by_user_id": sam.ID,
		"amount_minor":        4000,
	})
	// Pending refund must NOT count toward RefundCount, TotalRefundsRecoveredMinor, or merchant net.
	postRefund(newerHotelID, map[string]any{
		"description":         "Pending deposit",
		"refund_date":         "2026-04-16",
		"mode":                "proportional",
		"status":              "pending",
		"received_by_user_id": alex.ID,
		"amount_minor":        1000,
	})

	y26 := getSpending(alex.ID, "period=year&year=2026")
	w := y26.Wrapped
	if w == nil {
		t.Fatalf("expected wrapped for 2026")
	}
	if w.BiggestExpense == nil || w.BiggestExpense.ExpenseID != samPersonalID || w.BiggestExpense.AmountMinor != 50000 {
		t.Fatalf("expected Sam personal $500 expense in group scope, got %+v", w.BiggestExpense)
	}
	if w.MostVisitedMerchant == nil || w.MostVisitedMerchant.DisplayName != "Alpha Cafe" || w.MostVisitedMerchant.VisitCount != 3 || w.MostVisitedMerchant.NetSpendMinor != 53000 {
		t.Fatalf("expected Alpha Cafe (3 visits, $530) in group scope, got %+v", w.MostVisitedMerchant)
	}
	// Mar: 50000 (Sam personal) beats Jan (23000), Feb (5000), Apr (16000).
	if w.HighestSpendMonth == nil || w.HighestSpendMonth.Month != "2026-03" || w.HighestSpendMonth.Label != "March 2026" || w.HighestSpendMonth.NetSpendMinor != 50000 {
		t.Fatalf("unexpected group HighestSpendMonth: %+v", w.HighestSpendMonth)
	}
	if w.TotalRefundsRecoveredMinor != 4000 || w.ExpenseCount != 7 || w.RefundCount != 1 {
		t.Fatalf("unexpected wrapped totals/counts: %+v", w)
	}
	if len(w.ByMember) != 2 {
		t.Fatalf("expected 2 members on period wrapped, got %+v", w.ByMember)
	}
	var memberSum int64
	for _, m := range w.ByMember {
		memberSum += m.NetSpendMinor
	}
	if memberSum != y26.NetSpendMinor {
		t.Fatalf("wrapped by_member sum=%d != net=%d", memberSum, y26.NetSpendMinor)
	}

	// scope=my_share excludes Sam's personal expense -> Newer Hotel wins tie-break, Beta Roasters wins visit tie-break, January 2026 wins highest month!
	y26MS := getSpending(alex.ID, "period=year&year=2026&scope=my_share")
	wms := y26MS.Wrapped
	if wms == nil ||
		wms.BiggestExpense == nil || wms.BiggestExpense.ExpenseID != newerHotelID || wms.BiggestExpense.AmountMinor != 10000 ||
		wms.MostVisitedMerchant == nil || wms.MostVisitedMerchant.DisplayName != "Beta Roasters" || wms.MostVisitedMerchant.VisitCount != 2 || wms.MostVisitedMerchant.NetSpendMinor != 2500 ||
		wms.TotalRefundsRecoveredMinor != 2000 ||
		wms.HighestSpendMonth == nil || wms.HighestSpendMonth.Month != "2026-01" || wms.HighestSpendMonth.NetSpendMinor != 11500 ||
		len(wms.ByMember) != 1 || wms.ByMember[0].UserID != alex.ID || wms.ByMember[0].NetSpendMinor != y26MS.NetSpendMinor {
		t.Fatalf("unexpected my_share wrapped: %+v", wms)
	}

	// period=all_time includes Wrapped != nil.
	allTime := getSpending(alex.ID, "period=all_time")
	if allTime.Wrapped == nil || allTime.Wrapped.ExpenseCount != 8 || allTime.Wrapped.RefundCount != 2 {
		t.Fatalf("expected all_time wrapped (8 expenses, 2 confirmed refunds), got %+v", allTime.Wrapped)
	}

	// Tags wrapped (selected tag omits raw JSON "by_member" inside "wrapped", retains top-level ByMember).
	tagTrip, tagTripRaw := getTagsRaw(alex.ID, "tag=trip")
	var rawMap map[string]any
	if err := json.Unmarshal(tagTripRaw, &rawMap); err != nil {
		t.Fatalf("decode raw tags json: %v", err)
	}
	wrappedJSON, ok := rawMap["wrapped"].(map[string]any)
	if !ok {
		t.Fatalf("expected wrapped object in raw tags JSON: %s", string(tagTripRaw))
	}
	if _, leaked := wrappedJSON["by_member"]; leaked {
		t.Fatalf("expected by_member absent inside tags wrapped JSON: %s", string(tagTripRaw))
	}
	if tagTrip.Wrapped == nil || tagTrip.Wrapped.ByMember != nil || len(tagTrip.ByMember) != 2 {
		t.Fatalf("expected tag wrapped without duplicated by_member, got wrapped=%+v top_members=%+v", tagTrip.Wrapped, tagTrip.ByMember)
	}
	if tagTrip.Wrapped.BiggestExpense == nil || tagTrip.Wrapped.BiggestExpense.ExpenseID != newerHotelID {
		t.Fatalf("unexpected trip tag biggest_expense: %+v", tagTrip.Wrapped.BiggestExpense)
	}
	if tagTrip.Wrapped.MostVisitedMerchant == nil || tagTrip.Wrapped.MostVisitedMerchant.DisplayName != "Beta Roasters" || tagTrip.Wrapped.MostVisitedMerchant.VisitCount != 2 {
		t.Fatalf("unexpected trip tag most_visited_merchant: %+v", tagTrip.Wrapped.MostVisitedMerchant)
	}
	if tagTrip.Wrapped.HighestSpendMonth == nil || tagTrip.Wrapped.HighestSpendMonth.Month != "2026-01" || tagTrip.Wrapped.HighestSpendMonth.NetSpendMinor != 21500 {
		t.Fatalf("unexpected trip tag highest_spend_month: %+v", tagTrip.Wrapped.HighestSpendMonth)
	}
	if tagTrip.Wrapped.TotalRefundsRecoveredMinor != 4000 || tagTrip.Wrapped.ExpenseCount != 5 || tagTrip.Wrapped.RefundCount != 1 {
		t.Fatalf("unexpected trip tag wrapped counts: %+v", tagTrip.Wrapped)
	}

	// Tags wrapped under scope=my_share.
	tagTripMS, _ := getTagsRaw(alex.ID, "tag=trip&scope=my_share")
	if tagTripMS.Wrapped == nil || tagTripMS.Wrapped.ByMember != nil || tagTripMS.Wrapped.BiggestExpense.AmountMinor != 10000 || tagTripMS.Wrapped.TotalRefundsRecoveredMinor != 2000 {
		t.Fatalf("unexpected my_share trip tag wrapped: %+v", tagTripMS.Wrapped)
	}

	// Untagged wrapped (Alpha Cafe Latte 2 in Jan + Sam personal at Alpha Cafe in Mar -> 2 visits, Mar wins highest month).
	tagUnt, _ := getTagsRaw(alex.ID, "untagged=true")
	if tagUnt.Wrapped == nil || tagUnt.Wrapped.ByMember != nil || tagUnt.Wrapped.ExpenseCount != 2 || tagUnt.Wrapped.MostVisitedMerchant == nil || tagUnt.Wrapped.MostVisitedMerchant.DisplayName != "Alpha Cafe" || tagUnt.Wrapped.HighestSpendMonth == nil || tagUnt.Wrapped.HighestSpendMonth.Month != "2026-03" {
		t.Fatalf("unexpected untagged wrapped: %+v", tagUnt.Wrapped)
	}

	// Unselected tag overview omits Wrapped.
	tagOverview, _ := getTagsRaw(alex.ID, "")
	if tagOverview.Wrapped != nil {
		t.Fatalf("expected nil wrapped when no tag selected, got %+v", tagOverview.Wrapped)
	}

	// Direct unit checks for tie-breaking helpers:
	// 1. MostVisitedMerchant: confirmed refund breaks visit-count tie; pending refund excluded; merchant_key asc breaks final tie.
	tieMerch := pickMostVisitedMerchant(map[string]*merchantAggEntry{
		"zeta":  {key: "zeta", visitCount: 2, gross: 5000, confirmed: 0, pending: 4000, expPayeeNames: map[string]int{"Zeta": 2}},
		"alpha": {key: "alpha", visitCount: 2, gross: 6000, confirmed: 2000, pending: 0, expPayeeNames: map[string]int{"Alpha": 2}},
	})
	if tieMerch == nil || tieMerch.MerchantKey != "zeta" || tieMerch.NetSpendMinor != 5000 {
		t.Fatalf("expected Zeta (confirmed refund drops Alpha net to 4000; pending excluded from Zeta), got %+v", tieMerch)
	}
	keyTieMerch := pickMostVisitedMerchant(map[string]*merchantAggEntry{
		"beta":  {key: "beta", visitCount: 2, gross: 4000, expPayeeNames: map[string]int{"Beta": 2}},
		"alpha": {key: "alpha", visitCount: 2, gross: 4000, expPayeeNames: map[string]int{"Alpha": 2}},
	})
	if keyTieMerch == nil || keyTieMerch.MerchantKey != "alpha" {
		t.Fatalf("expected alpha key asc to win final merchant tie-break, got %+v", keyTieMerch)
	}

	// 2. HighestSpendMonth: all <= 0 omitted, $0 offset month counts as active, equal max tie-breaks ym desc.
	if got := pickHighestSpendMonth(map[string]int64{"2026-01": -500, "2026-02": -100}); got != nil {
		t.Fatalf("expected nil highest spend month when all months <= 0, got %+v", got)
	}
	if got := pickHighestSpendMonth(map[string]int64{"2026-01": 0, "2026-02": 500}); got == nil || got.Month != "2026-02" {
		t.Fatalf("expected 2026-02 highest spend month when Jan netted to 0, got %+v", got)
	}
	if got := pickHighestSpendMonth(map[string]int64{"2026-01": 1000, "2026-05": 1000}); got == nil || got.Month != "2026-05" {
		t.Fatalf("expected 2026-05 to win equal HighestSpendMonth tie-break, got %+v", got)
	}

	// 3. Both directions of isBetterBiggestExpense (same amount+date ID asc, and opposite).
	if !isBetterBiggestExpense(&SpendingWrappedExpenseDTO{ExpenseID: "b", Date: "2026-05-01", AmountMinor: 100}, 100, "2026-05-01", "a") {
		t.Fatalf("expected smaller ID 'a' to win same-amount same-date tie-break")
	}
	if isBetterBiggestExpense(&SpendingWrappedExpenseDTO{ExpenseID: "a", Date: "2026-05-01", AmountMinor: 100}, 100, "2026-05-01", "b") {
		t.Fatalf("expected larger ID 'b' not to replace 'a' on same-amount same-date tie-break")
	}
}
