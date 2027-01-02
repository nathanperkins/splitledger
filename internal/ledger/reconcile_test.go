package ledger

import (
	"testing"
)

func TestFindReconciliationMatchesRankingAndReasons(t *testing.T) {
	baseFP := ExpenseFingerprint("2026-12-10", 4250, "Trader Joe's")
	existing := []ReconcileExisting{
		{
			DuplicateExisting: DuplicateExisting{
				ExpenseID:    "exp-near",
				Payee:        "Trader Joe's",
				ExpenseDate:  "2026-12-10",
				AmountMinor:  4400, // diff 150 <= max(200, 15% of 4400 = 660)
				PaidByUserID: "u1",
			},
			Currency: "USD",
		},
		{
			DuplicateExisting: DuplicateExisting{
				ExpenseID:    "exp-same-amt",
				Payee:        "Corner Market",
				ExpenseDate:  "2026-12-10",
				AmountMinor:  4250,
				PaidByUserID: "u1",
			},
			Currency: "USD",
		},
		{
			DuplicateExisting: DuplicateExisting{
				ExpenseID:    "exp-similar",
				Payee:        "Trader Joe's #102",
				ExpenseDate:  "2026-12-12",
				AmountMinor:  4250,
				PaidByUserID: "u1",
			},
			Currency: "USD",
		},
		{
			DuplicateExisting: DuplicateExisting{
				ExpenseID:         "exp-exact",
				Payee:             "Trader Joe's",
				ExpenseDate:       "2026-12-10",
				AmountMinor:       4250,
				PaidByUserID:      "u1",
				ImportFingerprint: baseFP,
			},
			Currency: "USD",
		},
		{
			DuplicateExisting: DuplicateExisting{
				ExpenseID:    "exp-order",
				Payee:        "Amazon",
				ExpenseDate:  "2026-11-25", // 15 days shifted
				AmountMinor:  1999,         // partial shipment diff
				PaidByUserID: "u1",
			},
			Currency: "USD",
			Metadata: map[string]string{"statement_ref": "  ORD-ABC-123  "},
		},
		{
			DuplicateExisting: DuplicateExisting{
				ExpenseID:    "exp-deleted",
				Payee:        "Trader Joe's",
				ExpenseDate:  "2026-12-10",
				AmountMinor:  4250,
				PaidByUserID: "u1",
				Deleted:      true,
			},
			Currency: "USD",
			Metadata: map[string]string{"order_id": "ORD-ABC-123"},
		},
		{
			DuplicateExisting: DuplicateExisting{
				ExpenseID:    "exp-excluded",
				Payee:        "Trader Joe's",
				ExpenseDate:  "2026-12-10",
				AmountMinor:  4250,
				PaidByUserID: "u1",
			},
			Currency: "USD",
			Metadata: map[string]string{"order_id": "ORD-ABC-123"},
		},
		{
			DuplicateExisting: DuplicateExisting{
				ExpenseID:    "exp-far-near",
				Payee:        "Trader Joe's",
				ExpenseDate:  "2026-12-10",
				AmountMinor:  5200, // diff 950 > max(200, 15% of 5200 = 780)
				PaidByUserID: "u1",
			},
			Currency: "USD",
		},
	}

	got := FindReconciliationMatches(ReconcileCandidate{
		Payee:            "Trader Joe's",
		ExpenseDate:      "2026-12-10",
		AmountMinor:      4250,
		Currency:         "USD",
		GroupCurrency:    "USD",
		Fingerprint:      baseFP,
		OrderID:          "ord-abc-123",
		ExcludeExpenseID: "exp-excluded",
	}, existing, 10)

	want := []struct {
		id      string
		reason  string
		amtDiff int64
	}{
		{"exp-order", DuplicateReasonOrderID, 2251},
		{"exp-exact", DuplicateReasonExactFingerprint, 0},
		{"exp-similar", DuplicateReasonSimilarExpense, 0},
		{"exp-same-amt", DuplicateReasonSameAmountDate, 0},
		{"exp-near", DuplicateReasonNearAmount, -150},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d matches (%+v), want %d", len(got), got, len(want))
	}
	for i, w := range want {
		if got[i].ExpenseID != w.id || got[i].Reason != w.reason || got[i].AmountDiffMinor != w.amtDiff {
			t.Errorf("match[%d] = (%s, %s, diff=%d), want (%s, %s, diff=%d)",
				i, got[i].ExpenseID, got[i].Reason, got[i].AmountDiffMinor, w.id, w.reason, w.amtDiff)
		}
	}

	// Deduplication: exp-exact also matches order_id -> keeps order_id_match only once.
	existingDup := []ReconcileExisting{
		{
			DuplicateExisting: DuplicateExisting{
				ExpenseID:         "exp-both",
				Payee:             "Trader Joe's",
				ExpenseDate:       "2026-12-10",
				AmountMinor:       4250,
				ImportFingerprint: baseFP,
			},
			Currency: "USD",
			Metadata: map[string]string{"external_id": "EXT-9"},
		},
	}
	dedup := FindReconciliationMatches(ReconcileCandidate{
		Payee:         "Trader Joe's",
		ExpenseDate:   "2026-12-10",
		AmountMinor:   4250,
		Currency:      "USD",
		GroupCurrency: "USD",
		Fingerprint:   baseFP,
		ExternalID:    "ext-9",
	}, existingDup, 10)
	if len(dedup) != 1 || dedup[0].Reason != DuplicateReasonOrderID {
		t.Fatalf("expected single order_id_match after dedup, got %+v", dedup)
	}

	// Capping works.
	capped := FindReconciliationMatches(ReconcileCandidate{
		Payee:            "Trader Joe's",
		ExpenseDate:      "2026-12-10",
		AmountMinor:      4250,
		Currency:         "USD",
		GroupCurrency:    "USD",
		Fingerprint:      baseFP,
		OrderID:          "ord-abc-123",
		ExcludeExpenseID: "exp-excluded",
	}, existing, 2)
	if len(capped) != 2 || capped[0].ExpenseID != "exp-order" || capped[1].ExpenseID != "exp-exact" {
		t.Fatalf("unexpected capped matches: %+v", capped)
	}
}

