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
