package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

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
