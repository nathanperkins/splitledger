package api

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/ledger"
)

func TestSpendingInsights_MoversAndCategoryDeltas(t *testing.T) {
	ctx := context.Background()
	ts, _, q, sessions := newInternalTestServer(t)

	alex := seedInternalTestUser(t, ctx, q, "u-alex", "alex@example.com", "Alex", "")
	sam := seedInternalTestUser(t, ctx, q, "u-sam", "sam@example.com", "Sam", "")

	resp, body := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups", map[string]any{
		"name":           "Insights Group",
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

	postExp := func(payload map[string]any) string {
		r, b := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+grp.ID+"/expenses", payload)
		if r.StatusCode != http.StatusCreated {
			t.Fatalf("create expense status=%d body=%s", r.StatusCode, string(b))
		}
		var out ExpenseDetailDTO
		if err := json.Unmarshal(b, &out); err != nil {
			t.Fatalf("decode expense: %v", err)
		}
		return out.ID
	}
	postRefund := func(expID string, payload map[string]any) {
		r, b := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+grp.ID+"/expenses/"+expID+"/refunds", payload)
		if r.StatusCode != http.StatusCreated {
			t.Fatalf("create refund status=%d body=%s", r.StatusCode, string(b))
		}
	}
	getSpending := func(userID, qs string) SpendingSummaryDTO {
		r, b := doRefundReq(t, ts, sessions, userID, http.MethodGet, "/api/groups/"+grp.ID+"/spending?"+qs, nil)
		if r.StatusCode != http.StatusOK {
			t.Fatalf("get spending %q status=%d body=%s", qs, r.StatusCode, string(b))
		}
		var out SpendingSummaryDTO
		if err := json.Unmarshal(b, &out); err != nil {
			t.Fatalf("decode spending %q: %v", qs, err)
		}
		return out
	}

	// Prior year (2025) baseline for year-over-year check.
	postExp(map[string]any{
		"payee":           "Airline",
		"description":     "2025 Flight",
		"amount_minor":    50000,
		"expense_date":    "2025-05-10",
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"category":        "Travel",
	})

	// Q3 2026 (2026-08) baseline for quarter-over-quarter check ($250 so Q4 drop ranks in top 3).
	postExp(map[string]any{
		"payee":           "Clinic",
		"description":     "Summer checkup",
		"amount_minor":    25000,
		"expense_date":    "2026-08-12",
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"category":        "Health",
	})

	// October 2026 (prior month for November 2026):
	// Dining: $200.00 -> drops to $0.00 in Nov (delta -$200.00, -100.0%)
	postExp(map[string]any{
		"payee":           "Bistro",
		"description":     "Oct dinner",
		"amount_minor":    20000,
		"expense_date":    "2026-10-05",
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"category":        "Dining",
		"tags":            []string{"food"},
	})
	// Groceries: $100.00 -> rises to $180.00 in Nov (delta +$80.00, +80.0%)
	postExp(map[string]any{
		"payee":           "Market",
		"description":     "Oct groceries",
		"amount_minor":    10000,
		"expense_date":    "2026-10-08",
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"category":        "Groceries",
		"tags":            []string{"food"},
	})
	// Utilities: $50.00 -> unchanged at $50.00 in Nov (delta 0, must be excluded from movers)
	postExp(map[string]any{
		"payee":           "Power Co",
		"description":     "Oct power",
		"amount_minor":    5000,
		"expense_date":    "2026-10-10",
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"category":        "Utilities",
	})
	// Transport: $40.00 -> rises to $120.00 in Nov (delta +$80.00, +200.0%; ties Groceries abs delta!)
	postExp(map[string]any{
		"payee":           "Transit",
		"description":     "Oct pass",
		"amount_minor":    4000,
		"expense_date":    "2026-10-12",
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"category":        "Transport",
	})

	// November 2026 (non-current past month relative to Dec 2026):
	// Groceries: $200.00 gross, $20.00 confirmed refund, $99.00 pending refund -> $180.00 net (received by Sam, credited equally -> my_share delta uses CreditedByUser!)
	gNovID := postExp(map[string]any{
		"payee":           "Market",
		"description":     "Nov groceries",
		"amount_minor":    20000,
		"expense_date":    "2026-11-04",
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"category":        "Groceries",
		"tags":            []string{"food"},
	})
	postRefund(gNovID, map[string]any{
		"description":         "Spoiled produce",
		"refund_date":         "2026-11-05",
		"mode":                "proportional",
		"status":              "confirmed",
		"received_by_user_id": sam.ID,
		"amount_minor":        2000,
	})
	postRefund(gNovID, map[string]any{
		"description":         "Pending grocery adjustment",
		"refund_date":         "2026-11-06",
		"mode":                "proportional",
		"status":              "pending",
		"received_by_user_id": alex.ID,
		"amount_minor":        9900,
	})
	// Utilities unchanged ($50.00)
	postExp(map[string]any{
		"payee":           "Power Co",
		"description":     "Nov power",
		"amount_minor":    5000,
		"expense_date":    "2026-11-10",
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"category":        "Utilities",
	})
	// Transport: $120.00 (+$80.00 vs Oct)
	postExp(map[string]any{
		"payee":           "Transit",
		"description":     "Nov pass",
		"amount_minor":    12000,
		"expense_date":    "2026-11-12",
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"category":        "Transport",
	})
	// Entertainment (new category, $0 -> $60.00, personal to Sam so excluded from Alex's my_share and involved_only):
	postExp(map[string]any{
		"payee":           "Cinema",
		"description":     "Sam movie",
		"amount_minor":    6000,
		"expense_date":    "2026-11-15",
		"paid_by_user_id": sam.ID,
		"split_mode":      "personal",
		"category":        "Entertainment",
	})

	// 1. Month: 2026-11 vs October 2026.
	nov := getSpending(alex.ID, "period=month&month=2026-11")
	if nov.Insights == nil {
		t.Fatalf("expected insights for 2026-11")
	}
	if nov.Insights.PriorPeriodLabel != "October 2026" {
		t.Fatalf("prior_period_label = %q, want October 2026", nov.Insights.PriorPeriodLabel)
	}
	if nov.Insights.Pace != nil {
		t.Fatalf("expected pace omitted for non-current month 2026-11, got %+v", nov.Insights.Pace)
	}
	if len(nov.Insights.CategoryMovers) != 3 {
		t.Fatalf("expected top 3 movers, got %+v", nov.Insights.CategoryMovers)
	}
	// Order: Dining (-20000, -100.0%), Groceries (+8000, +80.0%), Transport (+8000, +200.0%) [ties sorted category ASC!]
	m0, m1, m2 := nov.Insights.CategoryMovers[0], nov.Insights.CategoryMovers[1], nov.Insights.CategoryMovers[2]
	if m0.Category != "Dining" || m0.CurrentNetMinor != 0 || m0.PriorNetMinor != 20000 || m0.DeltaMinor != -20000 || m0.DeltaPct == nil || *m0.DeltaPct != -100 {
		t.Fatalf("unexpected mover[0] (dropped category): %+v", m0)
	}
	if m1.Category != "Groceries" || m1.CurrentNetMinor != 18000 || m1.PriorNetMinor != 10000 || m1.DeltaMinor != 8000 || m1.DeltaPct == nil || *m1.DeltaPct != 80 {
		t.Fatalf("unexpected mover[1]: %+v", m1)
	}
	if m2.Category != "Transport" || m2.CurrentNetMinor != 12000 || m2.PriorNetMinor != 4000 || m2.DeltaMinor != 8000 || m2.DeltaPct == nil || *m2.DeltaPct != 200 {
		t.Fatalf("unexpected mover[2]: %+v", m2)
	}

	// Verify CategorySpendingDTO prior_net_minor and delta_minor match movers & handle new category ($0 prior).
	byCat := make(map[string]CategorySpendingDTO, len(nov.ByCategory))
	for _, c := range nov.ByCategory {
		byCat[c.Category] = c
	}
	if c := byCat["Groceries"]; c.PriorNetMinor == nil || *c.PriorNetMinor != 10000 || c.DeltaMinor == nil || *c.DeltaMinor != 8000 {
		t.Fatalf("Groceries prior/delta mismatch: %+v", c)
	}
	if c := byCat["Utilities"]; c.PriorNetMinor == nil || *c.PriorNetMinor != 5000 || c.DeltaMinor == nil || *c.DeltaMinor != 0 {
		t.Fatalf("Utilities prior/delta mismatch: %+v", c)
	}
	if c := byCat["Entertainment"]; c.PriorNetMinor == nil || *c.PriorNetMinor != 0 || c.DeltaMinor == nil || *c.DeltaMinor != 6000 {
		t.Fatalf("Entertainment new-category prior/delta mismatch: %+v", c)
	}

	// 2. Single-category filter omits category_movers (and insights on past month), keeps category prior/delta.
	novGroceries := getSpending(alex.ID, "period=month&month=2026-11&category=Groceries")
	if novGroceries.Insights != nil {
		t.Fatalf("expected nil insights for single-category past month filter, got %+v", novGroceries.Insights)
	}
	if len(novGroceries.ByCategory) != 1 || novGroceries.ByCategory[0].PriorNetMinor == nil || *novGroceries.ByCategory[0].PriorNetMinor != 10000 || *novGroceries.ByCategory[0].DeltaMinor != 8000 {
		t.Fatalf("filtered Groceries prior/delta mismatch: %+v", novGroceries.ByCategory)
	}

	// 3. Tag filter narrows movers to tagged rows only (food -> Dining -$200, Groceries +$80).
	novFood := getSpending(alex.ID, "period=month&month=2026-11&tag=food")
	if novFood.Insights == nil || len(novFood.Insights.CategoryMovers) != 2 {
		t.Fatalf("expected 2 food-tagged movers, got %+v", novFood.Insights)
	}
	if novFood.Insights.CategoryMovers[0].Category != "Dining" || novFood.Insights.CategoryMovers[1].Category != "Groceries" {
		t.Fatalf("unexpected food-tagged movers: %+v", novFood.Insights.CategoryMovers)
	}

	// 4. scope=my_share uses Alex's exact share (50% of shared; Sam's refund payout still credits Alex $10!).
	novMyShare := getSpending(alex.ID, "period=month&month=2026-11&scope=my_share")
	if novMyShare.Insights == nil || len(novMyShare.Insights.CategoryMovers) != 3 {
		t.Fatalf("expected 3 my_share movers, got %+v", novMyShare.Insights)
	}
	ms0, ms1 := novMyShare.Insights.CategoryMovers[0], novMyShare.Insights.CategoryMovers[1]
	if ms0.Category != "Dining" || ms0.CurrentNetMinor != 0 || ms0.PriorNetMinor != 10000 || ms0.DeltaMinor != -10000 {
		t.Fatalf("unexpected my_share mover[0]: %+v", ms0)
	}
	if ms1.Category != "Groceries" || ms1.CurrentNetMinor != 9000 || ms1.PriorNetMinor != 5000 || ms1.DeltaMinor != 4000 {
		t.Fatalf("unexpected my_share mover[1] (refund credited by user): %+v", ms1)
	}

	// 4b. involved_only=true excludes Sam's personal Entertainment expense.
	novInvolved := getSpending(alex.ID, "period=month&month=2026-11&involved_only=true")
	for _, m := range novInvolved.Insights.CategoryMovers {
		if m.Category == "Entertainment" {
			t.Fatalf("involved_only should exclude Sam's personal Entertainment, got %+v", novInvolved.Insights.CategoryMovers)
		}
	}
	for _, c := range novInvolved.ByCategory {
		if c.Category == "Entertainment" {
			t.Fatalf("involved_only by_category should exclude Sam's personal Entertainment, got %+v", novInvolved.ByCategory)
		}
	}

	// 5. Quarter: 2026-Q4 vs Q3 2026.
	q4 := getSpending(alex.ID, "period=quarter&quarter=2026-Q4")
	if q4.Insights == nil || q4.Insights.PriorPeriodLabel != "Q3 2026" {
		t.Fatalf("expected Q4 prior_period_label=Q3 2026, got %+v", q4.Insights)
	}
	var foundHealthDrop, foundGroceriesNew bool
	for _, m := range q4.Insights.CategoryMovers {
		if m.Category == "Health" && m.CurrentNetMinor == 0 && m.PriorNetMinor == 25000 && m.DeltaMinor == -25000 {
			foundHealthDrop = true
		}
		if m.Category == "Groceries" && m.PriorNetMinor == 0 && m.DeltaMinor == 28000 && m.DeltaPct == nil {
			foundGroceriesNew = true
		}
	}
	if !foundHealthDrop || !foundGroceriesNew {
		t.Fatalf("unexpected Q4 movers: %+v", q4.Insights.CategoryMovers)
	}
	// Confirm new category in Q4 has delta_pct == nil in JSON (omitted).
	for _, c := range q4.ByCategory {
		if c.Category == "Groceries" {
			if c.PriorNetMinor == nil || *c.PriorNetMinor != 0 || c.DeltaMinor == nil || *c.DeltaMinor != 28000 {
				t.Fatalf("unexpected Q4 Groceries prior/delta: %+v", c)
			}
		}
	}

	// 6. Year: 2026 vs 2025.
	y26 := getSpending(alex.ID, "period=year&year=2026")
	if y26.Insights == nil || y26.Insights.PriorPeriodLabel != "2025" {
		t.Fatalf("expected 2026 prior_period_label=2025, got %+v", y26.Insights)
	}
	if y26.Insights.CategoryMovers[0].Category != "Travel" || y26.Insights.CategoryMovers[0].DeltaMinor != -50000 {
		t.Fatalf("expected Travel -$500 top YoY mover, got %+v", y26.Insights.CategoryMovers)
	}

	// 7. all_time omits insights and all category prior/delta fields.
	allTime := getSpending(alex.ID, "period=all_time")
	if allTime.Insights != nil {
		t.Fatalf("expected nil insights for all_time, got %+v", allTime.Insights)
	}
	for _, c := range allTime.ByCategory {
		if c.PriorNetMinor != nil || c.DeltaMinor != nil {
			t.Fatalf("expected nil prior/delta on all_time category %+v", c)
		}
	}
}

