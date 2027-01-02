package api

import (
	"encoding/csv"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestSpendingMultiCategoryFiltersExportsAndTrends(t *testing.T) {
	ts, sessions, _, alex, sam, _, _, _ := setupRefundAPITest(t)

	resp, body := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups", map[string]any{
		"name":           "Multi Cat Group",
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
	cats := append(slices.Clone(grp.Categories), "Health, Wellness")
	icons := make(map[string]string, len(grp.CategoryIcons)+1)
	for k, v := range grp.CategoryIcons {
		icons[k] = v
	}
	icons["Health, Wellness"] = "💊"
	patchResp, patchBody := doRefundReq(t, ts, sessions, alex.ID, http.MethodPatch, "/api/groups/"+gid, map[string]any{
		"categories":     cats,
		"category_icons": icons,
	})
	if patchResp.StatusCode != http.StatusOK {
		t.Fatalf("patch group categories status=%d body=%s", patchResp.StatusCode, string(patchBody))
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

	// Prior month (2026-11) expenses to exercise category_movers gating & scoping.
	mustExp(map[string]any{
		"description":     "Nov Groceries",
		"category":        "Groceries",
		"amount_minor":    10000,
		"expense_date":    "2026-11-10",
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
	})
	mustExp(map[string]any{
		"description":     "Nov Travel",
		"category":        "Travel",
		"amount_minor":    90000,
		"expense_date":    "2026-11-12",
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
	})

	// Current target month (2026-12):
	// 1) Mixed 3-slice itemized receipt with tax, tip, and negative proportional discount:
	//    Produce (Groceries) $40.00 + Hot bar (Dining) $25.00 + Soap (Household) $35.00 = $100.00 subtotal.
	//    Proportional pool: -$10.00 coupon + $9.00 tax + $11.00 tip = +$10.00 (+10% exact).
	//    Allocated slices: Groceries $44.00 (4400) + Dining $27.50 (2750) + Household $38.50 (3850) = $110.00 (11000).
	//    When filtering Groceries + Dining -> exact combined slice = $71.50 (7150 minor).
	mixed := mustExp(map[string]any{
		"payee":           "Supermart",
		"description":     "Mixed run",
		"category":        "Groceries",
		"amount_minor":    11000,
		"tax_minor":       900,
		"tip_minor":       1100,
		"expense_date":    "2026-12-03",
		"paid_by_user_id": alex.ID,
		"split_mode":      "itemized",
		"items": []map[string]any{
			{"name": "Produce", "category": "Groceries", "quantity": 1, "amount_minor": 4000, "assigned_user_ids": []string{alex.ID, sam.ID}},
			{"name": "Hot bar", "category": "Dining", "quantity": 1, "amount_minor": 2500, "assigned_user_ids": []string{alex.ID, sam.ID}},
			{"name": "Soap", "category": "Household", "quantity": 1, "amount_minor": 3500, "assigned_user_ids": []string{alex.ID, sam.ID}},
			{"name": "Coupon", "allocation_mode": "proportional", "quantity": 1, "amount_minor": -1000},
		},
	})
	hotBarID := ""
	for _, it := range mixed.Items {
		if it.Name == "Hot bar" {
			hotBarID = it.ID
			break
		}
	}
	if hotBarID == "" {
		t.Fatalf("missing Hot bar item id in %+v", mixed.Items)
	}
	// Items-mode confirmed refund for Hot bar (Dining slice = 2750 minor including proportional tax/tip/coupon).
	mustRef(mixed.ID, map[string]any{
		"description":         "Hot bar return",
		"refund_date":         "2026-12-04",
		"received_by_user_id": alex.ID,
		"mode":                "items",
		"status":              "confirmed",
		"items":               []map[string]any{{"expense_item_id": hotBarID, "quantity": 1}},
	})
	// Partial confirmed refund on mixed receipt (proportional): $11.00 -> Groceries 440, Dining 275, Household 385.
	mustRef(mixed.ID, map[string]any{
		"description":         "Partial return",
		"amount_minor":        1100,
		"refund_date":         "2026-12-04",
		"received_by_user_id": alex.ID,
		"mode":                "proportional",
		"status":              "confirmed",
	})

	// 2) Pure Dining shared expense: $50.00 (Alex owes $25.00, Sam owes $25.00).
	mustExp(map[string]any{
		"payee":           "Bistro",
		"description":     "Dinner",
		"category":        "Dining",
		"amount_minor":    5000,
		"expense_date":    "2026-12-05",
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
	})

	// 3) Personal Groceries expense (excluded under shared_only=true): $20.00.
	mustExp(map[string]any{
		"payee":           "Corner Shop",
		"description":     "Solo snacks",
		"category":        "Groceries",
		"amount_minor":    2000,
		"expense_date":    "2026-12-06",
		"paid_by_user_id": alex.ID,
		"split_mode":      "personal",
	})

	// 4) Unselected category expense (Travel): $300.00.
	mustExp(map[string]any{
		"payee":           "Airlines",
		"description":     "Flight",
		"category":        "Travel",
		"amount_minor":    30000,
		"expense_date":    "2026-12-07",
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
	})

	// 5) Category with a literal comma: "Health, Wellness" $18.00.
	mustExp(map[string]any{
		"payee":           "Pharmacy",
		"description":     "Vitamins",
		"category":        "Health, Wellness",
		"amount_minor":    1800,
		"expense_date":    "2026-12-08",
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
	})

	getSummary := func(query string) SpendingSummaryDTO {
		t.Helper()
		r, b := doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gid+"/spending?"+query, nil)
		if r.StatusCode != http.StatusOK {
			t.Fatalf("GET spending?%s status=%d body=%s", query, r.StatusCode, string(b))
		}
		var out SpendingSummaryDTO
		if err := json.Unmarshal(b, &out); err != nil {
			t.Fatalf("decode spending: %v", err)
		}
		return out
	}

	assertInvariants := func(label string, s SpendingSummaryDTO) {
		t.Helper()
		if s.GrossSpendMinor-s.ConfirmedRefundsMinor != s.NetSpendMinor {
			t.Fatalf("%s: gross(%d) - confirmed(%d) != net(%d)", label, s.GrossSpendMinor, s.ConfirmedRefundsMinor, s.NetSpendMinor)
		}
		var catSum int64
		for _, c := range s.ByCategory {
			catSum += c.NetSpendMinor
		}
		if catSum != s.NetSpendMinor {
			t.Fatalf("%s: sum(ByCategory)=%d != net=%d (%+v)", label, catSum, s.NetSpendMinor, s.ByCategory)
		}
	}

	// Single category: populates both active_category and active_categories, omits category_movers.
	single := getSummary("period=month&month=2026-12&category=Groceries")
	if single.ActiveCategory != "Groceries" || !slices.Equal(single.ActiveCategories, []string{"Groceries"}) {
		t.Fatalf("single category active fields mismatch: %q / %v", single.ActiveCategory, single.ActiveCategories)
	}
	if single.Insights != nil && len(single.Insights.CategoryMovers) != 0 {
		t.Fatalf("single category must omit category_movers, got %+v", single.Insights.CategoryMovers)
	}
	assertInvariants("single", single)

	// Two categories (with duplicate casing): Groceries + Dining.
	// Gross: mixed (4400+2750=7150) + Bistro (5000) + Solo snacks (2000) = 14150.
	// Confirmed refunds: items Hot bar (2750) + proportional (440+275=715) = 3465.
	// Net: 14150 - 3465 = 10685.
	multi := getSummary("period=month&month=2026-12&category=groceries&category=Dining&category=GROCERIES&include_items=true")
	if multi.ActiveCategory != "" {
		t.Fatalf("expected active_category omitted for 2+ categories, got %q", multi.ActiveCategory)
	}
	if !slices.Equal(multi.ActiveCategories, []string{"Groceries", "Dining"}) {
		t.Fatalf("expected canonical active_categories [Groceries Dining], got %v", multi.ActiveCategories)
	}
	if multi.GrossSpendMinor != 14150 || multi.ConfirmedRefundsMinor != 3465 || multi.NetSpendMinor != 10685 {
		t.Fatalf("multi totals mismatch: gross=%d confirmed=%d net=%d", multi.GrossSpendMinor, multi.ConfirmedRefundsMinor, multi.NetSpendMinor)
	}
	assertInvariants("multi", multi)

	// Mixed receipt filtered_category_minor equals exact sum of matching slices (7150).
	foundMixed := false
	for _, it := range multi.Items {
		if it.ID == mixed.ID {
			foundMixed = true
			if it.FilteredCategoryMinor != 7150 {
				t.Fatalf("mixed receipt filtered_category_minor = %d, want 7150", it.FilteredCategoryMinor)
			}
		}
	}
	if !foundMixed {
		t.Fatalf("expected mixed receipt in filtered items: %+v", multi.Items)
	}

	// CategoryMovers MUST be present and strictly scoped to Groceries/Dining (NOT Travel!).
	if multi.Insights == nil || len(multi.Insights.CategoryMovers) == 0 {
		t.Fatalf("expected category_movers when 2+ categories selected, got %+v", multi.Insights)
	}
	for _, m := range multi.Insights.CategoryMovers {
		if m.Category != "Groceries" && m.Category != "Dining" {
			t.Fatalf("unexpected unselected category mover %+v", m)
		}
	}

	// shared_only=true excludes Solo snacks ($20.00): gross=12150, confirmed=3465, net=8685.
	shared := getSummary("period=month&month=2026-12&category=Groceries&category=Dining&shared_only=true")
	if shared.GrossSpendMinor != 12150 || shared.ConfirmedRefundsMinor != 3465 || shared.NetSpendMinor != 8685 {
		t.Fatalf("shared_only multi totals mismatch: gross=%d confirmed=%d net=%d", shared.GrossSpendMinor, shared.ConfirmedRefundsMinor, shared.NetSpendMinor)
	}
	assertInvariants("shared_multi", shared)

	// my_share scope: mixed Alex share (7150/2 = 3575), Bistro (2500), Solo (2000) -> gross=8075.
	// Refunds: items Hot bar (1375) + proportional (220 + 138 = 358) -> confirmed=1733, net=6342.
	myShare := getSummary("period=month&month=2026-12&scope=my_share&category=Groceries&category=Dining")
	if myShare.GrossSpendMinor != 8075 {
		t.Fatalf("my_share multi gross mismatch: gross=%d confirmed=%d net=%d", myShare.GrossSpendMinor, myShare.ConfirmedRefundsMinor, myShare.NetSpendMinor)
	}
	assertInvariants("my_share_multi", myShare)

	// Category with literal comma preserved when exploded.
	commaQuery := "period=month&month=2026-12&category=" + url.QueryEscape("Health, Wellness") + "&category=Dining"
	commaSum := getSummary(commaQuery)
	if !slices.Equal(commaSum.ActiveCategories, []string{"Health, Wellness", "Dining"}) {
		t.Fatalf("literal comma category corrupted: %v", commaSum.ActiveCategories)
	}
	if commaSum.GrossSpendMinor != 9550 { // 1800 + 2750 + 5000
		t.Fatalf("comma category gross=%d, want 9550", commaSum.GrossSpendMinor)
	}
	assertInvariants("comma_multi", commaSum)

	// Trends endpoint with repeated category=.
	r, b := doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gid+"/spending/trends?month=2026-12&months=2&category=Groceries&category=Dining", nil)
	if r.StatusCode != http.StatusOK {
		t.Fatalf("GET trends status=%d body=%s", r.StatusCode, string(b))
	}
	var trends SpendingTrendsDTO
	if err := json.Unmarshal(b, &trends); err != nil {
		t.Fatalf("decode trends: %v", err)
	}
	if trends.ActiveCategory != "" || !slices.Equal(trends.ActiveCategories, []string{"Groceries", "Dining"}) {
		t.Fatalf("trends active fields mismatch: %q / %v", trends.ActiveCategory, trends.ActiveCategories)
	}
	if len(trends.Points) != 2 || trends.Points[0].NetSpendMinor != 10000 || trends.Points[1].NetSpendMinor != 10685 {
		t.Fatalf("trends points mismatch: %+v", trends.Points)
	}

	// JSON export with repeated category=.
	r, b = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gid+"/spending/export?format=json&period=month&month=2026-12&category=Groceries&category=Dining", nil)
	if r.StatusCode != http.StatusOK {
		t.Fatalf("GET export json status=%d body=%s", r.StatusCode, string(b))
	}
	var report SpendingReportExport
	if err := json.Unmarshal(b, &report); err != nil {
		t.Fatalf("decode export json: %v", err)
	}
	if report.Filters.Category != "" || !slices.Equal(report.Filters.Categories, []string{"Groceries", "Dining"}) {
		t.Fatalf("export json filters mismatch: %+v", report.Filters)
	}
	if report.Summary.NetSpendMinor != 10685 {
		t.Fatalf("export json net=%d, want 10685", report.Summary.NetSpendMinor)
	}

	// CSV export with repeated category= asserts exact amount_minor vs total_amount_minor for mixed receipt.
	r, b = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gid+"/spending/export?format=csv&period=month&month=2026-12&category=Groceries&category=Dining", nil)
	if r.StatusCode != http.StatusOK {
		t.Fatalf("GET export csv status=%d body=%s", r.StatusCode, string(b))
	}
	rows, err := csv.NewReader(strings.NewReader(string(b))).ReadAll()
	if err != nil {
		t.Fatalf("parse export csv: %v", err)
	}
	csvText := string(b)
	if len(rows) < 4 || !strings.Contains(csvText, "Mixed run") || !strings.Contains(csvText, "Dinner") || strings.Contains(csvText, "Flight") {
		t.Fatalf("unexpected csv rows: %s", csvText)
	}
	colIdx := make(map[string]int, len(rows[0]))
	for i, name := range rows[0] {
		colIdx[name] = i
	}
	foundCSVMixed := false
	for _, row := range rows[1:] {
		if row[colIdx["description"]] == "Mixed run" {
			foundCSVMixed = true
			if row[colIdx["amount_minor"]] != "7150" || row[colIdx["total_amount_minor"]] != "11000" {
				t.Fatalf("mixed CSV amounts mismatch: amount_minor=%q total_amount_minor=%q", row[colIdx["amount_minor"]], row[colIdx["total_amount_minor"]])
			}
		}
	}
	if !foundCSVMixed {
		t.Fatalf("Mixed run row not found in CSV: %v", rows)
	}

	// Input bounds: >50 categories and >40-char category rejected with 422 across spending/trends/export.
	manyQs := url.Values{}
	manyQs.Set("period", "month")
	manyQs.Set("month", "2026-12")
	for i := 0; i <= maxSpendingCategoryFilters; i++ {
		manyQs.Add("category", "Cat")
	}
	for _, ep := range []string{
		"/api/groups/" + gid + "/spending?" + manyQs.Encode(),
		"/api/groups/" + gid + "/spending/trends?month=2026-12&" + manyQs.Encode(),
		"/api/groups/" + gid + "/spending/export?format=json&" + manyQs.Encode(),
	} {
		resp, _ := doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, ep, nil)
		if resp.StatusCode != http.StatusUnprocessableEntity {
			t.Fatalf("expected 422 for >50 categories on %s, got %d", ep, resp.StatusCode)
		}
	}
	tooLong := strings.Repeat("a", maxSpendingCategoryFilterLen+1)
	for _, ep := range []string{
		"/api/groups/" + gid + "/spending?period=month&month=2026-12&category=" + tooLong,
		"/api/groups/" + gid + "/spending/trends?month=2026-12&category=" + tooLong,
		"/api/groups/" + gid + "/spending/export?format=json&period=month&month=2026-12&category=" + tooLong,
	} {
		resp, _ := doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, ep, nil)
		if resp.StatusCode != http.StatusUnprocessableEntity {
			t.Fatalf("expected 422 for >40-char category on %s, got %d", ep, resp.StatusCode)
		}
	}
}

