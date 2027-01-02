package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
)

func assertSpendingSlicesConserved(t *testing.T, label string, s SpendingSummaryDTO) {
	t.Helper()
	if s.SharedVsPersonal == nil {
		t.Fatalf("%s: expected non-nil shared_vs_personal", label)
	}
	sp := s.SharedVsPersonal
	if sp.SharedGrossMinor+sp.PersonalGrossMinor != s.GrossSpendMinor {
		t.Fatalf("%s: shared+personal gross=%d+%d != %d", label, sp.SharedGrossMinor, sp.PersonalGrossMinor, s.GrossSpendMinor)
	}
	if sp.SharedConfirmedRefundsMinor+sp.PersonalConfirmedRefundsMinor != s.ConfirmedRefundsMinor {
		t.Fatalf("%s: shared+personal confirmed=%d+%d != %d", label, sp.SharedConfirmedRefundsMinor, sp.PersonalConfirmedRefundsMinor, s.ConfirmedRefundsMinor)
	}
	if sp.SharedNetMinor+sp.PersonalNetMinor != s.NetSpendMinor {
		t.Fatalf("%s: shared+personal net=%d+%d != %d", label, sp.SharedNetMinor, sp.PersonalNetMinor, s.NetSpendMinor)
	}
	if sp.SharedPendingRefundsMinor+sp.PersonalPendingRefundsMinor != s.PendingRefundsMinor {
		t.Fatalf("%s: shared+personal pending=%d+%d != %d", label, sp.SharedPendingRefundsMinor, sp.PersonalPendingRefundsMinor, s.PendingRefundsMinor)
	}

	if s.FixedVsVariable == nil {
		t.Fatalf("%s: expected non-nil fixed_vs_variable", label)
	}
	fv := s.FixedVsVariable
	if fv.FixedGrossMinor+fv.VariableGrossMinor != s.GrossSpendMinor {
		t.Fatalf("%s: fixed+variable gross=%d+%d != %d", label, fv.FixedGrossMinor, fv.VariableGrossMinor, s.GrossSpendMinor)
	}
	if fv.FixedConfirmedRefundsMinor+fv.VariableConfirmedRefundsMinor != s.ConfirmedRefundsMinor {
		t.Fatalf("%s: fixed+variable confirmed=%d+%d != %d", label, fv.FixedConfirmedRefundsMinor, fv.VariableConfirmedRefundsMinor, s.ConfirmedRefundsMinor)
	}
	if fv.FixedNetMinor+fv.VariableNetMinor != s.NetSpendMinor {
		t.Fatalf("%s: fixed+variable net=%d+%d != %d", label, fv.FixedNetMinor, fv.VariableNetMinor, s.NetSpendMinor)
	}
	if fv.FixedPendingRefundsMinor+fv.VariablePendingRefundsMinor != s.PendingRefundsMinor {
		t.Fatalf("%s: fixed+variable pending=%d+%d != %d", label, fv.FixedPendingRefundsMinor, fv.VariablePendingRefundsMinor, s.PendingRefundsMinor)
	}
	if len(s.TopMerchants) > maxTopMerchants {
		t.Fatalf("%s: expected at most %d top_merchants, got %d", label, maxTopMerchants, len(s.TopMerchants))
	}
}

