package ledger

import (
	"crypto/sha256"
	"encoding/hex"
	"math"
	"reflect"
	"testing"
)

func TestNormalizeMerchantForMatch(t *testing.T) {
	tests := []struct {
		in   string
		want string
	}{
		{"COSTCO WHSE #0421", "costco wholesale"},
		{"Costco Wholesale Run", "costco wholesale run"},
		{"POS DEBIT CARD PURCHASE COSTCO WHSE #0421", "costco wholesale"},
		{"#1 POS Costco", "costco"},
		{"SQ *Blue Bottle", "blue bottle"},
		{"TST* Ramen Nagi", "ramen nagi"},
		{"PAYPAL *WHOLEFDS MKT #102", "whole foods market"},
		{"AMZN MKTP US*2F9A1B", "amazon 2f9a1b"},
		{"AMZN MKTP US*AB12CD", "amazon ab12cd"},
		{"AMZN MKTP US Whole Foods", "whole foods"},
		{"AMZN MKTP US", "amazon"},
		{"CHECKCARD Target Store #12", "target"},
		{"DEBIT CARD Safeway Store 42", "safeway"},
		{"Debit Cardigans", "debit cardigans"},
		{"Checkcardboard", "checkcardboard"},
		{"PURCHASE AMZN Marketplace", "amazon marketplace"},
		{"ACH PG&E", "pg e"},
		{"TJ's #142", "trader joe"},
		{"Trader Joe's", "trader joe"},
		{"Trader Joes Market", "trader joe market"},
		{"MKTP Goods", "marketplace goods"},
		{"Café Blue #7", "café blue"},
		{"東京ラーメン #12", "東京ラーメン"},
		{"   ", ""},
		{"### 1234", ""},
	}
	for _, tc := range tests {
		if got := NormalizeMerchantForMatch(tc.in); got != tc.want {
			t.Errorf("NormalizeMerchantForMatch(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	// Idempotence check across tricky inputs.
	for _, in := range []string{"#1 POS Costco", "POS DEBIT CARD PURCHASE COSTCO WHSE #0421", "AMZN MKTP US*2F9A1B", "AMZN MKTP US Whole Foods", "Debit Cardigans"} {
		once := NormalizeMerchantForMatch(in)
		twice := NormalizeMerchantForMatch(once)
		if twice != once {
			t.Errorf("NormalizeMerchantForMatch not idempotent for %q: once=%q twice=%q", in, once, twice)
		}
	}
}

func TestExpenseFingerprint(t *testing.T) {
	got := ExpenseFingerprint("2026-12-20", 14200, "COSTCO WHSE #0421")
	sum := sha256.Sum256([]byte("2026-12-20|14200|costco wholesale"))
	want := hex.EncodeToString(sum[:])
	if got != want {
		t.Fatalf("ExpenseFingerprint() = %q, want %q", got, want)
	}
	if len(got) != 64 {
		t.Fatalf("expected 64-char lowercase hex SHA-256, got len %d", len(got))
	}

	other := ExpenseFingerprint("2026-12-20", 14200, "POS Costco Wholesale #999")
	if other != got {
		t.Fatalf("expected equivalent normalized merchants to produce same fingerprint: %q != %q", other, got)
	}
	diffAmt := ExpenseFingerprint("2026-12-20", 14201, "COSTCO WHSE #0421")
	if diffAmt == got {
		t.Fatalf("expected different amounts to produce different fingerprints")
	}

	// Empty normalized merchants return "" so punctuation-only entries never collide.
	for _, empty := range []string{"", "   ", "### 1234", "---"} {
		if fp := ExpenseFingerprint("2026-12-20", 500, empty); fp != "" {
			t.Errorf("ExpenseFingerprint(%q) = %q, want empty string", empty, fp)
		}
	}
}

func TestTokenOverlapCoefficient(t *testing.T) {
	tests := []struct {
		a, b string
		want float64
	}{
		{"COSTCO WHSE #0421", "Costco Wholesale Run", 1.0},
		{"Trader Joe's", "TJ's #102", 1.0},
		{"AMZN MKTP US*2F9A1B", "Amazon Order", 0.5},
		{"AMZN MKTP US Whole Foods", "Whole Foods Market", 1.0},
		{"The Diner", "The Plumber", 0.0},
		{"Acme Inc", "Beta Inc", 0.0},
		{"The A", "The B", 0.5}, // falls back to raw tokens when filtering empties both sides
		{"", "Costco", 0.0},
		{"###", "Costco", 0.0},
		{"Blue Bottle Coffee", "Blue Mountain Hike", 1.0 / 3.0},
		{"Alpha Beta Gamma Delta Epsilon", "Alpha Beta Zeta Eta Theta Iota", 0.4}, // exact 2/5 = 0.4 boundary
		{"Alpha Beta Gamma Delta Epsilon Zeta", "Alpha Beta Eta Theta Iota Kappa", 2.0 / 6.0},
		{"Whole Foods Market", "Whole Foods Groceries", 2.0 / 3.0},
		{"Coffee Shop", "Coffee Shop Coffee", 1.0},
		{"東京ラーメン", "東京ラーメン #99", 1.0},
	}
	for _, tc := range tests {
		got := TokenOverlapCoefficient(tc.a, tc.b)
		if math.Abs(got-tc.want) > 1e-9 {
			t.Errorf("TokenOverlapCoefficient(%q, %q) = %.6f, want %.6f", tc.a, tc.b, got, tc.want)
		}
	}
}

func TestFindPossibleDuplicates(t *testing.T) {
	costcoFP := ExpenseFingerprint("2026-12-20", 14200, "Costco Wholesale")
	existing := []DuplicateExisting{
		{
			ExpenseID:         "exp-exact",
			Description:       "Costco Wholesale",
			ExpenseDate:       "2026-12-20",
			AmountMinor:       14200,
			PaidByUserID:      "u-alex",
			PaidByName:        "Alex",
			ImportFingerprint: costcoFP,
		},
		{
			ExpenseID:    "exp-d1",
			Description:  "Costco Wholesale Run",
			ExpenseDate:  "2026-12-19",
			AmountMinor:  14200,
			PaidByUserID: "u-sam",
			PaidByName:   "Sam",
		},
		{
			ExpenseID:    "exp-d3-plus",
			Description:  "COSTCO WHSE #10",
			ExpenseDate:  "2026-12-23",
			AmountMinor:  14200,
			PaidByUserID: "u-alex",
			PaidByName:   "Alex",
		},
		{
			ExpenseID:    "exp-d3-minus",
			Description:  "COSTCO WHSE #11",
			ExpenseDate:  "2026-12-17",
			AmountMinor:  14200,
			PaidByUserID: "u-alex",
			PaidByName:   "Alex",
		},
		{
			ExpenseID:    "exp-d4-out",
			Description:  "COSTCO WHSE #12",
			ExpenseDate:  "2026-12-24",
			AmountMinor:  14200,
			PaidByUserID: "u-alex",
			PaidByName:   "Alex",
		},
		{
			ExpenseID:    "exp-d4-before",
			Description:  "COSTCO WHSE #13",
			ExpenseDate:  "2026-12-16",
			AmountMinor:  14200,
			PaidByUserID: "u-alex",
			PaidByName:   "Alex",
		},
		{
			ExpenseID:    "exp-diff-amt",
			Description:  "Costco Wholesale",
			ExpenseDate:  "2026-12-20",
			AmountMinor:  14201,
			PaidByUserID: "u-alex",
			PaidByName:   "Alex",
		},
		{
			ExpenseID:         "exp-deleted",
			Description:       "Costco Wholesale",
			ExpenseDate:       "2026-12-20",
			AmountMinor:       14200,
			PaidByUserID:      "u-alex",
			PaidByName:        "Alex",
			ImportFingerprint: costcoFP,
			Deleted:           true,
		},
		{
			ExpenseID:    "exp-low-overlap",
			Description:  "Blue Mountain Hike Club",
			ExpenseDate:  "2026-12-20",
			AmountMinor:  14200,
			PaidByUserID: "u-alex",
			PaidByName:   "Alex",
		},
	}

	t.Run("exact fingerprint, ±3 window, deleted excluded, deterministic sort", func(t *testing.T) {
		matches := FindPossibleDuplicates(DuplicateCandidate{
			Description: "POS COSTCO WHSE #0421",
			ExpenseDate: "2026-12-20",
			AmountMinor: 14200,
		}, existing)
		wantIDs := []string{"exp-exact", "exp-d1", "exp-d3-plus", "exp-d3-minus", "exp-low-overlap"}
		gotIDs := make([]string, len(matches))
		for i, m := range matches {
			gotIDs[i] = m.ExpenseID
		}
		if !reflect.DeepEqual(gotIDs, wantIDs) {
			t.Fatalf("got IDs %v, want %v (matches=%+v)", gotIDs, wantIDs, matches)
		}
		if matches[0].Reason != DuplicateReasonExactFingerprint {
			t.Fatalf("first match reason = %q, want %q", matches[0].Reason, DuplicateReasonExactFingerprint)
		}
		if matches[1].Reason != DuplicateReasonSimilarExpense || matches[1].DayDiff != 1 {
			t.Fatalf("second match = %+v, want similar_expense with dayDiff=1", matches[1])
		}
		if matches[2].DayDiff != -3 || matches[3].DayDiff != 3 {
			t.Fatalf("±3 day diffs = (%d, %d), want (-3, 3)", matches[2].DayDiff, matches[3].DayDiff)
		}
		if matches[4].Reason != DuplicateReasonSameAmountDate || matches[4].DayDiff != 0 {
			t.Fatalf("fifth match = %+v, want same_amount_date with dayDiff=0", matches[4])
		}
	})

	t.Run("3-tier ranking prioritizes reason tier over closer date", func(t *testing.T) {
		costcoExactFP := ExpenseFingerprint("2026-12-20", 5619, "Trader Joe's")
		ranked := []DuplicateExisting{
			{ExpenseID: "tier2-same-day", Description: "Groceries for dinner", ExpenseDate: "2026-12-20", AmountMinor: 5619},
			{ExpenseID: "tier1-3d-away", Description: "TJ's Market", ExpenseDate: "2026-12-17", AmountMinor: 5619},
			{ExpenseID: "tier1-1d-away", Description: "Trader Joe's Market", ExpenseDate: "2026-12-21", AmountMinor: 5619},
			{ExpenseID: "tier0-exact", Description: "Trader Joe's", ExpenseDate: "2026-12-20", AmountMinor: 5619, ImportFingerprint: costcoExactFP},
			{ExpenseID: "tier2-1d-away", Description: "Unrelated Hardware Store", ExpenseDate: "2026-12-21", AmountMinor: 5619},
			{ExpenseID: "out-4d", Description: "Unrelated Too Far", ExpenseDate: "2026-12-24", AmountMinor: 5619},
			{ExpenseID: "diff-amt", Description: "Trader Joe's", ExpenseDate: "2026-12-20", AmountMinor: 5620},
		}
		matches := FindPossibleDuplicates(DuplicateCandidate{
			Description: "Trader Joe's",
			ExpenseDate: "2026-12-20",
			AmountMinor: 5619,
		}, ranked)
		wantIDs := []string{"tier0-exact", "tier1-1d-away", "tier1-3d-away", "tier2-same-day", "tier2-1d-away"}
		gotIDs := make([]string, len(matches))
		for i, m := range matches {
			gotIDs[i] = m.ExpenseID
		}
		if !reflect.DeepEqual(gotIDs, wantIDs) {
			t.Fatalf("ranked IDs = %v, want %v (matches=%+v)", gotIDs, wantIDs, matches)
		}
		wantReasons := []string{
			DuplicateReasonExactFingerprint,
			DuplicateReasonSimilarExpense,
			DuplicateReasonSimilarExpense,
			DuplicateReasonSameAmountDate,
			DuplicateReasonSameAmountDate,
		}
		for i, wantReason := range wantReasons {
			if matches[i].Reason != wantReason {
				t.Fatalf("matches[%d].Reason = %q, want %q", i, matches[i].Reason, wantReason)
			}
		}
	})

	t.Run("exact 0.4 overlap boundary classifies as similar_expense while 2/6 falls back to same_amount_date", func(t *testing.T) {
		boundary := []DuplicateExisting{
			{ExpenseID: "eq-04", Description: "Alpha Beta Zeta Eta Theta Iota", ExpenseDate: "2026-12-20", AmountMinor: 1000},
		}
		matchesEq := FindPossibleDuplicates(DuplicateCandidate{
			Description: "Alpha Beta Gamma Delta Epsilon",
			ExpenseDate: "2026-12-20",
			AmountMinor: 1000,
		}, boundary)
		if len(matchesEq) != 1 || matchesEq[0].ExpenseID != "eq-04" || matchesEq[0].Reason != DuplicateReasonSimilarExpense {
			t.Fatalf("expected eq-04 as similar_expense at 2/5=0.4 overlap, got %+v", matchesEq)
		}

		matchesBelow := FindPossibleDuplicates(DuplicateCandidate{
			Description: "Alpha Beta Gamma Delta Epsilon Kappa",
			ExpenseDate: "2026-12-20",
			AmountMinor: 1000,
		}, boundary)
		if len(matchesBelow) != 1 || matchesBelow[0].ExpenseID != "eq-04" || matchesBelow[0].Reason != DuplicateReasonSameAmountDate {
			t.Fatalf("expected eq-04 as same_amount_date at 2/6=0.333 overlap, got %+v", matchesBelow)
		}
	})

	t.Run("empty normalized merchant never collides on exact_fingerprint", func(t *testing.T) {
		emptyExisting := []DuplicateExisting{
			{ExpenseID: "empty-1", Description: "### 123", ExpenseDate: "2026-12-20", AmountMinor: 500, ImportFingerprint: ""},
		}
		matches := FindPossibleDuplicates(DuplicateCandidate{
			Description: "---",
			ExpenseDate: "2026-12-20",
			AmountMinor: 500,
		}, emptyExisting)
		if len(matches) != 1 || matches[0].Reason != DuplicateReasonSameAmountDate {
			t.Fatalf("expected same_amount_date (not exact_fingerprint) for empty normalized merchant, got %+v", matches)
		}
	})

	t.Run("exclude expense ID", func(t *testing.T) {
		matches := FindPossibleDuplicates(DuplicateCandidate{
			Description:      "POS COSTCO WHSE #0421",
			ExpenseDate:      "2026-12-20",
			AmountMinor:      14200,
			ExcludeExpenseID: "exp-exact",
		}, existing)
		for _, m := range matches {
			if m.ExpenseID == "exp-exact" {
				t.Fatalf("expected exp-exact to be excluded")
			}
		}
	})

	t.Run("invalid and empty dates handled safely without panic", func(t *testing.T) {
		matches := FindPossibleDuplicates(DuplicateCandidate{
			Description: "Costco",
			ExpenseDate: "not-a-date",
			AmountMinor: 14200,
		}, existing)
		if len(matches) != 0 {
			t.Fatalf("expected 0 matches for invalid candidate date, got %+v", matches)
		}

		// Explicit fingerprint still matches even when dates are empty.
		matchesFP := FindPossibleDuplicates(DuplicateCandidate{
			Description: "Costco",
			ExpenseDate: "",
			AmountMinor: 14200,
			Fingerprint: costcoFP,
		}, existing)
		if len(matchesFP) != 1 || matchesFP[0].ExpenseID != "exp-exact" {
			t.Fatalf("expected exact fingerprint match with empty date, got %+v", matchesFP)
		}

		// Invalid existing date is ignored without panic.
		badExisting := []DuplicateExisting{{
			ExpenseID:   "bad-date",
			Description: "Costco",
			ExpenseDate: "2026-99-99",
			AmountMinor: 14200,
		}}
		if got := FindPossibleDuplicates(DuplicateCandidate{
			Description: "Costco",
			ExpenseDate: "2026-12-20",
			AmountMinor: 14200,
		}, badExisting); len(got) != 0 {
			t.Fatalf("expected 0 matches against invalid existing date, got %+v", got)
		}
	})

	t.Run("deterministic tie-breaking by overlap then newest date then ascending ID", func(t *testing.T) {
		tied := []DuplicateExisting{
			{ExpenseID: "b", Description: "Costco Wholesale", ExpenseDate: "2026-12-20", AmountMinor: 5000},
			{ExpenseID: "a", Description: "Costco Wholesale", ExpenseDate: "2026-12-20", AmountMinor: 5000},
			{ExpenseID: "c", Description: "Costco Other Stuff", ExpenseDate: "2026-12-20", AmountMinor: 5000},
		}
		matches := FindPossibleDuplicates(DuplicateCandidate{
			Description: "Costco Wholesale",
			ExpenseDate: "2026-12-20",
			AmountMinor: 5000,
		}, tied)
		want := []string{"a", "b", "c"}
		got := []string{matches[0].ExpenseID, matches[1].ExpenseID, matches[2].ExpenseID}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("tie-break order = %v, want %v", got, want)
		}
	})
}

func TestSuggestRefundParent(t *testing.T) {
	existing := []DuplicateExisting{
		{ExpenseID: "too-old", Description: "Amazon Order", ExpenseDate: "2026-10-20", AmountMinor: 10000},
		{ExpenseID: "edge-60", Description: "Amazon Order", ExpenseDate: "2026-10-21", AmountMinor: 10000},
		{ExpenseID: "edge-minus-3", Description: "Amazon Order", ExpenseDate: "2026-12-23", AmountMinor: 10000},
		{ExpenseID: "too-future", Description: "Amazon Order", ExpenseDate: "2026-12-24", AmountMinor: 10000},
		{ExpenseID: "too-small", Description: "Amazon Order", ExpenseDate: "2026-12-19", AmountMinor: 2499},
		{ExpenseID: "deleted", Description: "Amazon Order", ExpenseDate: "2026-12-20", AmountMinor: 2500, Deleted: true},
		{ExpenseID: "wider-gap", Description: "Amazon Order", ExpenseDate: "2026-12-20", AmountMinor: 8000},
		{ExpenseID: "lower-overlap", Description: "AMZN Order Supplies", ExpenseDate: "2026-12-19", AmountMinor: 2500},
		{ExpenseID: "best-match", Description: "AMZN Order", ExpenseDate: "2026-12-18", AmountMinor: 2500},
	}

	got := SuggestRefundParent(RefundCandidate{
		Description: "AMZN MKTP Order",
		RefundDate:  "2026-12-20",
		AmountMinor: 2500,
	}, existing)
	if got == nil {
		t.Fatalf("expected refund parent match, got nil")
	}
	if got.ExpenseID != "best-match" {
		t.Fatalf("got parent %q, want best-match (match=%+v)", got.ExpenseID, got)
	}
	if got.DayDiff != 2 || got.AmountGap != 0 {
		t.Fatalf("unexpected match metrics: %+v", got)
	}

	// Tie-break prefers past purchase (+2) over future date (-2) at equal |dayDiff|.
	pastVsFuture := []DuplicateExisting{
		{ExpenseID: "future", Description: "Amazon Order", ExpenseDate: "2026-12-22", AmountMinor: 5000},
		{ExpenseID: "past", Description: "Amazon Order", ExpenseDate: "2026-12-18", AmountMinor: 5000},
	}
	if gotPF := SuggestRefundParent(RefundCandidate{
		Description: "Amazon Order",
		RefundDate:  "2026-12-20",
		AmountMinor: 5000,
	}, pastVsFuture); gotPF == nil || gotPF.ExpenseID != "past" {
		t.Fatalf("expected past purchase to win equal |dayDiff| tie-break, got %+v", gotPF)
	}

	// Verify exact window boundaries (-3 and +60 included, -4 and +61 excluded).
	boundaryOnly := existing[:4]
	gotBoundary := SuggestRefundParent(RefundCandidate{
		Description: "Amazon Order",
		RefundDate:  "2026-12-20",
		AmountMinor: 5000,
	}, boundaryOnly)
	if gotBoundary == nil || gotBoundary.ExpenseID != "edge-minus-3" {
		t.Fatalf("expected edge-minus-3 to win boundary tie-break, got %+v", gotBoundary)
	}

	tooOldOnly := []DuplicateExisting{existing[0]}
	if got := SuggestRefundParent(RefundCandidate{
		Description: "Amazon Order",
		RefundDate:  "2026-12-20",
		AmountMinor: 5000,
	}, tooOldOnly); got != nil {
		t.Fatalf("expected nil for +61 day old expense, got %+v", got)
	}

	edge60Only := []DuplicateExisting{existing[1]}
	if got := SuggestRefundParent(RefundCandidate{
		Description: "Amazon Order",
		RefundDate:  "2026-12-20",
		AmountMinor: 5000,
	}, edge60Only); got == nil || got.ExpenseID != "edge-60" {
		t.Fatalf("expected edge-60 to match at +60 days, got %+v", got)
	}

	tooFutureOnly := []DuplicateExisting{existing[3]}
	if got := SuggestRefundParent(RefundCandidate{
		Description: "Amazon Order",
		RefundDate:  "2026-12-20",
		AmountMinor: 5000,
	}, tooFutureOnly); got != nil {
		t.Fatalf("expected nil for -4 day future expense, got %+v", got)
	}

	// Invalid inputs fail safely.
	if got := SuggestRefundParent(RefundCandidate{Description: "Amazon", RefundDate: "bad", AmountMinor: 100}, existing); got != nil {
		t.Fatalf("expected nil for invalid date")
	}
	if got := SuggestRefundParent(RefundCandidate{Description: "Amazon", RefundDate: "2026-12-20", AmountMinor: 0}, existing); got != nil {
		t.Fatalf("expected nil for zero amount")
	}
}

func TestSuggestTagsOverlapFallback(t *testing.T) {
	history := map[string][]string{
		"Costco Wholesale Run": {"groceries", "bulk"},
		"A Coffee Shop":        {"coffee"},
		"Target Household":     {"household"},
	}

	tags, icon := SuggestTags("COSTCO WHSE #0421", history)
	if !reflect.DeepEqual(tags, []string{"groceries", "bulk"}) {
		t.Fatalf("COSTCO WHSE #0421 tags = %v, want [groceries bulk]", tags)
	}
	if icon != "🛒" {
		t.Fatalf("icon = %q, want 🛒", icon)
	}

	// Single-char/stopword overlap ("a") must not inherit unrelated tags.
	unrelatedTags, _ := SuggestTags("A Dentist", history)
	if len(unrelatedTags) != 0 {
		t.Fatalf("expected no inherited tags for unrelated merchant sharing only stopword, got %v", unrelatedTags)
	}

	// Single shared token must not override keyword rules for broader merchant names.
	targetTags, _ := SuggestTags("Target", history)
	if !reflect.DeepEqual(targetTags, []string{"groceries"}) {
		t.Fatalf("Target tags = %v, want [groceries] (keyword rule, not Target Household)", targetTags)
	}

	// Exact normalized match after prefix stripping inherits in both directions.
	exactNormTags, _ := SuggestTags("SQ *Target #10", map[string][]string{"Target": {"essentials"}})
	if !reflect.DeepEqual(exactNormTags, []string{"essentials"}) {
		t.Fatalf("SQ *Target #10 tags = %v, want [essentials]", exactNormTags)
	}
	reverseTags, _ := SuggestTags("Target", map[string][]string{"SQ *Target #10": {"essentials"}})
	if !reflect.DeepEqual(reverseTags, []string{"essentials"}) {
		t.Fatalf("Target tags from SQ *Target #10 history = %v, want [essentials]", reverseTags)
	}
}