func TestFindReconciliationMatchesForeignCurrencyNoFalseUSDMatch(t *testing.T) {
	existing := []ReconcileExisting{
		{
			DuplicateExisting: DuplicateExisting{
				ExpenseID:   "exp-usd-coincidence",
				Payee:       "Ramen Shop",
				ExpenseDate: "2026-12-10",
				AmountMinor: 1500, // $15.00 USD — must NOT match ¥1500 JPY!
			},
			Currency: "USD",
		},
		{
			DuplicateExisting: DuplicateExisting{
				ExpenseID:   "exp-fx-match",
				Payee:       "Tokyo Ramen",
				ExpenseDate: "2026-12-12", // +2 days within ±3
				AmountMinor: 1005,         // $10.05 USD settled
			},
			Currency:            "USD",
			OriginalAmountMinor: 1500,
			OriginalCurrency:    "jpy",
			HasOriginalAmount:   true,
		},
		{
			DuplicateExisting: DuplicateExisting{
				ExpenseID:   "exp-fx-too-old",
				Payee:       "Tokyo Ramen",
				ExpenseDate: "2026-12-01", // 9 days apart (> 3)
				AmountMinor: 1005,
			},
			Currency:            "USD",
			OriginalAmountMinor: 1500,
			OriginalCurrency:    "JPY",
			HasOriginalAmount:   true,
		},
		{
			DuplicateExisting: DuplicateExisting{
				ExpenseID:   "exp-fx-order",
				Payee:       "JR East",
				ExpenseDate: "2026-11-20", // outside ±3d, matched via order_id
				AmountMinor: 2100,
			},
			Currency:            "USD",
			OriginalAmountMinor: 3000,
			OriginalCurrency:    "JPY",
			HasOriginalAmount:   true,
			Metadata:            map[string]string{"order_id": "JP-777"},
		},
	}

	got := FindReconciliationMatches(ReconcileCandidate{
		Payee:         "Ramen Shop",
		ExpenseDate:   "2026-12-10",
		AmountMinor:   1500,
		Currency:      "JPY",
		GroupCurrency: "USD",
		OrderID:       "jp-777",
	}, existing, 10)

	if len(got) != 2 {
		t.Fatalf("expected 2 matches (order_id + fx_original), got %+v", got)
	}
	if got[0].ExpenseID != "exp-fx-order" || got[0].Reason != DuplicateReasonOrderID || got[0].AmountDiffMinor != -1500 {
		t.Fatalf("unexpected match[0]: %+v", got[0])
	}
	if got[1].ExpenseID != "exp-fx-match" || got[1].Reason != DuplicateReasonFXOriginalMatch || got[1].AmountDiffMinor != 0 {
		t.Fatalf("unexpected match[1]: %+v", got[1])
	}
}