func TestSpendingSlices_ConservationRecurringAndMerchants(t *testing.T) {
	ctx := context.Background()
	ts, _, q, sessions := newInternalTestServer(t)
	now := db.NowRFC3339()

	alex := seedInternalTestUser(t, ctx, q, "u-alex", "alex@example.com", "Alex", "")
	sam := seedInternalTestUser(t, ctx, q, "u-sam", "sam@example.com", "Sam", "")

	resp, body := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups", map[string]any{
		"name":           "Slices Group",
		"member_ids":     []string{sam.ID},
		"simplify_debts": false,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create group status=%d body=%s", resp.StatusCode, string(body))
	}
	var grp GroupDetailDTO
	if err := json.Unmarshal(body, &grp); err != nil {
		t.Fatalf("decode group: %v", err)
	}
	gid := grp.ID

	// Create a recurring rule so we can mark fixed expenses cleanly.
	rule, err := q.CreateRecurringRule(ctx, sqlc.CreateRecurringRuleParams{
		ID:              "rule-rent",
		GroupID:         gid,
		Payee:           "Oakwood Apartments",
		Description:     "Monthly Rent",
		Category:        "Housing",
		TagsJson:        "[]",
		AmountMinor:     200000,
		Currency:        "USD",
		PaidByUserID:    alex.ID,
		SplitMode:       "equal",
		SplitConfigJson: "{}",
		Frequency:       "monthly",
		IntervalCount:   1,
		IntervalUnit:    "months",
		DayOfMonth:      1,
		NextRunDate:     "2026-12-01",
		Active:          1,
		CreatedBy:       alex.ID,
		CreatedAt:       now,
		UpdatedAt:       now,
	})
	if err != nil {
		t.Fatalf("create recurring rule: %v", err)
	}

	mustExp := func(payload map[string]any) ExpenseDetailDTO {
		t.Helper()
		r, b := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gid+"/expenses", payload)
		if r.StatusCode != http.StatusCreated {
			t.Fatalf("create expense status=%d body=%s", r.StatusCode, string(b))
		}
		var out ExpenseDetailDTO
		if err := json.Unmarshal(b, &out); err != nil {
			t.Fatalf("decode expense: %v", err)
		}
		return out
	}
	mustRef := func(expID string, payload map[string]any) {
		t.Helper()
		r, b := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gid+"/expenses/"+expID+"/refunds", payload)
		if r.StatusCode != http.StatusCreated {
			t.Fatalf("create refund status=%d body=%s", r.StatusCode, string(b))
		}
	}
	getSpending := func(query string) SpendingSummaryDTO {
		t.Helper()
		r, b := doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gid+"/spending"+query, nil)
		if r.StatusCode != http.StatusOK {
			t.Fatalf("GET spending%s status=%d body=%s", query, r.StatusCode, string(b))
		}
		var out SpendingSummaryDTO
		if err := json.Unmarshal(b, &out); err != nil {
			t.Fatalf("decode spending%s: %v", query, err)
		}
		return out
	}

	// 1. Fixed shared expense (rent, $2000.00, 50/50) with confirmed refund ($200.00) and pending ($50.00).
	rent := mustExp(map[string]any{
		"payee":           "Oakwood Apartments",
		"description":     "December Rent",
		"amount_minor":    200000,
		"expense_date":    "2026-12-01",
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"category":        "Housing",
	})
	if _, err := q.SetExpenseRecurringRule(ctx, sqlc.SetExpenseRecurringRuleParams{
		RecurringRuleID: sql.NullString{String: rule.ID, Valid: true},
		UpdatedAt:       now,
		ID:              rent.ID,
		GroupID:         gid,
	}); err != nil {
		t.Fatalf("link rent to recurring rule: %v", err)
	}
	mustRef(rent.ID, map[string]any{
		"description":         "Utility rebate",
		"refund_date":         "2026-12-05",
		"mode":                "proportional",
		"status":              "confirmed",
		"received_by_user_id": alex.ID,
		"amount_minor":        20000,
	})
	mustRef(rent.ID, map[string]any{
		"description":         "Overpayment review",
		"refund_date":         "2026-12-06",
		"mode":                "proportional",
		"status":              "pending",
		"received_by_user_id": alex.ID,
		"amount_minor":        5000,
	})

	// 2. Variable personal mixed-category expense (Groceries $60, Dining $40) -> category filter tests exact slice conservation.
	mixed := mustExp(map[string]any{
		"payee":           "Trader Joe's #102",
		"description":     "Weekly groceries and lunch",
		"amount_minor":    10000,
		"tax_minor":       0,
		"tip_minor":       0,
		"expense_date":    "2026-12-07",
		"paid_by_user_id": alex.ID,
		"split_mode":      "itemized",
		"category":        "Groceries",
		"items": []map[string]any{
			{"name": "Produce", "amount_minor": 6000, "quantity": 1, "category": "Groceries", "assigned_user_ids": []string{alex.ID}},
			{"name": "Sushi box", "amount_minor": 4000, "quantity": 1, "category": "Dining", "assigned_user_ids": []string{alex.ID, sam.ID}},
		},
	})
	// Refund $10 proportionally across the mixed receipt (Groceries -$6, Dining -$4).
	mustRef(mixed.ID, map[string]any{
		"description":         "Spoiled items credit",
		"refund_date":         "2026-12-08",
		"mode":                "proportional",
		"status":              "confirmed",
		"received_by_user_id": alex.ID,
		"amount_minor":        1000,
	})

	// 3. Same normalized merchant key via empty-payee description and store-number variant.
	mustExp(map[string]any{
		"payee":           "Costco #0421",
		"description":     "Paper towels",
		"amount_minor":    1005,
		"expense_date":    "2026-12-09",
		"paid_by_user_id": alex.ID,
		"split_mode":      "personal",
		"category":        "Groceries",
	})
	mustExp(map[string]any{
		"payee":           "",
		"description":     "Costco",
		"amount_minor":    1000,
		"expense_date":    "2026-12-10",
		"paid_by_user_id": alex.ID,
		"split_mode":      "personal",
		"category":        "Groceries",
	})
	// Two separate WHSE visits verify exact NormalizeMerchantKey grouping ("costco whse").
	mustExp(map[string]any{
		"payee":           "COSTCO WHSE #0421",
		"description":     "Bulk run 1",
		"amount_minor":    5000,
		"expense_date":    "2026-12-11",
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"category":        "Groceries",
	})
	mustExp(map[string]any{
		"payee":           "COSTCO WHSE #0999",
		"description":     "Bulk run 2",
		"amount_minor":    3000,
		"expense_date":    "2026-12-12",
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"category":        "Groceries",
	})

	// 4. Soft-deleted fixed parent expense with active confirmed refund -> refund inherits recurring_rule_id & merchant!
	delFixed := mustExp(map[string]any{
		"payee":           "FiberNet ISP",
		"description":     "Old Internet Plan",
		"amount_minor":    7500,
		"expense_date":    "2026-11-15",
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"category":        "Utilities",
	})
	if _, err := q.SetExpenseRecurringRule(ctx, sqlc.SetExpenseRecurringRuleParams{
		RecurringRuleID: sql.NullString{String: rule.ID, Valid: true},
		UpdatedAt:       now,
		ID:              delFixed.ID,
		GroupID:         gid,
	}); err != nil {
		t.Fatalf("link deleted fixed expense: %v", err)
	}
	mustRef(delFixed.ID, map[string]any{
		"description":         "Canceled service refund",
		"refund_date":         "2026-12-14",
		"mode":                "full",
		"status":              "confirmed",
		"received_by_user_id": alex.ID,
	})
	if _, err := q.SoftDeleteExpense(ctx, sqlc.SoftDeleteExpenseParams{
		DeletedAt: sql.NullString{String: now, Valid: true},
		UpdatedAt: now,
		ID:        delFixed.ID,
		GroupID:   gid,
	}); err != nil {
		t.Fatalf("soft delete fixed parent: %v", err)
	}

	// Verify group scope conservation and exact fixed/variable + merchant numbers for 2026-12.
	decGroup := getSpending("?period=month&month=2026-12&scope=group&include_items=true")
	assertSpendingSlicesConserved(t, "dec-group", decGroup)

	// Fixed: Rent (200000 gross, 20000 confirmed, 5000 pending) + FiberNet deleted-parent refund (7500 confirmed).
	if decGroup.FixedVsVariable.FixedGrossMinor != 200000 ||
		decGroup.FixedVsVariable.FixedConfirmedRefundsMinor != 27500 ||
		decGroup.FixedVsVariable.FixedNetMinor != 172500 ||
		decGroup.FixedVsVariable.FixedPendingRefundsMinor != 5000 {
		t.Fatalf("unexpected dec fixed totals: %+v", decGroup.FixedVsVariable)
	}
	// Personal: Costco #0421 (1005) + Costco desc (1000) = 2005.
	if decGroup.SharedVsPersonal.PersonalGrossMinor != 2005 ||
		decGroup.SharedVsPersonal.PersonalNetMinor != 2005 {
		t.Fatalf("unexpected dec personal totals: %+v", decGroup.SharedVsPersonal)
	}

	// Verify merchant grouping, display_name preference (payee over description), avg rounding, and refund-only FiberNet.
	byKey := make(map[string]SpendingMerchantDTO, len(decGroup.TopMerchants))
	var mGross, mConfirmed, mNet, mPending int64
	for _, m := range decGroup.TopMerchants {
		byKey[m.MerchantKey] = m
		mGross += m.GrossSpendMinor
		mConfirmed += m.ConfirmedRefundsMinor
		mNet += m.NetSpendMinor
		mPending += m.PendingRefundsMinor
	}
	if len(decGroup.TopMerchants) != 5 {
		t.Fatalf("expected 5 distinct merchants in decGroup, got %d (%+v)", len(decGroup.TopMerchants), decGroup.TopMerchants)
	}
	if mGross != decGroup.GrossSpendMinor || mConfirmed != decGroup.ConfirmedRefundsMinor || mNet != decGroup.NetSpendMinor || mPending != decGroup.PendingRefundsMinor {
		t.Fatalf("top_merchants totals (%d/%d/%d/%d) != headline (%d/%d/%d/%d)",
			mGross, mConfirmed, mNet, mPending,
			decGroup.GrossSpendMinor, decGroup.ConfirmedRefundsMinor, decGroup.NetSpendMinor, decGroup.PendingRefundsMinor)
	}
	costco, ok := byKey["costco"]
	if !ok {
		t.Fatalf("expected merchant key 'costco' in %+v", decGroup.TopMerchants)
	}
	// (1005 + 1000) / 2 = 2005 / 2 = 1002.5 -> half-away-from-zero = 1003.
	if costco.DisplayName != "Costco #0421" || costco.VisitCount != 2 || costco.GrossSpendMinor != 2005 || costco.AvgExpenseMinor != 1003 {
		t.Fatalf("expected Costco payee preferred with avg 1003, got %+v", costco)
	}
	whse, ok := byKey["costco whse"]
	if !ok || whse.VisitCount != 2 || whse.NetSpendMinor != 8000 || whse.AvgExpenseMinor != 4000 {
		t.Fatalf("expected 'costco whse' grouped with 2 visits / 8000 net / 4000 avg, got ok=%v %+v", ok, whse)
	}
	fiber, ok := byKey["fibernet isp"]
	if !ok || fiber.DisplayName != "FiberNet ISP" || fiber.VisitCount != 0 || fiber.RefundCount != 1 || fiber.NetSpendMinor != -7500 || fiber.AvgExpenseMinor != 0 {
		t.Fatalf("expected refund-only soft-deleted parent FiberNet ISP, got ok=%v %+v", ok, fiber)
	}
	// Verify every SpendingItemDTO carries a matching non-empty merchant_key present in TopMerchants.
	for _, it := range decGroup.Items {
		if it.MerchantKey == "" {
			t.Fatalf("expected non-empty merchant_key on item %+v", it)
		}
		if _, exists := byKey[it.MerchantKey]; !exists {
			t.Fatalf("item merchant_key %q missing from top_merchants %+v", it.MerchantKey, decGroup.TopMerchants)
		}
		if it.ExpenseID == delFixed.ID && it.MerchantKey != "fibernet isp" {
			t.Fatalf("expected refund on deleted parent to inherit merchant_key 'fibernet isp', got %+v", it)
		}
	}

	// Verify my_share scope conservation.
	decMyShare := getSpending("?period=month&month=2026-12&scope=my_share&include_items=true")
	assertSpendingSlicesConserved(t, "dec-my-share", decMyShare)
	if decMyShare.FixedVsVariable.FixedGrossMinor != 100000 || decMyShare.FixedVsVariable.FixedConfirmedRefundsMinor != 13750 {
		t.Fatalf("unexpected my_share fixed totals: %+v", decMyShare.FixedVsVariable)
	}

	// Verify category filter on mixed-category receipt conserves filtered slice across all slices.
	decGroc := getSpending("?period=month&month=2026-12&scope=group&category=Groceries&include_items=true")
	assertSpendingSlicesConserved(t, "dec-groceries-group", decGroc)
	// Groceries gross: Trader Joe's slice (6000) + Costco (2005) + Costco WHSE (8000) = 16005.
	// Confirmed refunds: Trader Joe's Groceries slice (600).
	if decGroc.GrossSpendMinor != 16005 || decGroc.ConfirmedRefundsMinor != 600 || decGroc.NetSpendMinor != 15405 {
		t.Fatalf("unexpected dec groceries summary: %+v", decGroc)
	}
	if decGroc.FixedVsVariable.VariableNetMinor != 15405 || decGroc.FixedVsVariable.FixedNetMinor != 0 {
		t.Fatalf("unexpected dec groceries fixed/variable: %+v", decGroc.FixedVsVariable)
	}
	decGrocMyShare := getSpending("?period=month&month=2026-12&scope=my_share&category=Groceries")
	assertSpendingSlicesConserved(t, "dec-groceries-my-share", decGrocMyShare)

	// Verify quarter/year/all_time conservation too.
	for _, qs := range []string{
		"?period=quarter&quarter=2026-Q4&scope=group",
		"?period=year&year=2026&scope=my_share",
		"?period=all_time&scope=group",
	} {
		assertSpendingSlicesConserved(t, qs, getSpending(qs))
	}
}

