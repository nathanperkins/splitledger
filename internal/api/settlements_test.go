package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/nathanperkins/splitledger/internal/api"
	"github.com/nathanperkins/splitledger/internal/auth"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
)

func TestMultiCycleSettlementHistoryPartialPaymentsAndAdjustments(t *testing.T) {
	h := newTestHarness(t, "development", true, auth.OAuthConfig{})
	g := mustCreateGroup(t, h, "Settlement History", []string{"sam@example.com"}, true, h.alex.ID)

	alexCookie := h.sessionCookie(t, h.alex.ID)
	samCookie := h.sessionCookie(t, h.sam.ID)

	// 1. Pre-C1 expense: Alex pays $100.00 split equally ($50.00 each).
	dinner := mustCreateExpense(t, h, g.ID, h.alex.ID, map[string]any{
		"description":     "Dinner",
		"expense_date":    "2026-12-10",
		"amount_minor":    10000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
		"participants":    []string{h.alex.ID, h.sam.ID},
		"tags":            []string{"dining"},
	})

	// 2. C1 settlement: Sam pays Alex $50.00 via venmo.
	rec := h.doJSON(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/settlements", g.ID), map[string]any{
		"from_user_id": h.sam.ID,
		"to_user_id":   h.alex.ID,
		"amount_minor": 5000,
		"method":       "venmo",
		"note":         "Cycle 1 settle",
		"settled_date": "2026-12-12",
	}, samCookie)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create C1 settlement = %d, want 201 (body=%s)", rec.Code, rec.Body.String())
	}
	var c1Resp struct {
		Settlement     api.SettlementDTO       `json:"settlement"`
		NewCheckpoints []api.UserCheckpointDTO `json:"new_checkpoints"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&c1Resp); err != nil {
		t.Fatalf("decode C1 settlement: %v", err)
	}
	if len(c1Resp.NewCheckpoints) != 2 {
		t.Fatalf("C1 new_checkpoints len = %d, want 2", len(c1Resp.NewCheckpoints))
	}
	for _, cp := range c1Resp.NewCheckpoints {
		if cp.Settlement == nil || cp.Settlement.ID != c1Resp.Settlement.ID {
			t.Fatalf("expected C1 checkpoint %s to include triggering settlement, got %+v", cp.ID, cp.Settlement)
		}
	}

	// 3. Post-C1 edit on Dinner ($100 -> $120, creating +$10 / -$10 adjustment) + new Groceries ($60 -> +$30 / -$30).
	rec = h.doJSON(t, http.MethodPatch, fmt.Sprintf("/api/groups/%s/expenses/%s", g.ID, dinner.ID), map[string]any{
		"amount_minor": 12000,
	}, alexCookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("patch dinner = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	mustCreateExpense(t, h, g.ID, h.alex.ID, map[string]any{
		"description":     "Groceries",
		"expense_date":    "2026-12-15",
		"amount_minor":    6000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
		"participants":    []string{h.alex.ID, h.sam.ID},
		"tags":            []string{"groceries"},
	})

	// 4. Partial payment: Sam pays Alex $10.00 via zelle (no checkpoint stamped yet).
	rec = h.doJSON(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/settlements", g.ID), map[string]any{
		"from_user_id": h.sam.ID,
		"to_user_id":   h.alex.ID,
		"amount_minor": 1000,
		"method":       "zelle",
		"note":         "Partial payment",
		"settled_date": "2026-12-18",
	}, samCookie)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create partial settlement = %d, want 201 (body=%s)", rec.Code, rec.Body.String())
	}
	var partialResp struct {
		NewCheckpoints []api.UserCheckpointDTO `json:"new_checkpoints"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&partialResp); err != nil {
		t.Fatalf("decode partial settlement: %v", err)
	}
	if len(partialResp.NewCheckpoints) != 0 {
		t.Fatalf("expected 0 checkpoints for partial payment, got %d", len(partialResp.NewCheckpoints))
	}

	// 5. Final closing payment: Sam pays Alex $30.00 via bank -> closes BOTH partial ($10) and closing ($30) in C2!
	// Before migration 007 this returned HTTP 500 due to UNIQUE(user_checkpoint_id) on settlement_user_checkpoints.
	rec = h.doJSON(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/settlements", g.ID), map[string]any{
		"from_user_id": h.sam.ID,
		"to_user_id":   h.alex.ID,
		"amount_minor": 3000,
		"method":       "bank",
		"note":         "Final cycle 2 settle",
		"settled_date": "2026-12-20",
	}, samCookie)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create C2 settlement = %d, want 201 (body=%s)", rec.Code, rec.Body.String())
	}

	// 6. Without include_settled: checkpoints + latest_checkpoint still include triggering Settlement DTOs.
	rec = h.doJSON(t, http.MethodGet, fmt.Sprintf("/api/groups/%s/ledger", g.ID), nil, alexCookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("get ledger (include_settled=false) = %d, want 200", rec.Code)
	}
	var baseLedger api.LedgerResponse
	if err := json.NewDecoder(rec.Body).Decode(&baseLedger); err != nil {
		t.Fatalf("decode base ledger: %v", err)
	}
	if baseLedger.OpenCycleNetMinor != baseLedger.YourBalanceMinor || baseLedger.YourBalanceMinor != 0 {
		t.Fatalf("expected OpenCycleNet == YourBalance == 0, got open=%d bal=%d", baseLedger.OpenCycleNetMinor, baseLedger.YourBalanceMinor)
	}
	if len(baseLedger.Checkpoints) != 2 {
		t.Fatalf("checkpoints len = %d, want 2", len(baseLedger.Checkpoints))
	}
	if baseLedger.Checkpoints[0].Label != "C2" || baseLedger.Checkpoints[0].Settlement == nil || baseLedger.Checkpoints[0].Settlement.AmountMinor != 3000 {
		t.Fatalf("unexpected C2 checkpoint: %+v", baseLedger.Checkpoints[0])
	}
	if baseLedger.Checkpoints[1].Label != "C1" || baseLedger.Checkpoints[1].Settlement == nil || baseLedger.Checkpoints[1].Settlement.AmountMinor != 5000 {
		t.Fatalf("unexpected C1 checkpoint: %+v", baseLedger.Checkpoints[1])
	}
	if baseLedger.LatestCheckpoint == nil || baseLedger.LatestCheckpoint.Settlement == nil || baseLedger.LatestCheckpoint.Settlement.Method != "bank" {
		t.Fatalf("unexpected latest_checkpoint: %+v", baseLedger.LatestCheckpoint)
	}
	if len(baseLedger.SettledSettlements) != 0 || len(baseLedger.SettledAdjustments) != 0 {
		t.Fatalf("expected empty settled arrays when include_settled=false, got st=%d adj=%d",
			len(baseLedger.SettledSettlements), len(baseLedger.SettledAdjustments))
	}

	// 7. With include_settled=true: verify Alex and Sam views.
	for _, tc := range []struct {
		name      string
		cookie    *http.Cookie
		wantDelta int64
	}{
		{"Alex", alexCookie, 1000},
		{"Sam", samCookie, -1000},
	} {
		rec = h.doJSON(t, http.MethodGet, fmt.Sprintf("/api/groups/%s/ledger?include_settled=true", g.ID), nil, tc.cookie)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s get ledger (include_settled=true) = %d, want 200", tc.name, rec.Code)
		}
		var full api.LedgerResponse
		if err := json.NewDecoder(rec.Body).Decode(&full); err != nil {
			t.Fatalf("%s decode full ledger: %v", tc.name, err)
		}
		if full.OpenCycleNetMinor != full.YourBalanceMinor || full.YourBalanceMinor != 0 {
			t.Fatalf("%s OpenCycleNet=%d YourBalance=%d, want 0", tc.name, full.OpenCycleNetMinor, full.YourBalanceMinor)
		}
		if len(full.SettledSettlements) != 3 {
			t.Fatalf("%s settled_settlements len = %d, want 3 (%+v)", tc.name, len(full.SettledSettlements), full.SettledSettlements)
		}
		if full.SettledSettlements[0].CheckpointLabel != "C2" || full.SettledSettlements[0].AmountMinor != 3000 || full.SettledSettlements[0].Method != "bank" {
			t.Fatalf("%s settled_settlements[0] = %+v, want C2 $30 bank", tc.name, full.SettledSettlements[0])
		}
		if full.SettledSettlements[1].CheckpointLabel != "C2" || full.SettledSettlements[1].AmountMinor != 1000 || full.SettledSettlements[1].Method != "zelle" {
			t.Fatalf("%s settled_settlements[1] = %+v, want C2 $10 zelle", tc.name, full.SettledSettlements[1])
		}
		if full.SettledSettlements[2].CheckpointLabel != "C1" || full.SettledSettlements[2].AmountMinor != 5000 || full.SettledSettlements[2].Method != "venmo" {
			t.Fatalf("%s settled_settlements[2] = %+v, want C1 $50 venmo", tc.name, full.SettledSettlements[2])
		}
		if len(full.SettledAdjustments) != 1 {
			t.Fatalf("%s settled_adjustments len = %d, want 1 (%+v)", tc.name, len(full.SettledAdjustments), full.SettledAdjustments)
		}
		adj := full.SettledAdjustments[0]
		if adj.Description != "Dinner" || adj.DeltaMinor != tc.wantDelta || adj.BaselineCheckpointLabel != "C1" || adj.SettledCheckpointLabel != "C2" || adj.SettledDate != "2026-12-20" {
			t.Fatalf("%s settled adjustment mismatch: %+v", tc.name, adj)
		}
		if len(full.SettledItems) != 2 {
			t.Fatalf("%s settled_items len = %d, want 2 (no duplicate Dinner across C1/C2): %+v", tc.name, len(full.SettledItems), full.SettledItems)
		}
		if full.SettledCount != 2 {
			t.Fatalf("%s settled_count = %d, want 2", tc.name, full.SettledCount)
		}
	}

	// 8. Verify search & tag filtering cleanly scopes settled_settlements and settled_adjustments without altering balances.
	rec = h.doJSON(t, http.MethodGet, fmt.Sprintf("/api/groups/%s/ledger?include_settled=true&tag=dining", g.ID), nil, alexCookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("get ledger filtered by tag = %d, want 200", rec.Code)
	}
	var tagFiltered api.LedgerResponse
	if err := json.NewDecoder(rec.Body).Decode(&tagFiltered); err != nil {
		t.Fatalf("decode tag-filtered ledger: %v", err)
	}
	if len(tagFiltered.SettledSettlements) != 0 {
		t.Fatalf("expected 0 settled_settlements under tag filter, got %d", len(tagFiltered.SettledSettlements))
	}
	if len(tagFiltered.SettledAdjustments) != 1 || tagFiltered.SettledAdjustments[0].Description != "Dinner" {
		t.Fatalf("expected Dinner settled adjustment under tag=dining, got %+v", tagFiltered.SettledAdjustments)
	}

	rec = h.doJSON(t, http.MethodGet, fmt.Sprintf("/api/groups/%s/ledger?include_settled=true&q=zelle", g.ID), nil, alexCookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("get ledger filtered by q=zelle = %d, want 200", rec.Code)
	}
	var qFiltered api.LedgerResponse
	if err := json.NewDecoder(rec.Body).Decode(&qFiltered); err != nil {
		t.Fatalf("decode q-filtered ledger: %v", err)
	}
	if len(qFiltered.SettledSettlements) != 1 || qFiltered.SettledSettlements[0].AmountMinor != 1000 {
		t.Fatalf("expected only $10 zelle payment for q=zelle, got %+v", qFiltered.SettledSettlements)
	}
}

