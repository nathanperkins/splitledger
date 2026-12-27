package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/nathanperkins/splitledger/internal/api"
)

func TestProportionalItemsAPILifecycle(t *testing.T) {
	env := newPushInviteEnv(t, false)
	today := time.Now().UTC().Format("2006-01-02")

	// 1. Validation rejections (422): assignees on proportional item, proportional-only items,
	//    personal with proportional + assigned_user_ids, non-itemized with proportional-only.
	for _, tc := range []struct {
		name string
		body map[string]any
		want string
	}{
		{
			name: "proportional item with assignees",
			want: "assigned_user_ids",
			body: map[string]any{
				"payee":           "Store",
				"expense_date":    today,
				"paid_by_user_id": env.alex.ID,
				"split_mode":      "itemized",
				"items": []map[string]any{
					{"name": "Shirt", "amount_minor": 2000, "quantity": 1, "assigned_user_ids": []string{env.alex.ID}},
					{"name": "Shipping", "amount_minor": 500, "quantity": 1, "allocation_mode": "proportional", "assigned_user_ids": []string{env.alex.ID}},
				},
			},
		},
		{
			name: "proportional-only itemized",
			want: "positive subtotal",
			body: map[string]any{
				"payee":           "Store",
				"expense_date":    today,
				"paid_by_user_id": env.alex.ID,
				"split_mode":      "itemized",
				"items": []map[string]any{
					{"name": "Shipping", "amount_minor": 500, "quantity": 1, "allocation_mode": "proportional"},
				},
			},
		},
		{
			name: "proportional-only personal",
			want: "positive subtotal",
			body: map[string]any{
				"payee":           "Store",
				"expense_date":    today,
				"amount_minor":    500,
				"paid_by_user_id": env.alex.ID,
				"split_mode":      "personal",
				"items": []map[string]any{
					{"name": "Shipping", "amount_minor": 500, "quantity": 1, "allocation_mode": "proportional"},
				},
			},
		},
		{
			name: "personal with proportional item and assigned_user_ids",
			want: "assigned_user_ids",
			body: map[string]any{
				"payee":           "Store",
				"expense_date":    today,
				"amount_minor":    2500,
				"paid_by_user_id": env.alex.ID,
				"split_mode":      "personal",
				"items": []map[string]any{
					{"name": "Shoes", "amount_minor": 2000, "quantity": 1},
					{"name": "Shipping", "amount_minor": 500, "quantity": 1, "allocation_mode": "proportional", "assigned_user_ids": []string{env.alex.ID}},
				},
			},
		},
		{
			name: "non-itemized equal with proportional-only items",
			want: "positive subtotal",
			body: map[string]any{
				"payee":           "Store",
				"expense_date":    today,
				"amount_minor":    500,
				"paid_by_user_id": env.alex.ID,
				"split_mode":      "equal",
				"participants":    []string{env.alex.ID, env.sam.ID},
				"items": []map[string]any{
					{"name": "Shipping", "amount_minor": 500, "quantity": 1, "allocation_mode": "proportional"},
				},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resp, body := env.do(t, http.MethodPost, "/api/groups/"+env.group.ID+"/expenses", tc.body, env.alex.ID)
			if resp.StatusCode != http.StatusUnprocessableEntity {
				t.Fatalf("status = %d, want 422; body=%s", resp.StatusCode, string(body))
			}
			if !strings.Contains(string(body), tc.want) {
				t.Fatalf("body = %s, want substring %q", string(body), tc.want)
			}
		})
	}

	// 2. Create itemized expense with assigned items, $0 promo item, proportional shipping + fee (explicit parent category preserved), tax & tip.
	// Assigned positive subtotal = 2000 (Alex) + 3000 (Sam) = 5000.
	// propNet = tax(200) + tip(100) + shipping(500) + fee(200) = 1000 (20% of assigned subtotal).
	// Total = 6000; Alex owes 2400, Sam owes 3600.
	createResp, createBody := env.do(t, http.MethodPost, "/api/groups/"+env.group.ID+"/expenses", map[string]any{
		"payee":           "Online Shop",
		"category":        "Shopping",
		"expense_date":    today,
		"paid_by_user_id": env.alex.ID,
		"split_mode":      "itemized",
		"tax_minor":       200,
		"tip_minor":       100,
		"items": []map[string]any{
			{"name": "Shirt", "amount_minor": 2000, "quantity": 1, "assigned_user_ids": []string{env.alex.ID}},
			{"name": "Pants", "amount_minor": 3000, "quantity": 1, "assigned_user_ids": []string{env.sam.ID}},
			{"name": "Free Sticker", "amount_minor": 0, "quantity": 1, "assigned_user_ids": []string{env.alex.ID}},
			{"name": "Shipping", "amount_minor": 500, "quantity": 1, "allocation_mode": "proportional", "category": "Shopping"},
			{"name": "Service Fee", "amount_minor": 200, "quantity": 1, "allocation_mode": "proportional"},
		},
	}, env.alex.ID)
	if createResp.StatusCode != http.StatusCreated {
		t.Fatalf("create itemized status = %d, body=%s", createResp.StatusCode, string(createBody))
	}
	var detail api.ExpenseDetailDTO
	if err := json.Unmarshal(createBody, &detail); err != nil {
		t.Fatalf("unmarshal detail: %v", err)
	}
	if detail.AmountMinor != 6000 {
		t.Fatalf("amount_minor = %d, want 6000", detail.AmountMinor)
	}
	owed := map[string]int64{}
	for _, sp := range detail.Splits {
		owed[sp.UserID] = sp.OwedMinor
	}
	if owed[env.alex.ID] != 2400 || owed[env.sam.ID] != 3600 {
		t.Fatalf("owed = %v, want alex=2400 sam=3600", owed)
	}

	// Verify refundable_items[] strictly equals {Shirt, Pants} with non-empty IDs.
	if len(detail.RefundableItems) != 2 {
		t.Fatalf("refundable_items len = %d, want 2 (%+v)", len(detail.RefundableItems), detail.RefundableItems)
	}
	refNames := map[string]bool{}
	for _, ri := range detail.RefundableItems {
		if ri.ExpenseItemID == "" {
			t.Fatalf("refundable item %q has empty ID", ri.Name)
		}
		refNames[ri.Name] = true
	}
	if !refNames["Shirt"] || !refNames["Pants"] {
		t.Fatalf("refundable_items = %+v, want {Shirt, Pants}", detail.RefundableItems)
	}

	var shirtID, shipID string
	for _, it := range detail.Items {
		if it.ID == "" {
			t.Fatalf("item %q has empty ID", it.Name)
		}
		switch it.Name {
		case "Shirt":
			shirtID = it.ID
			if it.AllocationMode != "assigned" {
				t.Fatalf("Shirt allocation_mode = %q, want assigned", it.AllocationMode)
			}
		case "Shipping":
			shipID = it.ID
			if it.AllocationMode != "proportional" {
				t.Fatalf("Shipping allocation_mode = %q, want proportional", it.AllocationMode)
			}
			// Explicit category matching parent MUST be preserved on proportional items.
			if it.Category != "Shopping" {
				t.Fatalf("Shipping category = %q, want preserved explicit Shopping", it.Category)
			}
		}
	}

	// 3. Directly refunding a proportional item returns 422 with clear message.
	badRefResp, badRefBody := env.do(t, http.MethodPost, "/api/groups/"+env.group.ID+"/expenses/"+detail.ID+"/refunds", map[string]any{
		"mode":                "items",
		"refund_date":         today,
		"received_by_user_id": env.alex.ID,
		"items":               []map[string]any{{"expense_item_id": shipID, "quantity": 1}},
	}, env.alex.ID)
	if badRefResp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("refund proportional item status = %d, want 422; body=%s", badRefResp.StatusCode, string(badRefBody))
	}
	if !strings.Contains(string(badRefBody), "proportional") {
		t.Fatalf("422 body = %s, want substring 'proportional'", string(badRefBody))
	}

	// 4. Refunding Shirt ($20.00) includes its 20% share of propNet ($4.00) -> $24.00 to Alex.
	okRefResp, okRefBody := env.do(t, http.MethodPost, "/api/groups/"+env.group.ID+"/expenses/"+detail.ID+"/refunds", map[string]any{
		"mode":                "items",
		"refund_date":         today,
		"received_by_user_id": env.alex.ID,
		"items":               []map[string]any{{"expense_item_id": shirtID, "quantity": 1}},
	}, env.alex.ID)
	if okRefResp.StatusCode != http.StatusCreated {
		t.Fatalf("refund Shirt status = %d, body=%s", okRefResp.StatusCode, string(okRefBody))
	}
	var refDTO api.RefundDTO
	if err := json.Unmarshal(okRefBody, &refDTO); err != nil {
		t.Fatalf("unmarshal refund: %v", err)
	}
	if refDTO.AmountMinor != 2400 || refDTO.CreditedByUser[env.alex.ID] != 2400 {
		t.Fatalf("refund = %+v, want amount=2400 alex=2400", refDTO)
	}

	// 5. Switching a refunded item to proportional returns 409 Conflict with "refunded".
	buildSwitchPayload := func(targetID string) []map[string]any {
		out := make([]map[string]any, 0, len(detail.Items))
		for _, it := range detail.Items {
			if it.ID == targetID {
				out = append(out, map[string]any{
					"id":                it.ID,
					"name":              it.Name,
					"amount_minor":      it.AmountMinor,
					"quantity":          it.Quantity,
					"assigned_user_ids": []string{},
					"allocation_mode":   "proportional",
				})
			} else {
				out = append(out, map[string]any{
					"id":                it.ID,
					"name":              it.Name,
					"amount_minor":      it.AmountMinor,
					"quantity":          it.Quantity,
					"assigned_user_ids": it.AssignedUserIDs,
					"allocation_mode":   it.AllocationMode,
					"category":          it.Category,
				})
			}
		}
		return out
	}
	conflictResp, conflictBody := env.do(t, http.MethodPatch, "/api/groups/"+env.group.ID+"/expenses/"+detail.ID, map[string]any{
		"items": buildSwitchPayload(shirtID),
	}, env.alex.ID)
	if conflictResp.StatusCode != http.StatusConflict {
		t.Fatalf("switch refunded item to proportional status = %d, want 409; body=%s", conflictResp.StatusCode, string(conflictBody))
	}
	if !strings.Contains(string(conflictBody), "refunded") {
		t.Fatalf("409 body = %s, want substring 'refunded'", string(conflictBody))
	}

	// 5b. Create -> delete -> switch Shirt to proportional -> restore MUST fail with 409 Conflict.
	delResp, delBody := env.do(t, http.MethodDelete, "/api/groups/"+env.group.ID+"/refunds/"+refDTO.ID, nil, env.alex.ID)
	if delResp.StatusCode != http.StatusOK {
		t.Fatalf("delete refund status = %d, body=%s", delResp.StatusCode, string(delBody))
	}
	swResp, swBody := env.do(t, http.MethodPatch, "/api/groups/"+env.group.ID+"/expenses/"+detail.ID, map[string]any{
		"items": buildSwitchPayload(shirtID),
	}, env.alex.ID)
	if swResp.StatusCode != http.StatusOK {
		t.Fatalf("switch Shirt after delete status = %d, body=%s", swResp.StatusCode, string(swBody))
	}
	restoreResp, restoreBody := env.do(t, http.MethodPost, "/api/groups/"+env.group.ID+"/refunds/"+refDTO.ID+"/restore", nil, env.alex.ID)
	if restoreResp.StatusCode != http.StatusConflict {
		t.Fatalf("restore refund referencing proportional item status = %d, want 409; body=%s", restoreResp.StatusCode, string(restoreBody))
	}
	if !strings.Contains(string(restoreBody), "proportional") {
		t.Fatalf("restore 409 body = %s, want substring 'proportional'", string(restoreBody))
	}

	// 6. Toggle allocation_mode on an unrefunded item (not treated as a no-op).
	toggleResp, toggleBody := env.do(t, http.MethodPost, "/api/groups/"+env.group.ID+"/expenses", map[string]any{
		"payee":           "Bakery",
		"expense_date":    today,
		"paid_by_user_id": env.alex.ID,
		"split_mode":      "itemized",
		"items": []map[string]any{
			{"name": "Cake", "amount_minor": 2000, "quantity": 1, "assigned_user_ids": []string{env.alex.ID}},
			{"name": "Delivery", "amount_minor": 500, "quantity": 1, "assigned_user_ids": []string{env.sam.ID}, "allocation_mode": "assigned"},
		},
	}, env.alex.ID)
	if toggleResp.StatusCode != http.StatusCreated {
		t.Fatalf("toggleCreate status = %d, body=%s", toggleResp.StatusCode, string(toggleBody))
	}
	var toggleDetail api.ExpenseDetailDTO
	if err := json.Unmarshal(toggleBody, &toggleDetail); err != nil {
		t.Fatalf("unmarshal toggleDetail: %v", err)
	}
	patchResp, patchBody := env.do(t, http.MethodPatch, "/api/groups/"+env.group.ID+"/expenses/"+toggleDetail.ID, map[string]any{
		"items": []map[string]any{
			{"id": toggleDetail.Items[0].ID, "name": "Cake", "amount_minor": 2000, "quantity": 1, "assigned_user_ids": []string{env.alex.ID}, "allocation_mode": "assigned"},
			{"id": toggleDetail.Items[1].ID, "name": "Delivery", "amount_minor": 500, "quantity": 1, "assigned_user_ids": []string{}, "allocation_mode": "proportional"},
		},
	}, env.alex.ID)
	if patchResp.StatusCode != http.StatusOK {
		t.Fatalf("toggle patch status = %d, body=%s", patchResp.StatusCode, string(patchBody))
	}
	var patched api.ExpenseDetailDTO
	if err := json.Unmarshal(patchBody, &patched); err != nil {
		t.Fatalf("unmarshal patched: %v", err)
	}
	if patched.Items[1].Name != "Delivery" ||
		patched.Items[1].AllocationMode != "proportional" ||
		len(patched.Items[1].AssignedUserIDs) != 0 ||
		len(patched.Splits) != 1 ||
		patched.Splits[0].UserID != env.alex.ID ||
		patched.Splits[0].OwedMinor != 2500 {
		t.Fatalf("unexpected toggled state: items=%+v splits=%+v", patched.Items, patched.Splits)
	}

	// 7. Personal mode with proportional item succeeds and persists cleanly.
	persResp, persBody := env.do(t, http.MethodPost, "/api/groups/"+env.group.ID+"/expenses", map[string]any{
		"payee":           "Solo Shop",
		"expense_date":    today,
		"amount_minor":    2550,
		"paid_by_user_id": env.alex.ID,
		"split_mode":      "personal",
		"tax_minor":       150,
		"items": []map[string]any{
			{"name": "Shoes", "amount_minor": 2000, "quantity": 1},
			{"name": "Shipping", "amount_minor": 400, "quantity": 1, "allocation_mode": "proportional"},
		},
	}, env.alex.ID)
	if persResp.StatusCode != http.StatusCreated {
		t.Fatalf("personal with proportional status = %d, body=%s", persResp.StatusCode, string(persBody))
	}
	var persDetail api.ExpenseDetailDTO
	if err := json.Unmarshal(persBody, &persDetail); err != nil {
		t.Fatalf("unmarshal persDetail: %v", err)
	}
	if persDetail.AmountMinor != 2550 ||
		len(persDetail.Splits) != 1 ||
		persDetail.Splits[0].UserID != env.alex.ID ||
		persDetail.Splits[0].OwedMinor != 2550 ||
		len(persDetail.Items) != 2 ||
		persDetail.Items[1].AllocationMode != "proportional" ||
		len(persDetail.RefundableItems) != 1 ||
		persDetail.RefundableItems[0].Name != "Shoes" {
		t.Fatalf("unexpected personal detail: %+v", persDetail)
	}

	// 8. JSON backup export includes allocation_mode on expense items.
	expResp, expBody := env.do(t, http.MethodGet, "/api/groups/"+env.group.ID+"/export?format=json", nil, env.alex.ID)
	if expResp.StatusCode != http.StatusOK {
		t.Fatalf("export json status = %d, body=%s", expResp.StatusCode, string(expBody))
	}
	var backup struct {
		Expenses []struct {
			ID    string               `json:"id"`
			Items []api.ExpenseItemDTO `json:"items"`
		} `json:"expenses"`
	}
	if err := json.Unmarshal(expBody, &backup); err != nil {
		t.Fatalf("unmarshal export backup: %v", err)
	}
	foundExportProp := false
	for _, be := range backup.Expenses {
		if be.ID == patched.ID {
			for _, it := range be.Items {
				if it.Name == "Delivery" && it.AllocationMode == "proportional" {
					foundExportProp = true
				}
			}
		}
	}
	if !foundExportProp {
		t.Fatalf("expected exported Delivery item with allocation_mode=proportional")
	}

	// 9. Reconciliation is clean for expense_items_sum & refunds_integrity BEFORE corruption.
	cleanStatus, err := api.RunReconciliation(context.Background(), env.sqlDB, nil, nil, time.Now().UTC(), nil)
	if err != nil {
		t.Fatalf("RunReconciliation clean: %v", err)
	}
	for _, f := range cleanStatus.Findings {
		if f.Check == "expense_items_sum" || f.Check == "refunds_integrity" {
			t.Fatalf("unexpected pre-corruption reconciliation finding: %+v", f)
		}
	}

	// Corrupt 1: proportional item with non-empty assigned_user_ids (bound SQL param).
	assignedJSON, _ := json.Marshal([]string{env.alex.ID})
	if _, err := env.sqlDB.ExecContext(context.Background(),
		`UPDATE expense_items SET assigned_user_ids_json = ? WHERE id = ?`, string(assignedJSON), patched.Items[1].ID); err != nil {
		t.Fatalf("corrupt prop assigned: %v", err)
	}
	// Corrupt 2: expense with proportional item and zero assigned subtotal (set Cake to proportional).
	if _, err := env.sqlDB.ExecContext(context.Background(),
		`UPDATE expense_items SET allocation_mode = 'proportional', assigned_user_ids_json = '[]' WHERE id = ?`, patched.Items[0].ID); err != nil {
		t.Fatalf("corrupt zero assigned: %v", err)
	}
	// Corrupt 3: restore deleted refund directly in DB so active items-mode refund references proportional item (Shirt).
	if _, err := env.sqlDB.ExecContext(context.Background(),
		`UPDATE refunds SET deleted_at = NULL WHERE id = ?`, refDTO.ID); err != nil {
		t.Fatalf("corrupt active refund on prop item: %v", err)
	}

	dirtyStatus, err := api.RunReconciliation(context.Background(), env.sqlDB, nil, nil, time.Now().UTC(), nil)
	if err != nil {
		t.Fatalf("RunReconciliation dirty: %v", err)
	}
	var gotPropAssigned, gotZeroAssigned, gotRefundProp bool
	for _, f := range dirtyStatus.Findings {
		switch {
		case strings.HasPrefix(f.Fingerprint, "expense_items_sum:prop_assigned:"+patched.Items[1].ID) &&
			f.Severity == api.ReconciliationSeverityError &&
			f.EntityID != nil && *f.EntityID == patched.ID:
			gotPropAssigned = true
		case f.Fingerprint == "expense_items_sum:prop_zero_assigned:"+patched.ID &&
			f.Severity == api.ReconciliationSeverityError &&
			f.EntityID != nil && *f.EntityID == patched.ID:
			gotZeroAssigned = true
		case f.Fingerprint == "refunds_integrity:proportional_item:"+refDTO.ID+":"+shirtID &&
			f.Severity == api.ReconciliationSeverityError &&
			f.EntityID != nil && *f.EntityID == refDTO.ID:
			gotRefundProp = true
		}
	}
	if !gotPropAssigned || !gotZeroAssigned || !gotRefundProp {
		t.Fatalf("missing reconciliation findings (propAssigned=%v zeroAssigned=%v refundProp=%v); got=%+v",
			gotPropAssigned, gotZeroAssigned, gotRefundProp, dirtyStatus.Findings)
	}
}