func TestSpendingInsights_PaceAndProjection(t *testing.T) {
	if got := ledger.RoundHalfAwayFromZeroMulDiv(1001, 31, 10); got != 3103 {
		t.Fatalf("ledger.RoundHalfAwayFromZeroMulDiv(1001,31,10) = %d, want 3103", got)
	}
	if got := ledger.RoundHalfAwayFromZeroMulDiv(1, 3, 2); got != 2 {
		t.Fatalf("ledger.RoundHalfAwayFromZeroMulDiv(1,3,2) = %d, want 2", got)
	}
	if got := ledger.RoundHalfAwayFromZeroMulDiv(-1, 3, 2); got != -2 {
		t.Fatalf("ledger.RoundHalfAwayFromZeroMulDiv(-1,3,2) = %d, want -2", got)
	}

	grp := sqlc.Group{ID: "g1", Currency: "USD"}
	now := time.Date(2026, 12, 10, 14, 0, 0, 0, time.UTC)
	decPeriod, err := parseSpendingPeriod("month", "2026-12", "", "", "", "", now)
	if err != nil {
		t.Fatalf("parse dec period: %v", err)
	}
	novPeriod, err := parseSpendingPeriod("month", "2026-11", "", "", "", "", now)
	if err != nil {
		t.Fatalf("parse nov period: %v", err)
	}

	// Case A: Full 6+ months history (older 2026-04 expense must NOT widen window past 6 months).
	fullExps := []sqlc.Expense{
		{ID: "old", GroupID: "g1", ExpenseDate: "2026-04-01", AmountMinor: 999999, Category: "Housing", TagsJson: "[]", SplitMode: "equal"},
		{ID: "m1", GroupID: "g1", ExpenseDate: "2026-06-05", AmountMinor: 10000, Category: "Groceries", TagsJson: "[]", SplitMode: "equal"},
		{ID: "m2", GroupID: "g1", ExpenseDate: "2026-07-05", AmountMinor: 20000, Category: "Groceries", TagsJson: "[]", SplitMode: "equal"},
		{ID: "m3", GroupID: "g1", ExpenseDate: "2026-08-05", AmountMinor: 30000, Category: "Groceries", TagsJson: "[]", SplitMode: "equal"},
		{ID: "m4", GroupID: "g1", ExpenseDate: "2026-09-05", AmountMinor: 40000, Category: "Groceries", TagsJson: "[]", SplitMode: "equal"},
		{ID: "m5", GroupID: "g1", ExpenseDate: "2026-10-05", AmountMinor: 50000, Category: "Groceries", TagsJson: "[]", SplitMode: "equal"},
		{ID: "m6", GroupID: "g1", ExpenseDate: "2026-11-05", AmountMinor: 60000, Category: "Dining", TagsJson: "[]", SplitMode: "equal"},
		{ID: "cur", GroupID: "g1", ExpenseDate: "2026-12-03", AmountMinor: 15005, Category: "Groceries", TagsJson: "[]", SplitMode: "equal"},
	}
	fullRefunds := []sqlc.Refund{
		{ID: "r1", GroupID: "g1", ExpenseID: "m1", RefundDate: "2026-06-10", AmountMinor: 2000, Status: "confirmed", Mode: "proportional", SplitsJson: `{"u1":1000,"u2":1000}`},
		// Pending refund must not reduce pace or rolling average.
		{ID: "r2", GroupID: "g1", ExpenseID: "cur", RefundDate: "2026-12-04", AmountMinor: 5000, Status: "pending", Mode: "proportional", SplitsJson: `{"u1":2500,"u2":2500}`},
	}
	// Prior 6 months net: 8000 + 20000 + 30000 + 40000 + 50000 + 60000 = 208000; /6 = 34666.666... -> 34667.
	// Current month net: 15005; days 10/31 -> daily_avg = round(15005/10) = 1501; projected = round(15005*31/10) = 46516.
	// delta_vs_avg = 46516 - 34667 = 11849.
	sumA := aggregateSpendingFromRows(grp, fullExps, map[string][]sqlc.ExpenseItem{}, fullRefunds, SpendingAggregationOptions{
		Period: decPeriod,
		Scope:  SpendingScopeGroup,
		Now:    now,
	})
	if sumA.Insights == nil || sumA.Insights.Pace == nil {
		t.Fatalf("expected pace for current month, got %+v", sumA.Insights)
	}
	pA := sumA.Insights.Pace
	if pA.DaysElapsed != 10 || pA.DaysInMonth != 31 || pA.DailyAvgMinor != 1501 || pA.ProjectedNetMinor != 46516 || pA.RollingAvgMonths != 6 || pA.RollingAvgMinor != 34667 || pA.DeltaVsAvgMinor != 11849 {
		t.Fatalf("unexpected Case A pace: %+v", pA)
	}

	// Single-category filter on current month keeps pace & prior_period_label, omits category_movers,
	// and preserves rolling_avg_months=6 (not narrowed to only months with Dining!).
	sumDining := aggregateSpendingFromRows(grp, fullExps, map[string][]sqlc.ExpenseItem{}, fullRefunds, SpendingAggregationOptions{
		Period:         decPeriod,
		Scope:          SpendingScopeGroup,
		FilterCategory: "Dining",
		Now:            now,
	})
	if sumDining.Insights == nil || sumDining.Insights.Pace == nil || len(sumDining.Insights.CategoryMovers) != 0 || sumDining.Insights.PriorPeriodLabel != "November 2026" {
		t.Fatalf("unexpected Dining-filtered insights: %+v", sumDining.Insights)
	}
	if sumDining.Insights.Pace.RollingAvgMonths != 6 || sumDining.Insights.Pace.RollingAvgMinor != 10000 || sumDining.Insights.Pace.ProjectedNetMinor != 0 || sumDining.Insights.Pace.DeltaVsAvgMinor != -10000 {
		t.Fatalf("unexpected Dining-filtered pace: %+v", sumDining.Insights.Pace)
	}

	// Case B: Non-current month omits pace.
	sumNov := aggregateSpendingFromRows(grp, fullExps, map[string][]sqlc.ExpenseItem{}, fullRefunds, SpendingAggregationOptions{
		Period: novPeriod,
		Scope:  SpendingScopeGroup,
		Now:    now,
	})
	if sumNov.Insights == nil || sumNov.Insights.Pace != nil {
		t.Fatalf("expected nil pace for non-current month, got %+v", sumNov.Insights)
	}

	// Case C: Group started 3 months ago (2026-09), with $0 in 2026-10 -> rolling_avg_months == 3.
	shortExps := []sqlc.Expense{
		{ID: "s1", GroupID: "g1", ExpenseDate: "2026-09-12", AmountMinor: 9000, Category: "Groceries", TagsJson: "[]", SplitMode: "equal"},
		{ID: "s2", GroupID: "g1", ExpenseDate: "2026-11-12", AmountMinor: 12000, Category: "Groceries", TagsJson: "[]", SplitMode: "equal"},
		{ID: "s3", GroupID: "g1", ExpenseDate: "2026-12-01", AmountMinor: 5000, Category: "Groceries", TagsJson: "[]", SplitMode: "equal"},
	}
	sumShort := aggregateSpendingFromRows(grp, shortExps, map[string][]sqlc.ExpenseItem{}, nil, SpendingAggregationOptions{
		Period: decPeriod,
		Scope:  SpendingScopeGroup,
		Now:    now,
	})
	// Prior 3 months (Sep, Oct, Nov): (9000 + 0 + 12000) / 3 = 7000; Dec projected: 5000*31/10 = 15500.
	pS := sumShort.Insights.Pace
	if pS == nil || pS.RollingAvgMonths != 3 || pS.RollingAvgMinor != 7000 || pS.ProjectedNetMinor != 15500 || pS.DeltaVsAvgMinor != 8500 {
		t.Fatalf("unexpected Case C pace: %+v", pS)
	}

	// Case D: 0 closed prior months -> rolling_avg_months == 0, rolling_avg_minor == 0, delta_vs_avg_minor == 0.
	firstMonthExps := []sqlc.Expense{
		{ID: "f1", GroupID: "g1", ExpenseDate: "2026-12-02", AmountMinor: 3000, Category: "Dining", TagsJson: "[]", SplitMode: "equal"},
	}
	sumFirst := aggregateSpendingFromRows(grp, firstMonthExps, map[string][]sqlc.ExpenseItem{}, nil, SpendingAggregationOptions{
		Period: decPeriod,
		Scope:  SpendingScopeGroup,
		Now:    now,
	})
	pF := sumFirst.Insights.Pace
	if pF == nil || pF.RollingAvgMonths != 0 || pF.RollingAvgMinor != 0 || pF.DeltaVsAvgMinor != 0 || pF.DailyAvgMinor != 300 || pF.ProjectedNetMinor != 9300 {
		t.Fatalf("unexpected Case D pace: %+v", pF)
	}

	// Case E: Net <= 0 in current month -> daily_avg_minor == 0, projected_net_minor == 0, delta_vs_avg_minor == -rolling_avg_minor.
	negExps := []sqlc.Expense{
		{ID: "n0", GroupID: "g1", ExpenseDate: "2026-11-15", AmountMinor: 10000, Category: "Shopping", TagsJson: "[]", SplitMode: "equal"},
		{ID: "n1", GroupID: "g1", ExpenseDate: "2026-12-02", AmountMinor: 2000, Category: "Shopping", TagsJson: "[]", SplitMode: "equal"},
	}
	negRefunds := []sqlc.Refund{
		{ID: "nr1", GroupID: "g1", ExpenseID: "n0", RefundDate: "2026-12-05", AmountMinor: 8000, Status: "confirmed", Mode: "proportional", SplitsJson: `{"u1":8000}`},
	}
	sumNeg := aggregateSpendingFromRows(grp, negExps, map[string][]sqlc.ExpenseItem{}, negRefunds, SpendingAggregationOptions{
		Period: decPeriod,
		Scope:  SpendingScopeGroup,
		Now:    now,
	})
	pN := sumNeg.Insights.Pace
	if pN == nil || pN.DailyAvgMinor != 0 || pN.ProjectedNetMinor != 0 || pN.RollingAvgMonths != 1 || pN.RollingAvgMinor != 10000 || pN.DeltaVsAvgMinor != -10000 {
		t.Fatalf("unexpected Case E pace (net <= 0): %+v", pN)
	}

	// Case F: scope=my_share parity on pace (using OwedByExp & CreditedByUser).
	owed := map[string]map[string]int64{
		"n0": {"u1": 5000, "u2": 5000},
		"n1": {"u1": 2000},
	}
	sumMS := aggregateSpendingFromRows(grp, negExps, map[string][]sqlc.ExpenseItem{}, negRefunds, SpendingAggregationOptions{
		Period:    decPeriod,
		Scope:     SpendingScopeMyShare,
		CallerID:  "u1",
		OwedByExp: owed,
		Now:       now,
	})
	// u1 net in Dec = 2000 - 8000 = -6000 (clamped to 0); u1 net in Nov = 5000.
	pMS := sumMS.Insights.Pace
	if pMS == nil || pMS.DailyAvgMinor != 0 || pMS.ProjectedNetMinor != 0 || pMS.RollingAvgMonths != 1 || pMS.RollingAvgMinor != 5000 || pMS.DeltaVsAvgMinor != -5000 {
		t.Fatalf("unexpected Case F my_share pace: %+v", pMS)
	}

	// Case G: Prior-month pending refund MUST NOT widen rolling_avg_months (only confirmed refunds/expenses count).
	pendingPriorExps := []sqlc.Expense{
		{ID: "p-oct", GroupID: "g1", ExpenseDate: "2026-10-10", AmountMinor: 10000, Category: "Groceries", TagsJson: "[]", SplitMode: "equal"},
		{ID: "p-nov", GroupID: "g1", ExpenseDate: "2026-11-10", AmountMinor: 20000, Category: "Groceries", TagsJson: "[]", SplitMode: "equal"},
		{ID: "p-dec", GroupID: "g1", ExpenseDate: "2026-12-02", AmountMinor: 5000, Category: "Groceries", TagsJson: "[]", SplitMode: "equal"},
	}
	pendingPriorRefunds := []sqlc.Refund{
		{ID: "r-aug-pending", GroupID: "g1", ExpenseID: "p-oct", RefundDate: "2026-08-05", AmountMinor: 1500, Status: "pending", Mode: "proportional", SplitsJson: `{"u1":1500}`},
	}
	sumPend := aggregateSpendingFromRows(grp, pendingPriorExps, map[string][]sqlc.ExpenseItem{}, pendingPriorRefunds, SpendingAggregationOptions{
		Period: decPeriod,
		Scope:  SpendingScopeGroup,
		Now:    now,
	})
	pPend := sumPend.Insights.Pace
	if pPend == nil || pPend.RollingAvgMonths != 2 || pPend.RollingAvgMinor != 15000 {
		t.Fatalf("expected pending refund in 2026-08 not to widen rolling_avg_months beyond 2, got %+v", pPend)
	}
}