func TestSpendingSlices_UnitMerchantEdgesAndRounding(t *testing.T) {
	// Direct unit test for half-away-from-zero rounding.
	roundCases := []struct {
		num, den, want int64
	}{
		{0, 0, 0},
		{1000, 0, 0},
		{1005, 2, 503},
		{1004, 2, 502},
		{-1005, 2, -503},
		{10, 3, 3},
		{5, 3, 2},
		{1, 2, 1},
		{-1, 2, -1},
	}
	for _, tc := range roundCases {
		if got := roundHalfAwayFromZeroDiv(tc.num, tc.den); got != tc.want {
			t.Fatalf("roundHalfAwayFromZeroDiv(%d, %d) = %d, want %d", tc.num, tc.den, got, tc.want)
		}
	}

	// Build 10 distinct merchants (plus blank, punctuation-only, frequency tie-break, and orphan refund).
	grp := sqlc.Group{ID: "g1", Currency: "USD"}
	exps := make([]sqlc.Expense, 0, 14)
	for i := 1; i <= 10; i++ {
		exps = append(exps, sqlc.Expense{
			ID:           fmt.Sprintf("m-%02d", i),
			GroupID:      "g1",
			Payee:        fmt.Sprintf("Merchant %02d", i),
			Description:  "purchase",
			ExpenseDate:  "2026-12-01",
			AmountMinor:  int64(i * 1000),
			Currency:     "USD",
			SplitMode:    "equal",
			Category:     "Shopping",
			TagsJson:     "[]",
			PaidByUserID: "u1",
		})
	}
	// Tie-break test on identical key "cafe rio" with equal net spend:
	// frequency wins over length, and length wins when frequency ties.
	exps = append(exps,
		sqlc.Expense{ID: "c1", GroupID: "g1", Payee: "Cafe Rio", Description: "Lunch", ExpenseDate: "2026-12-02", AmountMinor: 1000, Currency: "USD", SplitMode: "equal", Category: "Dining", TagsJson: "[]"},
		sqlc.Expense{ID: "c2", GroupID: "g1", Payee: "Cafe Rio", Description: "Lunch", ExpenseDate: "2026-12-03", AmountMinor: 1000, Currency: "USD", SplitMode: "equal", Category: "Dining", TagsJson: "[]"},
		sqlc.Expense{ID: "c3", GroupID: "g1", Payee: "CAFE RIO!!", Description: "Lunch", ExpenseDate: "2026-12-04", AmountMinor: 1000, Currency: "USD", SplitMode: "equal", Category: "Dining", TagsJson: "[]"},
		// Shorter wins on equal count:
		sqlc.Expense{ID: "s1", GroupID: "g1", Payee: "Alpha #1", Description: "Shop", ExpenseDate: "2026-12-05", AmountMinor: 500, Currency: "USD", SplitMode: "equal", Category: "Shopping", TagsJson: "[]"},
		sqlc.Expense{ID: "s2", GroupID: "g1", Payee: "Alpha", Description: "Shop", ExpenseDate: "2026-12-06", AmountMinor: 500, Currency: "USD", SplitMode: "equal", Category: "Shopping", TagsJson: "[]"},
		// Blank payee & description -> "unknown"
		sqlc.Expense{ID: "u1", GroupID: "g1", Payee: "  ", Description: "   ", ExpenseDate: "2026-12-07", AmountMinor: 25000, Currency: "USD", SplitMode: "personal", Category: "Other", TagsJson: "[]"},
		// Punctuation-only -> deterministic lower trimmed raw key
		sqlc.Expense{ID: "p1", GroupID: "g1", Payee: "!!!", Description: "Symbols", ExpenseDate: "2026-12-08", AmountMinor: 24000, Currency: "USD", SplitMode: "personal", Category: "Other", TagsJson: "[]"},
	)
	// Orphan refund (no matching parent expense) -> falls back to refund description.
	refunds := []sqlc.Refund{
		{
			ID:          "r-orphan",
			GroupID:     "g1",
			ExpenseID:   "missing-parent",
			Description: "Orphan Credit",
			RefundDate:  "2026-12-09",
			AmountMinor: 100,
			Currency:    "USD",
			Mode:        "custom",
			Status:      "confirmed",
			SplitsJson:  `{"u1":100}`,
		},
	}

	period, err := parseSpendingPeriod("month", "2026-12", "", "", "", "", time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("parse period: %v", err)
	}
	sum := aggregateSpendingFromRows(grp, exps, map[string][]sqlc.ExpenseItem{}, refunds, SpendingAggregationOptions{
		Period:       period,
		Scope:        SpendingScopeGroup,
		IncludeItems: true,
	})
	assertSpendingSlicesConserved(t, "unit-edges", sum)
	if len(sum.TopMerchants) != 8 {
		t.Fatalf("expected top_merchants capped at 8, got %d (%+v)", len(sum.TopMerchants), sum.TopMerchants)
	}
	// Top two are blank ("unknown", 25000) and punctuation-only ("!!!", 24000).
	if sum.TopMerchants[0].MerchantKey != "unknown" || sum.TopMerchants[0].DisplayName != "Unknown" {
		t.Fatalf("expected blank merchant bucket 'unknown'/'Unknown' at rank 0, got %+v", sum.TopMerchants[0])
	}
	if sum.TopMerchants[1].MerchantKey != "!!!" || sum.TopMerchants[1].DisplayName != "!!!" {
		t.Fatalf("expected punctuation-only merchant bucket '!!!' at rank 1, got %+v", sum.TopMerchants[1])
	}
	// Verify descending net spend order across all 8.
	for i := 1; i < len(sum.TopMerchants); i++ {
		if sum.TopMerchants[i].NetSpendMinor > sum.TopMerchants[i-1].NetSpendMinor {
			t.Fatalf("top_merchants not sorted DESC at %d: %+v", i, sum.TopMerchants)
		}
	}
	// Check frequency and length tie-breaks on the full un-capped helper.
	agg := make(map[string]*merchantAggEntry)
	for _, exp := range exps {
		k, d, fp := resolveMerchantIdentity(exp.Payee, exp.Description)
		e := ensureMerchantAgg(agg, k)
		e.gross += exp.AmountMinor
		e.visitCount++
		if fp {
			recordMerchantName(&e.expPayeeNames, d)
		} else {
			recordMerchantName(&e.expDescNames, d)
		}
	}
	if got := agg["cafe rio"].displayName(); got != "Cafe Rio" {
		t.Fatalf("expected frequency tie-break 'Cafe Rio', got %q", got)
	}
	if got := agg["alpha"].displayName(); got != "Alpha" {
		t.Fatalf("expected shorter-length tie-break 'Alpha', got %q", got)
	}
	// Verify orphan refund item fell back to refund description.
	var foundOrphan bool
	for _, it := range sum.Items {
		if it.ID == "r-orphan" {
			foundOrphan = true
			if it.MerchantKey != "orphan credit" {
				t.Fatalf("expected orphan refund merchant_key 'orphan credit', got %q", it.MerchantKey)
			}
		}
	}
	if !foundOrphan {
		t.Fatalf("expected orphan refund in items")
	}
}