func TestMCPMultiCategorySpendingTools(t *testing.T) {
	h := newMCPTestHarness(t, []string{"alex@example.com", "sam@example.com"}, nil, 30)
	gid := mustCreateGroup(t, h, h.alex.ID, "MCP Multi Cat", "USD", []string{h.sam.ID})
	now := time.Now().UTC()
	curMonth := now.Format("2006-01")
	curDate := curMonth + "-01"
	_, roTok := seedOAuthGrant(t, h.queries, h.clientID, h.alex.ID, "ledger:read", now.Add(time.Hour))

	for _, tc := range []struct {
		cat string
		amt int64
	}{
		{"Groceries", 4000},
		{"Dining", 2500},
		{"Travel", 12000},
	} {
		mustCreateExpense(t, h, h.alex.ID, gid, map[string]any{
			"description":     tc.cat + " item",
			"category":        tc.cat,
			"amount_minor":    tc.amt,
			"expense_date":    curDate,
			"paid_by_user_id": h.alex.ID,
			"split_mode":      "equal",
			"participants":    []string{h.alex.ID, h.sam.ID},
		})
	}

	// get_spending_summary: categories takes precedence over legacy category.
	res, body := h.callTool(t, roTok, "get_spending_summary", map[string]any{
		"group_id":   gid,
		"period":     "month",
		"month":      curMonth,
		"category":   "Travel",
		"categories": []string{"groceries", "Dining"},
	})
	if res.IsError {
		t.Fatalf("get_spending_summary error: %+v", body)
	}
	if int64(body["net_spend_minor"].(float64)) != 6500 {
		t.Fatalf("expected net 6500, got %+v", body)
	}
	if body["active_category"] != "" {
		t.Fatalf("expected empty active_category for 2+ categories, got %v", body["active_category"])
	}
	rawCats, _ := body["active_categories"].([]any)
	if len(rawCats) != 2 || rawCats[0] != "Groceries" || rawCats[1] != "Dining" {
		t.Fatalf("expected active_categories [Groceries Dining], got %+v", body["active_categories"])
	}
	link := body["url"].(string)
	if !strings.Contains(link, "category=Groceries") || !strings.Contains(link, "category=Dining") {
		t.Fatalf("expected repeated category params in url, got %q", link)
	}

	// get_monthly_spending single-month mode with categories.
	res2, body2 := h.callTool(t, roTok, "get_monthly_spending", map[string]any{
		"group_id":   gid,
		"month":      curMonth,
		"categories": []string{"Groceries", "Dining"},
	})
	if res2.IsError {
		t.Fatalf("get_monthly_spending error: %+v", body2)
	}
	if int64(body2["net_spend_minor"].(float64)) != 6500 {
		t.Fatalf("expected monthly net 6500, got %+v", body2)
	}
	link2 := body2["url"].(string)
	if !strings.Contains(link2, "category=Groceries") || !strings.Contains(link2, "category=Dining") {
		t.Fatalf("expected repeated category params in monthly url, got %q", link2)
	}

	// get_spending_summary with include_by_payee=true and 2+ categories.
	resPayee, bodyPayee := h.callTool(t, roTok, "get_spending_summary", map[string]any{
		"group_id":         gid,
		"period":           "month",
		"month":            curMonth,
		"categories":       []string{"Groceries", "Dining"},
		"include_by_payee": true,
	})
	if resPayee.IsError {
		t.Fatalf("get_spending_summary include_by_payee error: %+v", bodyPayee)
	}
	byPayee, _ := bodyPayee["by_payee"].([]any)
	if len(byPayee) != 2 {
		t.Fatalf("expected 2 payee rows matching Groceries+Dining, got %+v", bodyPayee)
	}
	var payeeSum int64
	for _, row := range byPayee {
		m := row.(map[string]any)
		payeeSum += int64(m["net_spend_minor"].(float64))
	}
	if payeeSum != 6500 {
		t.Fatalf("expected by_payee sum 6500, got %d (%+v)", payeeSum, byPayee)
	}

	// Whitespace-only categories falls back to legacy category.
	resFallback, bodyFallback := h.callTool(t, roTok, "get_spending_summary", map[string]any{
		"group_id":   gid,
		"period":     "month",
		"month":      curMonth,
		"category":   "Travel",
		"categories": []string{"  ", "\t"},
	})
	if resFallback.IsError {
		t.Fatalf("get_spending_summary whitespace fallback error: %+v", bodyFallback)
	}
	if int64(bodyFallback["net_spend_minor"].(float64)) != 12000 || bodyFallback["active_category"] != "Travel" {
		t.Fatalf("expected Travel fallback (12000), got %+v", bodyFallback)
	}

	// get_monthly_spending multi-month range with categories.
	prevMonth := now.AddDate(0, -1, 0).Format("2006-01")
	resRange, bodyRange := h.callTool(t, roTok, "get_monthly_spending", map[string]any{
		"group_id":   gid,
		"from_month": prevMonth,
		"to_month":   curMonth,
		"categories": []string{"Groceries", "Dining"},
	})
	if resRange.IsError {
		t.Fatalf("get_monthly_spending range error: %+v", bodyRange)
	}
	totals := bodyRange["totals"].(map[string]any)
	if int64(totals["net_spend_minor"].(float64)) != 6500 {
		t.Fatalf("expected multi-month range net 6500, got %+v", bodyRange)
	}
	rangeCats, _ := bodyRange["active_categories"].([]any)
	if len(rangeCats) != 2 || rangeCats[0] != "Groceries" || rangeCats[1] != "Dining" {
		t.Fatalf("expected range active_categories [Groceries Dining], got %+v", bodyRange["active_categories"])
	}

	// MCP bounds validation (>50 items and >40-char item).
	tooMany := make([]string, maxSpendingCategoryFilters+1)
	for i := range tooMany {
		tooMany[i] = "Groceries"
	}
	tooLong := strings.Repeat("z", maxSpendingCategoryFilterLen+1)
	for _, tc := range []struct {
		tool   string
		args   map[string]any
		substr string
	}{
		{"get_spending_summary", map[string]any{"group_id": gid, "period": "month", "month": curMonth, "categories": tooMany}, "50"},
		{"get_spending_summary", map[string]any{"group_id": gid, "period": "month", "month": curMonth, "categories": []string{tooLong}}, "40"},
		{"get_monthly_spending", map[string]any{"group_id": gid, "month": curMonth, "categories": tooMany}, "50"},
		{"get_monthly_spending", map[string]any{"group_id": gid, "month": curMonth, "categories": []string{tooLong}}, "40"},
	} {
		h.callToolExpectRejected(t, roTok, tc.tool, tc.args, tc.substr)
	}
}