func TestResolvePriorSpendingPeriod(t *testing.T) {
	// Jan -> Dec previous year
	jan, err := parseSpendingPeriod("month", "2026-01", "", "", "", "", time.Date(2026, 1, 15, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("parse jan: %v", err)
	}
	prevJan, ok := resolvePriorSpendingPeriod(jan)
	if !ok || prevJan.Key != "2025-12" || prevJan.Label != "December 2025" || prevJan.FromDate != "2025-12-01" || prevJan.ToDate != "2025-12-31" {
		t.Fatalf("prior of 2026-01 = (%+v, %v), want 2025-12 / December 2025", prevJan, ok)
	}

	// Q1 -> Q4 previous year
	q1, err := parseSpendingPeriod("quarter", "", "2026-Q1", "", "", "", time.Date(2026, 1, 15, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("parse q1: %v", err)
	}
	prevQ1, ok := resolvePriorSpendingPeriod(q1)
	if !ok || prevQ1.Key != "2025-Q4" || prevQ1.Label != "Q4 2025" || prevQ1.FromDate != "2025-10-01" || prevQ1.ToDate != "2025-12-31" {
		t.Fatalf("prior of 2026-Q1 = (%+v, %v), want 2025-Q4 / Q4 2025", prevQ1, ok)
	}

	// Year 0001 boundaries return false (no year 0000).
	for _, tc := range []struct {
		name string
		p    ResolvedSpendingPeriod
	}{
		{"month_0001_01", ResolvedSpendingPeriod{Period: SpendingPeriodMonth, Year: 1, Month: 1, Key: "0001-01"}},
		{"quarter_0001_Q1", ResolvedSpendingPeriod{Period: SpendingPeriodQuarter, Year: 1, Quarter: 1, Key: "0001-Q1"}},
		{"year_0001", ResolvedSpendingPeriod{Period: SpendingPeriodYear, Year: 1, Key: "0001"}},
		{"all_time", ResolvedSpendingPeriod{Period: SpendingPeriodAllTime, Key: "all_time"}},
	} {
		if got, ok := resolvePriorSpendingPeriod(tc.p); ok {
			t.Fatalf("%s: expected ok=false, got (%+v, true)", tc.name, got)
		}
	}

	// MonthSet override omits PriorNetMinor, DeltaMinor, and Insights.
	grp := sqlc.Group{ID: "g1", Currency: "USD"}
	exps := []sqlc.Expense{
		{ID: "e1", GroupID: "g1", ExpenseDate: "2026-11-10", AmountMinor: 10000, Category: "Dining", TagsJson: "[]", SplitMode: "equal"},
		{ID: "e2", GroupID: "g1", ExpenseDate: "2026-12-10", AmountMinor: 20000, Category: "Dining", TagsJson: "[]", SplitMode: "equal"},
	}
	now := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
	dec, _ := parseSpendingPeriod("month", "2026-12", "", "", "", "", now)
	msSum := aggregateSpendingFromRows(grp, exps, map[string][]sqlc.ExpenseItem{}, nil, SpendingAggregationOptions{
		Period:   dec,
		MonthSet: map[string]struct{}{"2026-12": {}},
		Scope:    SpendingScopeGroup,
		Now:      now,
	})
	if msSum.Insights != nil {
		t.Fatalf("expected nil Insights with MonthSet override, got %+v", msSum.Insights)
	}
	if len(msSum.ByCategory) != 1 || msSum.ByCategory[0].PriorNetMinor != nil || msSum.ByCategory[0].DeltaMinor != nil {
		t.Fatalf("expected nil PriorNetMinor/DeltaMinor with MonthSet override, got %+v", msSum.ByCategory)
	}
	if len(msSum.DailyNet) != 0 {
		t.Fatalf("expected empty DailyNet with MonthSet override, got %+v", msSum.DailyNet)
	}
	yr26, _ := parseSpendingPeriod("year", "", "", "2026", "", "", now)
	msYearSum := aggregateSpendingFromRows(grp, exps, map[string][]sqlc.ExpenseItem{}, nil, SpendingAggregationOptions{
		Period:   yr26,
		MonthSet: map[string]struct{}{"2026-11": {}, "2026-12": {}},
		Scope:    SpendingScopeGroup,
		Now:      now,
	})
	if msYearSum.Wrapped != nil {
		t.Fatalf("expected nil Wrapped with MonthSet override on year period, got %+v", msYearSum.Wrapped)
	}
}