func TestProportionalNegativeDiscountsAPIAndReconciliation(t *testing.T) {
	env := newPushInviteEnv(t, false)

	// 1. Create itemized expense with tax + negative proportional coupon.
	createResp, createBody := env.do(t, http.MethodPost, "/api/groups/"+env.group.ID+"/expenses", map[string]any{
		"payee":           "REI",
		"description":     "Gear Order",
		"expense_date":    "2026-12-27",
		"amount_minor":    0,
		"tax_minor":       500,
		"paid_by_user_id": env.alex.ID,
		"split_mode":      "itemized",
		"category":        "Shopping",
		"items": []map[string]any{
			{"name": "Jacket", "amount_minor": 6000, "quantity": 1, "assigned_user_ids": []string{env.alex.ID}},
			{"name": "Boots", "amount_minor": 4000, "quantity": 1, "assigned_user_ids": []string{env.sam.ID}},
			{"name": "Member Coupon", "amount_minor": -1500, "quantity": 1, "allocation_mode": "proportional"},
		},
	}, env.alex.ID)
	if createResp.StatusCode != http.StatusCreated {
		t.Fatalf("POST negative proportional expense = %d, body=%s", createResp.StatusCode, string(createBody))
	}
	var exp api.ExpenseDetailDTO
	if err := json.Unmarshal(createBody, &exp); err != nil {
		t.Fatalf("unmarshal expense: %v", err)
	}
	if exp.AmountMinor != 9000 {
		t.Fatalf("amount_minor = %d, want 9000", exp.AmountMinor)
	}
	owed := map[string]int64{}
	for _, sp := range exp.Splits {
		owed[sp.UserID] = sp.OwedMinor
	}
	if owed[env.alex.ID] != 5400 || owed[env.sam.ID] != 3600 {
		t.Fatalf("splits = %v, want alex=5400 sam=3600", owed)
	}

	// 2. Reject negative assigned item.
	badAssignedResp, _ := env.do(t, http.MethodPost, "/api/groups/"+env.group.ID+"/expenses", map[string]any{
		"payee":           "REI",
		"description":     "Bad",
		"expense_date":    "2026-12-27",
		"amount_minor":    0,
		"paid_by_user_id": env.alex.ID,
		"split_mode":      "itemized",
		"items": []map[string]any{
			{"name": "Jacket", "amount_minor": 6000, "quantity": 1, "assigned_user_ids": []string{env.alex.ID}},
			{"name": "Bad", "amount_minor": -500, "quantity": 1, "assigned_user_ids": []string{env.alex.ID}, "allocation_mode": "assigned"},
		},
	}, env.alex.ID)
	if badAssignedResp.StatusCode != http.StatusBadRequest && badAssignedResp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("expected 400/422 for negative assigned item, got %d", badAssignedResp.StatusCode)
	}

	// 3. Reject negative proportional item with explicit category.
	badCatResp, _ := env.do(t, http.MethodPost, "/api/groups/"+env.group.ID+"/expenses", map[string]any{
		"payee":           "REI",
		"description":     "Bad Cat",
		"expense_date":    "2026-12-27",
		"amount_minor":    0,
		"paid_by_user_id": env.alex.ID,
		"split_mode":      "itemized",
		"items": []map[string]any{
			{"name": "Jacket", "amount_minor": 6000, "quantity": 1, "assigned_user_ids": []string{env.alex.ID}},
			{"name": "Coupon", "amount_minor": -500, "quantity": 1, "category": "Shopping", "allocation_mode": "proportional"},
		},
	}, env.alex.ID)
	if badCatResp.StatusCode != http.StatusBadRequest && badCatResp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("expected 400/422 for negative proportional item with explicit category, got %d", badCatResp.StatusCode)
	}

	// 4. Reconciliation is clean for the valid negative proportional coupon.
	cleanStatus, err := api.RunReconciliation(context.Background(), env.sqlDB, nil, nil, time.Now().UTC(), nil)
	if err != nil {
		t.Fatalf("RunReconciliation clean: %v", err)
	}
	for _, f := range cleanStatus.Findings {
		if f.Check == "expense_items_sum" {
			t.Fatalf("unexpected expense_items_sum finding on valid negative proportional coupon: %+v", f)
		}
	}

	// 5. Corrupt DB: give the negative proportional item a non-empty category and verify reconciliation flags it.
	couponID := exp.Items[2].ID
	if _, err := env.sqlDB.ExecContext(context.Background(), `UPDATE expense_items SET category = 'Shopping' WHERE id = ?`, couponID); err != nil {
		t.Fatalf("corrupt negative proportional category: %v", err)
	}
	dirtyStatus, err := api.RunReconciliation(context.Background(), env.sqlDB, nil, nil, time.Now().UTC(), nil)
	if err != nil {
		t.Fatalf("RunReconciliation dirty: %v", err)
	}
	foundNegCat := false
	for _, f := range dirtyStatus.Findings {
		if f.Fingerprint == "expense_items_sum:neg_prop_category:"+couponID && f.Severity == api.ReconciliationSeverityError {
			foundNegCat = true
		}
	}
	if !foundNegCat {
		t.Fatalf("expected neg_prop_category reconciliation finding for %s, got %+v", couponID, dirtyStatus.Findings)
	}
}