func TestWithinNearAmountToleranceBoundaries(t *testing.T) {
	cases := []struct {
		a, b int64
		want bool
	}{
		{1000, 1000, false}, // exact excluded
		{0, 100, false},     // non-positive excluded
		{500, 700, true},    // diff 200 == floor 200
		{500, 701, false},   // diff 201 > max(200, 15% of 701=105)
		{8500, 10000, true}, // diff 1500 == 15% of 10000
		{8499, 10000, false},
		{10000, 11500, true}, // 1500 <= 1725
	}
	for _, tc := range cases {
		if got := withinNearAmountTolerance(tc.a, tc.b); got != tc.want {
			t.Errorf("withinNearAmountTolerance(%d, %d) = %v, want %v", tc.a, tc.b, got, tc.want)
		}
	}
}

func TestSuggestRefundParentsAndExistingRefunds(t *testing.T) {
	existing := []ReconcileExisting{
		{
			DuplicateExisting: DuplicateExisting{
				ExpenseID:   "p-order-old",
				Payee:       "Other Descriptor",
				ExpenseDate: "2026-08-01", // >60d ago, low overlap, matched via order_id
				AmountMinor: 5000,
			},
			Currency: "USD",
			Metadata: map[string]string{"order_id": "AMZ-100"},
		},
		{
			DuplicateExisting: DuplicateExisting{
				ExpenseID:   "p-merchant",
				Payee:       "Target Store",
				ExpenseDate: "2026-12-01",
				AmountMinor: 4000,
			},
			Currency: "USD",
		},
		{
			DuplicateExisting: DuplicateExisting{
				ExpenseID:   "p-too-small",
				Payee:       "Target Store",
				ExpenseDate: "2026-12-05",
				AmountMinor: 1000,
			},
			Currency: "USD",
		},
		{
			DuplicateExisting: DuplicateExisting{
				ExpenseID:   "p-too-old",
				Payee:       "Target Store",
				ExpenseDate: "2026-09-01", // >60d, no order_id
				AmountMinor: 4000,
			},
			Currency: "USD",
		},
		{
			DuplicateExisting: DuplicateExisting{
				ExpenseID:   "p-deleted",
				Payee:       "Target Store",
				ExpenseDate: "2026-12-05",
				AmountMinor: 4000,
				Deleted:     true,
			},
			Currency: "USD",
		},
	}

	parents := SuggestRefundParents(ReconcileRefundCandidate{
		Payee:       "Target",
		RefundDate:  "2026-12-10",
		AmountMinor: 2500,
		OrderID:     "amz-100",
	}, existing, 5)
	if len(parents) != 2 {
		t.Fatalf("expected 2 refund parents, got %+v", parents)
	}
	if parents[0].ExpenseID != "p-order-old" || parents[0].Reason != RefundParentReasonOrderID {
		t.Fatalf("expected order_id parent first, got %+v", parents[0])
	}
	if parents[1].ExpenseID != "p-merchant" || parents[1].Reason != RefundParentReasonMerchantAmount || parents[1].AmountGap != 1500 {
		t.Fatalf("unexpected second parent: %+v", parents[1])
	}

	refunds := []ExistingRefundForMatch{
		{
			RefundID:         "rf-order",
			ExpenseID:        "p-order-old",
			Description:      "Partial item credit",
			RefundDate:       "2026-12-11",
			AmountMinor:      2500,
			Currency:         "USD",
			ParentPayee:      "Unrelated Name",
			ParentMetadata:   map[string]string{"order_id": "AMZ-100"},
			ReceivedByUserID: "u1",
			ReceivedByName:   "Alex",
			Status:           "confirmed",
			Mode:             "custom",
		},
		{
			RefundID:         "rf-parent-overlap",
			ExpenseID:        "p-merchant",
			Description:      "Returned jacket",
			RefundDate:       "2026-12-09",
			AmountMinor:      2500,
			Currency:         "USD",
			ParentPayee:      "Target Store",
			ReceivedByUserID: "u1",
		},
		{
			RefundID:    "rf-wrong-curr",
			ExpenseID:   "p-merchant",
			Description: "Target return",
			RefundDate:  "2026-12-10",
			AmountMinor: 2500,
			Currency:    "JPY",
		},
		{
			RefundID:    "rf-deleted",
			ExpenseID:   "p-merchant",
			Description: "Target return",
			RefundDate:  "2026-12-10",
			AmountMinor: 2500,
			Currency:    "USD",
			Deleted:     true,
		},
		{
			RefundID:    "rf-too-far",
			ExpenseID:   "p-merchant",
			Description: "Target return",
			RefundDate:  "2026-12-01", // 9 days apart
			AmountMinor: 2500,
			Currency:    "USD",
		},
	}

	rfMatches := FindMatchingExistingRefunds(ReconcileRefundCandidate{
		Payee:       "Target",
		RefundDate:  "2026-12-10",
		AmountMinor: 2500,
		OrderID:     "AMZ-100",
	}, "USD", refunds, 10)
	if len(rfMatches) != 2 {
		t.Fatalf("expected 2 existing refund matches, got %+v", rfMatches)
	}
	if rfMatches[0].RefundID != "rf-order" || rfMatches[0].Reason != DuplicateReasonOrderID {
		t.Fatalf("unexpected rfMatches[0]: %+v", rfMatches[0])
	}
	if rfMatches[1].RefundID != "rf-parent-overlap" || rfMatches[1].Reason != DuplicateReasonSimilarExpense {
		t.Fatalf("unexpected rfMatches[1]: %+v", rfMatches[1])
	}
}

