package ledger

import (
	"math"
	"strings"
	"testing"
)

func TestSplitModeValid(t *testing.T) {
	for _, m := range []SplitMode{SplitEqual, SplitExact, SplitPercent, SplitShares, SplitItemized, SplitPersonal} {
		if !m.Valid() {
			t.Errorf("expected %q to be valid", m)
		}
	}
	if SplitMode("invalid").Valid() {
		t.Errorf("expected invalid split mode to return false")
	}
}

func TestSpec01_EqualSplitIndivisible(t *testing.T) {
	res, err := ComputeSplits(SplitInput{
		Mode:         SplitEqual,
		AmountMinor:  1000,
		Participants: []string{"Alex", "Sam", "Jordan"},
		AllowedMembers: map[string]struct{}{
			"Alex": {}, "Sam": {}, "Jordan": {},
		},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.TotalMinor != 1000 {
		t.Fatalf("TotalMinor = %d, want 1000", res.TotalMinor)
	}
	if res.OwedByUser["Alex"] != 334 || res.OwedByUser["Jordan"] != 333 || res.OwedByUser["Sam"] != 333 {
		t.Fatalf("unexpected owed amounts: %v", res.OwedByUser)
	}
	if len(res.Shares) != 3 || res.Shares[0].UserID != "Alex" || res.Shares[1].UserID != "Jordan" || res.Shares[2].UserID != "Sam" {
		t.Fatalf("shares not sorted by userID asc: %+v", res.Shares)
	}
	for _, s := range res.Shares {
		if s.ShareValue != 1 {
			t.Errorf("share value for %s = %v, want 1", s.UserID, s.ShareValue)
		}
	}

	bals := ComputeLifetimeBalances([]string{"Alex", "Sam", "Jordan"}, []Expense{{
		ID: "e1", AmountMinor: 1000, PaidByUserID: "Alex", OwedByUser: res.OwedByUser,
	}}, nil)
	if sum := bals["Alex"] + bals["Sam"] + bals["Jordan"]; sum != 0 {
		t.Fatalf("group net balances sum = %d, want 0", sum)
	}
}

func TestSpec01_DefaultSplitNonRetroactive(t *testing.T) {
	members := []string{"user-alex", "user-sam"}
	cfg := DefaultSplitConfig{
		Mode:     SplitPercent,
		Percents: map[string]float64{"user-alex": 60, "user-sam": 40},
	}

	rentRes, err := ApplyDefaultSplit(cfg, members, 10000)
	if err != nil {
		t.Fatalf("ApplyDefaultSplit(rent) error: %v", err)
	}
	if rentRes.OwedByUser["user-alex"] != 6000 || rentRes.OwedByUser["user-sam"] != 4000 {
		t.Fatalf("rent splits = %v, want alex=6000, sam=4000", rentRes.OwedByUser)
	}

	// Mutating original config map after expense creation must not affect rentRes.
	cfg.Percents["user-alex"] = 10
	cfg.Percents["user-sam"] = 90
	if rentRes.OwedByUser["user-alex"] != 6000 || rentRes.OwedByUser["user-sam"] != 4000 {
		t.Fatalf("rent splits mutated after config edit: %v", rentRes.OwedByUser)
	}

	// Change default split to equal (empty Participants defaults to all members).
	equalCfg := DefaultSplitConfig{Mode: SplitEqual}
	elecRes, err := ApplyDefaultSplit(equalCfg, members, 10000)
	if err != nil {
		t.Fatalf("ApplyDefaultSplit(electric) error: %v", err)
	}
	if elecRes.OwedByUser["user-alex"] != 5000 || elecRes.OwedByUser["user-sam"] != 5000 {
		t.Fatalf("electric splits = %v, want 5000/5000", elecRes.OwedByUser)
	}
	if rentRes.OwedByUser["user-alex"] != 6000 || rentRes.OwedByUser["user-sam"] != 4000 {
		t.Fatalf("rent splits unexpectedly changed: %v", rentRes.OwedByUser)
	}
}

func TestSpec01_ExactPercentShares(t *testing.T) {
	allowed := map[string]struct{}{"Alex": {}, "Sam": {}}

	cases := []struct {
		name string
		in   SplitInput
	}{
		{
			name: "exact",
			in: SplitInput{
				Mode:           SplitExact,
				AmountMinor:    10000,
				ExactMinor:     map[string]int64{"Alex": 6000, "Sam": 4000},
				AllowedMembers: allowed,
			},
		},
		{
			name: "percent",
			in: SplitInput{
				Mode:           SplitPercent,
				AmountMinor:    10000,
				Percents:       map[string]float64{"Alex": 60, "Sam": 40},
				AllowedMembers: allowed,
			},
		},
		{
			name: "shares",
			in: SplitInput{
				Mode:           SplitShares,
				AmountMinor:    10000,
				Shares:         map[string]float64{"Alex": 3, "Sam": 2},
				AllowedMembers: allowed,
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res, err := ComputeSplits(tc.in)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if res.OwedByUser["Sam"] != 4000 || res.OwedByUser["Alex"] != 6000 {
				t.Fatalf("got %v, want Alex=6000, Sam=4000", res.OwedByUser)
			}
			exp := Expense{ID: "e1", AmountMinor: 10000, PaidByUserID: "Alex", OwedByUser: res.OwedByUser}
			if net := ExpenseUserNet(exp, "Alex"); net != 4000 {
				t.Fatalf("Alex net = %d, want 4000", net)
			}
		})
	}
}

func TestSpec01_ExactSplitMismatchRejected(t *testing.T) {
	_, err := ComputeSplits(SplitInput{
		Mode:        SplitExact,
		AmountMinor: 5000,
		ExactMinor:  map[string]int64{"Alex": 3000, "Sam": 1999},
	})
	if err == nil {
		t.Fatal("expected exact mismatch error, got nil")
	}
	if !strings.Contains(err.Error(), "$50.00") {
		t.Fatalf("error %q should mention $50.00", err.Error())
	}
}

func TestSpec01_ItemizedSplitSushiDinner(t *testing.T) {
	res, err := ComputeSplits(SplitInput{
		Mode:     SplitItemized,
		TaxMinor: 700,
		TipMinor: 1400,
		Items: []ExpenseItem{
			{ID: "1", Name: "Ramen", Quantity: 1, AmountMinor: 2000, AssignedUserIDs: []string{"Alex"}},
			{ID: "2", Name: "Sushi", Quantity: 1, AmountMinor: 4000, AssignedUserIDs: []string{"Sam"}},
			{ID: "3", Name: "Edamame", Quantity: 1, AmountMinor: 1000, AssignedUserIDs: []string{"Alex", "Sam"}},
		},
		AllowedMembers: map[string]struct{}{"Alex": {}, "Sam": {}},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.TotalMinor != 9100 {
		t.Fatalf("TotalMinor = %d, want 9100", res.TotalMinor)
	}
	if res.OwedByUser["Alex"] != 3250 || res.OwedByUser["Sam"] != 5850 {
		t.Fatalf("owed = %v, want Alex=3250, Sam=5850", res.OwedByUser)
	}
	if res.Shares[0].ShareValue != 2500 || res.Shares[1].ShareValue != 4500 {
		t.Fatalf("expected pre-tax subtotal share values 2500/4500, got %+v", res.Shares)
	}
}

func TestSplitsValidationEdgeCases(t *testing.T) {
	allowed := map[string]struct{}{"Alex": {}, "Sam": {}}

	t.Run("percent tolerance boundary exact ±0.05%", func(t *testing.T) {
		for _, tc := range []struct {
			name    string
			p       map[string]float64
			wantErr bool
		}{
			{"sum=99.95 ok", map[string]float64{"Alex": 60, "Sam": 39.95}, false},
			{"sum=100.05 ok", map[string]float64{"Alex": 33.33, "Sam": 33.33, "Jordan": 33.39}, false},
			{"sum=99.94 fail", map[string]float64{"Alex": 60, "Sam": 39.94}, true},
			{"sum=100.06 fail", map[string]float64{"Alex": 60, "Sam": 40.06}, true},
			{"NaN fail", map[string]float64{"Alex": math.NaN(), "Sam": 100}, true},
			{"Inf fail", map[string]float64{"Alex": math.Inf(1), "Sam": 0}, true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				_, err := ComputeSplits(SplitInput{
					Mode:        SplitPercent,
					AmountMinor: 1000,
					Percents:    tc.p,
				})
				if (err != nil) != tc.wantErr {
					t.Fatalf("err = %v, wantErr = %v", err, tc.wantErr)
				}
			})
		}
	})

	t.Run("duplicate participants and disallowed members", func(t *testing.T) {
		if _, err := ComputeSplits(SplitInput{
			Mode:           SplitEqual,
			AmountMinor:    1000,
			Participants:   []string{"Alex", "Alex"},
			AllowedMembers: allowed,
		}); err == nil {
			t.Error("expected error for duplicate participant")
		}
		if _, err := ComputeSplits(SplitInput{
			Mode:           SplitEqual,
			AmountMinor:    1000,
			Participants:   []string{"Alex", "Eve"},
			AllowedMembers: allowed,
		}); err == nil {
			t.Error("expected error for non-member")
		}
		if _, err := ComputeSplits(SplitInput{
			Mode:           SplitEqual,
			AmountMinor:    1000,
			Participants:   []string{"Alex"},
			AllowedMembers: map[string]struct{}{},
		}); err == nil {
			t.Error("expected error for explicitly empty non-nil AllowedMembers")
		}
	})

	t.Run("shares must be positive and finite", func(t *testing.T) {
		for _, bad := range []float64{0, -1, math.NaN(), math.Inf(1)} {
			if _, err := ComputeSplits(SplitInput{
				Mode:        SplitShares,
				AmountMinor: 1000,
				Shares:      map[string]float64{"Alex": 1, "Sam": bad},
			}); err == nil {
				t.Errorf("expected error for share %v", bad)
			}
		}
	})

	t.Run("itemized edge cases", func(t *testing.T) {
		// Mismatched explicit AmountMinor
		if _, err := ComputeSplits(SplitInput{
			Mode:        SplitItemized,
			AmountMinor: 1001,
			Items:       []ExpenseItem{{Name: "A", Quantity: 1, AmountMinor: 1000, AssignedUserIDs: []string{"Alex"}}},
		}); err == nil {
			t.Error("expected error for mismatched itemized AmountMinor")
		}
		// Zero subtotal with positive tax/tip allocates equally across assigned users.
		res, err := ComputeSplits(SplitInput{
			Mode:     SplitItemized,
			TaxMinor: 300,
			TipMinor: 100,
			Items: []ExpenseItem{
				{Name: "Free App", Quantity: 1, AmountMinor: 0, AssignedUserIDs: []string{"Alex", "Sam"}},
			},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.TotalMinor != 400 || res.OwedByUser["Alex"] != 200 || res.OwedByUser["Sam"] != 200 {
			t.Fatalf("unexpected zero-subtotal allocation: %+v", res)
		}
		// Quantity < 1
		if _, err := ComputeSplits(SplitInput{
			Mode:  SplitItemized,
			Items: []ExpenseItem{{Name: "A", Quantity: 0, AmountMinor: 100, AssignedUserIDs: []string{"Alex"}}},
		}); err == nil {
			t.Error("expected error for quantity < 1")
		}
	})

	t.Run("default split rejects exact and itemized", func(t *testing.T) {
		if err := ValidateDefaultSplitConfig(DefaultSplitConfig{Mode: SplitExact}, []string{"Alex", "Sam"}); err == nil {
			t.Error("expected error for exact default split")
		}
		if err := ValidateDefaultSplitConfig(DefaultSplitConfig{Mode: SplitItemized}, []string{"Alex", "Sam"}); err == nil {
			t.Error("expected error for itemized default split")
		}
		if err := ValidateDefaultSplitConfig(DefaultSplitConfig{Mode: SplitPersonal}, []string{"Alex", "Sam"}); err == nil {
			t.Error("expected error for personal default split")
		}
	})
}

func TestSplitPersonal(t *testing.T) {
	allowed := map[string]struct{}{"Alex": {}, "Sam": {}}

	res, err := ComputeSplits(SplitInput{
		Mode:           SplitPersonal,
		AmountMinor:    3250,
		PaidByUserID:   "Alex",
		AllowedMembers: allowed,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.TotalMinor != 3250 || len(res.OwedByUser) != 1 || res.OwedByUser["Alex"] != 3250 {
		t.Fatalf("unexpected result: %+v", res)
	}
	exp := Expense{ID: "p1", AmountMinor: 3250, PaidByUserID: "Alex", OwedByUser: res.OwedByUser}
	if net := ExpenseUserNet(exp, "Alex"); net != 0 {
		t.Fatalf("payer net = %d, want 0", net)
	}
	if net := ExpenseUserNet(exp, "Sam"); net != 0 {
		t.Fatalf("other member net = %d, want 0", net)
	}
	bals := ComputeLifetimeBalances([]string{"Alex", "Sam"}, []Expense{exp}, nil)
	if bals["Alex"] != 0 || bals["Sam"] != 0 {
		t.Fatalf("balances = %v, want 0/0", bals)
	}

	// Single payer listed in Participants is accepted.
	if _, err := ComputeSplits(SplitInput{
		Mode:           SplitPersonal,
		AmountMinor:    1000,
		PaidByUserID:   "Alex",
		Participants:   []string{"Alex"},
		AllowedMembers: allowed,
	}); err != nil {
		t.Fatalf("expected single payer participant to pass: %v", err)
	}

	// Unassigned items with matching total (with and without tax/tip) and tax/tip without items are accepted.
	for _, tc := range []struct {
		name string
		in   SplitInput
	}{
		{
			name: "items only matching total",
			in: SplitInput{
				Mode:         SplitPersonal,
				AmountMinor:  4000,
				PaidByUserID: "Alex",
				Items: []ExpenseItem{
					{Name: "Gift 1", Quantity: 1, AmountMinor: 1000},
					{Name: "Gift 2", Quantity: 1, AmountMinor: 1000},
					{Name: "Gift 3", Quantity: 1, AmountMinor: 1000},
					{Name: "Gift 4", Quantity: 1, AmountMinor: 1000},
				},
				AllowedMembers: allowed,
			},
		},
		{
			name: "items plus tax and tip matching total",
			in: SplitInput{
				Mode:         SplitPersonal,
				AmountMinor:  4500,
				PaidByUserID: "Alex",
				Items: []ExpenseItem{
					{Name: "Ticket", Quantity: 1, AmountMinor: 4000},
				},
				TaxMinor:       300,
				TipMinor:       200,
				AllowedMembers: allowed,
			},
		},
		{
			name: "tax and tip without items",
			in: SplitInput{
				Mode:           SplitPersonal,
				AmountMinor:    2000,
				PaidByUserID:   "Alex",
				TaxMinor:       150,
				TipMinor:       250,
				AllowedMembers: allowed,
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ComputeSplits(tc.in)
			if err != nil {
				t.Fatalf("ComputeSplits(%s) unexpected error: %v", tc.name, err)
			}
			if got.TotalMinor != tc.in.AmountMinor || len(got.OwedByUser) != 1 || got.OwedByUser["Alex"] != tc.in.AmountMinor {
				t.Fatalf("ComputeSplits(%s) = %+v, want total=%d owed={Alex:%d}", tc.name, got, tc.in.AmountMinor, tc.in.AmountMinor)
			}
			pExp := Expense{ID: "p-item", AmountMinor: tc.in.AmountMinor, PaidByUserID: "Alex", OwedByUser: got.OwedByUser}
			if ExpenseUserNet(pExp, "Alex") != 0 || ExpenseUserNet(pExp, "Sam") != 0 {
				t.Fatalf("expected zero net balance impact for %s", tc.name)
			}
		})
	}

	// Rejects missing payer, non-member payer, and conflicting split inputs.
	for _, tc := range []struct {
		name          string
		in            SplitInput
		wantErrSubstr string
	}{
		{"missing payer", SplitInput{Mode: SplitPersonal, AmountMinor: 1000, AllowedMembers: allowed}, "paid_by_user_id"},
		{"non-member payer", SplitInput{Mode: SplitPersonal, AmountMinor: 1000, PaidByUserID: "Eve", AllowedMembers: allowed}, "not a group member"},
		{"other participant", SplitInput{Mode: SplitPersonal, AmountMinor: 1000, PaidByUserID: "Alex", Participants: []string{"Sam"}, AllowedMembers: allowed}, "other participants"},
		{"multiple participants", SplitInput{Mode: SplitPersonal, AmountMinor: 1000, PaidByUserID: "Alex", Participants: []string{"Alex", "Sam"}, AllowedMembers: allowed}, "other participants"},
		{"exact_minor set", SplitInput{Mode: SplitPersonal, AmountMinor: 1000, PaidByUserID: "Alex", ExactMinor: map[string]int64{"Alex": 1000}, AllowedMembers: allowed}, "exact, percent, or shares"},
		{"percents set", SplitInput{Mode: SplitPersonal, AmountMinor: 1000, PaidByUserID: "Alex", Percents: map[string]float64{"Alex": 100}, AllowedMembers: allowed}, "exact, percent, or shares"},
		{"shares set", SplitInput{Mode: SplitPersonal, AmountMinor: 1000, PaidByUserID: "Alex", Shares: map[string]float64{"Alex": 1}, AllowedMembers: allowed}, "exact, percent, or shares"},
		{"item with payer assigned_user_ids", SplitInput{Mode: SplitPersonal, AmountMinor: 1000, PaidByUserID: "Alex", Items: []ExpenseItem{{Name: "A", Quantity: 1, AmountMinor: 1000, AssignedUserIDs: []string{"Alex"}}}, AllowedMembers: allowed}, "assigned_user_ids"},
		{"item with other assigned_user_ids", SplitInput{Mode: SplitPersonal, AmountMinor: 1000, PaidByUserID: "Alex", Items: []ExpenseItem{{Name: "A", Quantity: 1, AmountMinor: 1000, AssignedUserIDs: []string{"Sam"}}}, AllowedMembers: allowed}, "assigned_user_ids"},
		{"item with blank assigned_user_ids", SplitInput{Mode: SplitPersonal, AmountMinor: 1000, PaidByUserID: "Alex", Items: []ExpenseItem{{Name: "A", Quantity: 1, AmountMinor: 1000, AssignedUserIDs: []string{""}}}, AllowedMembers: allowed}, "assigned_user_ids"},
		{"item total mismatch under", SplitInput{Mode: SplitPersonal, AmountMinor: 1000, PaidByUserID: "Alex", Items: []ExpenseItem{{Name: "A", Quantity: 1, AmountMinor: 800}}, TaxMinor: 100, AllowedMembers: allowed}, "must match"},
		{"item total mismatch over", SplitInput{Mode: SplitPersonal, AmountMinor: 1000, PaidByUserID: "Alex", Items: []ExpenseItem{{Name: "A", Quantity: 1, AmountMinor: 800}}, TaxMinor: 300, AllowedMembers: allowed}, "must match"},
		{"item negative amount", SplitInput{Mode: SplitPersonal, AmountMinor: 1000, PaidByUserID: "Alex", Items: []ExpenseItem{{Name: "A", Quantity: 1, AmountMinor: -100}}, AllowedMembers: allowed}, "non-negative"},
		{"item zero quantity", SplitInput{Mode: SplitPersonal, AmountMinor: 1000, PaidByUserID: "Alex", Items: []ExpenseItem{{Name: "A", Quantity: 0, AmountMinor: 1000}}, AllowedMembers: allowed}, "quantity must be at least 1"},
		{"negative tax", SplitInput{Mode: SplitPersonal, AmountMinor: 1000, PaidByUserID: "Alex", TaxMinor: -1, AllowedMembers: allowed}, "tax cents must be non-negative"},
		{"negative tip", SplitInput{Mode: SplitPersonal, AmountMinor: 1000, PaidByUserID: "Alex", TipMinor: -1, AllowedMembers: allowed}, "tip cents must be non-negative"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ComputeSplits(tc.in)
			if err == nil {
				t.Fatalf("expected error for %s", tc.name)
			}
			if !strings.Contains(err.Error(), tc.wantErrSubstr) {
				t.Fatalf("error = %q, want substring %q", err.Error(), tc.wantErrSubstr)
			}
		})
	}

	// Proportional refund on a personal expense stays 100% with the payer.
	refRes, err := ComputeRefundSplits(RefundSplitInput{
		Mode:              RefundProportional,
		AmountMinor:       1000,
		ParentSplitMode:   SplitPersonal,
		ParentAmountMinor: 3250,
		ParentOwedByUser:  res.OwedByUser,
		AllowedMembers:    allowed,
	})
	if err != nil {
		t.Fatalf("ComputeRefundSplits proportional error: %v", err)
	}
	if len(refRes.CreditedByUser) != 1 || refRes.CreditedByUser["Alex"] != 1000 {
		t.Fatalf("refund credit = %v, want {Alex:1000}", refRes.CreditedByUser)
	}
}

func TestProportionalItems(t *testing.T) {
	allowed := map[string]struct{}{"Alex": {}, "Jordan": {}, "Sam": {}}

	// Single-pass propNet allocates tax + tip + proportional items once across assigned subtotals.
	res, err := ComputeSplits(SplitInput{
		Mode:        SplitItemized,
		AmountMinor: 3101,
		Items: []ExpenseItem{
			{Name: "A", AmountMinor: 1000, Quantity: 1, AssignedUserIDs: []string{"Alex"}},
			{Name: "B", AmountMinor: 1000, Quantity: 1, AssignedUserIDs: []string{"Jordan"}},
			{Name: "C", AmountMinor: 1000, Quantity: 1, AssignedUserIDs: []string{"Sam"}},
			{Name: "Shipping", AmountMinor: 50, Quantity: 1, AllocationMode: ItemAllocationProportional},
			{Name: "CRV", AmountMinor: 10, Quantity: 1, AllocationMode: ItemAllocationProportional},
		},
		TaxMinor:       40,
		TipMinor:       1,
		AllowedMembers: allowed,
	})
	if err != nil {
		t.Fatalf("ComputeSplits proportional items error: %v", err)
	}
	// propNet = 40 + 1 + 50 + 10 = 101 -> 34 (Alex), 34 (Jordan), 33 (Sam)
	if res.TotalMinor != 3101 {
		t.Fatalf("TotalMinor = %d, want 3101", res.TotalMinor)
	}
	if res.OwedByUser["Alex"] != 1034 || res.OwedByUser["Jordan"] != 1034 || res.OwedByUser["Sam"] != 1033 {
		t.Fatalf("OwedByUser = %v, want Alex=1034 Jordan=1034 Sam=1033", res.OwedByUser)
	}

	// Single-pass propNet on tax+tip alone (no proportional items): 100 + 1 = 101 -> 34/34/33.
	resTaxTip, err := ComputeSplits(SplitInput{
		Mode:        SplitItemized,
		AmountMinor: 3101,
		Items: []ExpenseItem{
			{Name: "A", AmountMinor: 1000, Quantity: 1, AssignedUserIDs: []string{"Alex"}},
			{Name: "B", AmountMinor: 1000, Quantity: 1, AssignedUserIDs: []string{"Jordan"}},
			{Name: "C", AmountMinor: 1000, Quantity: 1, AssignedUserIDs: []string{"Sam"}},
		},
		TaxMinor:       100,
		TipMinor:       1,
		AllowedMembers: allowed,
	})
	if err != nil {
		t.Fatalf("ComputeSplits netted tax+tip error: %v", err)
	}
	if resTaxTip.OwedByUser["Alex"] != 1034 || resTaxTip.OwedByUser["Jordan"] != 1034 || resTaxTip.OwedByUser["Sam"] != 1033 {
		t.Fatalf("netted tax+tip OwedByUser = %v, want Alex=1034 Jordan=1034 Sam=1033", resTaxTip.OwedByUser)
	}

	// Personal mode accepts proportional items when assigned items sum > 0 and all assignees are empty.
	persRes, err := ComputeSplits(SplitInput{
		Mode:         SplitPersonal,
		AmountMinor:  2550,
		PaidByUserID: "Alex",
		Items: []ExpenseItem{
			{Name: "Shoes", AmountMinor: 2000, Quantity: 1},
			{Name: "Shipping", AmountMinor: 400, Quantity: 1, AllocationMode: ItemAllocationProportional},
		},
		TaxMinor:       150,
		AllowedMembers: allowed,
	})
	if err != nil {
		t.Fatalf("personal mode with proportional item failed: %v", err)
	}
	if persRes.OwedByUser["Alex"] != 2550 || len(persRes.OwedByUser) != 1 {
		t.Fatalf("personal OwedByUser = %v, want {Alex:2550}", persRes.OwedByUser)
	}

	// Validation errors.
	badCases := []struct {
		name string
		in   SplitInput
		want string
	}{
		{
			name: "proportional item with assignees",
			in: SplitInput{
				Mode: SplitItemized,
				Items: []ExpenseItem{
					{Name: "Item", AmountMinor: 1000, Quantity: 1, AssignedUserIDs: []string{"Alex"}},
					{Name: "Fee", AmountMinor: 200, Quantity: 1, AssignedUserIDs: []string{"Alex"}, AllocationMode: ItemAllocationProportional},
				},
				AllowedMembers: allowed,
			},
			want: "cannot include assigned_user_ids",
		},
		{
			name: "proportional-only items in itemized mode",
			in: SplitInput{
				Mode: SplitItemized,
				Items: []ExpenseItem{
					{Name: "Fee", AmountMinor: 200, Quantity: 1, AllocationMode: ItemAllocationProportional},
				},
				AllowedMembers: allowed,
			},
			want: "positive subtotal",
		},
		{
			name: "proportional with zero assigned subtotal in itemized mode",
			in: SplitInput{
				Mode: SplitItemized,
				Items: []ExpenseItem{
					{Name: "Free", AmountMinor: 0, Quantity: 1, AssignedUserIDs: []string{"Alex"}},
					{Name: "Shipping", AmountMinor: 500, Quantity: 1, AllocationMode: ItemAllocationProportional},
				},
				AllowedMembers: allowed,
			},
			want: "positive subtotal",
		},
		{
			name: "proportional-only items in personal mode",
			in: SplitInput{
				Mode:         SplitPersonal,
				AmountMinor:  500,
				PaidByUserID: "Alex",
				Items: []ExpenseItem{
					{Name: "Shipping", AmountMinor: 500, Quantity: 1, AllocationMode: ItemAllocationProportional},
				},
				AllowedMembers: allowed,
			},
			want: "positive subtotal",
		},
		{
			name: "invalid allocation_mode",
			in: SplitInput{
				Mode: SplitItemized,
				Items: []ExpenseItem{
					{Name: "Item", AmountMinor: 1000, Quantity: 1, AssignedUserIDs: []string{"Alex"}, AllocationMode: "bogus"},
				},
				AllowedMembers: allowed,
			},
			want: "invalid allocation_mode",
		},
	}
	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ComputeSplits(tc.in)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got err=%v, want substring %q", err, tc.want)
			}
		})
	}
}

func TestProportionalDiscountSplits(t *testing.T) {
	allowed := map[string]struct{}{"a": {}, "b": {}, "c": {}}

	t.Run("flat coupon spreads proportionally", func(t *testing.T) {
		res, err := ComputeSplits(SplitInput{
			Mode: SplitItemized,
			Items: []ExpenseItem{
				{Name: "Steak", AmountMinor: 6000, Quantity: 1, AssignedUserIDs: []string{"a"}},
				{Name: "Salad", AmountMinor: 4000, Quantity: 1, AssignedUserIDs: []string{"b"}},
				{Name: "Coupon -$10", AmountMinor: -1000, Quantity: 1, AllocationMode: ItemAllocationProportional},
			},
			TaxMinor:       500,
			AllowedMembers: allowed,
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		// propNet = 500 - 1000 = -500 -> a: -300 (5700), b: -200 (3800), total: 9500
		if res.TotalMinor != 9500 || res.OwedByUser["a"] != 5700 || res.OwedByUser["b"] != 3800 {
			t.Fatalf("got %+v, want total=9500 a=5700 b=3800", res)
		}
	})

	t.Run("tax and coupon cancel to exact zero", func(t *testing.T) {
		res, err := ComputeSplits(SplitInput{
			Mode: SplitItemized,
			Items: []ExpenseItem{
				{Name: "A", AmountMinor: 1000, Quantity: 1, AssignedUserIDs: []string{"a"}},
				{Name: "B", AmountMinor: 1000, Quantity: 1, AssignedUserIDs: []string{"b"}},
				{Name: "C", AmountMinor: 1000, Quantity: 1, AssignedUserIDs: []string{"c"}},
				{Name: "Coupon -$1", AmountMinor: -100, Quantity: 1, AllocationMode: ItemAllocationProportional},
			},
			TaxMinor:       100,
			AllowedMembers: allowed,
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.TotalMinor != 3000 || res.OwedByUser["a"] != 1000 || res.OwedByUser["b"] != 1000 || res.OwedByUser["c"] != 1000 {
			t.Fatalf("got %+v, want total=3000 and 1000 each", res)
		}
	})

	t.Run("symmetric rounding on negative coupon", func(t *testing.T) {
		res, err := ComputeSplits(SplitInput{
			Mode: SplitItemized,
			Items: []ExpenseItem{
				{Name: "A", AmountMinor: 1000, Quantity: 1, AssignedUserIDs: []string{"a"}},
				{Name: "B", AmountMinor: 1000, Quantity: 1, AssignedUserIDs: []string{"b"}},
				{Name: "C", AmountMinor: 1000, Quantity: 1, AssignedUserIDs: []string{"c"}},
				{Name: "Coupon -$1", AmountMinor: -100, Quantity: 1, AllocationMode: ItemAllocationProportional},
			},
			AllowedMembers: allowed,
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		// -100 across 3 equal -> -34, -33, -33 => 966, 967, 967
		if res.TotalMinor != 2900 || res.OwedByUser["a"] != 966 || res.OwedByUser["b"] != 967 || res.OwedByUser["c"] != 967 {
			t.Fatalf("got %+v, want total=2900 a=966 b=967 c=967", res)
		}
	})

	t.Run("percent coupon equivalent", func(t *testing.T) {
		// 20% off $50 subtotal = -$10.00
		res, err := ComputeSplits(SplitInput{
			Mode: SplitItemized,
			Items: []ExpenseItem{
				{Name: "Entree", AmountMinor: 3000, Quantity: 1, AssignedUserIDs: []string{"a"}},
				{Name: "Drink", AmountMinor: 2000, Quantity: 1, AssignedUserIDs: []string{"b"}},
				{Name: "20% Off", AmountMinor: -1000, Quantity: 1, AllocationMode: ItemAllocationProportional},
			},
			AllowedMembers: allowed,
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.TotalMinor != 4000 || res.OwedByUser["a"] != 2400 || res.OwedByUser["b"] != 1600 {
			t.Fatalf("got %+v, want total=4000 a=2400 b=1600", res)
		}
	})

	t.Run("personal mode allows negative proportional coupon", func(t *testing.T) {
		res, err := ComputeSplits(SplitInput{
			Mode:         SplitPersonal,
			AmountMinor:  4500,
			PaidByUserID: "a",
			Items: []ExpenseItem{
				{Name: "Shoes", AmountMinor: 5000, Quantity: 1},
				{Name: "Coupon", AmountMinor: -500, Quantity: 1, AllocationMode: ItemAllocationProportional},
			},
			AllowedMembers: allowed,
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.TotalMinor != 4500 || res.OwedByUser["a"] != 4500 {
			t.Fatalf("got %+v, want total=4500 a=4500", res)
		}
	})

	badCases := []struct {
		name string
		in   SplitInput
		want string
	}{
		{
			name: "negative assigned item rejected",
			in: SplitInput{
				Mode: SplitItemized,
				Items: []ExpenseItem{
					{Name: "Lamp", AmountMinor: 5000, Quantity: 1, AssignedUserIDs: []string{"a"}},
					{Name: "Bad Discount", AmountMinor: -500, Quantity: 1, AssignedUserIDs: []string{"a"}, AllocationMode: ItemAllocationAssigned},
				},
				AllowedMembers: allowed,
			},
			want: "must be non-negative",
		},
		{
			name: "negative proportional item with explicit category rejected",
			in: SplitInput{
				Mode: SplitItemized,
				Items: []ExpenseItem{
					{Name: "Lamp", AmountMinor: 5000, Quantity: 1, AssignedUserIDs: []string{"a"}},
					{Name: "Coupon", AmountMinor: -500, Quantity: 1, Category: "Shopping", AllocationMode: ItemAllocationProportional},
				},
				AllowedMembers: allowed,
			},
			want: "cannot have an explicit category",
		},
		{
			name: "steep discount pushing grand total to zero rejected",
			in: SplitInput{
				Mode: SplitItemized,
				Items: []ExpenseItem{
					{Name: "Lamp", AmountMinor: 1000, Quantity: 1, AssignedUserIDs: []string{"a"}},
					{Name: "Coupon", AmountMinor: -1000, Quantity: 1, AllocationMode: ItemAllocationProportional},
				},
				AllowedMembers: allowed,
			},
			want: "must be positive",
		},
		{
			name: "out-of-range negative proportional item rejected",
			in: SplitInput{
				Mode: SplitItemized,
				Items: []ExpenseItem{
					{Name: "Lamp", AmountMinor: 1000, Quantity: 1, AssignedUserIDs: []string{"a"}},
					{Name: "Huge", AmountMinor: -MaxLedgerAmountMinor - 1, Quantity: 1, AllocationMode: ItemAllocationProportional},
				},
				AllowedMembers: allowed,
			},
			want: "out of allowed range",
		},
		{
			name: "personal negative proportional with explicit category rejected",
			in: SplitInput{
				Mode:         SplitPersonal,
				AmountMinor:  4500,
				PaidByUserID: "a",
				Items: []ExpenseItem{
					{Name: "Shoes", AmountMinor: 5000, Quantity: 1},
					{Name: "Coupon", AmountMinor: -500, Quantity: 1, Category: "Shopping", AllocationMode: ItemAllocationProportional},
				},
				AllowedMembers: allowed,
			},
			want: "cannot have an explicit category",
		},
		{
			name: "assigned subtotal overflowing int64 rejected despite offsetting proportional discounts",
			in: SplitInput{
				Mode: SplitItemized,
				Items: []ExpenseItem{
					{Name: "A1", AmountMinor: MaxLedgerAmountMinor, Quantity: 1, AssignedUserIDs: []string{"a"}},
					{Name: "A2", AmountMinor: MaxLedgerAmountMinor, Quantity: 1, AssignedUserIDs: []string{"a"}},
					{Name: "A3", AmountMinor: MaxLedgerAmountMinor, Quantity: 1, AssignedUserIDs: []string{"a"}},
					{Name: "A4", AmountMinor: MaxLedgerAmountMinor, Quantity: 1, AssignedUserIDs: []string{"a"}},
					{Name: "A5", AmountMinor: MaxLedgerAmountMinor, Quantity: 1, AssignedUserIDs: []string{"a"}},
					{Name: "D1", AmountMinor: -MaxLedgerAmountMinor, Quantity: 1, AllocationMode: ItemAllocationProportional},
					{Name: "D2", AmountMinor: -MaxLedgerAmountMinor, Quantity: 1, AllocationMode: ItemAllocationProportional},
					{Name: "D3", AmountMinor: -MaxLedgerAmountMinor, Quantity: 1, AllocationMode: ItemAllocationProportional},
					{Name: "D4", AmountMinor: -MaxLedgerAmountMinor, Quantity: 1, AllocationMode: ItemAllocationProportional},
				},
				AllowedMembers: allowed,
			},
			want: "subtotal overflows int64",
		},
	}
	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ComputeSplits(tc.in); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got err=%v, want substring %q", err, tc.want)
			}
		})
	}
}