func TestMCPGetMonthlySpending_NoTopMerchantsLeak(t *testing.T) {
	h := newMCPTestHarness(t, []string{"alex@example.com"}, nil, 30)
	ts := httptest.NewServer(h.router)
	t.Cleanup(ts.Close)

	resp, body := doRefundReq(t, ts, h.sessions, h.alex.ID, http.MethodPost, "/api/groups", map[string]any{
		"name":           "MCP Privacy Group",
		"member_ids":     []string{h.sam.ID},
		"simplify_debts": false,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create group status=%d body=%s", resp.StatusCode, string(body))
	}
	var grp GroupDetailDTO
	if err := json.Unmarshal(body, &grp); err != nil {
		t.Fatalf("decode group: %v", err)
	}

	expResp, expBody := doRefundReq(t, ts, h.sessions, h.alex.ID, http.MethodPost, "/api/groups/"+grp.ID+"/expenses", map[string]any{
		"payee":           "Secret Boutique #42",
		"description":     "Gift purchase",
		"amount_minor":    4200,
		"expense_date":    "2026-12-03",
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
		"participants":    []string{h.alex.ID, h.sam.ID},
		"category":        "Shopping",
	})
	if expResp.StatusCode != http.StatusCreated {
		t.Fatalf("create expense status=%d body=%s", expResp.StatusCode, string(expBody))
	}

	for _, tc := range []struct {
		name string
		args map[string]any
	}{
		{
			name: "single_month",
			args: map[string]any{"group_id": grp.ID, "month": "2026-12"},
		},
		{
			name: "multi_month_range",
			args: map[string]any{"group_id": grp.ID, "from_month": "2026-11", "to_month": "2026-12"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res, body := h.callTool(t, h.alexToken, "get_monthly_spending", tc.args)
			if res.IsError {
				t.Fatalf("get_monthly_spending %s failed: %+v", tc.name, body)
			}
			raw := res.Content[0].Text
			for _, forbidden := range []string{"top_merchants", "shared_vs_personal", "fixed_vs_variable", "insights", "category_movers", "prior_net_minor", "delta_minor", "prior_period_label", "pace", "daily_net", "wrapped", "by_category_net", "biggest_expense", "most_visited_merchant", "highest_spend_month", "total_refunds_recovered_minor", "Secret Boutique"} {
				if strings.Contains(raw, forbidden) {
					t.Fatalf("get_monthly_spending %s leaked %q: %s", tc.name, forbidden, raw)
				}
			}
		})
	}
}
