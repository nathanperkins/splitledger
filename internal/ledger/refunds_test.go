package ledger

import (
	"reflect"
	"strings"
	"testing"
)

func amazonOrderItems() []ExpenseItem {
	return []ExpenseItem{
		{ID: "item-yoga", Name: "Yoga Mat", AmountMinor: 4000, Quantity: 1, AssignedUserIDs: []string{"Sam"}},
		{ID: "item-soap", Name: "Soap Refill", AmountMinor: 4000, Quantity: 2, AssignedUserIDs: []string{"Alex", "Sam"}},
		{ID: "item-cable", Name: "USB-C Cable", AmountMinor: 2000, Quantity: 1, AssignedUserIDs: []string{"Alex"}},
	}
}

func TestComputeRefundSplits_AllModes(t *testing.T) {
	allowed := map[string]struct{}{"Alex": {}, "Sam": {}}

	t.Run("full refund reverses parent split exactly", func(t *testing.T) {
		res, err := ComputeRefundSplits(RefundSplitInput{
			Mode:              RefundFull,
			ParentAmountMinor: 11000,
			ParentOwedByUser:  map[string]int64{"Alex": 4400, "Sam": 6600},
			AllowedMembers:    allowed,
		})
		if err != nil {
			t.Fatalf("ComputeRefundSplits(full): %v", err)
		}
		if res.AmountMinor != 11000 {
			t.Fatalf("AmountMinor = %d, want 11000", res.AmountMinor)
		}
		want := map[string]int64{"Alex": 4400, "Sam": 6600}
		if !reflect.DeepEqual(res.CreditedByUser, want) {
			t.Fatalf("CreditedByUser = %v, want %v", res.CreditedByUser, want)
		}
	})

	t.Run("full refund rejects mismatched explicit amount", func(t *testing.T) {
		if _, err := ComputeRefundSplits(RefundSplitInput{
			Mode:              RefundFull,
			ParentAmountMinor: 10000,
			AmountMinor:       9000,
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
			ParentTaxMinor: 1000,
			ParentTipMinor: 0,
			SelectedItems:  []RefundItemSelection{{ExpenseItemID: "item-yoga", Quantity: 1}},
			AllowedMembers: allowed,
		})
		if err != nil {
			t.Fatalf("ComputeRefundSplits(items solo): %v", err)
		}
		if res.AmountMinor != 4400 {
			t.Fatalf("AmountMinor = %d, want 4400", res.AmountMinor)
		}
		want := map[string]int64{"Sam": 4400}
		if !reflect.DeepEqual(res.CreditedByUser, want) {
			t.Fatalf("CreditedByUser = %v, want %v", res.CreditedByUser, want)
		}
		if len(res.Items) != 1 || res.Items[0].AmountMinor != 4400 || res.Items[0].Quantity != 1 {
			t.Fatalf("unexpected Items: %+v", res.Items)
		}
	})

	t.Run("items partial quantity splits shared item and rejects over-refund", func(t *testing.T) {
		res, err := ComputeRefundSplits(RefundSplitInput{
			Mode:           RefundItems,
			ParentItems:    amazonOrderItems(),
			ParentTaxMinor: 1000,
			SelectedItems:  []RefundItemSelection{{ExpenseItemID: "item-soap", Quantity: 1}},
			AllowedMembers: allowed,
		})
		if err != nil {
			t.Fatalf("ComputeRefundSplits(items partial): %v", err)
		}
		if res.AmountMinor != 2200 {
			t.Fatalf("AmountMinor = %d, want 2200", res.AmountMinor)
		}
		want := map[string]int64{"Alex": 1100, "Sam": 1100}
		if !reflect.DeepEqual(res.CreditedByUser, want) {
			t.Fatalf("CreditedByUser = %v, want %v", res.CreditedByUser, want)
		}

		// Second attempt requesting qty 2 when only 1 remains must fail clearly.
		_, err = ComputeRefundSplits(RefundSplitInput{
			Mode:             RefundItems,
			ParentItems:      amazonOrderItems(),
			ParentTaxMinor:   1000,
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
			ParentTaxMinor: 1000,
			SelectedItems: []RefundItemSelection{
				{ExpenseItemID: "item-yoga", Quantity: 1}, // $40 sub
				{ExpenseItemID: "item-soap", Quantity: 1}, // $20 sub
			},
			AmountMinor:    6000, // $66 default minus $6 restocking/shipping fee
			AllowedMembers: allowed,
		})
		if err != nil {
			t.Fatalf("ComputeRefundSplits(items fee override): %v", err)
		}
		if res.AmountMinor != 6000 {
			t.Fatalf("AmountMinor = %d, want 6000", res.AmountMinor)
		}
		want := map[string]int64{"Sam": 5000, "Alex": 1000}
		if !reflect.DeepEqual(res.CreditedByUser, want) {
			t.Fatalf("CreditedByUser = %v, want %v", res.CreditedByUser, want)
		}
		if res.Items[0].AmountMinor != 4000 || res.Items[1].AmountMinor != 2000 {
			t.Fatalf("unexpected item allocations: %+v", res.Items)
		}
	})

	t.Run("items zero-dollar item with explicit positive override", func(t *testing.T) {
		res, err := ComputeRefundSplits(RefundSplitInput{
			Mode: RefundItems,
			ParentItems: []ExpenseItem{
				{ID: "free", Name: "Promo", AmountMinor: 0, Quantity: 1, AssignedUserIDs: []string{"Sam"}},
			},
			SelectedItems:  []RefundItemSelection{{ExpenseItemID: "free", Quantity: 1}},
			AmountMinor:    150,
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
			AmountMinor:      4000,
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
			AmountMinor:      100,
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
			AmountMinor:    3000,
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
			AmountMinor:    3000,
			CustomCredits:  map[string]int64{"Sam": 2999},
			AllowedMembers: allowed,
		}); err == nil {
			t.Fatal("expected error for mismatched custom sum")
		}
		if _, err := ComputeRefundSplits(RefundSplitInput{
			Mode:           RefundCustom,
			AmountMinor:    3000,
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
		AmountMinor: 20000, PaidByUserID: "Alex", OwedByUser: map[string]int64{"Alex": 10000, "Sam": 10000},
	}); err != nil {
		t.Fatalf("AddExpense hotel: %v", err)
	}

	// Non-payer Sam receives $50 proportional refund -> Alex +$25, Sam -$25 -> Sam owes Alex $125.
	if err := st.AddRefund(Refund{
		ID: "r-voucher", ExpenseID: "hotel", Description: "Hotel voucher", RefundDate: "2026-12-12",
		AmountMinor: 5000, ReceivedByUserID: "Sam", Mode: RefundProportional, Status: RefundConfirmed,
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
		AmountMinor: 2000, ReceivedByUserID: "Alex", Mode: RefundProportional, Status: RefundPending,
		CreditedByUser: map[string]int64{"Alex": 1000, "Sam": 1000},
	}); err != nil {
		t.Fatalf("AddRefund pending: %v", err)
	}
	if got := st.LifetimeBalances()["Alex"]; got != 12500 {
		t.Fatalf("pending refund altered balance: got %d want 12500", got)
	}

	cps, err := st.RecordSettlement(Settlement{
		ID: "st-1", FromUserID: "Sam", ToUserID: "Alex", AmountMinor: 12500, Method: "venmo", SettledDate: "2026-12-15",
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
		if len(view.OpenRefunds) != 1 || view.OpenRefunds[0].Refund.ID != "r-pending" || view.OpenRefunds[0].UserNetMinor != 0 {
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

func TestComputeItemRefundSplits_NonItemizedParent(t *testing.T) {
	allowed := map[string]struct{}{"Alex": {}, "Sam": {}}

	// 1. Equal split with empty assigned_user_ids + tax -> proportional tax included, split 50/50.
	res, err := ComputeRefundSplits(RefundSplitInput{
		Mode:              RefundItems,
		ParentSplitMode:   SplitEqual,
		ParentAmountMinor: 3800, // differs from items+tax (4400) due to coupon
		ParentOwedByUser:  map[string]int64{"Alex": 1900, "Sam": 1900},
		ParentItems: []ExpenseItem{
			{ID: "soap", Name: "Dish Soap", AmountMinor: 1000, Quantity: 1},
			{ID: "hat", Name: "Running Hat", AmountMinor: 3000, Quantity: 1},
		},
		ParentTaxMinor: 400,
		SelectedItems:  []RefundItemSelection{{ExpenseItemID: "soap", Quantity: 1}},
		AllowedMembers: allowed,
	})
	if err != nil {
		t.Fatalf("equal items refund failed: %v", err)
	}
	if res.AmountMinor != 1100 || res.CreditedByUser["Alex"] != 550 || res.CreditedByUser["Sam"] != 550 {
		t.Fatalf("got amount=%d credited=%v, want 1100 Alex=550 Sam=550", res.AmountMinor, res.CreditedByUser)
	}

	// 2. Two 1-cent items on equal 50/50 parent allocate total once (1c each, zero rounding drift).
	res, err = ComputeRefundSplits(RefundSplitInput{
		Mode:              RefundItems,
		ParentSplitMode:   SplitEqual,
		ParentAmountMinor: 100,
		ParentOwedByUser:  map[string]int64{"Alex": 50, "Sam": 50},
		ParentItems: []ExpenseItem{
			{ID: "a", Name: "A", AmountMinor: 1, Quantity: 1},
			{ID: "b", Name: "B", AmountMinor: 1, Quantity: 1},
		},
		SelectedItems: []RefundItemSelection{
			{ExpenseItemID: "a", Quantity: 1},
			{ExpenseItemID: "b", Quantity: 1},
		},
		AllowedMembers: allowed,
	})
	if err != nil {
		t.Fatalf("two 1c items refund failed: %v", err)
	}
	if res.AmountMinor != 2 || res.CreditedByUser["Alex"] != 1 || res.CreditedByUser["Sam"] != 1 {
		t.Fatalf("got amount=%d credited=%v, want 2 Alex=1 Sam=1", res.AmountMinor, res.CreditedByUser)
	}

	// 3. Percent 60/40 parent overrides any leftover item assignees.
	res, err = ComputeRefundSplits(RefundSplitInput{
		Mode:              RefundItems,
		ParentSplitMode:   SplitPercent,
		ParentAmountMinor: 10000,
		ParentOwedByUser:  map[string]int64{"Alex": 6000, "Sam": 4000},
		ParentItems: []ExpenseItem{
			{ID: "item1", Name: "Towel", AmountMinor: 2500, Quantity: 1, AssignedUserIDs: []string{"Sam"}},
		},
		SelectedItems:  []RefundItemSelection{{ExpenseItemID: "item1", Quantity: 1}},
		AllowedMembers: allowed,
	})
	if err != nil {
		t.Fatalf("percent items refund failed: %v", err)
	}
	if res.CreditedByUser["Alex"] != 1500 || res.CreditedByUser["Sam"] != 1000 {
		t.Fatalf("got credited=%v, want Alex=1500 Sam=1000", res.CreditedByUser)
	}

	// 4. parentSubtotal == 0 with tax > 0 on non-itemized parent requires explicit amount override
	//    (since default subtotal+extra is 0), and allocates strictly by parent owed_minor.
	res, err = ComputeRefundSplits(RefundSplitInput{
		Mode:              RefundItems,
		ParentSplitMode:   SplitEqual,
		ParentAmountMinor: 400,
		ParentOwedByUser:  map[string]int64{"Alex": 200, "Sam": 200},
		ParentItems: []ExpenseItem{
			{ID: "free1", Name: "Promo Bag", AmountMinor: 0, Quantity: 1},
		},
		ParentTaxMinor: 400,
		AmountMinor:    400,
		SelectedItems:  []RefundItemSelection{{ExpenseItemID: "free1", Quantity: 1}},
		AllowedMembers: allowed,
	})
	if err != nil {
		t.Fatalf("zero-subtotal tax override refund failed: %v", err)
	}
	if res.AmountMinor != 400 || res.CreditedByUser["Alex"] != 200 || res.CreditedByUser["Sam"] != 200 {
		t.Fatalf("got amount=%d credited=%v, want 400 Alex=200 Sam=200", res.AmountMinor, res.CreditedByUser)
	}

	// 5. 3-way odd-cent conservation on non-itemized multi-item refund (two 2c items = 4c across 3 equal shares).
	allowed3 := map[string]struct{}{"Alex": {}, "Jordan": {}, "Sam": {}}
	res, err = ComputeRefundSplits(RefundSplitInput{
		Mode:              RefundItems,
		ParentSplitMode:   SplitEqual,
		ParentAmountMinor: 300,
		ParentOwedByUser:  map[string]int64{"Alex": 100, "Jordan": 100, "Sam": 100},
		ParentItems: []ExpenseItem{
			{ID: "x", Name: "X", AmountMinor: 2, Quantity: 1},
			{ID: "y", Name: "Y", AmountMinor: 2, Quantity: 1},
		},
		SelectedItems: []RefundItemSelection{
			{ExpenseItemID: "x", Quantity: 1},
			{ExpenseItemID: "y", Quantity: 1},
		},
		AllowedMembers: allowed3,
	})
	if err != nil {
		t.Fatalf("3-way odd-cent refund failed: %v", err)
	}
	sum3 := res.CreditedByUser["Alex"] + res.CreditedByUser["Jordan"] + res.CreditedByUser["Sam"]
	if res.AmountMinor != 4 || sum3 != 4 {
		t.Fatalf("3-way conservation failed: amount=%d sum=%d credited=%v", res.AmountMinor, sum3, res.CreditedByUser)
	}
	if res.CreditedByUser["Alex"] != 2 || res.CreditedByUser["Jordan"] != 1 || res.CreditedByUser["Sam"] != 1 {
		t.Fatalf("3-way tie-break mismatch: credited=%v", res.CreditedByUser)
	}
}

func TestComputeRefundSplits_CumulativeCapAndDiscountDefault(t *testing.T) {
	allowed := map[string]struct{}{"Alex": {}, "Sam": {}}
	int64Ptr := func(v int64) *int64 { return &v }
	items := []ExpenseItem{
		{ID: "soap", Name: "Dish Soap", AmountMinor: 1000, Quantity: 1},
		{ID: "hat", Name: "Running Hat", AmountMinor: 3000, Quantity: 1},
	}

	// Discounted non-itemized parent: $40 items + $4 tax - $6 coupon = $38 paid.
	// Single item ($10 + $1 tax = $11) stays uncapped because $11 <= $38.
	res, err := ComputeRefundSplits(RefundSplitInput{
		Mode:               RefundItems,
		ParentSplitMode:    SplitEqual,
		ParentAmountMinor:  3800,
		ParentOwedByUser:   map[string]int64{"Alex": 1900, "Sam": 1900},
		ParentItems:        items,
		ParentTaxMinor:     400,
		SelectedItems:      []RefundItemSelection{{ExpenseItemID: "soap", Quantity: 1}},
		MaxRefundableMinor: int64Ptr(3800),
		AllowedMembers:     allowed,
	})
	if err != nil {
		t.Fatalf("single item on discounted parent: %v", err)
	}
	if res.AmountMinor != 1100 || res.CreditedByUser["Alex"] != 550 || res.CreditedByUser["Sam"] != 550 {
		t.Fatalf("single item got amount=%d credited=%v, want 1100 (550/550)", res.AmountMinor, res.CreditedByUser)
	}

	// Full set of items (raw default $44) caps default at $38 remaining.
	res, err = ComputeRefundSplits(RefundSplitInput{
		Mode:               RefundItems,
		ParentSplitMode:    SplitEqual,
		ParentAmountMinor:  3800,
		ParentOwedByUser:   map[string]int64{"Alex": 1900, "Sam": 1900},
		ParentItems:        items,
		ParentTaxMinor:     400,
		SelectedItems:      []RefundItemSelection{{ExpenseItemID: "soap", Quantity: 1}, {ExpenseItemID: "hat", Quantity: 1}},
		MaxRefundableMinor: int64Ptr(3800),
		AllowedMembers:     allowed,
	})
	if err != nil {
		t.Fatalf("full items on discounted parent: %v", err)
	}
	if res.AmountMinor != 3800 || res.CreditedByUser["Alex"] != 1900 || res.CreditedByUser["Sam"] != 1900 {
		t.Fatalf("full items got amount=%d credited=%v, want 3800 (1900/1900)", res.AmountMinor, res.CreditedByUser)
	}

	// After refunding soap ($11), hat ($33 raw) caps at $27 remaining.
	res, err = ComputeRefundSplits(RefundSplitInput{
		Mode:               RefundItems,
		ParentSplitMode:    SplitEqual,
		ParentAmountMinor:  3800,
		ParentOwedByUser:   map[string]int64{"Alex": 1900, "Sam": 1900},
		ParentItems:        items,
		ParentTaxMinor:     400,
		PriorRefundedQty:   map[string]int{"soap": 1},
		SelectedItems:      []RefundItemSelection{{ExpenseItemID: "hat", Quantity: 1}},
		MaxRefundableMinor: int64Ptr(2700),
		AllowedMembers:     allowed,
	})
	if err != nil {
		t.Fatalf("second item after partial refund: %v", err)
	}
	if res.AmountMinor != 2700 || res.CreditedByUser["Alex"] != 1350 || res.CreditedByUser["Sam"] != 1350 {
		t.Fatalf("second item got amount=%d credited=%v, want 2700 (1350/1350)", res.AmountMinor, res.CreditedByUser)
	}

	// Explicit override above remaining cap fails clearly.
	if _, err = ComputeRefundSplits(RefundSplitInput{
		Mode:               RefundItems,
		ParentSplitMode:    SplitEqual,
		ParentAmountMinor:  3800,
		ParentOwedByUser:   map[string]int64{"Alex": 1900, "Sam": 1900},
		ParentItems:        items,
		ParentTaxMinor:     400,
		SelectedItems:      []RefundItemSelection{{ExpenseItemID: "soap", Quantity: 1}, {ExpenseItemID: "hat", Quantity: 1}},
		AmountMinor:        4400,
		MaxRefundableMinor: int64Ptr(3800),
		AllowedMembers:     allowed,
	}); err == nil || !strings.Contains(err.Error(), "remaining refundable balance ($38.00)") {
		t.Fatalf("expected override cap error, got %v", err)
	}

	// Cap of $0 rejects items default, items override, full, proportional, and custom.
	zeroCases := []RefundSplitInput{
		{
			Mode: RefundItems, ParentSplitMode: SplitEqual, ParentAmountMinor: 3800,
			ParentOwedByUser: map[string]int64{"Alex": 1900, "Sam": 1900}, ParentItems: items,
			SelectedItems: []RefundItemSelection{{ExpenseItemID: "soap", Quantity: 1}}, MaxRefundableMinor: int64Ptr(0), AllowedMembers: allowed,
		},
		{
			Mode: RefundItems, ParentSplitMode: SplitEqual, ParentAmountMinor: 3800,
			ParentOwedByUser: map[string]int64{"Alex": 1900, "Sam": 1900}, ParentItems: items,
			SelectedItems: []RefundItemSelection{{ExpenseItemID: "soap", Quantity: 1}}, AmountMinor: 100, MaxRefundableMinor: int64Ptr(0), AllowedMembers: allowed,
		},
		{
			Mode: RefundFull, ParentAmountMinor: 3800,
			ParentOwedByUser: map[string]int64{"Alex": 1900, "Sam": 1900}, MaxRefundableMinor: int64Ptr(0), AllowedMembers: allowed,
		},
		{
			Mode: RefundProportional, ParentAmountMinor: 3800,
			ParentOwedByUser: map[string]int64{"Alex": 1900, "Sam": 1900}, AmountMinor: 100, MaxRefundableMinor: int64Ptr(0), AllowedMembers: allowed,
		},
		{
			Mode: RefundCustom, ParentAmountMinor: 3800,
			CustomCredits: map[string]int64{"Alex": 100}, AmountMinor: 100, MaxRefundableMinor: int64Ptr(0), AllowedMembers: allowed,
		},
	}
	for i, tc := range zeroCases {
		if _, err := ComputeRefundSplits(tc); err == nil || !strings.Contains(err.Error(), "remaining refundable balance ($0.00)") {
			t.Fatalf("case %d (mode=%s): expected $0.00 cap error, got %v", i, tc.Mode, err)
		}
	}

	// Exact cap succeeds for proportional and custom.
	if _, err := ComputeRefundSplits(RefundSplitInput{
		Mode: RefundProportional, ParentOwedByUser: map[string]int64{"Alex": 1900, "Sam": 1900},
		AmountMinor: 500, MaxRefundableMinor: int64Ptr(500), AllowedMembers: allowed,
	}); err != nil {
		t.Fatalf("proportional at exact cap failed: %v", err)
	}
	if _, err := ComputeRefundSplits(RefundSplitInput{
		Mode: RefundCustom, CustomCredits: map[string]int64{"Sam": 500},
		AmountMinor: 500, MaxRefundableMinor: int64Ptr(500), AllowedMembers: allowed,
	}); err != nil {
		t.Fatalf("custom at exact cap failed: %v", err)
	}
	// Negative cap clamps safely to $0.00.
	if _, err := ComputeRefundSplits(RefundSplitInput{
		Mode: RefundProportional, ParentOwedByUser: map[string]int64{"Alex": 1900, "Sam": 1900},
		AmountMinor: 1, MaxRefundableMinor: int64Ptr(-50), AllowedMembers: allowed,
	}); err == nil || !strings.Contains(err.Error(), "remaining refundable balance ($0.00)") {
		t.Fatalf("expected negative cap to clamp to $0.00, got %v", err)
	}

	// Capped multi-item default on SplitItemized with different assignees under odd-cent tie-breaks.
	allowed3 := map[string]struct{}{"Alex": {}, "Jordan": {}, "Sam": {}}
	itemizedItems := []ExpenseItem{
		{ID: "i1", Name: "Book", AmountMinor: 1000, Quantity: 1, AssignedUserIDs: []string{"Alex", "Jordan", "Sam"}},
		{ID: "i2", Name: "Lamp", AmountMinor: 1000, Quantity: 1, AssignedUserIDs: []string{"Sam"}},
		{ID: "i3", Name: "Mug", AmountMinor: 1000, Quantity: 1, AssignedUserIDs: []string{"Alex", "Jordan"}},
	}
	res, err = ComputeRefundSplits(RefundSplitInput{
		Mode:               RefundItems,
		ParentSplitMode:    SplitItemized,
		ParentAmountMinor:  3000,
		ParentOwedByUser:   map[string]int64{"Alex": 834, "Jordan": 833, "Sam": 1333},
		ParentItems:        itemizedItems,
		SelectedItems:      []RefundItemSelection{{ExpenseItemID: "i1", Quantity: 1}, {ExpenseItemID: "i2", Quantity: 1}, {ExpenseItemID: "i3", Quantity: 1}},
		MaxRefundableMinor: int64Ptr(1000), // odd 1000/3 split across 3 equal-weight items: 334/333/333
		AllowedMembers:     allowed3,
	})
	if err != nil {
		t.Fatalf("capped itemized multi-item refund failed: %v", err)
	}
	if res.AmountMinor != 1000 {
		t.Fatalf("capped itemized amount = %d, want 1000", res.AmountMinor)
	}
	var lineSum, creditSum int64
	for _, it := range res.Items {
		lineSum += it.AmountMinor
	}
	for _, c := range res.CreditedByUser {
		creditSum += c
	}
	if lineSum != res.AmountMinor || creditSum != res.AmountMinor {
		t.Fatalf("conservation mismatch: amount=%d lineSum=%d creditSum=%d items=%+v credited=%v",
			res.AmountMinor, lineSum, creditSum, res.Items, res.CreditedByUser)
	}
	if res.Items[0].AmountMinor != 334 || res.Items[1].AmountMinor != 333 || res.Items[2].AmountMinor != 333 {
		t.Fatalf("unexpected odd-cent item allocation: %+v", res.Items)
	}
	// i1 (334 -> Alex 112, Jordan 111, Sam 111) + i2 (333 -> Sam 333) + i3 (333 -> Alex 167, Jordan 166)
	wantCredited := map[string]int64{"Alex": 279, "Jordan": 277, "Sam": 444}
	if !reflect.DeepEqual(res.CreditedByUser, wantCredited) {
		t.Fatalf("unexpected itemized credited map: got %v want %v", res.CreditedByUser, wantCredited)
	}
}

func TestComputeItemRefundSplits_ProportionalItems(t *testing.T) {
	allowed := map[string]struct{}{"Alex": {}, "Sam": {}}
	parentItems := []ExpenseItem{
		{ID: "i1", Name: "Shirt", AmountMinor: 2000, Quantity: 1, AssignedUserIDs: []string{"Alex"}},
		{ID: "i2", Name: "Pants", AmountMinor: 3000, Quantity: 1, AssignedUserIDs: []string{"Sam"}},
		{ID: "ship", Name: "Shipping", AmountMinor: 500, Quantity: 1, AllocationMode: ItemAllocationProportional},
		{ID: "fee", Name: "Service Fee", AmountMinor: 200, Quantity: 1, AllocationMode: ItemAllocationProportional},
	}
	// Assigned subtotal = 5000. propNet = tax(300) + tip(0) + ship(500) + fee(200) = 1000 (20% of assigned subtotal).
	// Refunding Shirt (2000) -> extra = 2000 * 1000 / 5000 = 400 -> total refund 2400 credited to Alex.
	res, err := ComputeRefundSplits(RefundSplitInput{
		Mode:              RefundItems,
		ParentSplitMode:   SplitItemized,
		ParentAmountMinor: 6000,
		ParentOwedByUser:  map[string]int64{"Alex": 2400, "Sam": 3600},
		ParentItems:       parentItems,
		ParentTaxMinor:    300,
		SelectedItems:     []RefundItemSelection{{ExpenseItemID: "i1", Quantity: 1}},
		AllowedMembers:    allowed,
	})
	if err != nil {
		t.Fatalf("refund assigned item with proportional parent fees failed: %v", err)
	}
	if res.AmountMinor != 2400 || res.CreditedByUser["Alex"] != 2400 {
		t.Fatalf("got amount=%d credited=%v, want 2400 to Alex", res.AmountMinor, res.CreditedByUser)
	}

	// Directly refunding a proportional item is rejected.
	if _, err := ComputeRefundSplits(RefundSplitInput{
		Mode:              RefundItems,
		ParentSplitMode:   SplitItemized,
		ParentAmountMinor: 6000,
		ParentOwedByUser:  map[string]int64{"Alex": 2400, "Sam": 3600},
		ParentItems:       parentItems,
		ParentTaxMinor:    300,
		SelectedItems:     []RefundItemSelection{{ExpenseItemID: "ship", Quantity: 1}},
		AllowedMembers:    allowed,
	}); err == nil || !strings.Contains(err.Error(), "proportional item") {
		t.Fatalf("expected error refunding proportional item, got %v", err)
	}

	// Sequential partial refunds + rounding cap: 3 x 1000, propNet=101 -> total 3101 (1034, 1034, 1033).
	allowed3 := map[string]struct{}{"Alex": {}, "Jordan": {}, "Sam": {}}
	seqItems := []ExpenseItem{
		{ID: "a", Name: "A", AmountMinor: 1000, Quantity: 1, AssignedUserIDs: []string{"Alex"}},
		{ID: "b", Name: "B", AmountMinor: 1000, Quantity: 1, AssignedUserIDs: []string{"Jordan"}},
		{ID: "c", Name: "C", AmountMinor: 1000, Quantity: 1, AssignedUserIDs: []string{"Sam"}},
		{ID: "ship", Name: "Shipping", AmountMinor: 60, Quantity: 1, AllocationMode: ItemAllocationProportional},
	}
	parentOwed3 := map[string]int64{"Alex": 1034, "Jordan": 1034, "Sam": 1033}
	remaining := int64(3101)
	var gotAmounts []int64
	for _, id := range []string{"a", "b", "c"} {
		capCopy := remaining
		r, err := ComputeRefundSplits(RefundSplitInput{
			Mode:               RefundItems,
			ParentSplitMode:    SplitItemized,
			ParentAmountMinor:  3101,
			ParentOwedByUser:   parentOwed3,
			ParentItems:        seqItems,
			ParentTaxMinor:     41,
			SelectedItems:      []RefundItemSelection{{ExpenseItemID: id, Quantity: 1}},
			MaxRefundableMinor: &capCopy,
			AllowedMembers:     allowed3,
		})
		if err != nil {
			t.Fatalf("sequential refund %s failed: %v", id, err)
		}
		gotAmounts = append(gotAmounts, r.AmountMinor)
		remaining -= r.AmountMinor
	}
	if remaining != 0 || gotAmounts[0] != 1034 || gotAmounts[1] != 1034 || gotAmounts[2] != 1033 {
		t.Fatalf("sequential refunds = %v remaining=%d, want [1034 1034 1033] remaining=0", gotAmounts, remaining)
	}

	// Partial quantity return (qty 1 of 2) with proportional shipping.
	qtyItems := []ExpenseItem{
		{ID: "mugs", Name: "Mugs", AmountMinor: 2000, Quantity: 2, AssignedUserIDs: []string{"Alex"}},
		{ID: "other", Name: "Plate", AmountMinor: 2000, Quantity: 1, AssignedUserIDs: []string{"Sam"}},
		{ID: "ship", Name: "Shipping", AmountMinor: 400, Quantity: 1, AllocationMode: ItemAllocationProportional},
	}
	// Assigned subtotal = 4000, propNet = 400 (10%). Returning 1 of 2 Mugs -> 1000 + 100 = 1100.
	qtyRes, err := ComputeRefundSplits(RefundSplitInput{
		Mode:              RefundItems,
		ParentSplitMode:   SplitItemized,
		ParentAmountMinor: 4400,
		ParentOwedByUser:  map[string]int64{"Alex": 2200, "Sam": 2200},
		ParentItems:       qtyItems,
		SelectedItems:     []RefundItemSelection{{ExpenseItemID: "mugs", Quantity: 1}},
		AllowedMembers:    allowed,
	})
	if err != nil {
		t.Fatalf("partial qty refund failed: %v", err)
	}
	if qtyRes.AmountMinor != 1100 || qtyRes.CreditedByUser["Alex"] != 1100 {
		t.Fatalf("partial qty refund = %+v, want 1100 to Alex", qtyRes)
	}
}

func TestItemRefundWithProportionalDiscount(t *testing.T) {
	allowed := map[string]struct{}{"Alex": {}, "Sam": {}}

	// Parent: $60 Alex + $40 Sam = $100 subtotal, +$5 tax, -$15 coupon -> propNet = -$10 (-10%), total = $90.
	items := []ExpenseItem{
		{ID: "a_item", Name: "Jacket", AmountMinor: 6000, Quantity: 1, AssignedUserIDs: []string{"Alex"}},
		{ID: "s_item", Name: "Boots", AmountMinor: 4000, Quantity: 1, AssignedUserIDs: []string{"Sam"}},
		{ID: "coupon", Name: "Promo -$15", AmountMinor: -1500, Quantity: 1, AllocationMode: ItemAllocationProportional},
	}

	t.Run("partial refund applies net discount proportionally", func(t *testing.T) {
		res, err := ComputeRefundSplits(RefundSplitInput{
			Mode:              RefundItems,
			ParentSplitMode:   SplitItemized,
			ParentAmountMinor: 9000,
			ParentTaxMinor:    500,
			ParentOwedByUser:  map[string]int64{"Alex": 5400, "Sam": 3600},
			ParentItems:       items,
			SelectedItems:     []RefundItemSelection{{ExpenseItemID: "s_item", Quantity: 1}},
			AllowedMembers:    allowed,
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		// 4000 - roundHalfUp(1000 * 4000 / 10000) = 4000 - 400 = 3600
		if res.AmountMinor != 3600 || res.CreditedByUser["Sam"] != 3600 {
			t.Fatalf("got %+v, want amount=3600 credited Sam=3600", res)
		}
	})

	t.Run("negative assigned parent item still rejected", func(t *testing.T) {
		badItems := []ExpenseItem{
			{ID: "a_item", Name: "Jacket", AmountMinor: 6000, Quantity: 1, AssignedUserIDs: []string{"Alex"}},
			{ID: "bad", Name: "Bad", AmountMinor: -500, Quantity: 1, AssignedUserIDs: []string{"Alex"}, AllocationMode: ItemAllocationAssigned},
		}
		_, err := ComputeRefundSplits(RefundSplitInput{
			Mode:              RefundItems,
			ParentSplitMode:   SplitItemized,
			ParentAmountMinor: 5500,
			ParentOwedByUser:  map[string]int64{"Alex": 5500},
			ParentItems:       badItems,
			SelectedItems:     []RefundItemSelection{{ExpenseItemID: "a_item", Quantity: 1}},
			AllowedMembers:    allowed,
		})
		if err == nil || !strings.Contains(err.Error(), "must be non-negative") {
			t.Fatalf("got err=%v, want non-negative error", err)
		}
	})

	t.Run("steep discount non-positive default total prompts for explicit override", func(t *testing.T) {
		// Assigned items subtotal = 10000, coupon = -10000 -> propNet = -10000 -> default refund for jacket = 6000 - 6000 = 0.
		steepItems := []ExpenseItem{
			{ID: "a_item", Name: "Jacket", AmountMinor: 6000, Quantity: 1, AssignedUserIDs: []string{"Alex"}},
			{ID: "s_item", Name: "Boots", AmountMinor: 4000, Quantity: 1, AssignedUserIDs: []string{"Sam"}},
			{ID: "coupon", Name: "Full Coupon", AmountMinor: -10000, Quantity: 1, AllocationMode: ItemAllocationProportional},
		}
		_, err := ComputeRefundSplits(RefundSplitInput{
			Mode:              RefundItems,
			ParentSplitMode:   SplitItemized,
			ParentAmountMinor: 100,
			ParentOwedByUser:  map[string]int64{"Alex": 100},
			ParentItems:       steepItems,
			SelectedItems:     []RefundItemSelection{{ExpenseItemID: "a_item", Quantity: 1}},
			AllowedMembers:    allowed,
		})
		if err == nil || !strings.Contains(err.Error(), "specify an explicit refund amount") {
			t.Fatalf("got err=%v, want explicit refund amount message", err)
		}

		// Explicit override succeeds.
		res, err := ComputeRefundSplits(RefundSplitInput{
			Mode:              RefundItems,
			ParentSplitMode:   SplitItemized,
			ParentAmountMinor: 100,
			ParentOwedByUser:  map[string]int64{"Alex": 100},
			ParentItems:       steepItems,
			SelectedItems:     []RefundItemSelection{{ExpenseItemID: "a_item", Quantity: 1}},
			AmountMinor:       50,
			AllowedMembers:    allowed,
		})
		if err != nil {
			t.Fatalf("expected explicit override to succeed: %v", err)
		}
		if res.AmountMinor != 50 || res.CreditedByUser["Alex"] != 50 {
			t.Fatalf("got %+v, want amount=50 credited Alex=50", res)
		}
	})
}
