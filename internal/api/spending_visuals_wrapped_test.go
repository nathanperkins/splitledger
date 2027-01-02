package api

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/nathanperkins/splitledger/internal/db/sqlc"
)

func TestSpendingVisuals_ByCategoryNetAndDailyNet(t *testing.T) {
	ctx := context.Background()
	ts, _, q, sessions := newInternalTestServer(t)

	alex := seedInternalTestUser(t, ctx, q, "u-alex", "alex@example.com", "Alex", "")
	sam := seedInternalTestUser(t, ctx, q, "u-sam", "sam@example.com", "Sam", "")

	resp, body := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups", map[string]any{
		"name":           "Visuals Group",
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

	// October 2026 mixed-category receipt: Groceries $60 + Dining $40 = $100.
	mixID := postExp(map[string]any{
		"payee":           "Superstore",
		"description":     "Mixed run",
		"amount_minor":    10000,
		"expense_date":    "2026-10-05",
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"category":        "Groceries",
		"items": []map[string]any{
			{"name": "Produce", "amount_minor": 6000, "quantity": 1, "category": "Groceries", "assigned_user_ids": []string{alex.ID, sam.ID}},
			{"name": "Sushi", "amount_minor": 4000, "quantity": 1, "category": "Dining", "assigned_user_ids": []string{alex.ID, sam.ID}},
		},
	})
	// Refund $20 on Oct 10 (proportional: Groceries -$12, Dining -$8).
	postRefund(mixID, map[string]any{
		"description":         "Partial return",
		"refund_date":         "2026-10-10",
		"mode":                "proportional",
		"status":              "confirmed",
		"received_by_user_id": alex.ID,
		"amount_minor":        2000,
	})
	// Pending refund on Oct 11 (pending-only day: must NOT appear in DailyNet).
	postRefund(mixID, map[string]any{
		"description":         "Pending return",
		"refund_date":         "2026-10-11",
		"mode":                "proportional",
		"status":              "pending",
		"received_by_user_id": alex.ID,
		"amount_minor":        500,
	})
	// Pending refund on already-active Oct 05 (must NOT increment item_count or alter net_spend_minor).
	postRefund(mixID, map[string]any{
		"description":         "Pending same-day return",
		"refund_date":         "2026-10-05",
		"mode":                "proportional",
		"status":              "pending",
		"received_by_user_id": alex.ID,
		"amount_minor":        300,
	})
	// Expense + full confirmed refund on same day (Oct 15) netting to $0 (must remain active with item_count=2, zero category omitted from ByCategoryNet).
	zeroID := postExp(map[string]any{
		"payee":           "Bookshop",
		"description":     "Returned same day",
		"amount_minor":    2500,
		"expense_date":    "2026-10-15",
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"category":        "Shopping",
	})
	postRefund(zeroID, map[string]any{
		"description":         "Full return",
		"refund_date":         "2026-10-15",
		"mode":                "full",
		"status":              "confirmed",
		"received_by_user_id": alex.ID,
	})
	// Prior-month expense fully refunded in Nov 2026 to test negative-net bucket/day.
	novCarryID := postExp(map[string]any{
		"payee":           "Tech Shop",
		"description":     "Headphones",
		"amount_minor":    15000,
		"expense_date":    "2026-10-20",
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"category":        "Travel",
	})
	postRefund(novCarryID, map[string]any{
		"description":         "Returned headphones",
		"refund_date":         "2026-11-02",
		"mode":                "full",
		"status":              "confirmed",
		"received_by_user_id": alex.ID,
	})

	oct := getSpending(alex.ID, "period=month&month=2026-10&trend_months=3")
	if oct.Wrapped != nil {
		t.Fatalf("expected nil wrapped for month period, got %+v", oct.Wrapped)
	}
	if len(oct.DailyNet) != 4 {
		t.Fatalf("expected exactly 4 active daily_net points in Oct, got %+v", oct.DailyNet)
	}
	var dailySum int64
	for i, pt := range oct.DailyNet {
		if i > 0 && pt.Date <= oct.DailyNet[i-1].Date {
			t.Fatalf("daily_net not strictly sorted ascending: %+v", oct.DailyNet)
		}
		dailySum += pt.NetSpendMinor
	}
	if dailySum != oct.NetSpendMinor {
		t.Fatalf("sum(daily_net)=%d != net_spend_minor=%d (%+v)", dailySum, oct.NetSpendMinor, oct.DailyNet)
	}
	byDate := make(map[string]SpendingDailyPointDTO, len(oct.DailyNet))
	for _, pt := range oct.DailyNet {
		byDate[pt.Date] = pt
	}
	if oct.DailyNet[0].Date != "2026-10-05" || oct.DailyNet[1].Date != "2026-10-10" || oct.DailyNet[2].Date != "2026-10-15" || oct.DailyNet[3].Date != "2026-10-20" {
		t.Fatalf("unexpected Oct daily_net dates: %+v", oct.DailyNet)
	}
	if p := byDate["2026-10-05"]; p.NetSpendMinor != 10000 || p.ItemCount != 1 {
		t.Fatalf("pending refund on active Oct 05 must not affect net or count, got %+v", p)
	}
	if _, ok := byDate["2026-10-11"]; ok {
		t.Fatalf("pending-only date 2026-10-11 must not appear in daily_net: %+v", oct.DailyNet)
	}
	if _, ok := byDate["2026-11-02"]; ok {
		t.Fatalf("out-of-month date 2026-11-02 must not appear in Oct daily_net: %+v", oct.DailyNet)
	}
	if p := byDate["2026-10-10"]; p.NetSpendMinor != -2000 || p.ItemCount != 1 {
		t.Fatalf("expected Oct 10 refund-only day (-2000, count 1), got %+v", p)
	}
	if p := byDate["2026-10-15"]; p.NetSpendMinor != 0 || p.ItemCount != 2 {
		t.Fatalf("expected Oct 15 offset day (0, count 2), got %+v", p)
	}

	// DailyNet under scope=my_share uses exact owed minus credited share.
	octMS := getSpending(alex.ID, "period=month&month=2026-10&scope=my_share")
	if len(octMS.DailyNet) != 4 || octMS.DailyNet[0].NetSpendMinor != 5000 || octMS.DailyNet[1].NetSpendMinor != -1000 || octMS.DailyNet[2].NetSpendMinor != 0 || octMS.DailyNet[3].NetSpendMinor != 7500 {
		t.Fatalf("unexpected my_share Oct daily_net: %+v", octMS.DailyNet)
	}

	// Verify sum(bucket.ByCategoryNet) == bucket.NetSpendMinor across all trend buckets, and zero Shopping omitted.
	for _, b := range oct.Trends {
		var bSum int64
		for cat, v := range b.ByCategoryNet {
			if v == 0 {
				t.Fatalf("bucket %s leaked zero entry for %q: %+v", b.Key, cat, b.ByCategoryNet)
			}
			bSum += v
		}
		if bSum != b.NetSpendMinor {
			t.Fatalf("bucket %s sum(by_category_net)=%d != net_spend_minor=%d (%+v)", b.Key, bSum, b.NetSpendMinor, b.ByCategoryNet)
		}
		if b.Key == "2026-10" {
			if _, hasShop := b.ByCategoryNet["Shopping"]; hasShop {
				t.Fatalf("expected zero-net Shopping omitted from 2026-10 by_category_net, got %+v", b.ByCategoryNet)
			}
			if b.ByCategoryNet["Groceries"] != 4800 || b.ByCategoryNet["Dining"] != 3200 || b.ByCategoryNet["Travel"] != 15000 {
				t.Fatalf("unexpected 2026-10 by_category_net: %+v", b.ByCategoryNet)
			}
		}
	}

	// Negative-net month (Nov 2026: -$150 Travel refund).
	nov := getSpending(alex.ID, "period=month&month=2026-11&trend_months=3")
	if nov.NetSpendMinor != -15000 || len(nov.DailyNet) != 1 || nov.DailyNet[0].Date != "2026-11-02" || nov.DailyNet[0].NetSpendMinor != -15000 {
		t.Fatalf("unexpected negative-net Nov summary/daily: net=%d daily=%+v", nov.NetSpendMinor, nov.DailyNet)
	}
	for _, b := range nov.Trends {
		var bSum int64
		for _, v := range b.ByCategoryNet {
			bSum += v
		}
		if bSum != b.NetSpendMinor {
			t.Fatalf("nov trend bucket %s sum=%d != net=%d", b.Key, bSum, b.NetSpendMinor)
		}
	}

	// Quarter, Year, All-Time omit DailyNet.
	for _, qs := range []string{"period=quarter&quarter=2026-Q4", "period=year&year=2026", "period=all_time"} {
		s := getSpending(alex.ID, qs)
		if len(s.DailyNet) != 0 {
			t.Fatalf("expected daily_net omitted for %s, got %+v", qs, s.DailyNet)
		}
	}

	// Category filter on mixed receipt keeps Trends.ByCategoryNet and Wrapped.ByMember conserving exact net spend!
	q4Dining := getSpending(alex.ID, "period=quarter&quarter=2026-Q4&category=Dining")
	if q4Dining.NetSpendMinor != 3200 || q4Dining.Wrapped == nil {
		t.Fatalf("unexpected Q4 Dining summary: net=%d wrapped=%+v", q4Dining.NetSpendMinor, q4Dining.Wrapped)
	}
	for _, b := range q4Dining.Trends {
		var bSum int64
		for _, v := range b.ByCategoryNet {
			bSum += v
		}
		if bSum != b.NetSpendMinor {
			t.Fatalf("Q4 Dining trend %s sum(by_category_net)=%d != net=%d", b.Key, bSum, b.NetSpendMinor)
		}
	}
	if len(q4Dining.Wrapped.ByMember) != 2 {
		t.Fatalf("expected 2 members on Q4 Dining wrapped, got %+v", q4Dining.Wrapped.ByMember)
	}
	var mSum int64
	for _, m := range q4Dining.Wrapped.ByMember {
		if m.NetSpendMinor != 1600 {
			t.Fatalf("expected each member net=1600 on Q4 Dining, got %+v", q4Dining.Wrapped.ByMember)
		}
		mSum += m.NetSpendMinor
	}
	if mSum != q4Dining.NetSpendMinor {
		t.Fatalf("Q4 Dining sum(wrapped.by_member)=%d != net_spend_minor=%d (%+v)", mSum, q4Dining.NetSpendMinor, q4Dining.Wrapped.ByMember)
	}
	if q4Dining.Wrapped.BiggestExpense == nil || q4Dining.Wrapped.BiggestExpense.AmountMinor != 4000 || q4Dining.Wrapped.BiggestExpense.Category != "Dining" {
		t.Fatalf("unexpected Q4 Dining biggest_expense: %+v", q4Dining.Wrapped.BiggestExpense)
	}

	// scope=my_share&category=Dining scales both BiggestExpense and ByMember accurately.
	q4DiningMS := getSpending(alex.ID, "period=quarter&quarter=2026-Q4&scope=my_share&category=Dining")
	if q4DiningMS.NetSpendMinor != 1600 || q4DiningMS.Wrapped == nil || q4DiningMS.Wrapped.BiggestExpense.AmountMinor != 2000 || len(q4DiningMS.Wrapped.ByMember) != 1 || q4DiningMS.Wrapped.ByMember[0].NetSpendMinor != 1600 {
		t.Fatalf("unexpected my_share Q4 Dining wrapped: net=%d wrapped=%+v", q4DiningMS.NetSpendMinor, q4DiningMS.Wrapped)
	}

	// Direct aggregation checks: mixed-case category merging ("dining" vs "Dining"),
	// negative-net category inside a positive-net month, odd-penny AllocateExactWeights,
	// and negative matchedMinor in scaleMemberMapForFilter via AllocateSignedExactWeights.
	unitGrp := sqlc.Group{ID: "g-unit", Currency: "USD", CategoriesJson: `["Groceries","Dining","Travel"]`}
	unitNow := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
	unitDec, _ := parseSpendingPeriod("month", "2026-12", "", "", "", "", unitNow)
	unitExps := []sqlc.Expense{
		{ID: "u1", GroupID: "g-unit", ExpenseDate: "2026-12-01", AmountMinor: 1000, Category: "dining", TagsJson: "[]", SplitMode: "equal"},
		{ID: "u2", GroupID: "g-unit", ExpenseDate: "2026-12-02", AmountMinor: 500, Category: "Dining", TagsJson: "[]", SplitMode: "equal"},
		{ID: "u3", GroupID: "g-unit", ExpenseDate: "2026-12-03", AmountMinor: 5000, Category: "Groceries", TagsJson: "[]", SplitMode: "equal"},
		{ID: "u4", GroupID: "g-unit", ExpenseDate: "2026-11-20", AmountMinor: 2000, Category: "Travel", TagsJson: "[]", SplitMode: "equal"},
	}
	unitRefs := []sqlc.Refund{
		{ID: "ur1", GroupID: "g-unit", ExpenseID: "u4", RefundDate: "2026-12-04", AmountMinor: 2000, Status: "confirmed", Mode: "full", SplitsJson: `{"u-a":1000,"u-b":1000}`},
	}
	unitSum := aggregateSpendingFromRows(unitGrp, unitExps, map[string][]sqlc.ExpenseItem{}, unitRefs, SpendingAggregationOptions{
		Period:        unitDec,
		Scope:         SpendingScopeGroup,
		IncludeTrends: true,
		TrendMonths:   2,
		Now:           unitNow,
	})
	if unitSum.NetSpendMinor != 4500 {
		t.Fatalf("expected positive net month 4500, got %d", unitSum.NetSpendMinor)
	}
	var decBucket SpendingTrendBucketDTO
	for _, b := range unitSum.Trends {
		if b.Key == "2026-12" {
			decBucket = b
		}
	}
	if decBucket.ByCategoryNet["Dining"] != 1500 || decBucket.ByCategoryNet["Groceries"] != 5000 || decBucket.ByCategoryNet["Travel"] != -2000 {
		t.Fatalf("expected merged Dining=1500, Groceries=5000, negative Travel=-2000 inside positive month, got %+v", decBucket.ByCategoryNet)
	}

	// Odd-penny unequal mixed receipt (101 cents split 1:2 weights -> 34/67).
	oddScaled := scaleMemberMapForFilter(SpendingScopeGroup, "u-a", map[string]int64{"u-a": 1, "u-b": 2}, 300, 101, true)
	if oddScaled["u-a"]+oddScaled["u-b"] != 101 {
		t.Fatalf("odd-penny scaleMemberMapForFilter did not conserve 101: %+v", oddScaled)
	}
	// Negative matchedMinor with positive weights uses AllocateSignedExactWeights.
	negScaled := scaleMemberMapForFilter(SpendingScopeGroup, "u-a", map[string]int64{"u-a": 1, "u-b": 2}, 300, -101, true)
	if negScaled["u-a"]+negScaled["u-b"] != -101 || negScaled["u-a"] >= 0 || negScaled["u-b"] >= 0 {
		t.Fatalf("negative scaleMemberMapForFilter did not conserve -101 via signed allocation: %+v", negScaled)
	}
}

