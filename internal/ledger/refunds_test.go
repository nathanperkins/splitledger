package ledger

import (
	"reflect"
	"strings"
	"testing"
)

func amazonOrderItems() []ExpenseItem {
	return []ExpenseItem{
		{ID: "item-yoga", Name: "Yoga Mat", AmountCents: 4000, Quantity: 1, AssignedUserIDs: []string{"Sam"}},
		{ID: "item-soap", Name: "Soap Refill", AmountCents: 4000, Quantity: 2, AssignedUserIDs: []string{"Alex", "Sam"}},
		{ID: "item-cable", Name: "USB-C Cable", AmountCents: 2000, Quantity: 1, AssignedUserIDs: []string{"Alex"}},
	}
}

func TestComputeRefundSplits_AllModes(t *testing.T) {
	allowed := map[string]struct{}{"Alex": {}, "Sam": {}}

	t.Run("full refund reverses parent split exactly", func(t *testing.T) {
		res, err := ComputeRefundSplits(RefundSplitInput{
			Mode:              RefundFull,
			ParentAmountCents: 11000,
			ParentOwedByUser:  map[string]int64{"Alex": 4400, "Sam": 6600},
			AllowedMembers:    allowed,
		})
		if err != nil {
			t.Fatalf("ComputeRefundSplits(full): %v", err)
		}
		if res.AmountCents != 11000 {
			t.Fatalf("AmountCents = %d, want 11000", res.AmountCents)
		}
		want := map[string]int64{"Alex": 4400, "Sam": 6600}
		if !reflect.DeepEqual(res.CreditedByUser, want) {
			t.Fatalf("CreditedByUser = %v, want %v", res.CreditedByUser, want)
		}
	})

	t.Run("full refund rejects mismatched explicit amount", func(t *testing.T) {
		if _, err := ComputeRefundSplits(RefundSplitInput{
			Mode:              RefundFull,
			ParentAmountCents: 10000,
			AmountCents:       9000,
			ParentOwedByUser:  map[string]int64{"Alex": 5000, "Sam": 5000},
			AllowedMembers:    allowed,
		}); err == nil {
			t.Fatal("expected error for mismatched full refund amount")
		}
	})

	t.Run("items solo item includes proportional tax and credits only assignee", func(t *testing.T) {
		res, err := ComputeRefundSplits(RefundSplitInput{
			Mode:           RefundItems,
			ParentItems:    amazonOrderItems(),
			ParentTaxCents: 1000,
			ParentTipCents: 0,
			SelectedItems:  []RefundItemSelection{{ExpenseItemID: "item-yoga", Quantity: 1}},
			AllowedMembers: allowed,
		})
		if err != nil {
			t.Fatalf("ComputeRefundSplits(items solo): %v", err)
		}
		if res.AmountCents != 4400 {
			t.Fatalf("AmountCents = %d, want 4400", res.AmountCents)
		}
		want := map[string]int64{"Sam": 4400}
		if !reflect.DeepEqual(res.CreditedByUser, want) {
			t.Fatalf("CreditedByUser = %v, want %v", res.CreditedByUser, want)
		}
		if len(res.Items) != 1 || res.Items[0].AmountCents != 4400 || res.Items[0].Quantity != 1 {
			t.Fatalf("unexpected Items: %+v", res.Items)
		}
	})

	t.Run("items partial quantity splits shared item and rejects over-refund", func(t *testing.T) {
		res, err := ComputeRefundSplits(RefundSplitInput{
			Mode:           RefundItems,
			ParentItems:    amazonOrderItems(),
			ParentTaxCents: 1000,
			SelectedItems:  []RefundItemSelection{{ExpenseItemID: "item-soap", Quantity: 1}},
			AllowedMembers: allowed,
		})
		if err != nil {
			t.Fatalf("ComputeRefundSplits(items partial): %v", err)
		}
		if res.AmountCents != 2200 {
			t.Fatalf("AmountCents = %d, want 2200", res.AmountCents)
		}
		want := map[string]int64{"Alex": 1100, "Sam": 1100}
		if !reflect.DeepEqual(res.CreditedByUser, want) {
			t.Fatalf("CreditedByUser = %v, want %v", res.CreditedByUser, want)
		}

		// Second attempt requesting qty 2 when only 1 remains must fail clearly.
		_, err = ComputeRefundSplits(RefundSplitInput{
			Mode:             RefundItems,
			ParentItems:      amazonOrderItems(),
			ParentTaxCents:   1000,
			PriorRefundedQty: map[string]int{"item-soap": 1},
			SelectedItems:    []RefundItemSelection{{ExpenseItemID: "item-soap", Quantity: 2}},
			AllowedMembers:   allowed,
		})
		if err == nil || !strings.Contains(err.Error(), "only 1 remains refundable") {
			t.Fatalf("expected over-refund error mentioning remaining quantity 1, got %v", err)
		}
	})

	t.Run("items fee override distributes proportionally across selected items", func(t *testing.T) {
		res, err := ComputeRefundSplits(RefundSplitInput{
			Mode:           RefundItems,
			ParentItems:    amazonOrderItems(),
			ParentTaxCents: 1000,
			SelectedItems: []RefundItemSelection{
				{ExpenseItemID: "item-yoga", Quantity: 1}, // $40 sub
				{ExpenseItemID: "item-soap", Quantity: 1}, // $20 sub
			},
			AmountCents:    6000, // $66 default minus $6 restocking/shipping fee
			AllowedMembers: allowed,
		})
		if err != nil {
			t.Fatalf("ComputeRefundSplits(items fee override): %v", err)
		}
		if res.AmountCents != 6000 {
			t.Fatalf("AmountCents = %d, want 6000", res.AmountCents)
		}
		want := map[string]int64{"Sam": 5000, "Alex": 1000}
		if !reflect.DeepEqual(res.CreditedByUser, want) {
			t.Fatalf("CreditedByUser = %v, want %v", res.CreditedByUser, want)
		}
		if res.Items[0].AmountCents != 4000 || res.Items[1].AmountCents != 2000 {
			t.Fatalf("unexpected item allocations: %+v", res.Items)
		}
	})

	t.Run("items zero-dollar item with explicit positive override", func(t *testing.T) {
		res, err := ComputeRefundSplits(RefundSplitInput{
			Mode: RefundItems,
			ParentItems: []ExpenseItem{
				{ID: "free", Name: "Promo", AmountCents: 0, Quantity: 1, AssignedUserIDs: []string{"Sam"}},
			},
			SelectedItems:  []RefundItemSelection{{ExpenseItemID: "free", Quantity: 1}},
			AmountCents:    150,
			AllowedMembers: allowed,
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.CreditedByUser["Sam"] != 150 {
			t.Fatalf("CreditedByUser = %v, want Sam=150", res.CreditedByUser)
		}
	})

	t.Run("items rejects duplicate selection and unknown item", func(t *testing.T) {
		if _, err := ComputeRefundSplits(RefundSplitInput{
			Mode:        RefundItems,
			ParentItems: amazonOrderItems(),
			SelectedItems: []RefundItemSelection{
				{ExpenseItemID: "item-yoga", Quantity: 1},
				{ExpenseItemID: "item-yoga", Quantity: 1},
			},
		}); err == nil {
			t.Fatal("expected error for duplicate selected item")
		}
		if _, err := ComputeRefundSplits(RefundSplitInput{
			Mode:          RefundItems,
			ParentItems:   amazonOrderItems(),
			SelectedItems: []RefundItemSelection{{ExpenseItemID: "missing", Quantity: 1}},
		}); err == nil {
			t.Fatal("expected error for unknown item")
		}
	})

	t.Run("proportional preserves unequal ratios and handles odd cent rounding", func(t *testing.T) {
		res, err := ComputeRefundSplits(RefundSplitInput{
			Mode:             RefundProportional,
			ParentOwedByUser: map[string]int64{"Alex": 6000, "Sam": 4000},
			AmountCents:      4000,
			AllowedMembers:   allowed,
		})
		if err != nil {
			t.Fatalf("ComputeRefundSplits(proportional): %v", err)
		}
		want := map[string]int64{"Alex": 2400, "Sam": 1600}
		if !reflect.DeepEqual(res.CreditedByUser, want) {
			t.Fatalf("CreditedByUser = %v, want %v", res.CreditedByUser, want)
		}

		odd, err := ComputeRefundSplits(RefundSplitInput{
			Mode:             RefundProportional,
			ParentOwedByUser: map[string]int64{"a": 1, "b": 1, "c": 1},
			AmountCents:      100,
		})
		if err != nil {
			t.Fatalf("ComputeRefundSplits(proportional odd): %v", err)
		}
		if odd.CreditedByUser["a"] != 34 || odd.CreditedByUser["b"] != 33 || odd.CreditedByUser["c"] != 33 {
			t.Fatalf("unexpected odd proportional allocation: %v", odd.CreditedByUser)
		}
	})

	t.Run("custom requires exact sum and valid members", func(t *testing.T) {
		res, err := ComputeRefundSplits(RefundSplitInput{
			Mode:           RefundCustom,
			AmountCents:    3000,
			CustomCredits:  map[string]int64{"Sam": 3000},
			AllowedMembers: allowed,
		})
		if err != nil {
			t.Fatalf("ComputeRefundSplits(custom): %v", err)
		}
		if res.CreditedByUser["Sam"] != 3000 {
			t.Fatalf("CreditedByUser = %v, want Sam=3000", res.CreditedByUser)
		}
		if _, err := ComputeRefundSplits(RefundSplitInput{
			Mode:           RefundCustom,
			AmountCents:    3000,
			CustomCredits:  map[string]int64{"Sam": 2999},
			AllowedMembers: allowed,
		}); err == nil {
			t.Fatal("expected error for mismatched custom sum")
		}
		if _, err := ComputeRefundSplits(RefundSplitInput{
			Mode:           RefundCustom,
			AmountCents:    3000,
			CustomCredits:  map[string]int64{"Eve": 3000},
			AllowedMembers: allowed,
		}); err == nil {
			t.Fatal("expected error for non-member in custom credits")
		}
	})
}

func TestGroupState_NonPayerRecipientAndPendingAcrossCheckpoints(t *testing.T) {
	st, err := NewGroupState([]string{"Alex", "Sam"})
	if err != nil {
		t.Fatalf("NewGroupState: %v", err)
	}
	// Hotel $200 paid by Alex, equal ($100 each) -> Sam owes Alex $100.
	if err := st.AddExpense(Expense{
		ID: "hotel", Description: "Hotel", ExpenseDate: "2026-12-10",
		AmountCents: 20000, PaidByUserID: "Alex", OwedByUser: map[string]int64{"Alex": 10000, "Sam": 10000},
	}); err != nil {
		t.Fatalf("AddExpense hotel: %v", err)
	}

	// Non-payer Sam receives $50 proportional refund -> Alex +$25, Sam -$25 -> Sam owes Alex $125.
	if err := st.AddRefund(Refund{
		ID: "r-voucher", ExpenseID: "hotel", Description: "Hotel voucher", RefundDate: "2026-12-12",
		AmountCents: 5000, ReceivedByUserID: "Sam", Mode: RefundProportional, Status: RefundConfirmed,
		CreditedByUser: map[string]int64{"Alex": 2500, "Sam": 2500},
	}); err != nil {
		t.Fatalf("AddRefund voucher: %v", err)
	}
	bals := st.LifetimeBalances()
	if bals["Alex"] != 12500 || bals["Sam"] != -12500 {
		t.Fatalf("balances after voucher = %v, want Alex=12500 Sam=-12500", bals)
	}
	assertOpenMatchesLifetime(t, st, "Alex", "Sam")

	// Pending refund of $20 to Alex contributes $0 and survives settlement checkpoint.
	if err := st.AddRefund(Refund{
		ID: "r-pending", ExpenseID: "hotel", Description: "Pending credit", RefundDate: "2026-12-13",
		AmountCents: 2000, ReceivedByUserID: "Alex", Mode: RefundProportional, Status: RefundPending,
		CreditedByUser: map[string]int64{"Alex": 1000, "Sam": 1000},
	}); err != nil {
		t.Fatalf("AddRefund pending: %v", err)
	}
	if got := st.LifetimeBalances()["Alex"]; got != 12500 {
		t.Fatalf("pending refund altered balance: got %d want 12500", got)
	}

	cps, err := st.RecordSettlement(Settlement{
		ID: "st-1", FromUserID: "Sam", ToUserID: "Alex", AmountCents: 12500, Method: "venmo", SettledDate: "2026-12-15",
	})
	if err != nil {
		t.Fatalf("RecordSettlement: %v", err)
	}
	if len(cps) != 2 {
		t.Fatalf("expected 2 checkpoints, got %d", len(cps))
	}

	// Confirmed refund MUST be snapshotted; pending refund MUST stay open!
	for _, cp := range cps {
		rSnaps := st.RefundSnapshotsForCheckpoint(cp.ID)
		if len(rSnaps) != 1 || rSnaps[0].RefundID != "r-voucher" {
			t.Fatalf("unexpected refund snapshots for %s: %+v", cp.UserID, rSnaps)
		}
		view, err := st.OpenCycleView(cp.UserID)
		if err != nil {
			t.Fatalf("OpenCycleView(%s): %v", cp.UserID, err)
		}
		if len(view.OpenRefunds) != 1 || view.OpenRefunds[0].Refund.ID != "r-pending" || view.OpenRefunds[0].UserNetCents != 0 {
			t.Fatalf("expected pending refund open with 0 net for %s, got %+v", cp.UserID, view.OpenRefunds)
		}
	}

	// Confirmed settled refund cannot be deleted or reverted.
	if err := st.DeleteRefund("r-voucher"); err == nil {
		t.Fatal("expected error deleting settled refund")
	}

	// Confirming the pending refund shifts Alex -$10, Sam +$10.
	if err := st.ConfirmRefund("r-pending"); err != nil {
		t.Fatalf("ConfirmRefund: %v", err)
	}
	bals = st.LifetimeBalances()
	if bals["Alex"] != -1000 || bals["Sam"] != 1000 {
		t.Fatalf("balances after confirm = %v, want Alex=-1000 Sam=1000", bals)
	}
	assertOpenMatchesLifetime(t, st, "Alex", "Sam")
}
