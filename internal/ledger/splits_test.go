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

	// Rejects missing payer, non-member payer, and conflicting split inputs.
	for _, tc := range []struct {
		name string
		in   SplitInput
	}{
		{"missing payer", SplitInput{Mode: SplitPersonal, AmountMinor: 1000, AllowedMembers: allowed}},
		{"non-member payer", SplitInput{Mode: SplitPersonal, AmountMinor: 1000, PaidByUserID: "Eve", AllowedMembers: allowed}},
		{"other participant", SplitInput{Mode: SplitPersonal, AmountMinor: 1000, PaidByUserID: "Alex", Participants: []string{"Sam"}, AllowedMembers: allowed}},
		{"multiple participants", SplitInput{Mode: SplitPersonal, AmountMinor: 1000, PaidByUserID: "Alex", Participants: []string{"Alex", "Sam"}, AllowedMembers: allowed}},
		{"exact_minor set", SplitInput{Mode: SplitPersonal, AmountMinor: 1000, PaidByUserID: "Alex", ExactMinor: map[string]int64{"Alex": 1000}, AllowedMembers: allowed}},
		{"percents set", SplitInput{Mode: SplitPersonal, AmountMinor: 1000, PaidByUserID: "Alex", Percents: map[string]float64{"Alex": 100}, AllowedMembers: allowed}},
		{"shares set", SplitInput{Mode: SplitPersonal, AmountMinor: 1000, PaidByUserID: "Alex", Shares: map[string]float64{"Alex": 1}, AllowedMembers: allowed}},
		{"items set", SplitInput{Mode: SplitPersonal, AmountMinor: 1000, PaidByUserID: "Alex", Items: []ExpenseItem{{Name: "A", Quantity: 1, AmountMinor: 1000, AssignedUserIDs: []string{"Alex"}}}, AllowedMembers: allowed}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ComputeSplits(tc.in); err == nil {
				t.Fatalf("expected error for %s", tc.name)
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