func TestSpendingWrapped_HighlightsAndTags(t *testing.T) {
	ctx := context.Background()
	ts, _, q, sessions := newInternalTestServer(t)

	alex := seedInternalTestUser(t, ctx, q, "u-alex", "alex@example.com", "Alex", "")
	sam := seedInternalTestUser(t, ctx, q, "u-sam", "sam@example.com", "Sam", "")

	resp, body := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups", map[string]any{
		"name":           "Wrapped Group",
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

	postExp := func(userID string, payload map[string]any) string {
		r, b := doRefundReq(t, ts, sessions, userID, http.MethodPost, "/api/groups/"+grp.ID+"/expenses", payload)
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
	getTagsRaw := func(userID, qs string) (SpendingTagsResponseDTO, []byte) {
		r, b := doRefundReq(t, ts, sessions, userID, http.MethodGet, "/api/groups/"+grp.ID+"/spending/tags?"+qs, nil)
		if r.StatusCode != http.StatusOK {
			t.Fatalf("get tags %q status=%d body=%s", qs, r.StatusCode, string(b))
		}
		var out SpendingTagsResponseDTO
		if err := json.Unmarshal(b, &out); err != nil {
			t.Fatalf("decode tags %q: %v", qs, err)
		}
		return out, b
	}

	// Empty year omits Wrapped.
	emptyYear := getSpending(alex.ID, "period=year&year=2024")
	if emptyYear.Wrapped != nil {
		t.Fatalf("expected nil wrapped on empty year, got %+v", emptyYear.Wrapped)
	}

	// Single active month in 2025 omits HighestSpendMonth.
	solo25ID := postExp(alex.ID, map[string]any{
		"payee":           "Solo Cafe",
		"description":     "Coffee",
		"amount_minor":    1200,
		"expense_date":    "2025-03-10",
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"category":        "Dining",
		"tags":            []string{"solo-month"},
	})
	y25 := getSpending(alex.ID, "period=year&year=2025")
	if y25.Wrapped == nil || y25.Wrapped.HighestSpendMonth != nil || y25.Wrapped.ExpenseCount != 1 {
		t.Fatalf("expected single-month 2025 wrapped with nil HighestSpendMonth, got %+v", y25.Wrapped)
	}

	// Refund-only period (2025-Q2): 0 expenses, 1 confirmed refund -> Wrapped != nil with BiggestExpense/MostVisitedMerchant/HighestSpendMonth nil.
	postRefund(solo25ID, map[string]any{
		"description":         "Delayed refund",
		"refund_date":         "2025-04-05",
		"mode":                "full",
		"status":              "confirmed",
		"received_by_user_id": alex.ID,
	})
	q2_25 := getSpending(alex.ID, "period=quarter&quarter=2025-Q2")
	if q2_25.Wrapped == nil || q2_25.Wrapped.ExpenseCount != 0 || q2_25.Wrapped.RefundCount != 1 || q2_25.Wrapped.TotalRefundsRecoveredMinor != 1200 {
		t.Fatalf("unexpected refund-only wrapped: %+v", q2_25.Wrapped)
	}
	if q2_25.Wrapped.BiggestExpense != nil || q2_25.Wrapped.MostVisitedMerchant != nil || q2_25.Wrapped.HighestSpendMonth != nil {
		t.Fatalf("expected nil expense/merchant/month on refund-only wrapped, got %+v", q2_25.Wrapped)
	}

	// Year 2026: test tie-breaking on BiggestExpense (newer date wins), MostVisitedMerchant (visits desc, net desc), HighestSpendMonth.
	// Alpha Cafe: 2 visits, $30 total net. Beta Roasters: 2 visits, $50 total net (Beta wins tie!).
	postExp(alex.ID, map[string]any{
		"payee":           "Alpha Cafe",
		"description":     "Latte 1",
		"amount_minor":    1500,
		"expense_date":    "2026-01-05",
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"category":        "Dining",
		"tags":            []string{"trip"},
	})
	postExp(alex.ID, map[string]any{
		"payee":           "Alpha Cafe",
		"description":     "Latte 2",
		"amount_minor":    1500,
		"expense_date":    "2026-01-06",
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"category":        "Dining",
	})
	postExp(alex.ID, map[string]any{
		"payee":           "Beta Roasters",
		"description":     "Beans 1",
		"amount_minor":    2500,
		"expense_date":    "2026-02-10",
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"category":        "Groceries",
		"tags":            []string{"trip"},
	})
	postExp(alex.ID, map[string]any{
		"payee":           "Beta Roasters",
		"description":     "Beans 2",
		"amount_minor":    2500,
		"expense_date":    "2026-02-11",
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"category":        "Groceries",
		"tags":            []string{"trip"},
	})
	// Sam-only personal expense (caller Alex owes 0): huge $500 at Alpha Cafe in 2026-03.
	// In group scope it wins BiggestExpense and gives Alpha Cafe 3 visits; in Alex's my_share it is excluded!
	samPersonalID := postExp(sam.ID, map[string]any{
		"payee":           "Alpha Cafe",
		"description":     "Sam private event",
		"amount_minor":    50000,
		"expense_date":    "2026-03-01",
		"paid_by_user_id": sam.ID,
		"split_mode":      "personal",
		"category":        "Dining",
	})
	// Two tied $200 expenses: older on 2026-01-20, newer on 2026-04-12 -> newer wins when Sam's personal is excluded.
	postExp(alex.ID, map[string]any{
		"payee":           "Older Hotel",
		"description":     "Jan stay",
		"amount_minor":    20000,
		"expense_date":    "2026-01-20",
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"category":        "Travel",
		"tags":            []string{"trip"},
	})
	newerHotelID := postExp(alex.ID, map[string]any{
		"payee":           "Newer Hotel",
		"description":     "Apr stay",
		"amount_minor":    20000,
		"expense_date":    "2026-04-12",
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"category":        "Travel",
		"tags":            []string{"trip"},
	})
	// Confirmed refund on Newer Hotel ($40.00) received by Sam, credited equally.
	postRefund(newerHotelID, map[string]any{
		"description":         "Resort fee waived",
		"refund_date":         "2026-04-15",
		"mode":                "proportional",
		"status":              "confirmed",
		"received_by_user_id": sam.ID,
		"amount_minor":        4000,
	})
	// Pending refund must NOT count toward RefundCount, TotalRefundsRecoveredMinor, or merchant net.
	postRefund(newerHotelID, map[string]any{
		"description":         "Pending deposit",
		"refund_date":         "2026-04-16",
		"mode":                "proportional",
		"status":              "pending",
		"received_by_user_id": alex.ID,
		"amount_minor":        1000,
	})

	y26 := getSpending(alex.ID, "period=year&year=2026")
	w := y26.Wrapped
	if w == nil {
		t.Fatalf("expected wrapped for 2026")
	}
	if w.BiggestExpense == nil || w.BiggestExpense.ExpenseID != samPersonalID || w.BiggestExpense.AmountMinor != 50000 {
		t.Fatalf("expected Sam personal $500 expense in group scope, got %+v", w.BiggestExpense)
	}
	if w.MostVisitedMerchant == nil || w.MostVisitedMerchant.DisplayName != "Alpha Cafe" || w.MostVisitedMerchant.VisitCount != 3 || w.MostVisitedMerchant.NetSpendMinor != 53000 {
		t.Fatalf("expected Alpha Cafe (3 visits, $530) in group scope, got %+v", w.MostVisitedMerchant)
	}
	// Mar: 50000 (Sam personal) beats Jan (23000), Feb (5000), Apr (16000).
	if w.HighestSpendMonth == nil || w.HighestSpendMonth.Month != "2026-03" || w.HighestSpendMonth.Label != "March 2026" || w.HighestSpendMonth.NetSpendMinor != 50000 {
		t.Fatalf("unexpected group HighestSpendMonth: %+v", w.HighestSpendMonth)
	}
	if w.TotalRefundsRecoveredMinor != 4000 || w.ExpenseCount != 7 || w.RefundCount != 1 {
		t.Fatalf("unexpected wrapped totals/counts: %+v", w)
	}
	if len(w.ByMember) != 2 {
		t.Fatalf("expected 2 members on period wrapped, got %+v", w.ByMember)
	}
	var memberSum int64
	for _, m := range w.ByMember {
		memberSum += m.NetSpendMinor
	}
	if memberSum != y26.NetSpendMinor {
		t.Fatalf("wrapped by_member sum=%d != net=%d", memberSum, y26.NetSpendMinor)
	}

	// scope=my_share excludes Sam's personal expense -> Newer Hotel wins tie-break, Beta Roasters wins visit tie-break, January 2026 wins highest month!
	y26MS := getSpending(alex.ID, "period=year&year=2026&scope=my_share")
	wms := y26MS.Wrapped
	if wms == nil ||
		wms.BiggestExpense == nil || wms.BiggestExpense.ExpenseID != newerHotelID || wms.BiggestExpense.AmountMinor != 10000 ||
		wms.MostVisitedMerchant == nil || wms.MostVisitedMerchant.DisplayName != "Beta Roasters" || wms.MostVisitedMerchant.VisitCount != 2 || wms.MostVisitedMerchant.NetSpendMinor != 2500 ||
		wms.TotalRefundsRecoveredMinor != 2000 ||
		wms.HighestSpendMonth == nil || wms.HighestSpendMonth.Month != "2026-01" || wms.HighestSpendMonth.NetSpendMinor != 11500 ||
		len(wms.ByMember) != 1 || wms.ByMember[0].UserID != alex.ID || wms.ByMember[0].NetSpendMinor != y26MS.NetSpendMinor {
		t.Fatalf("unexpected my_share wrapped: %+v", wms)
	}

	// period=all_time includes Wrapped != nil.
	allTime := getSpending(alex.ID, "period=all_time")
	if allTime.Wrapped == nil || allTime.Wrapped.ExpenseCount != 8 || allTime.Wrapped.RefundCount != 2 {
		t.Fatalf("expected all_time wrapped (8 expenses, 2 confirmed refunds), got %+v", allTime.Wrapped)
	}

	// Tags wrapped (selected tag omits raw JSON "by_member" inside "wrapped", retains top-level ByMember).
	tagTrip, tagTripRaw := getTagsRaw(alex.ID, "tag=trip")
	var rawMap map[string]any
	if err := json.Unmarshal(tagTripRaw, &rawMap); err != nil {
		t.Fatalf("decode raw tags json: %v", err)
	}
	wrappedJSON, ok := rawMap["wrapped"].(map[string]any)
	if !ok {
		t.Fatalf("expected wrapped object in raw tags JSON: %s", string(tagTripRaw))
	}
	if _, leaked := wrappedJSON["by_member"]; leaked {
		t.Fatalf("expected by_member absent inside tags wrapped JSON: %s", string(tagTripRaw))
	}
	if tagTrip.Wrapped == nil || tagTrip.Wrapped.ByMember != nil || len(tagTrip.ByMember) != 2 {
		t.Fatalf("expected tag wrapped without duplicated by_member, got wrapped=%+v top_members=%+v", tagTrip.Wrapped, tagTrip.ByMember)
	}
	if tagTrip.Wrapped.BiggestExpense == nil || tagTrip.Wrapped.BiggestExpense.ExpenseID != newerHotelID {
		t.Fatalf("unexpected trip tag biggest_expense: %+v", tagTrip.Wrapped.BiggestExpense)
	}
	if tagTrip.Wrapped.MostVisitedMerchant == nil || tagTrip.Wrapped.MostVisitedMerchant.DisplayName != "Beta Roasters" || tagTrip.Wrapped.MostVisitedMerchant.VisitCount != 2 {
		t.Fatalf("unexpected trip tag most_visited_merchant: %+v", tagTrip.Wrapped.MostVisitedMerchant)
	}
	if tagTrip.Wrapped.HighestSpendMonth == nil || tagTrip.Wrapped.HighestSpendMonth.Month != "2026-01" || tagTrip.Wrapped.HighestSpendMonth.NetSpendMinor != 21500 {
		t.Fatalf("unexpected trip tag highest_spend_month: %+v", tagTrip.Wrapped.HighestSpendMonth)
	}
	if tagTrip.Wrapped.TotalRefundsRecoveredMinor != 4000 || tagTrip.Wrapped.ExpenseCount != 5 || tagTrip.Wrapped.RefundCount != 1 {
		t.Fatalf("unexpected trip tag wrapped counts: %+v", tagTrip.Wrapped)
	}

	// Tags wrapped under scope=my_share.
	tagTripMS, _ := getTagsRaw(alex.ID, "tag=trip&scope=my_share")
	if tagTripMS.Wrapped == nil || tagTripMS.Wrapped.ByMember != nil || tagTripMS.Wrapped.BiggestExpense.AmountMinor != 10000 || tagTripMS.Wrapped.TotalRefundsRecoveredMinor != 2000 {
		t.Fatalf("unexpected my_share trip tag wrapped: %+v", tagTripMS.Wrapped)
	}

	// Untagged wrapped (Alpha Cafe Latte 2 in Jan + Sam personal at Alpha Cafe in Mar -> 2 visits, Mar wins highest month).
	tagUnt, _ := getTagsRaw(alex.ID, "untagged=true")
	if tagUnt.Wrapped == nil || tagUnt.Wrapped.ByMember != nil || tagUnt.Wrapped.ExpenseCount != 2 || tagUnt.Wrapped.MostVisitedMerchant == nil || tagUnt.Wrapped.MostVisitedMerchant.DisplayName != "Alpha Cafe" || tagUnt.Wrapped.HighestSpendMonth == nil || tagUnt.Wrapped.HighestSpendMonth.Month != "2026-03" {
		t.Fatalf("unexpected untagged wrapped: %+v", tagUnt.Wrapped)
	}

	// Unselected tag overview omits Wrapped.
	tagOverview, _ := getTagsRaw(alex.ID, "")
	if tagOverview.Wrapped != nil {
		t.Fatalf("expected nil wrapped when no tag selected, got %+v", tagOverview.Wrapped)
	}

	// Direct unit checks for tie-breaking helpers:
	// 1. MostVisitedMerchant: confirmed refund breaks visit-count tie; pending refund excluded; merchant_key asc breaks final tie.
	tieMerch := pickMostVisitedMerchant(map[string]*merchantAggEntry{
		"zeta":  {key: "zeta", visitCount: 2, gross: 5000, confirmed: 0, pending: 4000, expPayeeNames: map[string]int{"Zeta": 2}},
		"alpha": {key: "alpha", visitCount: 2, gross: 6000, confirmed: 2000, pending: 0, expPayeeNames: map[string]int{"Alpha": 2}},
	})
	if tieMerch == nil || tieMerch.MerchantKey != "zeta" || tieMerch.NetSpendMinor != 5000 {
		t.Fatalf("expected Zeta (confirmed refund drops Alpha net to 4000; pending excluded from Zeta), got %+v", tieMerch)
	}
	keyTieMerch := pickMostVisitedMerchant(map[string]*merchantAggEntry{
		"beta":  {key: "beta", visitCount: 2, gross: 4000, expPayeeNames: map[string]int{"Beta": 2}},
		"alpha": {key: "alpha", visitCount: 2, gross: 4000, expPayeeNames: map[string]int{"Alpha": 2}},
	})
	if keyTieMerch == nil || keyTieMerch.MerchantKey != "alpha" {
		t.Fatalf("expected alpha key asc to win final merchant tie-break, got %+v", keyTieMerch)
	}

	// 2. HighestSpendMonth: all <= 0 omitted, $0 offset month counts as active, equal max tie-breaks ym desc.
	if got := pickHighestSpendMonth(map[string]int64{"2026-01": -500, "2026-02": -100}); got != nil {
		t.Fatalf("expected nil highest spend month when all months <= 0, got %+v", got)
	}
	if got := pickHighestSpendMonth(map[string]int64{"2026-01": 0, "2026-02": 500}); got == nil || got.Month != "2026-02" {
		t.Fatalf("expected 2026-02 highest spend month when Jan netted to 0, got %+v", got)
	}
	if got := pickHighestSpendMonth(map[string]int64{"2026-01": 1000, "2026-05": 1000}); got == nil || got.Month != "2026-05" {
		t.Fatalf("expected 2026-05 to win equal HighestSpendMonth tie-break, got %+v", got)
	}

	// 3. Both directions of isBetterBiggestExpense (same amount+date ID asc, and opposite).
	if !isBetterBiggestExpense(&SpendingWrappedExpenseDTO{ExpenseID: "b", Date: "2026-05-01", AmountMinor: 100}, 100, "2026-05-01", "a") {
		t.Fatalf("expected smaller ID 'a' to win same-amount same-date tie-break")
	}
	if isBetterBiggestExpense(&SpendingWrappedExpenseDTO{ExpenseID: "a", Date: "2026-05-01", AmountMinor: 100}, 100, "2026-05-01", "b") {
		t.Fatalf("expected larger ID 'b' not to replace 'a' on same-amount same-date tie-break")
	}
}