func TestFindMatchingExistingRefundsPendingWindowAndOrderID(t *testing.T) {
	cand := ReconcileRefundCandidate{
		Payee:       "REI Return",
		Description: "REI camping tent",
		RefundDate:  "2026-12-15",
		AmountMinor: 12000,
		OrderID:     "ORD-REI-99",
	}

	refunds := []ExistingRefundForMatch{
		{
			RefundID:    "rf-pend-14",
			ExpenseID:   "e1",
			Description: "REI camping tent return",
			RefundDate:  "2026-12-01", // dayDiff = +14
			AmountMinor: 12000,
			Currency:    "USD",
			Status:      "pending",
			ParentPayee: "REI",
		},
		{
			RefundID:    "rf-pend-60",
			ExpenseID:   "e2",
			Description: "REI camping tent",
			RefundDate:  "2026-10-16", // dayDiff = +60 (inclusive boundary)
			AmountMinor: 12000,
			Currency:    "USD",
			Status:      "pending",
		},
		{
			RefundID:    "rf-pend-61",
			ExpenseID:   "e3",
			Description: "REI camping tent",
			RefundDate:  "2026-10-15", // dayDiff = +61 (excluded)
			AmountMinor: 12000,
			Currency:    "USD",
			Status:      "pending",
		},
		{
			RefundID:    "rf-pend-m3",
			ExpenseID:   "e4",
			Description: "REI camping tent",
			RefundDate:  "2026-12-18", // dayDiff = -3 (inclusive boundary)
			AmountMinor: 12000,
			Currency:    "USD",
			Status:      "pending",
		},
		{
			RefundID:    "rf-pend-m4",
			ExpenseID:   "e5",
			Description: "REI camping tent",
			RefundDate:  "2026-12-19", // dayDiff = -4 (excluded)
			AmountMinor: 12000,
			Currency:    "USD",
			Status:      "pending",
		},
		{
			RefundID:    "rf-conf-10",
			ExpenseID:   "e6",
			Description: "REI camping tent",
			RefundDate:  "2026-12-05", // confirmed, dayDiff = +10 (excluded)
			AmountMinor: 12000,
			Currency:    "USD",
			Status:      "confirmed",
		},
		{
			RefundID:       "rf-order-conf-45",
			ExpenseID:      "e7",
			Description:    "Unrelated label",
			RefundDate:     "2026-10-31", // dayDiff = +45, confirmed, matched via order_id
			AmountMinor:    12000,
			Currency:       "USD",
			Status:         "confirmed",
			ParentMetadata: map[string]string{"order_id": "ord-rei-99"},
		},
		{
			RefundID:       "rf-order-pend-45",
			ExpenseID:      "e8",
			Description:    "Unrelated pending label",
			RefundDate:     "2026-10-31", // dayDiff = +45, pending, matched via order_id
			AmountMinor:    12000,
			Currency:       "USD",
			Status:         "pending",
			ParentMetadata: map[string]string{"order_id": "ORD-REI-99"},
		},
		{
			RefundID:    "rf-pend-wrong-curr",
			ExpenseID:   "e9",
			Description: "REI camping tent",
			RefundDate:  "2026-12-14",
			AmountMinor: 12000,
			Currency:    "JPY",
			Status:      "pending",
		},
		{
			RefundID:    "rf-pend-wrong-amt",
			ExpenseID:   "e10",
			Description: "REI camping tent",
			RefundDate:  "2026-12-14",
			AmountMinor: 11999,
			Currency:    "USD",
			Status:      "pending",
		},
		{
			RefundID:    "rf-pend-deleted",
			ExpenseID:   "e11",
			Description: "REI camping tent",
			RefundDate:  "2026-12-14",
			AmountMinor: 12000,
			Currency:    "USD",
			Status:      "pending",
			Deleted:     true,
		},
		{
			RefundID:    "rf-conf-3-tie",
			ExpenseID:   "e12",
			Description: "REI camping tent",
			RefundDate:  "2026-12-12", // dayDiff = +3 (ties rf-pend-m3 on absInt(dayDiff))
			AmountMinor: 12000,
			Currency:    "USD",
			Status:      "confirmed",
		},
	}

	got := FindMatchingExistingRefunds(cand, "USD", refunds, 20)
	want := []struct {
		id     string
		reason string
		diff   int
	}{
		{"rf-order-pend-45", DuplicateReasonOrderID, 45},
		{"rf-order-conf-45", DuplicateReasonOrderID, 45},
		{"rf-pend-m3", DuplicateReasonPendingRefund, -3},
		{"rf-conf-3-tie", DuplicateReasonSimilarExpense, 3},
		{"rf-pend-14", DuplicateReasonPendingRefund, 14},
		{"rf-pend-60", DuplicateReasonPendingRefund, 60},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d matches (%+v), want %d", len(got), got, len(want))
	}
	for i, w := range want {
		if got[i].RefundID != w.id || got[i].Reason != w.reason || got[i].DayDiff != w.diff {
			t.Errorf("match[%d] = {id:%s reason:%s diff:%d}, want %+v", i, got[i].RefundID, got[i].Reason, got[i].DayDiff, w)
		}
	}
}