func TestMultiCycleAdjustmentChainingReversalAndMemberScoping(t *testing.T) {
	h := newTestHarness(t, "development", true, auth.OAuthConfig{})
	// 3-person group: Jordan is uninvolved in Alex <-> Sam expenses and settlements.
	g := mustCreateGroup(t, h, "Triplet Ledger", []string{"sam@example.com", "jordan@example.com"}, true, h.alex.ID)

	alexCookie := h.sessionCookie(t, h.alex.ID)
	samCookie := h.sessionCookie(t, h.sam.ID)
	jordanCookie := h.sessionCookie(t, h.jordan.ID)

	// Pre-C1: Dinner ($100 equal Alex/Sam) + Appetizer ($20 equal Alex/Sam). Alex +$60, Sam -$60, Jordan $0.
	dinner := mustCreateExpense(t, h, g.ID, h.alex.ID, map[string]any{
		"description":     "Dinner",
		"expense_date":    "2026-12-01",
		"amount_minor":    10000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
		"participants":    []string{h.alex.ID, h.sam.ID},
	})
	appetizer := mustCreateExpense(t, h, g.ID, h.alex.ID, map[string]any{
		"description":     "Appetizer",
		"expense_date":    "2026-12-01",
		"amount_minor":    2000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
		"participants":    []string{h.alex.ID, h.sam.ID},
	})

	// C1: Sam pays Alex $60.00 via venmo.
	if rec := h.doJSON(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/settlements", g.ID), map[string]any{
		"from_user_id": h.sam.ID,
		"to_user_id":   h.alex.ID,
		"amount_minor": 6000,
		"method":       "venmo",
		"settled_date": "2026-12-05",
	}, samCookie); rec.Code != http.StatusCreated {
		t.Fatalf("C1 settlement = %d, want 201 (body=%s)", rec.Code, rec.Body.String())
	}

	// Post-C1: Edit Dinner $100 -> $120 (A1: +$10 for Alex / -$10 for Sam) AND soft-delete Appetizer (Reversal: -$10 for Alex / +$10 for Sam).
	if rec := h.doJSON(t, http.MethodPatch, fmt.Sprintf("/api/groups/%s/expenses/%s", g.ID, dinner.ID), map[string]any{
		"amount_minor": 12000,
	}, alexCookie); rec.Code != http.StatusOK {
		t.Fatalf("edit dinner post-C1 = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	if rec := h.doJSON(t, http.MethodDelete, fmt.Sprintf("/api/groups/%s/expenses/%s", g.ID, appetizer.ID), nil, alexCookie); rec.Code != http.StatusOK {
		t.Fatalf("delete appetizer post-C1 = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	// Add a small expense so Sam owes net $15.00 (Dinner +$10, Appetizer -$10, Dessert +$15 -> net $15) to stamp C2!
	mustCreateExpense(t, h, g.ID, h.alex.ID, map[string]any{
		"description":     "Dessert",
		"expense_date":    "2026-12-08",
		"amount_minor":    3000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
		"participants":    []string{h.alex.ID, h.sam.ID},
	})

	// C2: Sam pays Alex $15.00 via zelle -> closes BOTH A1 (edit) and Appetizer (reversal) in C2!
	if rec := h.doJSON(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/settlements", g.ID), map[string]any{
		"from_user_id": h.sam.ID,
		"to_user_id":   h.alex.ID,
		"amount_minor": 1500,
		"method":       "zelle",
		"settled_date": "2026-12-10",
	}, samCookie); rec.Code != http.StatusCreated {
		t.Fatalf("C2 settlement = %d, want 201 (body=%s)", rec.Code, rec.Body.String())
	}

	// Post-C2: Edit Dinner $120 -> $150 (A2: +$15 for Alex / -$15 for Sam, anchored to C2).
	if rec := h.doJSON(t, http.MethodPatch, fmt.Sprintf("/api/groups/%s/expenses/%s", g.ID, dinner.ID), map[string]any{
		"amount_minor": 15000,
	}, alexCookie); rec.Code != http.StatusOK {
		t.Fatalf("edit dinner post-C2 = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}

	// C3: Sam pays Alex $15.00 via bank -> closes A2 in C3!
	if rec := h.doJSON(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/settlements", g.ID), map[string]any{
		"from_user_id": h.sam.ID,
		"to_user_id":   h.alex.ID,
		"amount_minor": 1500,
		"method":       "bank",
		"settled_date": "2026-12-15",
	}, samCookie); rec.Code != http.StatusCreated {
		t.Fatalf("C3 settlement = %d, want 201 (body=%s)", rec.Code, rec.Body.String())
	}

	// Verify Alex's ledger lists C3, C2, C1 and settled_adjustments ordered uc.seq DESC (C3 A2, then C2 A1 & Reversal).
	rec := h.doJSON(t, http.MethodGet, fmt.Sprintf("/api/groups/%s/ledger?include_settled=true", g.ID), nil, alexCookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("alex ledger = %d, want 200", rec.Code)
	}
	var alexLedger api.LedgerResponse
	if err := json.NewDecoder(rec.Body).Decode(&alexLedger); err != nil {
		t.Fatalf("decode alex ledger: %v", err)
	}
	if alexLedger.OpenCycleNetMinor != alexLedger.YourBalanceMinor || alexLedger.YourBalanceMinor != 0 {
		t.Fatalf("alex OpenCycleNet=%d YourBalance=%d, want 0", alexLedger.OpenCycleNetMinor, alexLedger.YourBalanceMinor)
	}
	if len(alexLedger.Checkpoints) != 3 ||
		alexLedger.Checkpoints[0].Label != "C3" ||
		alexLedger.Checkpoints[1].Label != "C2" ||
		alexLedger.Checkpoints[2].Label != "C1" {
		t.Fatalf("unexpected alex checkpoints: %+v", alexLedger.Checkpoints)
	}
	if len(alexLedger.SettledAdjustments) != 3 {
		t.Fatalf("alex settled_adjustments len = %d, want 3 (%+v)", len(alexLedger.SettledAdjustments), alexLedger.SettledAdjustments)
	}
	a2 := alexLedger.SettledAdjustments[0]
	if a2.Description != "Dinner" || a2.Kind != "edit" || a2.BaselineCheckpointLabel != "C2" || a2.SettledCheckpointLabel != "C3" || a2.DeltaMinor != 1500 {
		t.Fatalf("expected A2 (C2->C3 +$15 edit) first, got %+v", a2)
	}
	var foundA1, foundRev bool
	for _, adj := range alexLedger.SettledAdjustments[1:] {
		if adj.SettledCheckpointLabel != "C2" || adj.BaselineCheckpointLabel != "C1" {
			t.Fatalf("expected C1->C2 adjustment after A2, got %+v", adj)
		}
		if adj.Description == "Dinner" && adj.Kind == "edit" && adj.DeltaMinor == 1000 {
			foundA1 = true
		}
		if adj.Description == "Appetizer" && adj.Kind == "reversal" && adj.DeltaMinor == -1000 {
			foundRev = true
		}
	}
	if !foundA1 || !foundRev {
		t.Fatalf("missing C2 settled adjustments (foundA1=%v foundRev=%v): %+v", foundA1, foundRev, alexLedger.SettledAdjustments)
	}

	// Verify Jordan (3rd member uninvolved in Alex <-> Sam expenses/settlements) has ZERO personal checkpoints or adjustments,
	// while seeing Alex <-> Sam's 3 fully-settled payments marked caller_involved=false with empty checkpoint_id.
	rec = h.doJSON(t, http.MethodGet, fmt.Sprintf("/api/groups/%s/ledger?include_settled=true", g.ID), nil, jordanCookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("jordan ledger = %d, want 200", rec.Code)
	}
	var jordanLedger api.LedgerResponse
	if err := json.NewDecoder(rec.Body).Decode(&jordanLedger); err != nil {
		t.Fatalf("decode jordan ledger: %v", err)
	}
	if jordanLedger.OpenCycleNetMinor != jordanLedger.YourBalanceMinor || jordanLedger.YourBalanceMinor != 0 {
		t.Fatalf("jordan OpenCycleNet=%d YourBalance=%d, want 0", jordanLedger.OpenCycleNetMinor, jordanLedger.YourBalanceMinor)
	}
	if len(jordanLedger.Checkpoints) != 0 || len(jordanLedger.SettledAdjustments) != 0 {
		t.Fatalf("jordan must not have personal checkpoints or adjustments, got cps=%d adjs=%d",
			len(jordanLedger.Checkpoints), len(jordanLedger.SettledAdjustments))
	}
	if len(jordanLedger.SettledSettlements) != 3 {
		t.Fatalf("jordan settled_settlements len = %d, want 3 (%+v)", len(jordanLedger.SettledSettlements), jordanLedger.SettledSettlements)
	}
	for _, st := range jordanLedger.SettledSettlements {
		if st.CallerInvolved || st.CheckpointID != "" {
			t.Fatalf("jordan non-caller settled settlement unexpected fields: %+v", st)
		}
	}
}

func TestGetSettlementCheckpointDetail(t *testing.T) {
	h := newTestHarness(t, "development", true, auth.OAuthConfig{})
	g := mustCreateGroup(t, h, "Cycle Details", []string{"sam@example.com"}, true, h.alex.ID)

	alexCookie := h.sessionCookie(t, h.alex.ID)
	samCookie := h.sessionCookie(t, h.sam.ID)
	outsiderCookie := h.sessionCookie(t, h.jordan.ID)

	// Cycle 1 expenses:
	// 1. Dining expense ($100, tag "weekend", "dining")
	dinner := mustCreateExpense(t, h, g.ID, h.alex.ID, map[string]any{
		"description":     "Bistro Dinner",
		"expense_date":    "2026-12-01",
		"amount_minor":    10000,
		"paid_by_user_id": h.alex.ID,
		"category":        "Dining",
		"split_mode":      "equal",
		"participants":    []string{h.alex.ID, h.sam.ID},
		"tags":            []string{"weekend", "dining"},
	})
	// 2. Groceries expense ($60, tag "home")
	groceries := mustCreateExpense(t, h, g.ID, h.alex.ID, map[string]any{
		"description":     "Trader Joes",
		"expense_date":    "2026-12-08",
		"amount_minor":    6000,
		"paid_by_user_id": h.alex.ID,
		"category":        "Groceries",
		"split_mode":      "equal",
		"participants":    []string{h.alex.ID, h.sam.ID},
		"tags":            []string{"home"},
	})

	// 3. Confirmed refund ($20) on Groceries -> Alex receives $20, net groceries = $40, Sam owes: $50 + $30 - $10 = $70
	rec := h.doJSON(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses/%s/refunds", g.ID, groceries.ID), map[string]any{
		"description":         "Damaged berries refund",
		"refund_date":         "2026-12-09",
		"amount_minor":        2000,
		"received_by_user_id": h.alex.ID,
		"mode":                "proportional",
		"status":              "confirmed",
	}, alexCookie)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create refund = %d, want 201 (body=%s)", rec.Code, rec.Body.String())
	}

	// Settle C1: Sam pays Alex $70.00 via venmo.
	rec = h.doJSON(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/settlements", g.ID), map[string]any{
		"from_user_id": h.sam.ID,
		"to_user_id":   h.alex.ID,
		"amount_minor": 7000,
		"method":       "venmo",
		"note":         "Early December",
		"settled_date": "2026-12-10",
	}, samCookie)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create C1 settlement = %d, want 201 (body=%s)", rec.Code, rec.Body.String())
	}
	var c1Resp struct {
		NewCheckpoints []api.UserCheckpointDTO `json:"new_checkpoints"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&c1Resp); err != nil {
		t.Fatalf("decode C1 settlement: %v", err)
	}
	var alexC1ID, samC1ID string
	for _, cp := range c1Resp.NewCheckpoints {
		if cp.UserID == h.alex.ID {
			alexC1ID = cp.ID
		} else if cp.UserID == h.sam.ID {
			samC1ID = cp.ID
		}
	}
	if alexC1ID == "" || samC1ID == "" {
		t.Fatalf("expected both Alex and Sam C1 checkpoints, got %+v", c1Resp.NewCheckpoints)
	}

	// Post-C1 edit to Bistro Dinner ($100 -> $120 -> +$10 adjustment for Alex, -$10 for Sam).
	rec = h.doJSON(t, http.MethodPatch, fmt.Sprintf("/api/groups/%s/expenses/%s", g.ID, dinner.ID), map[string]any{
		"amount_minor": 12000,
	}, alexCookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("patch dinner = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}

	// Cycle 2 expense: Utilities ($40 -> Alex +$20, Sam -$20). Total due from Sam = $30.
	utilities := mustCreateExpense(t, h, g.ID, h.alex.ID, map[string]any{
		"description":     "Electric Bill",
		"expense_date":    "2026-12-15",
		"amount_minor":    4000,
		"paid_by_user_id": h.alex.ID,
		"category":        "Utilities",
		"split_mode":      "equal",
		"participants":    []string{h.alex.ID, h.sam.ID},
		"tags":            []string{"home"},
	})

	// Partial payment ($10) + closing payment ($20) -> C2.
	rec = h.doJSON(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/settlements", g.ID), map[string]any{
		"from_user_id": h.sam.ID,
		"to_user_id":   h.alex.ID,
		"amount_minor": 1000,
		"method":       "cash",
		"note":         "Cash part",
		"settled_date": "2026-12-18",
	}, samCookie)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create partial = %d, want 201", rec.Code)
	}
	rec = h.doJSON(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/settlements", g.ID), map[string]any{
		"from_user_id": h.sam.ID,
		"to_user_id":   h.alex.ID,
		"amount_minor": 2000,
		"method":       "zelle",
		"note":         "Final C2",
		"settled_date": "2026-12-20",
	}, samCookie)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create C2 = %d, want 201", rec.Code)
	}
	var c2Resp struct {
		NewCheckpoints []api.UserCheckpointDTO `json:"new_checkpoints"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&c2Resp); err != nil {
		t.Fatalf("decode C2 settlement: %v", err)
	}
	var alexC2ID string
	for _, cp := range c2Resp.NewCheckpoints {
		if cp.UserID == h.alex.ID {
			alexC2ID = cp.ID
		}
	}
	if alexC2ID == "" {
		t.Fatalf("expected Alex C2 checkpoint, got %+v", c2Resp.NewCheckpoints)
	}

	// Fetch Alex's C1 detail.
	rec = h.doJSON(t, http.MethodGet, fmt.Sprintf("/api/groups/%s/settlements/checkpoints/%s", g.ID, alexC1ID), nil, alexCookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("get Alex C1 detail = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	var c1Detail api.SettlementCheckpointDetailResponse
	if err := json.NewDecoder(rec.Body).Decode(&c1Detail); err != nil {
		t.Fatalf("decode C1 detail: %v", err)
	}
	if c1Detail.Label != "C1" || c1Detail.Seq != 1 {
		t.Fatalf("C1 label/seq = %s/%d, want C1/1", c1Detail.Label, c1Detail.Seq)
	}
	if c1Detail.PreviousCheckpointID != "" || c1Detail.NextCheckpointID != alexC2ID {
		t.Fatalf("C1 prev/next = %q/%q, want %q/%q", c1Detail.PreviousCheckpointID, c1Detail.NextCheckpointID, "", alexC2ID)
	}
	if c1Detail.PeriodStartDate != "2026-12-01" || c1Detail.PeriodEndDate != "2026-12-08" {
		t.Fatalf("C1 period = %s..%s, want 2026-12-01..2026-12-08", c1Detail.PeriodStartDate, c1Detail.PeriodEndDate)
	}
	if c1Detail.TotalPaymentMinor != 7000 || c1Detail.NetSettledMinor != 7000 {
		t.Fatalf("C1 totals payment=%d net=%d, want 7000/7000", c1Detail.TotalPaymentMinor, c1Detail.NetSettledMinor)
	}
	if len(c1Detail.Expenses) != 2 || len(c1Detail.Refunds) != 1 || len(c1Detail.Payments) != 1 {
		t.Fatalf("C1 counts exp=%d ref=%d pay=%d, want 2/1/1", len(c1Detail.Expenses), len(c1Detail.Refunds), len(c1Detail.Payments))
	}
	var sawEditedDinner bool
	for _, e := range c1Detail.Expenses {
		if e.ExpenseID == dinner.ID {
			sawEditedDinner = e.HasBeenEdited
		}
	}
	if !sawEditedDinner {
		t.Fatalf("expected Bistro Dinner in C1 to have has_been_edited=true")
	}
	if c1Detail.Spending.GrossSpendMinor != 16000 || c1Detail.Spending.ConfirmedRefundsMinor != 2000 || c1Detail.Spending.NetSpendMinor != 14000 || c1Detail.Spending.PendingRefundsMinor != 0 {
		t.Fatalf("C1 spending = %+v, want gross=16000 confirmed=2000 net=14000 pending=0", c1Detail.Spending)
	}
	if len(c1Detail.Spending.ByCategory) != 2 {
		t.Fatalf("C1 by_category len = %d, want 2", len(c1Detail.Spending.ByCategory))
	}
	if len(c1Detail.Spending.ByTag) != 3 {
		t.Fatalf("C1 by_tag len = %d, want 3 (dining, home, weekend)", len(c1Detail.Spending.ByTag))
	}

	// Filter C1 by category=groceries (case-insensitive) -> available lists stay full!
	rec = h.doJSON(t, http.MethodGet, fmt.Sprintf("/api/groups/%s/settlements/checkpoints/%s?category=groceries", g.ID, alexC1ID), nil, alexCookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("get C1 filtered by category = %d, want 200", rec.Code)
	}
	var c1CatFiltered api.SettlementCheckpointDetailResponse
	if err := json.NewDecoder(rec.Body).Decode(&c1CatFiltered); err != nil {
		t.Fatalf("decode filtered C1: %v", err)
	}
	if c1CatFiltered.Spending.GrossSpendMinor != 6000 || c1CatFiltered.Spending.ConfirmedRefundsMinor != 2000 || c1CatFiltered.Spending.NetSpendMinor != 4000 {
		t.Fatalf("filtered groceries spending = %+v, want 6000/2000/4000", c1CatFiltered.Spending)
	}
	if len(c1CatFiltered.Spending.AvailableCategories) != 2 || len(c1CatFiltered.Spending.AvailableTags) != 3 {
		t.Fatalf("expected unfiltered available lists, got cats=%v tags=%v", c1CatFiltered.Spending.AvailableCategories, c1CatFiltered.Spending.AvailableTags)
	}

	// Filter C1 by tag=weekend.
	rec = h.doJSON(t, http.MethodGet, fmt.Sprintf("/api/groups/%s/settlements/checkpoints/%s?tag=weekend", g.ID, alexC1ID), nil, alexCookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("get C1 filtered by tag = %d, want 200", rec.Code)
	}
	var c1TagFiltered api.SettlementCheckpointDetailResponse
	if err := json.NewDecoder(rec.Body).Decode(&c1TagFiltered); err != nil {
		t.Fatalf("decode tag-filtered C1: %v", err)
	}
	if c1TagFiltered.Spending.GrossSpendMinor != 10000 || c1TagFiltered.Spending.ConfirmedRefundsMinor != 0 || c1TagFiltered.Spending.NetSpendMinor != 10000 {
		t.Fatalf("filtered weekend spending = %+v, want 10000/0/10000", c1TagFiltered.Spending)
	}

	// Fetch Alex's C2 detail (contains 2 payments, 1 new expense, 1 settled adjustment; NO double-count!).
	rec = h.doJSON(t, http.MethodGet, fmt.Sprintf("/api/groups/%s/settlements/checkpoints/%s", g.ID, alexC2ID), nil, alexCookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("get Alex C2 detail = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	var c2Detail api.SettlementCheckpointDetailResponse
	if err := json.NewDecoder(rec.Body).Decode(&c2Detail); err != nil {
		t.Fatalf("decode C2 detail: %v", err)
	}
	if c2Detail.PreviousCheckpointID != alexC1ID || c2Detail.NextCheckpointID != "" {
		t.Fatalf("C2 prev/next = %q/%q, want %q/%q", c2Detail.PreviousCheckpointID, c2Detail.NextCheckpointID, alexC1ID, "")
	}
	if len(c2Detail.Payments) != 2 || c2Detail.TotalPaymentMinor != 3000 {
		t.Fatalf("C2 payments len=%d total=%d, want 2/3000", len(c2Detail.Payments), c2Detail.TotalPaymentMinor)
	}
	if len(c2Detail.Expenses) != 1 || len(c2Detail.Adjustments) != 1 {
		t.Fatalf("C2 counts exp=%d adj=%d, want 1/1 (re-anchored snapshot excluded)", len(c2Detail.Expenses), len(c2Detail.Adjustments))
	}
	if c2Detail.NetSettledMinor != 3000 {
		t.Fatalf("C2 net_settled_minor = %d, want 3000 (2000 expense + 1000 adj delta)", c2Detail.NetSettledMinor)
	}
	// Adjustment-only category ("Dining" from Bistro Dinner edit) must NOT appear in C2 spending chips.
	if len(c2Detail.Spending.AvailableCategories) != 1 || c2Detail.Spending.AvailableCategories[0] != "Utilities" {
		t.Fatalf("C2 available_categories = %v, want [Utilities] (no adjustment-only chips)", c2Detail.Spending.AvailableCategories)
	}

	// Debtor view (Sam's C1): signed net_settled_minor = -7000, unsigned total_payment_minor = 7000.
	rec = h.doJSON(t, http.MethodGet, fmt.Sprintf("/api/groups/%s/settlements/checkpoints/%s", g.ID, samC1ID), nil, samCookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("get Sam C1 detail = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	var samC1Detail api.SettlementCheckpointDetailResponse
	if err := json.NewDecoder(rec.Body).Decode(&samC1Detail); err != nil {
		t.Fatalf("decode Sam C1 detail: %v", err)
	}
	if samC1Detail.NetSettledMinor != -7000 || samC1Detail.TotalPaymentMinor != 7000 {
		t.Fatalf("Sam C1 net=%d payment=%d, want -7000/7000", samC1Detail.NetSettledMinor, samC1Detail.TotalPaymentMinor)
	}

	// Cycle 3: cross-cycle confirmed refund on Bistro Dinner (C1 parent) + soft-delete reversal.
	rec = h.doJSON(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses/%s/refunds", g.ID, dinner.ID), map[string]any{
		"description":         "Late dinner comp",
		"refund_date":         "2026-12-21",
		"amount_minor":        2000,
		"received_by_user_id": h.alex.ID,
		"mode":                "proportional",
		"status":              "confirmed",
	}, alexCookie)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create cross-cycle refund = %d, want 201 (body=%s)", rec.Code, rec.Body.String())
	}
	// Soft-delete Electric Bill (settled in C2 at $40 -> reversal delta for Alex = -2000, Sam = +2000).
	rec = h.doJSON(t, http.MethodDelete, fmt.Sprintf("/api/groups/%s/expenses/%s", g.ID, utilities.ID), nil, alexCookie)
	if rec.Code != http.StatusOK && rec.Code != http.StatusNoContent {
		t.Fatalf("delete utilities = %d, want 200/204 (body=%s)", rec.Code, rec.Body.String())
	}
	// Total owed to Sam by Alex = +1000 (refund) + 2000 (reversal) = 3000.
	rec = h.doJSON(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/settlements", g.ID), map[string]any{
		"from_user_id": h.alex.ID,
		"to_user_id":   h.sam.ID,
		"amount_minor": 3000,
		"method":       "venmo",
		"note":         "Cycle 3 reversal + refund",
		"settled_date": "2026-12-22",
	}, alexCookie)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create C3 = %d, want 201 (body=%s)", rec.Code, rec.Body.String())
	}
	var c3Resp struct {
		NewCheckpoints []api.UserCheckpointDTO `json:"new_checkpoints"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&c3Resp); err != nil {
		t.Fatalf("decode C3 settlement: %v", err)
	}
	var alexC3ID string
	for _, cp := range c3Resp.NewCheckpoints {
		if cp.UserID == h.alex.ID {
			alexC3ID = cp.ID
		}
	}
	if alexC3ID == "" {
		t.Fatalf("expected Alex C3 checkpoint, got %+v", c3Resp.NewCheckpoints)
	}
	rec = h.doJSON(t, http.MethodGet, fmt.Sprintf("/api/groups/%s/settlements/checkpoints/%s", g.ID, alexC3ID), nil, alexCookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("get Alex C3 detail = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	var c3Detail api.SettlementCheckpointDetailResponse
	if err := json.NewDecoder(rec.Body).Decode(&c3Detail); err != nil {
		t.Fatalf("decode C3 detail: %v", err)
	}
	// Zeroed re-anchored snapshot for deleted Electric Bill must be excluded from C3 expenses.
	if len(c3Detail.Expenses) != 0 || len(c3Detail.Adjustments) != 1 || len(c3Detail.Refunds) != 1 {
		t.Fatalf("C3 counts exp=%d adj=%d ref=%d, want 0/1/1", len(c3Detail.Expenses), len(c3Detail.Adjustments), len(c3Detail.Refunds))
	}
	if c3Detail.Adjustments[0].Kind != "reversal" || c3Detail.Adjustments[0].DeltaMinor != -2000 {
		t.Fatalf("C3 adjustment = %+v, want reversal with delta=-2000", c3Detail.Adjustments[0])
	}
	if c3Detail.Refunds[0].Category != "Dining" || len(c3Detail.Refunds[0].Tags) != 2 {
		t.Fatalf("C3 cross-cycle refund parent attribution = cat:%q tags:%v, want Dining/[dining weekend]", c3Detail.Refunds[0].Category, c3Detail.Refunds[0].Tags)
	}
	if c3Detail.NetSettledMinor != -3000 || c3Detail.TotalPaymentMinor != 3000 {
		t.Fatalf("C3 net=%d payment=%d, want -3000/3000", c3Detail.NetSettledMinor, c3Detail.TotalPaymentMinor)
	}

	// 403 when Sam tries to read Alex's checkpoint.
	rec = h.doJSON(t, http.MethodGet, fmt.Sprintf("/api/groups/%s/settlements/checkpoints/%s", g.ID, alexC1ID), nil, samCookie)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("Sam reading Alex C1 = %d, want 403", rec.Code)
	}
	// 403 when non-member tries to read group checkpoint.
	rec = h.doJSON(t, http.MethodGet, fmt.Sprintf("/api/groups/%s/settlements/checkpoints/%s", g.ID, samC1ID), nil, outsiderCookie)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("outsider reading Sam C1 = %d, want 403", rec.Code)
	}
	// 404 for unknown checkpoint.
	rec = h.doJSON(t, http.MethodGet, fmt.Sprintf("/api/groups/%s/settlements/checkpoints/nonexistent-cp", g.ID), nil, alexCookie)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unknown checkpoint = %d, want 404", rec.Code)
	}
	// 404 for valid checkpoint belonging to a different group.
	g2 := mustCreateGroup(t, h, "Other Group", []string{"sam@example.com"}, true, h.alex.ID)
	rec = h.doJSON(t, http.MethodGet, fmt.Sprintf("/api/groups/%s/settlements/checkpoints/%s", g2.ID, alexC1ID), nil, alexCookie)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("cross-group checkpoint = %d, want 404", rec.Code)
	}
}

func TestLedgerShowsAllGroupItemsForNonParticipant(t *testing.T) {
	h := newTestHarness(t, "development", true, auth.OAuthConfig{})
	// 3-person group: Jordan is NOT involved in any expense, refund, or settlement between Alex and Sam.
	g := mustCreateGroup(t, h, "Show All Ledger", []string{"sam@example.com", "jordan@example.com"}, true, h.alex.ID)

	alexCookie := h.sessionCookie(t, h.alex.ID)
	samCookie := h.sessionCookie(t, h.sam.ID)
	jordanCookie := h.sessionCookie(t, h.jordan.ID)

	// 1. Open expense between Alex and Sam ($100 equal -> Alex +$50, Sam -$50, Jordan $0).
	dinner := mustCreateExpense(t, h, g.ID, h.alex.ID, map[string]any{
		"description":     "Alex Sam Dinner",
		"category":        "Dining",
		"expense_date":    "2026-12-01",
		"amount_minor":    10000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
		"participants":    []string{h.alex.ID, h.sam.ID},
		"tags":            []string{"trip"},
	})

	// 2. Confirmed refund on Dinner ($20 received by Alex -> Alex owes/credited net reduces Sam's debt by $10).
	rec := h.doJSON(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses/%s/refunds", g.ID, dinner.ID), map[string]any{
		"description":         "Overcharge refund",
		"refund_date":         "2026-12-02",
		"amount_minor":        2000,
		"received_by_user_id": h.alex.ID,
		"mode":                "proportional",
		"status":              "confirmed",
	}, alexCookie)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create refund = %d, want 201 (body=%s)", rec.Code, rec.Body.String())
	}

	// 3. Partial open settlement between Sam and Alex ($15 -> neither hits $0).
	rec = h.doJSON(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/settlements", g.ID), map[string]any{
		"from_user_id": h.sam.ID,
		"to_user_id":   h.alex.ID,
		"amount_minor": 1500,
		"method":       "venmo",
		"note":         "Partial Venmo",
		"settled_date": "2026-12-03",
	}, samCookie)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create partial settlement = %d, want 201 (body=%s)", rec.Code, rec.Body.String())
	}

	// Jordan checks ledger: sees all 3 open items, all marked caller_involved=false with $0 impact.
	rec = h.doJSON(t, http.MethodGet, fmt.Sprintf("/api/groups/%s/ledger", g.ID), nil, jordanCookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("jordan ledger = %d, want 200", rec.Code)
	}
	var jOpen api.LedgerResponse
	if err := json.NewDecoder(rec.Body).Decode(&jOpen); err != nil {
		t.Fatalf("decode jordan open ledger: %v", err)
	}
	if jOpen.YourBalanceMinor != 0 || jOpen.OpenCycleNetMinor != 0 {
		t.Fatalf("jordan balance=%d open_cycle_net=%d, want 0/0", jOpen.YourBalanceMinor, jOpen.OpenCycleNetMinor)
	}
	if len(jOpen.OpenExpenses) != 1 || jOpen.OpenExpenses[0].ID != dinner.ID {
		t.Fatalf("jordan open_expenses = %+v, want [Dinner]", jOpen.OpenExpenses)
	}
	if jOpen.OpenExpenses[0].CallerInvolved || jOpen.OpenExpenses[0].UserNetMinor != 0 {
		t.Fatalf("jordan dinner caller_involved=%v user_net=%d, want false/0", jOpen.OpenExpenses[0].CallerInvolved, jOpen.OpenExpenses[0].UserNetMinor)
	}
	if len(jOpen.OpenRefunds) != 1 || jOpen.OpenRefunds[0].CallerInvolved || jOpen.OpenRefunds[0].UserNetMinor != 0 {
		t.Fatalf("jordan open_refunds = %+v, want 1 non-caller refund with 0 net", jOpen.OpenRefunds)
	}
	if len(jOpen.OpenSettlements) != 1 || jOpen.OpenSettlements[0].CallerInvolved || jOpen.OpenSettlements[0].DeltaMinor != 0 {
		t.Fatalf("jordan open_settlements = %+v, want 1 non-caller settlement with 0 delta", jOpen.OpenSettlements)
	}

	// Filters apply uniformly to non-caller items without changing Jordan's balance.
	rec = h.doJSON(t, http.MethodGet, fmt.Sprintf("/api/groups/%s/ledger?category=Groceries", g.ID), nil, jordanCookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("jordan filtered ledger = %d, want 200", rec.Code)
	}
	var jFiltered api.LedgerResponse
	if err := json.NewDecoder(rec.Body).Decode(&jFiltered); err != nil {
		t.Fatalf("decode jordan filtered ledger: %v", err)
	}
	if len(jFiltered.OpenExpenses) != 0 || len(jFiltered.OpenRefunds) != 0 {
		t.Fatalf("expected category=Groceries to filter out non-caller Dining items, got exp=%d ref=%d", len(jFiltered.OpenExpenses), len(jFiltered.OpenRefunds))
	}
	if jFiltered.YourBalanceMinor != 0 || jFiltered.OpenCycleNetMinor != 0 {
		t.Fatalf("filtered balance=%d open_cycle_net=%d, want 0/0", jFiltered.YourBalanceMinor, jFiltered.OpenCycleNetMinor)
	}

	// 4. Sam pays remaining $25 ($50 - $10 - $15) -> BOTH Alex and Sam get C1 snapshots for Dinner & Refund & both settlements!
	rec = h.doJSON(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/settlements", g.ID), map[string]any{
		"from_user_id": h.sam.ID,
		"to_user_id":   h.alex.ID,
		"amount_minor": 2500,
		"method":       "zelle",
		"settled_date": "2026-12-04",
	}, samCookie)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create closing settlement = %d, want 201 (body=%s)", rec.Code, rec.Body.String())
	}

	// Jordan checks ledger with include_settled=false: nothing stuck in open_expenses/open_refunds/open_settlements, settled_count=2.
	rec = h.doJSON(t, http.MethodGet, fmt.Sprintf("/api/groups/%s/ledger", g.ID), nil, jordanCookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("jordan post-settle ledger = %d, want 200", rec.Code)
	}
	var jSettledBase api.LedgerResponse
	if err := json.NewDecoder(rec.Body).Decode(&jSettledBase); err != nil {
		t.Fatalf("decode jordan post-settle ledger: %v", err)
	}
	if len(jSettledBase.OpenExpenses) != 0 || len(jSettledBase.OpenRefunds) != 0 || len(jSettledBase.OpenSettlements) != 0 {
		t.Fatalf("fully-settled non-caller items must not stay open: exp=%d ref=%d st=%d",
			len(jSettledBase.OpenExpenses), len(jSettledBase.OpenRefunds), len(jSettledBase.OpenSettlements))
	}
	if jSettledBase.SettledCount != 4 {
		t.Fatalf("jordan settled_count = %d, want 4 (1 expense + 1 refund + 2 settlements)", jSettledBase.SettledCount)
	}

	// Jordan checks ledger with include_settled=true: Dinner, Refund, and both Settlements appear with caller_involved=false.
	rec = h.doJSON(t, http.MethodGet, fmt.Sprintf("/api/groups/%s/ledger?include_settled=true", g.ID), nil, jordanCookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("jordan full settled ledger = %d, want 200", rec.Code)
	}
	var jSettledFull api.LedgerResponse
	if err := json.NewDecoder(rec.Body).Decode(&jSettledFull); err != nil {
		t.Fatalf("decode jordan full settled ledger: %v", err)
	}
	if len(jSettledFull.SettledItems) != 1 || jSettledFull.SettledItems[0].ExpenseID != dinner.ID {
		t.Fatalf("jordan settled_items = %+v, want [Dinner]", jSettledFull.SettledItems)
	}
	if jSettledFull.SettledItems[0].CallerInvolved || jSettledFull.SettledItems[0].UserNetMinor != 0 || jSettledFull.SettledItems[0].OwedMinor != 0 {
		t.Fatalf("jordan settled item unexpected caller fields: %+v", jSettledFull.SettledItems[0])
	}
	if jSettledFull.SettledItems[0].CheckpointID != "" || jSettledFull.SettledItems[0].SettledDate != "2026-12-04" {
		t.Fatalf("jordan settled item checkpoint metadata = id:%q date:%q, want empty/2026-12-04",
			jSettledFull.SettledItems[0].CheckpointID, jSettledFull.SettledItems[0].SettledDate)
	}
	if len(jSettledFull.SettledRefunds) != 1 || jSettledFull.SettledRefunds[0].CallerInvolved || jSettledFull.SettledRefunds[0].UserNetMinor != 0 {
		t.Fatalf("jordan settled_refunds = %+v, want 1 non-caller refund", jSettledFull.SettledRefunds)
	}
	if len(jSettledFull.SettledSettlements) != 2 {
		t.Fatalf("jordan settled_settlements len = %d, want 2 (%+v)", len(jSettledFull.SettledSettlements), jSettledFull.SettledSettlements)
	}
	for _, st := range jSettledFull.SettledSettlements {
		if st.CallerInvolved || st.CheckpointID != "" || st.CheckpointSettledDate != "2026-12-04" {
			t.Fatalf("jordan non-caller settled settlement unexpected fields: %+v", st)
		}
	}
	if jSettledFull.YourBalanceMinor != 0 || jSettledFull.OpenCycleNetMinor != 0 {
		t.Fatalf("jordan final balance=%d open_cycle_net=%d, want 0/0", jSettledFull.YourBalanceMinor, jSettledFull.OpenCycleNetMinor)
	}

	// Verify export JSON backup is group-neutral (omits caller_involved and delta_minor).
	rec = h.doJSON(t, http.MethodGet, fmt.Sprintf("/api/groups/%s/export?format=json", g.ID), nil, jordanCookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("export?format=json = %d, want 200", rec.Code)
	}
	exportBody := rec.Body.String()
	if strings.Contains(exportBody, `"caller_involved"`) || strings.Contains(exportBody, `"delta_minor"`) {
		t.Fatalf("export?format=json must not contain caller-specific caller_involved/delta_minor fields")
	}

	// Verify Alex still sees caller_involved=true on his own settled items and settlements.
	rec = h.doJSON(t, http.MethodGet, fmt.Sprintf("/api/groups/%s/ledger?include_settled=true", g.ID), nil, alexCookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("alex full settled ledger = %d, want 200", rec.Code)
	}
	var aSettled api.LedgerResponse
	if err := json.NewDecoder(rec.Body).Decode(&aSettled); err != nil {
		t.Fatalf("decode alex settled ledger: %v", err)
	}
	if len(aSettled.SettledItems) != 1 || !aSettled.SettledItems[0].CallerInvolved {
		t.Fatalf("alex settled item should have caller_involved=true: %+v", aSettled.SettledItems)
	}
	if len(aSettled.SettledRefunds) != 1 || !aSettled.SettledRefunds[0].CallerInvolved {
		t.Fatalf("alex settled refund should have caller_involved=true: %+v", aSettled.SettledRefunds)
	}
	if len(aSettled.SettledSettlements) != 2 || !aSettled.SettledSettlements[0].CallerInvolved {
		t.Fatalf("alex settled settlements should have caller_involved=true: %+v", aSettled.SettledSettlements)
	}

	// 5. Editing a settled non-caller expense creates open adjustments -> must move back into Jordan's open_expenses (not settled_items)!
	rec = h.doJSON(t, http.MethodPatch, fmt.Sprintf("/api/groups/%s/expenses/%s", g.ID, dinner.ID), map[string]any{
		"amount_minor": 12000,
	}, alexCookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("edit settled dinner = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	rec = h.doJSON(t, http.MethodGet, fmt.Sprintf("/api/groups/%s/ledger?include_settled=true", g.ID), nil, jordanCookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("jordan ledger after edit = %d, want 200", rec.Code)
	}
	var jEdited api.LedgerResponse
	if err := json.NewDecoder(rec.Body).Decode(&jEdited); err != nil {
		t.Fatalf("decode jordan ledger after edit: %v", err)
	}
	if len(jEdited.OpenExpenses) != 1 || jEdited.OpenExpenses[0].ID != dinner.ID || jEdited.OpenExpenses[0].CallerInvolved || jEdited.OpenExpenses[0].UserNetMinor != 0 {
		t.Fatalf("edited settled non-caller expense must appear in open_expenses: %+v", jEdited.OpenExpenses)
	}
	if len(jEdited.SettledItems) != 0 {
		t.Fatalf("edited settled non-caller expense must not stay in settled_items: %+v", jEdited.SettledItems)
	}

	// 6. Single-party settlement: add an expense involving Alex & Taylor (4th member), then settle only Sam's side with Alex
	// so Sam hits $0 (gets checkpoint) while Alex stays non-zero -> settlement must stay in Jordan's open_settlements!
	taylor, err := h.queries.CreateUser(context.Background(), sqlc.CreateUserParams{
		ID: "u_taylor", Email: "taylor@example.com", Name: "Taylor", CreatedAt: "2026-12-01T00:00:00Z",
	})
	if err != nil {
		t.Fatalf("create taylor: %v", err)
	}
	g2 := mustCreateGroup(t, h, "Single Party Settle", []string{"sam@example.com", "jordan@example.com", "taylor@example.com"}, true, h.alex.ID)
	// Alex & Sam split $40 (Alex +$20, Sam -$20); Alex & Taylor split $40 (Alex +$20, Taylor -$20).
	mustCreateExpense(t, h, g2.ID, h.alex.ID, map[string]any{
		"description":     "Alex Sam Coffee",
		"expense_date":    "2026-12-05",
		"amount_minor":    4000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
		"participants":    []string{h.alex.ID, h.sam.ID},
	})
	mustCreateExpense(t, h, g2.ID, h.alex.ID, map[string]any{
		"description":     "Alex Taylor Coffee",
		"expense_date":    "2026-12-05",
		"amount_minor":    4000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
		"participants":    []string{h.alex.ID, taylor.ID},
	})
	// Sam pays Alex $20 -> Sam hits $0 (checkpoint stamped for Sam), Alex is still +$20 (no checkpoint for Alex).
	rec = h.doJSON(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/settlements", g2.ID), map[string]any{
		"from_user_id": h.sam.ID,
		"to_user_id":   h.alex.ID,
		"amount_minor": 2000,
		"method":       "cash",
		"settled_date": "2026-12-06",
	}, samCookie)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create single-party settlement = %d, want 201 (body=%s)", rec.Code, rec.Body.String())
	}
	rec = h.doJSON(t, http.MethodGet, fmt.Sprintf("/api/groups/%s/ledger?include_settled=true", g2.ID), nil, jordanCookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("jordan g2 ledger = %d, want 200", rec.Code)
	}
	var jG2 api.LedgerResponse
	if err := json.NewDecoder(rec.Body).Decode(&jG2); err != nil {
		t.Fatalf("decode jordan g2 ledger: %v", err)
	}
	if len(jG2.OpenSettlements) != 1 || jG2.OpenSettlements[0].CallerInvolved || jG2.OpenSettlements[0].DeltaMinor != 0 {
		t.Fatalf("single-party non-caller settlement must stay in open_settlements: %+v", jG2.OpenSettlements)
	}
	if len(jG2.SettledSettlements) != 0 {
		t.Fatalf("single-party non-caller settlement must not be in settled_settlements: %+v", jG2.SettledSettlements)
	}
}

func TestSettledExpensePrefersLiveMetadata(t *testing.T) {
	h := newTestHarness(t, "development", true, auth.OAuthConfig{})
	// 3-member group so Jordan is a non-participant viewer for the Alex/Sam expense.
	g := mustCreateGroup(t, h, "Live Meta Group", []string{"sam@example.com", "jordan@example.com"}, false, h.alex.ID)

	alexCookie := h.sessionCookie(t, h.alex.ID)
	samCookie := h.sessionCookie(t, h.sam.ID)
	jordanCookie := h.sessionCookie(t, h.jordan.ID)

	// Earlier settled expense (2026-12-01) so we can verify period range & ledger re-sorting when edited expense date moves.
	anchorExp := mustCreateExpense(t, h, g.ID, h.alex.ID, map[string]any{
		"payee":           "AnchorStore",
		"description":     "AnchorItem",
		"expense_date":    "2026-12-01",
		"amount_minor":    2000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
		"participants":    []string{h.alex.ID, h.sam.ID},
	})
	exp := mustCreateExpense(t, h, g.ID, h.alex.ID, map[string]any{
		"payee":           "OldPayee",
		"description":     "OldDesc",
		"icon":            "🧾",
		"expense_date":    "2026-12-02",
		"amount_minor":    8000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
		"participants":    []string{h.alex.ID, h.sam.ID},
	})

	// Settle C1: Sam owes Alex $10 + $40 = $50.
	rec := h.doJSON(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/settlements", g.ID), map[string]any{
		"from_user_id": h.sam.ID,
		"to_user_id":   h.alex.ID,
		"amount_minor": 5000,
		"method":       "venmo",
		"settled_date": "2026-12-05",
	}, samCookie)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create C1 settlement = %d, want 201 (body=%s)", rec.Code, rec.Body.String())
	}
	var c1Resp struct {
		NewCheckpoints []api.UserCheckpointDTO `json:"new_checkpoints"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&c1Resp); err != nil {
		t.Fatalf("decode C1 settlement: %v", err)
	}
	var alexCPID string
	for _, cp := range c1Resp.NewCheckpoints {
		if cp.UserID == h.alex.ID {
			alexCPID = cp.ID
		}
	}
	if alexCPID == "" {
		t.Fatalf("expected Alex checkpoint in %+v", c1Resp.NewCheckpoints)
	}

	// 1. Metadata-only edit: update payee, description, icon, and expense_date (moved before anchorExp).
	rec = h.doJSON(t, http.MethodPatch, fmt.Sprintf("/api/groups/%s/expenses/%s", g.ID, exp.ID), map[string]any{
		"payee":        "NewPayee",
		"description":  "NewDesc",
		"icon":         "🍕",
		"expense_date": "2026-11-28",
	}, alexCookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("PATCH metadata = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}

	// Check GET /expenses/{id}: LatestSnapshot stays immutable with original snapshot values.
	rec = h.doJSON(t, http.MethodGet, fmt.Sprintf("/api/groups/%s/expenses/%s", g.ID, exp.ID), nil, alexCookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET expense detail = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	var detail api.ExpenseDetailDTO
	if err := json.NewDecoder(rec.Body).Decode(&detail); err != nil {
		t.Fatalf("decode expense detail: %v", err)
	}
	if detail.LatestSnapshot == nil ||
		detail.LatestSnapshot.Payee != "OldPayee" ||
		detail.LatestSnapshot.Description != "OldDesc" ||
		detail.LatestSnapshot.Icon != "🧾" ||
		detail.LatestSnapshot.ExpenseDate != "2026-12-02" {
		t.Fatalf("LatestSnapshot mutated: %+v", detail.LatestSnapshot)
	}

	// Check GET /ledger?include_settled=true for both caller-involved (Alex) and non-participant (Jordan).
	for _, tc := range []struct {
		name           string
		cookie         *http.Cookie
		callerInvolved bool
		wantOwed       int64
		wantNet        int64
	}{
		{name: "caller_involved", cookie: alexCookie, callerInvolved: true, wantOwed: 4000, wantNet: 4000},
		{name: "non_participant", cookie: jordanCookie, callerInvolved: false, wantOwed: 0, wantNet: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := h.doJSON(t, http.MethodGet, fmt.Sprintf("/api/groups/%s/ledger?include_settled=true", g.ID), nil, tc.cookie)
			if r.Code != http.StatusOK {
				t.Fatalf("GET ledger = %d (body=%s)", r.Code, r.Body.String())
			}
			var led api.LedgerResponse
			if err := json.NewDecoder(r.Body).Decode(&led); err != nil {
				t.Fatalf("decode ledger: %v", err)
			}
			if len(led.SettledItems) != 2 {
				t.Fatalf("settled items len = %d, want 2 (%+v)", len(led.SettledItems), led.SettledItems)
			}
			// AnchorStore (2026-12-01) must sort before edited exp (live 2026-11-28).
			if led.SettledItems[0].ExpenseID != anchorExp.ID || led.SettledItems[1].ExpenseID != exp.ID {
				t.Fatalf("settled order = [%s (%s), %s (%s)], want [%s, %s]",
					led.SettledItems[0].ExpenseID, led.SettledItems[0].ExpenseDate,
					led.SettledItems[1].ExpenseID, led.SettledItems[1].ExpenseDate,
					anchorExp.ID, exp.ID)
			}
			got := led.SettledItems[1]
			if got.Payee != "NewPayee" || got.Description != "NewDesc" || got.Icon != "🍕" || got.ExpenseDate != "2026-11-28" {
				t.Fatalf("settled item metadata = %+v, want NewPayee/NewDesc/🍕/2026-11-28", got)
			}
			if got.CallerInvolved != tc.callerInvolved || got.TotalMinor != 8000 || got.PaidByUserID != h.alex.ID ||
				got.OwedMinor != tc.wantOwed || got.UserNetMinor != tc.wantNet || len(got.Splits) != 2 {
				t.Fatalf("settled item financials = %+v, want total=8000 paidBy=%s owed=%d net=%d splits=2",
					got, h.alex.ID, tc.wantOwed, tc.wantNet)
			}

			for _, qMatch := range []string{"NewDesc", "NewPayee"} {
				qr := h.doJSON(t, http.MethodGet, fmt.Sprintf("/api/groups/%s/ledger?include_settled=true&q=%s", g.ID, qMatch), nil, tc.cookie)
				if qr.Code != http.StatusOK {
					t.Fatalf("GET ledger?q=%s = %d", qMatch, qr.Code)
				}
				var ql api.LedgerResponse
				if err := json.NewDecoder(qr.Body).Decode(&ql); err != nil {
					t.Fatalf("decode ledger?q=%s: %v", qMatch, err)
				}
				if len(ql.SettledItems) != 1 || ql.SettledItems[0].ExpenseID != exp.ID {
					t.Fatalf("ledger?q=%s settled items = %+v, want [%s]", qMatch, ql.SettledItems, exp.ID)
				}
			}
			for _, qMiss := range []string{"OldDesc", "OldPayee"} {
				qr := h.doJSON(t, http.MethodGet, fmt.Sprintf("/api/groups/%s/ledger?include_settled=true&q=%s", g.ID, qMiss), nil, tc.cookie)
				if qr.Code != http.StatusOK {
					t.Fatalf("GET ledger?q=%s = %d", qMiss, qr.Code)
				}
				var ql api.LedgerResponse
				if err := json.NewDecoder(qr.Body).Decode(&ql); err != nil {
					t.Fatalf("decode ledger?q=%s: %v", qMiss, err)
				}
				if len(ql.SettledItems) != 0 {
					t.Fatalf("ledger?q=%s settled items = %+v, want empty", qMiss, ql.SettledItems)
				}
			}
		})
	}

	// Check GET /settlements/checkpoints/{alexCPID}: live metadata, period updated, has_been_edited=false.
	rec = h.doJSON(t, http.MethodGet, fmt.Sprintf("/api/groups/%s/settlements/checkpoints/%s", g.ID, alexCPID), nil, alexCookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET checkpoint detail = %d (body=%s)", rec.Code, rec.Body.String())
	}
	var sd api.SettlementCheckpointDetailResponse
	if err := json.NewDecoder(rec.Body).Decode(&sd); err != nil {
		t.Fatalf("decode checkpoint detail: %v", err)
	}
	if sd.PeriodStartDate != "2026-11-28" || sd.PeriodEndDate != "2026-12-01" {
		t.Fatalf("checkpoint period = %s..%s, want 2026-11-28..2026-12-01", sd.PeriodStartDate, sd.PeriodEndDate)
	}
	if len(sd.Expenses) != 2 || sd.Expenses[0].ExpenseID != anchorExp.ID || sd.Expenses[1].ExpenseID != exp.ID {
		t.Fatalf("checkpoint expenses order = %+v, want [%s (2026-12-01), %s (2026-11-28)]", sd.Expenses, anchorExp.ID, exp.ID)
	}
	var found bool
	for _, e := range sd.Expenses {
		if e.ExpenseID == exp.ID {
			found = true
			if e.Payee != "NewPayee" || e.Description != "NewDesc" || e.Icon != "🍕" || e.ExpenseDate != "2026-11-28" {
				t.Fatalf("checkpoint expense meta = %+v, want NewPayee/NewDesc/🍕/2026-11-28", e)
			}
			if e.HasBeenEdited {
				t.Fatalf("checkpoint expense has_been_edited = true on metadata-only edit, want false")
			}
			if e.TotalMinor != 8000 || e.PaidByUserID != h.alex.ID || e.OwedMinor != 4000 || e.UserNetMinor != 4000 {
				t.Fatalf("checkpoint expense financials = %+v, want snapshot values", e)
			}
		}
	}
	if !found {
		t.Fatalf("expense %s not found in checkpoint detail %+v", exp.ID, sd.Expenses)
	}

	// 2. Clearing description to "" while payee is non-empty must NOT fall back to stale snapshot description.
	rec = h.doJSON(t, http.MethodPatch, fmt.Sprintf("/api/groups/%s/expenses/%s", g.ID, exp.ID), map[string]any{
		"description": "",
	}, alexCookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("PATCH clear description = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	for _, tc := range []struct {
		name   string
		cookie *http.Cookie
	}{
		{"caller_involved", alexCookie},
		{"non_participant", jordanCookie},
	} {
		r := h.doJSON(t, http.MethodGet, fmt.Sprintf("/api/groups/%s/ledger?include_settled=true", g.ID), nil, tc.cookie)
		if r.Code != http.StatusOK {
			t.Fatalf("%s GET ledger after clearing description = %d (body=%s)", tc.name, r.Code, r.Body.String())
		}
		var led api.LedgerResponse
		if err := json.NewDecoder(r.Body).Decode(&led); err != nil {
			t.Fatalf("%s decode ledger after clearing description: %v", tc.name, err)
		}
		var got *api.SettledItemDTO
		for i := range led.SettledItems {
			if led.SettledItems[i].ExpenseID == exp.ID {
				got = &led.SettledItems[i]
			}
		}
		if got == nil || got.Payee != "NewPayee" || got.Description != "" {
			t.Fatalf("%s ledger cleared description = %+v, want payee=NewPayee description=\"\"", tc.name, got)
		}
	}
	for _, qMiss := range []string{"OldDesc", "NewDesc"} {
		qr := h.doJSON(t, http.MethodGet, fmt.Sprintf("/api/groups/%s/ledger?include_settled=true&q=%s", g.ID, qMiss), nil, alexCookie)
		if qr.Code != http.StatusOK {
			t.Fatalf("GET ledger?q=%s after clearing description = %d (body=%s)", qMiss, qr.Code, qr.Body.String())
		}
		var ql api.LedgerResponse
		if err := json.NewDecoder(qr.Body).Decode(&ql); err != nil {
			t.Fatalf("decode ledger?q=%s after clearing description: %v", qMiss, err)
		}
		if len(ql.SettledItems) != 0 {
			t.Fatalf("ledger?q=%s after clearing description = %+v, want empty", qMiss, ql.SettledItems)
		}
	}
	rec = h.doJSON(t, http.MethodGet, fmt.Sprintf("/api/groups/%s/settlements/checkpoints/%s", g.ID, alexCPID), nil, alexCookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET checkpoint detail after clearing description = %d (body=%s)", rec.Code, rec.Body.String())
	}
	var sdClearedDesc api.SettlementCheckpointDetailResponse
	if err := json.NewDecoder(rec.Body).Decode(&sdClearedDesc); err != nil {
		t.Fatalf("decode checkpoint detail after clearing description: %v", err)
	}
	found = false
	for _, e := range sdClearedDesc.Expenses {
		if e.ExpenseID == exp.ID {
			found = true
			if e.Payee != "NewPayee" || e.Description != "" || e.HasBeenEdited {
				t.Fatalf("checkpoint expense after clearing description = %+v, want payee=NewPayee description=\"\" and has_been_edited=false", e)
			}
		}
	}
	if !found {
		t.Fatalf("expense %s not found in checkpoint detail after clearing description %+v", exp.ID, sdClearedDesc.Expenses)
	}

	// 3. Clearing payee and icon to "" (with description restored) must NOT fall back to stale snapshot values.
	rec = h.doJSON(t, http.MethodPatch, fmt.Sprintf("/api/groups/%s/expenses/%s", g.ID, exp.ID), map[string]any{
		"payee":       "",
		"icon":        "",
		"description": "RestoredDesc",
	}, alexCookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("PATCH clear payee/icon = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	for _, tc := range []struct {
		name   string
		cookie *http.Cookie
	}{
		{"caller_involved", alexCookie},
		{"non_participant", jordanCookie},
	} {
		r := h.doJSON(t, http.MethodGet, fmt.Sprintf("/api/groups/%s/ledger?include_settled=true", g.ID), nil, tc.cookie)
		if r.Code != http.StatusOK {
			t.Fatalf("%s GET ledger after clearing payee/icon = %d (body=%s)", tc.name, r.Code, r.Body.String())
		}
		var led api.LedgerResponse
		if err := json.NewDecoder(r.Body).Decode(&led); err != nil {
			t.Fatalf("%s decode ledger after clearing payee/icon: %v", tc.name, err)
		}
		var got *api.SettledItemDTO
		for i := range led.SettledItems {
			if led.SettledItems[i].ExpenseID == exp.ID {
				got = &led.SettledItems[i]
			}
		}
		if got == nil || got.Payee != "" || got.Icon != "" || got.Description != "RestoredDesc" {
			t.Fatalf("%s ledger cleared payee/icon = %+v, want empty payee/icon and RestoredDesc", tc.name, got)
		}
	}
	rec = h.doJSON(t, http.MethodGet, fmt.Sprintf("/api/groups/%s/ledger?include_settled=true&q=OldPayee", g.ID), nil, alexCookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET ledger?q=OldPayee after clearing payee = %d (body=%s)", rec.Code, rec.Body.String())
	}
	var oldPayeeLed api.LedgerResponse
	if err := json.NewDecoder(rec.Body).Decode(&oldPayeeLed); err != nil {
		t.Fatalf("decode ledger?q=OldPayee: %v", err)
	}
	if len(oldPayeeLed.SettledItems) != 0 {
		t.Fatalf("ledger?q=OldPayee after clearing payee = %+v, want empty", oldPayeeLed.SettledItems)
	}
	rec = h.doJSON(t, http.MethodGet, fmt.Sprintf("/api/groups/%s/settlements/checkpoints/%s", g.ID, alexCPID), nil, alexCookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET checkpoint detail after clearing payee/icon = %d (body=%s)", rec.Code, rec.Body.String())
	}
	var sdCleared api.SettlementCheckpointDetailResponse
	if err := json.NewDecoder(rec.Body).Decode(&sdCleared); err != nil {
		t.Fatalf("decode checkpoint detail after clearing payee/icon: %v", err)
	}
	found = false
	for _, e := range sdCleared.Expenses {
		if e.ExpenseID == exp.ID {
			found = true
			if e.Payee != "" || e.Icon != "" || e.Description != "RestoredDesc" || e.HasBeenEdited {
				t.Fatalf("checkpoint expense after clearing payee/icon = %+v, want empty payee/icon, RestoredDesc, and has_been_edited=false", e)
			}
		}
	}
	if !found {
		t.Fatalf("expense %s not found in checkpoint detail after clearing payee/icon %+v", exp.ID, sdCleared.Expenses)
	}

	// 4. Financial edit flips has_been_edited=true while snapshot financials remain anchored.
	rec = h.doJSON(t, http.MethodPatch, fmt.Sprintf("/api/groups/%s/expenses/%s", g.ID, exp.ID), map[string]any{
		"amount_minor": 10000,
	}, alexCookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("PATCH amount = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	rec = h.doJSON(t, http.MethodGet, fmt.Sprintf("/api/groups/%s/settlements/checkpoints/%s", g.ID, alexCPID), nil, alexCookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET checkpoint detail after financial edit = %d (body=%s)", rec.Code, rec.Body.String())
	}
	var sdEdited api.SettlementCheckpointDetailResponse
	if err := json.NewDecoder(rec.Body).Decode(&sdEdited); err != nil {
		t.Fatalf("decode checkpoint detail after financial edit: %v", err)
	}
	found = false
	for _, e := range sdEdited.Expenses {
		if e.ExpenseID == exp.ID {
			found = true
			if !e.HasBeenEdited {
				t.Fatalf("checkpoint expense has_been_edited = false after financial edit, want true")
			}
			if e.TotalMinor != 8000 || e.OwedMinor != 4000 || e.UserNetMinor != 4000 {
				t.Fatalf("checkpoint expense financials changed after financial edit: %+v", e)
			}
		}
	}
	if !found {
		t.Fatalf("expense %s not found in checkpoint detail after financial edit %+v", exp.ID, sdEdited.Expenses)
	}
}

func TestSettlementCheckpointDetailOrdersByResolvedLiveDate(t *testing.T) {
	h := newTestHarness(t, "development", true, auth.OAuthConfig{})
	g := mustCreateGroup(t, h, "Live Date Sort Group", []string{"sam@example.com"}, false, h.alex.ID)

	alexCookie := h.sessionCookie(t, h.alex.ID)
	samCookie := h.sessionCookie(t, h.sam.ID)

	// Create 3 expenses sequentially so e1.created_at < e2.created_at < e3.created_at.
	e1 := mustCreateExpense(t, h, g.ID, h.alex.ID, map[string]any{
		"description":     "Exp1",
		"expense_date":    "2026-12-01",
		"amount_minor":    1000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
		"participants":    []string{h.alex.ID, h.sam.ID},
	})
	e2 := mustCreateExpense(t, h, g.ID, h.alex.ID, map[string]any{
		"description":     "Exp2",
		"expense_date":    "2026-12-03",
		"amount_minor":    2000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
		"participants":    []string{h.alex.ID, h.sam.ID},
	})
	e3 := mustCreateExpense(t, h, g.ID, h.alex.ID, map[string]any{
		"description":     "Exp3",
		"expense_date":    "2026-12-02",
		"amount_minor":    3000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
		"participants":    []string{h.alex.ID, h.sam.ID},
	})

	createRefund := func(desc, date string, amount int64) api.RefundDTO {
		t.Helper()
		rec := h.doJSON(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses/%s/refunds", g.ID, e3.ID), map[string]any{
			"description":         desc,
			"refund_date":         date,
			"amount_minor":        amount,
			"received_by_user_id": h.alex.ID,
			"mode":                "proportional",
			"status":              "confirmed",
		}, alexCookie)
		if rec.Code != http.StatusCreated {
			t.Fatalf("create refund %s = %d, want 201 (body=%s)", desc, rec.Code, rec.Body.String())
		}
		var out api.RefundDTO
		if err := json.NewDecoder(rec.Body).Decode(&out); err != nil {
			t.Fatalf("decode refund %s: %v", desc, err)
		}
		return out
	}

	// Create 3 confirmed refunds sequentially so r1.created_at < r2.created_at < r3.created_at.
	r1 := createRefund("Ref1", "2026-12-04", 200)
	r2 := createRefund("Ref2", "2026-12-06", 400)
	r3 := createRefund("Ref3", "2026-12-05", 600)

	// Settle cycle: net = (1000+2000+3000 - 200-400-600)/2 = 2400 owed by Sam.
	rec := h.doJSON(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/settlements", g.ID), map[string]any{
		"from_user_id": h.sam.ID,
		"to_user_id":   h.alex.ID,
		"amount_minor": 2400,
		"method":       "venmo",
		"settled_date": "2026-12-10",
	}, samCookie)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create settlement = %d, want 201 (body=%s)", rec.Code, rec.Body.String())
	}
	var settleResp struct {
		NewCheckpoints []api.UserCheckpointDTO `json:"new_checkpoints"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&settleResp); err != nil {
		t.Fatalf("decode settlement: %v", err)
	}
	var alexCPID string
	for _, cp := range settleResp.NewCheckpoints {
		if cp.UserID == h.alex.ID {
			alexCPID = cp.ID
		}
	}
	if alexCPID == "" {
		t.Fatalf("expected Alex checkpoint in %+v", settleResp.NewCheckpoints)
	}

	getDetail := func() api.SettlementCheckpointDetailResponse {
		t.Helper()
		r := h.doJSON(t, http.MethodGet, fmt.Sprintf("/api/groups/%s/settlements/checkpoints/%s", g.ID, alexCPID), nil, alexCookie)
		if r.Code != http.StatusOK {
			t.Fatalf("GET checkpoint detail = %d (body=%s)", r.Code, r.Body.String())
		}
		var out api.SettlementCheckpointDetailResponse
		if err := json.NewDecoder(r.Body).Decode(&out); err != nil {
			t.Fatalf("decode checkpoint detail: %v", err)
		}
		return out
	}

	getLedger := func() api.LedgerResponse {
		t.Helper()
		r := h.doJSON(t, http.MethodGet, fmt.Sprintf("/api/groups/%s/ledger?include_settled=true", g.ID), nil, alexCookie)
		if r.Code != http.StatusOK {
			t.Fatalf("GET ledger = %d (body=%s)", r.Code, r.Body.String())
		}
		var out api.LedgerResponse
		if err := json.NewDecoder(r.Body).Decode(&out); err != nil {
			t.Fatalf("decode ledger: %v", err)
		}
		return out
	}

	expIDs := func(items []api.SettlementDetailExpenseDTO) []string {
		out := make([]string, len(items))
		for i, it := range items {
			out[i] = it.ExpenseID
		}
		return out
	}
	refIDs := func(items []api.SettlementDetailRefundDTO) []string {
		out := make([]string, len(items))
		for i, it := range items {
			out[i] = it.RefundID
		}
		return out
	}
	ledgerExpIDs := func(items []api.SettledItemDTO) []string {
		out := make([]string, len(items))
		for i, it := range items {
			out[i] = it.ExpenseID
		}
		return out
	}
	ledgerRefIDs := func(items []api.SettledRefundDTO) []string {
		out := make([]string, len(items))
		for i, it := range items {
			out[i] = it.RefundID
		}
		return out
	}

	// Initial order follows snapshot dates DESC: expenses [e2, e3, e1], refunds [r2, r3, r1].
	initial := getDetail()
	if got := expIDs(initial.Expenses); strings.Join(got, ",") != strings.Join([]string{e2.ID, e3.ID, e1.ID}, ",") {
		t.Fatalf("initial expenses order = %v, want [%s %s %s]", got, e2.ID, e3.ID, e1.ID)
	}
	if got := refIDs(initial.Refunds); strings.Join(got, ",") != strings.Join([]string{r2.ID, r3.ID, r1.ID}, ",") {
		t.Fatalf("initial refunds order = %v, want [%s %s %s]", got, r2.ID, r3.ID, r1.ID)
	}

	// Post-settlement date edits:
	// - Move e1 (was earliest 12-01) -> 12-08 (now newest)
	// - Move e2 (was newest 12-03) -> 12-02 (ties with e3; e3 has newer created_at so e3 > e2)
	// - Move r1 (was earliest 12-04) -> 12-09 (now newest)
	// - Move r2 (was newest 12-06) -> 12-05 (ties with r3; r3 has newer created_at so r3 > r2)
	for _, tc := range []struct {
		path string
		body map[string]any
	}{
		{fmt.Sprintf("/api/groups/%s/expenses/%s", g.ID, e1.ID), map[string]any{"expense_date": "2026-12-08"}},
		{fmt.Sprintf("/api/groups/%s/expenses/%s", g.ID, e2.ID), map[string]any{"expense_date": "2026-12-02"}},
		{fmt.Sprintf("/api/groups/%s/refunds/%s", g.ID, r1.ID), map[string]any{"refund_date": "2026-12-09"}},
		{fmt.Sprintf("/api/groups/%s/refunds/%s", g.ID, r2.ID), map[string]any{"refund_date": "2026-12-05"}},
	} {
		r := h.doJSON(t, http.MethodPatch, tc.path, tc.body, alexCookie)
		if r.Code != http.StatusOK {
			t.Fatalf("PATCH %s = %d, want 200 (body=%s)", tc.path, r.Code, r.Body.String())
		}
	}

	edited := getDetail()
	wantExp := []string{e1.ID, e3.ID, e2.ID}
	wantRef := []string{r1.ID, r3.ID, r2.ID}
	if got := expIDs(edited.Expenses); strings.Join(got, ",") != strings.Join(wantExp, ",") {
		t.Fatalf("re-sorted expenses = %v, want %v", got, wantExp)
	}
	if got := refIDs(edited.Refunds); strings.Join(got, ",") != strings.Join(wantRef, ",") {
		t.Fatalf("re-sorted refunds = %v, want %v", got, wantRef)
	}
	if edited.PeriodStartDate != "2026-12-02" || edited.PeriodEndDate != "2026-12-08" {
		t.Fatalf("edited period = %s..%s, want 2026-12-02..2026-12-08", edited.PeriodStartDate, edited.PeriodEndDate)
	}
	led := getLedger()
	if got := ledgerExpIDs(led.SettledItems); strings.Join(got, ",") != strings.Join(wantExp, ",") {
		t.Fatalf("ledger settled_items = %v, want parity with checkpoint detail %v", got, wantExp)
	}
	if got := ledgerRefIDs(led.SettledRefunds); strings.Join(got, ",") != strings.Join(wantRef, ",") {
		t.Fatalf("ledger settled_refunds = %v, want parity with checkpoint detail %v", got, wantRef)
	}

	// Verify final deterministic tie-breaker (snapshot_id DESC) when both resolved date and created_at match.
	ctx := context.Background()
	const sameCreatedAt = "2026-12-05T12:00:00.000000000Z"
	if _, err := h.db.ExecContext(ctx, `UPDATE expenses SET created_at = ? WHERE id IN (?, ?)`, sameCreatedAt, e2.ID, e3.ID); err != nil {
		t.Fatalf("update expenses created_at: %v", err)
	}
	if _, err := h.db.ExecContext(ctx, `UPDATE refunds SET created_at = ? WHERE id IN (?, ?)`, sameCreatedAt, r2.ID, r3.ID); err != nil {
		t.Fatalf("update refunds created_at: %v", err)
	}

	snapExpByExpID := map[string]string{}
	for _, it := range edited.Expenses {
		snapExpByExpID[it.ExpenseID] = it.SnapshotID
	}
	expTieFirst, expTieSecond := e3.ID, e2.ID
	if snapExpByExpID[e2.ID] > snapExpByExpID[e3.ID] {
		expTieFirst, expTieSecond = e2.ID, e3.ID
	}
	snapRefByRefID := map[string]string{}
	for _, it := range edited.Refunds {
		snapRefByRefID[it.RefundID] = it.SnapshotID
	}
	refTieFirst, refTieSecond := r3.ID, r2.ID
	if snapRefByRefID[r2.ID] > snapRefByRefID[r3.ID] {
		refTieFirst, refTieSecond = r2.ID, r3.ID
	}

	tied := getDetail()
	wantExpTied := []string{e1.ID, expTieFirst, expTieSecond}
	wantRefTied := []string{r1.ID, refTieFirst, refTieSecond}
	if got := expIDs(tied.Expenses); strings.Join(got, ",") != strings.Join(wantExpTied, ",") {
		t.Fatalf("snapshot_id tie-break expenses = %v, want %v (snaps: %s=%s, %s=%s)",
			got, wantExpTied, e2.ID, snapExpByExpID[e2.ID], e3.ID, snapExpByExpID[e3.ID])
	}
	if got := refIDs(tied.Refunds); strings.Join(got, ",") != strings.Join(wantRefTied, ",") {
		t.Fatalf("snapshot_id tie-break refunds = %v, want %v (snaps: %s=%s, %s=%s)",
			got, wantRefTied, r2.ID, snapRefByRefID[r2.ID], r3.ID, snapRefByRefID[r3.ID])
	}
	ledTied := getLedger()
	if got := ledgerExpIDs(ledTied.SettledItems); strings.Join(got, ",") != strings.Join(wantExpTied, ",") {
		t.Fatalf("ledger tied settled_items = %v, want parity with checkpoint detail %v", got, wantExpTied)
	}
	if got := ledgerRefIDs(ledTied.SettledRefunds); strings.Join(got, ",") != strings.Join(wantRefTied, ",") {
		t.Fatalf("ledger tied settled_refunds = %v, want parity with checkpoint detail %v", got, wantRefTied)
	}
}

func TestBackdatedOpenItemsCallerAndNonCaller(t *testing.T) {
	h := newTestHarness(t, "development", true, auth.OAuthConfig{})
	g := mustCreateGroup(t, h, "Backdated Classification", []string{"sam@example.com", "jordan@example.com"}, true, h.alex.ID)

	alexCookie := h.sessionCookie(t, h.alex.ID)
	samCookie := h.sessionCookie(t, h.sam.ID)
	jordanCookie := h.sessionCookie(t, h.jordan.ID)

	// 1. Alex & Sam share Dinner on 2026-12-10 and settle on 2026-12-15 -> C1 for Alex & Sam, none for Jordan.
	mustCreateExpense(t, h, g.ID, h.alex.ID, map[string]any{
		"description":     "Dinner",
		"expense_date":    "2026-12-10",
		"amount_minor":    6000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
		"participants":    []string{h.alex.ID, h.sam.ID},
	})
	settleRec := h.doJSON(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/settlements", g.ID), map[string]any{
		"from_user_id": h.sam.ID,
		"to_user_id":   h.alex.ID,
		"amount_minor": 3000,
		"method":       "venmo",
		"settled_date": "2026-12-15",
	}, samCookie)
	if settleRec.Code != http.StatusCreated {
		t.Fatalf("settle C1 = %d, want 201 (body=%s)", settleRec.Code, settleRec.Body.String())
	}

	// 2. Open expenses across caller-involved, non-caller shared, and partner personal, plus current-cycle and boundary dates.
	callerBackdated := mustCreateExpense(t, h, g.ID, h.alex.ID, map[string]any{
		"description":     "Caller Backdated",
		"expense_date":    "2026-12-11",
		"amount_minor":    2000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
		"participants":    []string{h.alex.ID, h.sam.ID},
	})
	partnerPersonalBackdated := mustCreateExpense(t, h, g.ID, h.sam.ID, map[string]any{
		"description":     "Sam Personal Backdated",
		"expense_date":    "2026-12-12",
		"amount_minor":    1500,
		"paid_by_user_id": h.sam.ID,
		"split_mode":      "personal",
	})
	nonCallerSharedBackdated := mustCreateExpense(t, h, g.ID, h.sam.ID, map[string]any{
		"description":     "Sam Jordan Backdated",
		"expense_date":    "2026-12-13",
		"amount_minor":    2400,
		"paid_by_user_id": h.sam.ID,
		"split_mode":      "equal",
		"participants":    []string{h.sam.ID, h.jordan.ID},
	})
	sameDayBoundary := mustCreateExpense(t, h, g.ID, h.alex.ID, map[string]any{
		"description":     "Same Day As Settlement",
		"expense_date":    "2026-12-15",
		"amount_minor":    1000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
		"participants":    []string{h.alex.ID, h.sam.ID},
	})
	callerCurrent := mustCreateExpense(t, h, g.ID, h.alex.ID, map[string]any{
		"description":     "Caller Current",
		"expense_date":    "2026-12-16",
		"amount_minor":    3000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
		"participants":    []string{h.alex.ID, h.sam.ID},
	})
	partnerPersonalCurrent := mustCreateExpense(t, h, g.ID, h.sam.ID, map[string]any{
		"description":     "Sam Personal Current",
		"expense_date":    "2026-12-18",
		"amount_minor":    1200,
		"paid_by_user_id": h.sam.ID,
		"split_mode":      "personal",
	})

	// 3. Open refunds: caller backdated, non-caller backdated (confirmed + pending), same-day boundary, and caller current-cycle.
	createRefund := func(expID, actorID, desc, date string, amount int64, status string) api.RefundDTO {
		t.Helper()
		payload := map[string]any{
			"description":         desc,
			"refund_date":         date,
			"amount_minor":        amount,
			"received_by_user_id": actorID,
			"mode":                "proportional",
		}
		if status != "" {
			payload["status"] = status
		}
		rec := h.doJSON(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses/%s/refunds", g.ID, expID), payload, h.sessionCookie(t, actorID))
		if rec.Code != http.StatusCreated {
			t.Fatalf("create refund %q = %d, want 201 (body=%s)", desc, rec.Code, rec.Body.String())
		}
		var dto api.RefundDTO
		if err := json.NewDecoder(rec.Body).Decode(&dto); err != nil {
			t.Fatalf("decode refund %q: %v", desc, err)
		}
		return dto
	}

	callerBackdatedRefund := createRefund(callerBackdated.ID, h.alex.ID, "Caller Backdated Refund", "2026-12-14", 500, "")
	nonCallerBackdatedRefund := createRefund(nonCallerSharedBackdated.ID, h.sam.ID, "NonCaller Backdated Refund", "2026-12-14", 600, "")
	nonCallerPendingBackdatedRefund := createRefund(nonCallerSharedBackdated.ID, h.sam.ID, "NonCaller Pending Backdated Refund", "2026-12-13", 400, "pending")
	sameDayBoundaryRefund := createRefund(sameDayBoundary.ID, h.alex.ID, "Same Day Refund", "2026-12-15", 200, "")
	callerCurrentRefund := createRefund(callerCurrent.ID, h.alex.ID, "Caller Current Refund", "2026-12-17", 500, "")

	getLedger := func(cookie *http.Cookie) api.LedgerResponse {
		t.Helper()
		rec := h.doJSON(t, http.MethodGet, fmt.Sprintf("/api/groups/%s/ledger", g.ID), nil, cookie)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET ledger = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
		}
		var out api.LedgerResponse
		if err := json.NewDecoder(rec.Body).Decode(&out); err != nil {
			t.Fatalf("decode ledger: %v", err)
		}
		return out
	}

	// Alex has latest checkpoint 2026-12-15 -> all items dated < 2026-12-15 must have is_backdated=true regardless of caller_involved.
	alexLedger := getLedger(alexCookie)
	expByID := make(map[string]api.OpenExpenseSummaryDTO, len(alexLedger.OpenExpenses))
	for _, e := range alexLedger.OpenExpenses {
		expByID[e.ID] = e
	}
	wantExpFlags := map[string]struct {
		involved  bool
		backdated bool
	}{
		callerBackdated.ID:          {involved: true, backdated: true},
		partnerPersonalBackdated.ID: {involved: false, backdated: true},
		nonCallerSharedBackdated.ID: {involved: false, backdated: true},
		sameDayBoundary.ID:          {involved: true, backdated: false},
		callerCurrent.ID:            {involved: true, backdated: false},
		partnerPersonalCurrent.ID:   {involved: false, backdated: false},
	}
	for id, want := range wantExpFlags {
		got, ok := expByID[id]
		if !ok {
			t.Fatalf("alex ledger missing open expense %s", id)
		}
		if got.CallerInvolved != want.involved || got.IsBackdated != want.backdated {
			t.Fatalf("alex expense %q (%s): caller_involved=%v is_backdated=%v, want (%v, %v)",
				got.Description, id, got.CallerInvolved, got.IsBackdated, want.involved, want.backdated)
		}
	}

	refByID := make(map[string]api.RefundDTO, len(alexLedger.OpenRefunds))
	for _, r := range alexLedger.OpenRefunds {
		refByID[r.ID] = r
	}
	wantRefFlags := map[string]struct {
		involved  bool
		backdated bool
	}{
		callerBackdatedRefund.ID:           {involved: true, backdated: true},
		nonCallerBackdatedRefund.ID:        {involved: false, backdated: true},
		nonCallerPendingBackdatedRefund.ID: {involved: false, backdated: true},
		sameDayBoundaryRefund.ID:           {involved: true, backdated: false},
		callerCurrentRefund.ID:             {involved: true, backdated: false},
	}
	for id, want := range wantRefFlags {
		got, ok := refByID[id]
		if !ok {
			t.Fatalf("alex ledger missing open refund %s", id)
		}
		if got.CallerInvolved != want.involved || got.IsBackdated != want.backdated {
			t.Fatalf("alex refund %q (%s): caller_involved=%v is_backdated=%v, want (%v, %v)",
				got.Description, id, got.CallerInvolved, got.IsBackdated, want.involved, want.backdated)
		}
	}

	// Jordan has no checkpoint -> nothing should be marked is_backdated for Jordan.
	jordanLedger := getLedger(jordanCookie)
	for _, e := range jordanLedger.OpenExpenses {
		if e.IsBackdated {
			t.Fatalf("jordan expense %q unexpectedly marked is_backdated=true without checkpoint", e.Description)
		}
	}
	for _, r := range jordanLedger.OpenRefunds {
		if r.IsBackdated {
			t.Fatalf("jordan refund %q unexpectedly marked is_backdated=true without checkpoint", r.Description)
		}
	}
}
