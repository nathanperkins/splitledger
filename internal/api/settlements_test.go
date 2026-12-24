package api_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/nathanperkins/splitledger/internal/api"
	"github.com/nathanperkins/splitledger/internal/auth"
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
		"amount_cents":    10000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
		"participants":    []string{h.alex.ID, h.sam.ID},
		"tags":            []string{"dining"},
	})

	// 2. C1 settlement: Sam pays Alex $50.00 via venmo.
	rec := h.doJSON(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/settlements", g.ID), map[string]any{
		"from_user_id": h.sam.ID,
		"to_user_id":   h.alex.ID,
		"amount_cents": 5000,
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
		"amount_cents": 12000,
	}, alexCookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("patch dinner = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	mustCreateExpense(t, h, g.ID, h.alex.ID, map[string]any{
		"description":     "Groceries",
		"expense_date":    "2026-12-15",
		"amount_cents":    6000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
		"participants":    []string{h.alex.ID, h.sam.ID},
		"tags":            []string{"groceries"},
	})

	// 4. Partial payment: Sam pays Alex $10.00 via zelle (no checkpoint stamped yet).
	rec = h.doJSON(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/settlements", g.ID), map[string]any{
		"from_user_id": h.sam.ID,
		"to_user_id":   h.alex.ID,
		"amount_cents": 1000,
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
		"amount_cents": 3000,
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
	if baseLedger.OpenCycleNetCents != baseLedger.YourBalanceCents || baseLedger.YourBalanceCents != 0 {
		t.Fatalf("expected OpenCycleNet == YourBalance == 0, got open=%d bal=%d", baseLedger.OpenCycleNetCents, baseLedger.YourBalanceCents)
	}
	if len(baseLedger.Checkpoints) != 2 {
		t.Fatalf("checkpoints len = %d, want 2", len(baseLedger.Checkpoints))
	}
	if baseLedger.Checkpoints[0].Label != "C2" || baseLedger.Checkpoints[0].Settlement == nil || baseLedger.Checkpoints[0].Settlement.AmountCents != 3000 {
		t.Fatalf("unexpected C2 checkpoint: %+v", baseLedger.Checkpoints[0])
	}
	if baseLedger.Checkpoints[1].Label != "C1" || baseLedger.Checkpoints[1].Settlement == nil || baseLedger.Checkpoints[1].Settlement.AmountCents != 5000 {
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
		if full.OpenCycleNetCents != full.YourBalanceCents || full.YourBalanceCents != 0 {
			t.Fatalf("%s OpenCycleNet=%d YourBalance=%d, want 0", tc.name, full.OpenCycleNetCents, full.YourBalanceCents)
		}
		if len(full.SettledSettlements) != 3 {
			t.Fatalf("%s settled_settlements len = %d, want 3 (%+v)", tc.name, len(full.SettledSettlements), full.SettledSettlements)
		}
		if full.SettledSettlements[0].CheckpointLabel != "C2" || full.SettledSettlements[0].AmountCents != 3000 || full.SettledSettlements[0].Method != "bank" {
			t.Fatalf("%s settled_settlements[0] = %+v, want C2 $30 bank", tc.name, full.SettledSettlements[0])
		}
		if full.SettledSettlements[1].CheckpointLabel != "C2" || full.SettledSettlements[1].AmountCents != 1000 || full.SettledSettlements[1].Method != "zelle" {
			t.Fatalf("%s settled_settlements[1] = %+v, want C2 $10 zelle", tc.name, full.SettledSettlements[1])
		}
		if full.SettledSettlements[2].CheckpointLabel != "C1" || full.SettledSettlements[2].AmountCents != 5000 || full.SettledSettlements[2].Method != "venmo" {
			t.Fatalf("%s settled_settlements[2] = %+v, want C1 $50 venmo", tc.name, full.SettledSettlements[2])
		}
		if len(full.SettledAdjustments) != 1 {
			t.Fatalf("%s settled_adjustments len = %d, want 1 (%+v)", tc.name, len(full.SettledAdjustments), full.SettledAdjustments)
		}
		adj := full.SettledAdjustments[0]
		if adj.Description != "Dinner" || adj.DeltaCents != tc.wantDelta || adj.BaselineCheckpointLabel != "C1" || adj.SettledCheckpointLabel != "C2" || adj.SettledDate != "2026-12-20" {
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
	if len(qFiltered.SettledSettlements) != 1 || qFiltered.SettledSettlements[0].AmountCents != 1000 {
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
		"amount_cents":    10000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
		"participants":    []string{h.alex.ID, h.sam.ID},
	})
	appetizer := mustCreateExpense(t, h, g.ID, h.alex.ID, map[string]any{
		"description":     "Appetizer",
		"expense_date":    "2026-12-01",
		"amount_cents":    2000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
		"participants":    []string{h.alex.ID, h.sam.ID},
	})

	// C1: Sam pays Alex $60.00 via venmo.
	if rec := h.doJSON(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/settlements", g.ID), map[string]any{
		"from_user_id": h.sam.ID,
		"to_user_id":   h.alex.ID,
		"amount_cents": 6000,
		"method":       "venmo",
		"settled_date": "2026-12-05",
	}, samCookie); rec.Code != http.StatusCreated {
		t.Fatalf("C1 settlement = %d, want 201 (body=%s)", rec.Code, rec.Body.String())
	}

	// Post-C1: Edit Dinner $100 -> $120 (A1: +$10 for Alex / -$10 for Sam) AND soft-delete Appetizer (Reversal: -$10 for Alex / +$10 for Sam).
	if rec := h.doJSON(t, http.MethodPatch, fmt.Sprintf("/api/groups/%s/expenses/%s", g.ID, dinner.ID), map[string]any{
		"amount_cents": 12000,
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
		"amount_cents":    3000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
		"participants":    []string{h.alex.ID, h.sam.ID},
	})

	// C2: Sam pays Alex $15.00 via zelle -> closes BOTH A1 (edit) and Appetizer (reversal) in C2!
	if rec := h.doJSON(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/settlements", g.ID), map[string]any{
		"from_user_id": h.sam.ID,
		"to_user_id":   h.alex.ID,
		"amount_cents": 1500,
		"method":       "zelle",
		"settled_date": "2026-12-10",
	}, samCookie); rec.Code != http.StatusCreated {
		t.Fatalf("C2 settlement = %d, want 201 (body=%s)", rec.Code, rec.Body.String())
	}

	// Post-C2: Edit Dinner $120 -> $150 (A2: +$15 for Alex / -$15 for Sam, anchored to C2).
	if rec := h.doJSON(t, http.MethodPatch, fmt.Sprintf("/api/groups/%s/expenses/%s", g.ID, dinner.ID), map[string]any{
		"amount_cents": 15000,
	}, alexCookie); rec.Code != http.StatusOK {
		t.Fatalf("edit dinner post-C2 = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}

	// C3: Sam pays Alex $15.00 via bank -> closes A2 in C3!
	if rec := h.doJSON(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/settlements", g.ID), map[string]any{
		"from_user_id": h.sam.ID,
		"to_user_id":   h.alex.ID,
		"amount_cents": 1500,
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
	if alexLedger.OpenCycleNetCents != alexLedger.YourBalanceCents || alexLedger.YourBalanceCents != 0 {
		t.Fatalf("alex OpenCycleNet=%d YourBalance=%d, want 0", alexLedger.OpenCycleNetCents, alexLedger.YourBalanceCents)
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
	if a2.Description != "Dinner" || a2.Kind != "edit" || a2.BaselineCheckpointLabel != "C2" || a2.SettledCheckpointLabel != "C3" || a2.DeltaCents != 1500 {
		t.Fatalf("expected A2 (C2->C3 +$15 edit) first, got %+v", a2)
	}
	var foundA1, foundRev bool
	for _, adj := range alexLedger.SettledAdjustments[1:] {
		if adj.SettledCheckpointLabel != "C2" || adj.BaselineCheckpointLabel != "C1" {
			t.Fatalf("expected C1->C2 adjustment after A2, got %+v", adj)
		}
		if adj.Description == "Dinner" && adj.Kind == "edit" && adj.DeltaCents == 1000 {
			foundA1 = true
		}
		if adj.Description == "Appetizer" && adj.Kind == "reversal" && adj.DeltaCents == -1000 {
			foundRev = true
		}
	}
	if !foundA1 || !foundRev {
		t.Fatalf("missing C2 settled adjustments (foundA1=%v foundRev=%v): %+v", foundA1, foundRev, alexLedger.SettledAdjustments)
	}

	// Verify Jordan (3rd member uninvolved in Alex <-> Sam expenses/settlements) sees ZERO of their settled payments or adjustments.
	rec = h.doJSON(t, http.MethodGet, fmt.Sprintf("/api/groups/%s/ledger?include_settled=true", g.ID), nil, jordanCookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("jordan ledger = %d, want 200", rec.Code)
	}
	var jordanLedger api.LedgerResponse
	if err := json.NewDecoder(rec.Body).Decode(&jordanLedger); err != nil {
		t.Fatalf("decode jordan ledger: %v", err)
	}
	if jordanLedger.OpenCycleNetCents != jordanLedger.YourBalanceCents || jordanLedger.YourBalanceCents != 0 {
		t.Fatalf("jordan OpenCycleNet=%d YourBalance=%d, want 0", jordanLedger.OpenCycleNetCents, jordanLedger.YourBalanceCents)
	}
	if len(jordanLedger.Checkpoints) != 0 || len(jordanLedger.SettledSettlements) != 0 || len(jordanLedger.SettledAdjustments) != 0 {
		t.Fatalf("jordan must not see Alex<->Sam settled history, got cps=%d sts=%d adjs=%d",
			len(jordanLedger.Checkpoints), len(jordanLedger.SettledSettlements), len(jordanLedger.SettledAdjustments))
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
		"amount_cents":    10000,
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
		"amount_cents":    6000,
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
		"amount_cents":        2000,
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
		"amount_cents": 7000,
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
		"amount_cents": 12000,
	}, alexCookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("patch dinner = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}

	// Cycle 2 expense: Utilities ($40 -> Alex +$20, Sam -$20). Total due from Sam = $30.
	utilities := mustCreateExpense(t, h, g.ID, h.alex.ID, map[string]any{
		"description":     "Electric Bill",
		"expense_date":    "2026-12-15",
		"amount_cents":    4000,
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
		"amount_cents": 1000,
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
		"amount_cents": 2000,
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
	if c1Detail.TotalPaymentCents != 7000 || c1Detail.NetSettledCents != 7000 {
		t.Fatalf("C1 totals payment=%d net=%d, want 7000/7000", c1Detail.TotalPaymentCents, c1Detail.NetSettledCents)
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
	if c1Detail.Spending.GrossSpendCents != 16000 || c1Detail.Spending.ConfirmedRefundsCents != 2000 || c1Detail.Spending.NetSpendCents != 14000 || c1Detail.Spending.PendingRefundsCents != 0 {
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
	if c1CatFiltered.Spending.GrossSpendCents != 6000 || c1CatFiltered.Spending.ConfirmedRefundsCents != 2000 || c1CatFiltered.Spending.NetSpendCents != 4000 {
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
	if c1TagFiltered.Spending.GrossSpendCents != 10000 || c1TagFiltered.Spending.ConfirmedRefundsCents != 0 || c1TagFiltered.Spending.NetSpendCents != 10000 {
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
	if len(c2Detail.Payments) != 2 || c2Detail.TotalPaymentCents != 3000 {
		t.Fatalf("C2 payments len=%d total=%d, want 2/3000", len(c2Detail.Payments), c2Detail.TotalPaymentCents)
	}
	if len(c2Detail.Expenses) != 1 || len(c2Detail.Adjustments) != 1 {
		t.Fatalf("C2 counts exp=%d adj=%d, want 1/1 (re-anchored snapshot excluded)", len(c2Detail.Expenses), len(c2Detail.Adjustments))
	}
	if c2Detail.NetSettledCents != 3000 {
		t.Fatalf("C2 net_settled_cents = %d, want 3000 (2000 expense + 1000 adj delta)", c2Detail.NetSettledCents)
	}
	// Adjustment-only category ("Dining" from Bistro Dinner edit) must NOT appear in C2 spending chips.
	if len(c2Detail.Spending.AvailableCategories) != 1 || c2Detail.Spending.AvailableCategories[0] != "Utilities" {
		t.Fatalf("C2 available_categories = %v, want [Utilities] (no adjustment-only chips)", c2Detail.Spending.AvailableCategories)
	}

	// Debtor view (Sam's C1): signed net_settled_cents = -7000, unsigned total_payment_cents = 7000.
	rec = h.doJSON(t, http.MethodGet, fmt.Sprintf("/api/groups/%s/settlements/checkpoints/%s", g.ID, samC1ID), nil, samCookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("get Sam C1 detail = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	var samC1Detail api.SettlementCheckpointDetailResponse
	if err := json.NewDecoder(rec.Body).Decode(&samC1Detail); err != nil {
		t.Fatalf("decode Sam C1 detail: %v", err)
	}
	if samC1Detail.NetSettledCents != -7000 || samC1Detail.TotalPaymentCents != 7000 {
		t.Fatalf("Sam C1 net=%d payment=%d, want -7000/7000", samC1Detail.NetSettledCents, samC1Detail.TotalPaymentCents)
	}

	// Cycle 3: cross-cycle confirmed refund on Bistro Dinner (C1 parent) + soft-delete reversal.
	rec = h.doJSON(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses/%s/refunds", g.ID, dinner.ID), map[string]any{
		"description":         "Late dinner comp",
		"refund_date":         "2026-12-21",
		"amount_cents":        2000,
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
		"amount_cents": 3000,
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
	if c3Detail.Adjustments[0].Kind != "reversal" || c3Detail.Adjustments[0].DeltaCents != -2000 {
		t.Fatalf("C3 adjustment = %+v, want reversal with delta=-2000", c3Detail.Adjustments[0])
	}
	if c3Detail.Refunds[0].Category != "Dining" || len(c3Detail.Refunds[0].Tags) != 2 {
		t.Fatalf("C3 cross-cycle refund parent attribution = cat:%q tags:%v, want Dining/[dining weekend]", c3Detail.Refunds[0].Category, c3Detail.Refunds[0].Tags)
	}
	if c3Detail.NetSettledCents != -3000 || c3Detail.TotalPaymentCents != 3000 {
		t.Fatalf("C3 net=%d payment=%d, want -3000/3000", c3Detail.NetSettledCents, c3Detail.TotalPaymentCents)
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