func TestMatchRecurringRuleHints(t *testing.T) {
	rules := []RecurringRuleForMatch{
		{
			RuleID:      "r-exact-near-date",
			Payee:       "Netflix",
			AmountMinor: 1599,
			Currency:    "USD",
			Frequency:   RecurringFrequencyMonthly,
			DayOfMonth:  15,
			NextRunDate: "2026-12-15",
			Active:      true,
		},
		{
			RuleID:      "r-near-amt",
			Payee:       "Netflix Streaming",
			AmountMinor: 1699, // diff -100 <= 200
			Currency:    "USD",
			Frequency:   RecurringFrequencyMonthly,
			DayOfMonth:  15,
			NextRunDate: "2026-12-15",
			Active:      true,
		},
		{
			RuleID:      "r-inactive",
			Payee:       "Netflix",
			AmountMinor: 1599,
			Currency:    "USD",
			Frequency:   RecurringFrequencyMonthly,
			DayOfMonth:  15,
			NextRunDate: "2026-12-15",
			Active:      false,
		},
		{
			RuleID:      "r-wrong-curr",
			Payee:       "Netflix",
			AmountMinor: 1599,
			Currency:    "JPY",
			Frequency:   RecurringFrequencyMonthly,
			DayOfMonth:  15,
			NextRunDate: "2026-12-15",
			Active:      true,
		},
		{
			RuleID:      "r-far-date-cadence",
			Payee:       "Netflix",
			AmountMinor: 1599,
			Currency:    "USD",
			Frequency:   RecurringFrequencyMonthly,
			DayOfMonth:  31, // matches Feb 28 clamped
			NextRunDate: "2026-08-31",
			Active:      true,
		},
	}

	hints := MatchRecurringRuleHints(ReconcileCandidate{
		Payee:         "Netflix",
		ExpenseDate:   "2026-12-12", // 3 days before 2026-12-15
		AmountMinor:   1599,
		Currency:      "USD",
		GroupCurrency: "USD",
	}, rules, 3)
	if len(hints) != 2 {
		t.Fatalf("expected 2 recurring hints, got %+v", hints)
	}
	if hints[0].RuleID != "r-exact-near-date" || hints[0].MatchReason != recurringHintReasonExact || hints[0].DayDiff != -3 {
		t.Fatalf("unexpected hints[0]: %+v", hints[0])
	}
	if hints[1].RuleID != "r-near-amt" || hints[1].MatchReason != recurringHintReasonNear || hints[1].AmountDiffMinor != -100 {
		t.Fatalf("unexpected hints[1]: %+v", hints[1])
	}

	// Cadence day-of-month clamping: anchor 31 matches 2026-02-28.
	febHints := MatchRecurringRuleHints(ReconcileCandidate{
		Payee:         "Netflix",
		ExpenseDate:   "2026-02-28",
		AmountMinor:   1599,
		Currency:      "USD",
		GroupCurrency: "USD",
	}, rules, 3)
	foundClamped := false
	for _, h := range febHints {
		if h.RuleID == "r-far-date-cadence" {
			foundClamped = true
		}
	}
	if !foundClamped {
		t.Fatalf("expected anchor-31 monthly rule to match 2026-02-28, got %+v", febHints)
	}
}

func TestMatchRecurringRuleHintsCadencePrecision(t *testing.T) {
	rules := []RecurringRuleForMatch{
		{
			RuleID:      "weekly-mon",
			Payee:       "Cleaning Service",
			AmountMinor: 8000,
			Currency:    "USD",
			Frequency:   RecurringFrequencyWeekly,
			NextRunDate: "2026-12-07", // Monday
			Active:      true,
		},
		{
			RuleID:        "biweekly-mon",
			Payee:         "Lawn Care",
			AmountMinor:   6000,
			Currency:      "USD",
			Frequency:     RecurringFrequencyCustom,
			IntervalCount: 2,
			IntervalUnit:  RecurringIntervalUnitWeeks,
			NextRunDate:   "2026-12-07", // Monday
			Active:        true,
		},
		{
			RuleID:        "quarterly-15",
			Payee:         "Water Utility",
			AmountMinor:   9000,
			Currency:      "USD",
			Frequency:     RecurringFrequencyCustom,
			IntervalCount: 3,
			IntervalUnit:  RecurringIntervalUnitMonths,
			DayOfMonth:    15,
			NextRunDate:   "2026-12-15",
			Active:        true,
		},
		{
			RuleID:        "semiannual-ins",
			Payee:         "Goose Insurance",
			AmountMinor:   245868,
			Currency:      "USD",
			Frequency:     RecurringFrequencyCustom,
			IntervalCount: 6,
			IntervalUnit:  RecurringIntervalUnitMonths,
			DayOfMonth:    15,
			NextRunDate:   "2026-11-15",
			Active:        true,
		},
		{
			RuleID:        "every-10-days",
			Payee:         "Filter Refill",
			AmountMinor:   1500,
			Currency:      "USD",
			Frequency:     RecurringFrequencyCustom,
			IntervalCount: 10,
			IntervalUnit:  RecurringIntervalUnitDays,
			NextRunDate:   "2026-12-01",
			Active:        true,
		},
		{
			RuleID:      "yearly-leap",
			Payee:       "Domain Renewal",
			AmountMinor: 1200,
			Currency:    "USD",
			Frequency:   RecurringFrequencyYearly,
			DayOfMonth:  29,
			NextRunDate: "2024-02-29",
			Active:      true,
		},
		{
			RuleID:        "biennial-cert",
			Payee:         "Cert Renewal",
			AmountMinor:   5000,
			Currency:      "USD",
			Frequency:     RecurringFrequencyCustom,
			IntervalCount: 2,
			IntervalUnit:  RecurringIntervalUnitYears,
			DayOfMonth:    10,
			NextRunDate:   "2024-05-10",
			Active:        true,
		},
	}

	// Weekly matches 21 days later (same weekday), while biweekly MUST NOT match 21 days later (off-week).
	if got := MatchRecurringRuleHints(ReconcileCandidate{
		Payee: "Cleaning Service", ExpenseDate: "2026-12-28", AmountMinor: 8000, Currency: "USD", GroupCurrency: "USD",
	}, rules, 3); len(got) != 1 || got[0].RuleID != "weekly-mon" {
		t.Fatalf("weekly expected match 21d later, got %+v", got)
	}
	if got := MatchRecurringRuleHints(ReconcileCandidate{
		Payee: "Lawn Care", ExpenseDate: "2026-12-28", AmountMinor: 6000, Currency: "USD", GroupCurrency: "USD",
	}, rules, 3); len(got) != 0 {
		t.Fatalf("biweekly off-week (21d) must not match, got %+v", got)
	}
	if got := MatchRecurringRuleHints(ReconcileCandidate{
		Payee: "Lawn Care", ExpenseDate: "2027-01-04", AmountMinor: 6000, Currency: "USD", GroupCurrency: "USD",
	}, rules, 3); len(got) != 1 || got[0].RuleID != "biweekly-mon" || got[0].Frequency != RecurringFrequencyCustom || got[0].IntervalCount != 2 || got[0].IntervalUnit != RecurringIntervalUnitWeeks {
		t.Fatalf("biweekly on-week (28d) expected match with cadence metadata, got %+v", got)
	}

	// Quarterly off-month (Jan 15) must NOT match; on-month (Sep 15 / Mar 15) matches.
	if got := MatchRecurringRuleHints(ReconcileCandidate{
		Payee: "Water Utility", ExpenseDate: "2027-01-15", AmountMinor: 9000, Currency: "USD", GroupCurrency: "USD",
	}, rules, 3); len(got) != 0 {
		t.Fatalf("quarterly off-month must not match, got %+v", got)
	}
	if got := MatchRecurringRuleHints(ReconcileCandidate{
		Payee: "Water Utility", ExpenseDate: "2026-09-15", AmountMinor: 9000, Currency: "USD", GroupCurrency: "USD",
	}, rules, 3); len(got) != 1 || got[0].RuleID != "quarterly-15" {
		t.Fatalf("quarterly on-month (-3m) expected match, got %+v", got)
	}
	if got := MatchRecurringRuleHints(ReconcileCandidate{
		Payee: "Water Utility", ExpenseDate: "2027-03-15", AmountMinor: 9000, Currency: "USD", GroupCurrency: "USD",
	}, rules, 3); len(got) != 1 || got[0].RuleID != "quarterly-15" {
		t.Fatalf("quarterly on-month (+3m) expected match, got %+v", got)
	}

	// Semi-annual (6 months): matches +6m (2027-05-15) and -6m (2026-05-15), not +3m (2027-02-15).
	if got := MatchRecurringRuleHints(ReconcileCandidate{
		Payee: "Goose Insurance", ExpenseDate: "2027-05-15", AmountMinor: 245868, Currency: "USD", GroupCurrency: "USD",
	}, rules, 3); len(got) != 1 || got[0].RuleID != "semiannual-ins" || got[0].IntervalCount != 6 || got[0].IntervalUnit != RecurringIntervalUnitMonths {
		t.Fatalf("semiannual (+6m) expected match, got %+v", got)
	}
	if got := MatchRecurringRuleHints(ReconcileCandidate{
		Payee: "Goose Insurance", ExpenseDate: "2027-02-15", AmountMinor: 245868, Currency: "USD", GroupCurrency: "USD",
	}, rules, 3); len(got) != 0 {
		t.Fatalf("semiannual (+3m) must not match, got %+v", got)
	}

	// Custom 10-day interval: matches +20d, not +15d.
	if got := MatchRecurringRuleHints(ReconcileCandidate{
		Payee: "Filter Refill", ExpenseDate: "2026-12-21", AmountMinor: 1500, Currency: "USD", GroupCurrency: "USD",
	}, rules, 3); len(got) != 1 || got[0].RuleID != "every-10-days" {
		t.Fatalf("10-day (+20d) expected match, got %+v", got)
	}
	if got := MatchRecurringRuleHints(ReconcileCandidate{
		Payee: "Filter Refill", ExpenseDate: "2026-12-16", AmountMinor: 1500, Currency: "USD", GroupCurrency: "USD",
	}, rules, 3); len(got) != 0 {
		t.Fatalf("10-day (+15d) must not match, got %+v", got)
	}

	// Yearly leap-day anchor 29 matches Feb 28 in non-leap year 2026 and does NOT match Mar 29.
	if got := MatchRecurringRuleHints(ReconcileCandidate{
		Payee: "Domain Renewal", ExpenseDate: "2026-02-28", AmountMinor: 1200, Currency: "USD", GroupCurrency: "USD",
	}, rules, 3); len(got) != 1 || got[0].RuleID != "yearly-leap" {
		t.Fatalf("yearly leap-day clamping expected match on 2026-02-28, got %+v", got)
	}
	if got := MatchRecurringRuleHints(ReconcileCandidate{
		Payee: "Domain Renewal", ExpenseDate: "2026-03-29", AmountMinor: 1200, Currency: "USD", GroupCurrency: "USD",
	}, rules, 3); len(got) != 0 {
		t.Fatalf("yearly wrong month must not match, got %+v", got)
	}

	// Custom 2-year interval: matches 2026-05-10, not 2025-05-10.
	if got := MatchRecurringRuleHints(ReconcileCandidate{
		Payee: "Cert Renewal", ExpenseDate: "2026-05-10", AmountMinor: 5000, Currency: "USD", GroupCurrency: "USD",
	}, rules, 3); len(got) != 1 || got[0].RuleID != "biennial-cert" {
		t.Fatalf("2-year on-cycle expected match, got %+v", got)
	}
	if got := MatchRecurringRuleHints(ReconcileCandidate{
		Payee: "Cert Renewal", ExpenseDate: "2025-05-10", AmountMinor: 5000, Currency: "USD", GroupCurrency: "USD",
	}, rules, 3); len(got) != 0 {
		t.Fatalf("2-year off-cycle must not match, got %+v", got)
	}
}

func TestReconcileEdgeCasesToleranceCrossCurrencyAndCaps(t *testing.T) {
	// Near-amount floor-to-15% crossover (1333 -> 199, 1334 -> 200, 1340 -> 201) + huge int64 (no overflow).
	const big int64 = 1_000_000_000_000_000_000
	cases := []struct {
		a, b int64
		want bool
	}{
		{1133, 1333, true},  // diff 200 <= floor 200 (15% of 1333 = 199)
		{1132, 1333, false}, // diff 201 > 200
		{1134, 1334, true},  // diff 200 == 15% of 1334
		{1139, 1340, true},  // diff 201 == 15% of 1340
		{1138, 1340, false}, // diff 202 > 201
		{big - 1000, big, true},
		{big - (big / 5), big, false}, // 20% > 15%
	}
	for _, tc := range cases {
		if got := withinNearAmountTolerance(tc.a, tc.b); got != tc.want {
			t.Errorf("withinNearAmountTolerance(%d, %d) = %v, want %v", tc.a, tc.b, got, tc.want)
		}
	}

	// Cross-currency order_id_match with no matching OriginalCurrency yields AmountDiffMinor == 0.
	cross := FindReconciliationMatches(ReconcileCandidate{
		Payee:         "Hotel",
		ExpenseDate:   "2026-12-10",
		AmountMinor:   15000,
		Currency:      "JPY",
		GroupCurrency: "USD",
		OrderID:       "CROSS-1",
	}, []ReconcileExisting{
		{
			DuplicateExisting: DuplicateExisting{
				ExpenseID:   "exp-usd-only",
				Payee:       "Hotel",
				ExpenseDate: "2026-12-01",
				AmountMinor: 10000,
			},
			Currency: "USD",
			Metadata: map[string]string{"order_id": "cross-1"},
		},
	}, 5)
	if len(cross) != 1 || cross[0].Reason != DuplicateReasonOrderID || cross[0].AmountDiffMinor != 0 {
		t.Fatalf("expected cross-currency order_id_match with AmountDiffMinor=0, got %+v", cross)
	}

	// maxResults capping for SuggestRefundParents and FindMatchingExistingRefunds.
	manyParents := []ReconcileExisting{
		{DuplicateExisting: DuplicateExisting{ExpenseID: "p1", Payee: "Target", ExpenseDate: "2026-12-10", AmountMinor: 5000}, Currency: "USD"},
		{DuplicateExisting: DuplicateExisting{ExpenseID: "p2", Payee: "Target", ExpenseDate: "2026-12-09", AmountMinor: 5000}, Currency: "USD"},
		{DuplicateExisting: DuplicateExisting{ExpenseID: "p3", Payee: "Target", ExpenseDate: "2026-12-08", AmountMinor: 5000}, Currency: "USD"},
	}
	if got := SuggestRefundParents(ReconcileRefundCandidate{Payee: "Target", RefundDate: "2026-12-10", AmountMinor: 1000}, manyParents, 2); len(got) != 2 {
		t.Fatalf("SuggestRefundParents cap=2 returned %d items", len(got))
	}

	manyRefunds := []ExistingRefundForMatch{
		{RefundID: "r1", ExpenseID: "p1", Description: "Target refund", RefundDate: "2026-12-10", AmountMinor: 1000, Currency: "USD"},
		{RefundID: "r2", ExpenseID: "p2", Description: "Target refund", RefundDate: "2026-12-10", AmountMinor: 1000, Currency: "USD"},
		{RefundID: "r3", ExpenseID: "p3", Description: "Target refund", RefundDate: "2026-12-10", AmountMinor: 1000, Currency: "USD"},
	}
	if got := FindMatchingExistingRefunds(ReconcileRefundCandidate{Payee: "Target", RefundDate: "2026-12-10", AmountMinor: 1000}, "USD", manyRefunds, 2); len(got) != 2 {
		t.Fatalf("FindMatchingExistingRefunds cap=2 returned %d items", len(got))
	}
}
