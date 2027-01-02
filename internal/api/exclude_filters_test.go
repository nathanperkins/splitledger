package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func apiGetHTTP(t *testing.T, h *mcpTestHarness, userID, path string) *httptest.ResponseRecorder {
	t.Helper()
	return doInternalJSON(t, h.router, "ledger.example.com", http.MethodGet, path, nil, h.sessionCookie(t, userID), nil)
}

func mustCreateRefundHTTP(t *testing.T, h *mcpTestHarness, actorID, groupID, expenseID string, body map[string]any) string {
	t.Helper()
	rec := h.apiPost(t, actorID, "/api/groups/"+groupID+"/expenses/"+expenseID+"/refunds", body)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create refund: HTTP %d body=%s", rec.Code, rec.Body.String())
	}
	var resp struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode refund: %v", err)
	}
	return resp.ID
}

func TestExcludeFilters_LedgerSpendingTrendsExportAndMCP(t *testing.T) {
	h := newMCPTestHarness(t, []string{"alex@example.com", "sam@example.com"}, nil, 30)
	groupID := mustCreateGroup(t, h, h.alex.ID, "Racing Club", "USD", []string{h.sam.ID})

	today := time.Now().UTC()
	curMonth := today.Format("2006-01")
	d1 := curMonth + "-01"
	d2 := curMonth + "-02"
	d3 := curMonth + "-03"
	d4 := curMonth + "-04"
	if d4 > today.Format("2006-01-02") {
		d1 = today.Format("2006-01-02")
		d2 = d1
		d3 = d1
		d4 = d1
	}

	// Out-of-window settled expense (older than 30 days) with an in-window confirmed refund for Section 7.6 privacy check.
	oldTime := today.AddDate(0, -2, 0)
	oldDate := oldTime.Format("2006-01-02")
	oldExpenseID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Old Sim Rig Shop",
		"description":     "Old simulator wheel",
		"expense_date":    oldDate,
		"amount_minor":    10000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
		"category":        "Shopping",
		"tags":            []string{"racing", "sim-racing"},
	})
	mustSettle(t, h, h.alex.ID, groupID, h.sam.ID, h.alex.ID, 5000, oldTime.AddDate(0, 0, 5).Format("2006-01-02"))
	oldRefundID := mustCreateRefundHTTP(t, h, h.alex.ID, groupID, oldExpenseID, map[string]any{
		"amount_minor": 1000,
		"refund_date":  d1,
		"status":       "confirmed",
		"description":  "Warranty rebate on old wheel",
		"mode":         "proportional",
	})

	// 1. Trackday fee: #racing (not sim-racing), category Travel ($120)
	expTrackID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Apex Raceway",
		"description":     "Arrive and drive",
		"expense_date":    d1,
		"amount_minor":    12000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
		"category":        "Travel",
		"tags":            []string{"racing"},
	})
	// 2. Sim racing subscription: #racing + #sim-racing, category Subscriptions ($30)
	expSimID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "iRacing",
		"description":     "Monthly sim sub",
		"expense_date":    d2,
		"amount_minor":    3000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
		"category":        "Entertainment",
		"tags":            []string{"racing", "sim-racing"},
	})
	// 3. Mixed-category receipt: primary Household ($40) + Groceries override ($20) = $60, untagged.
	expMixedID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Paddock Store",
		"description":     "Supplies and snacks",
		"expense_date":    d3,
		"amount_minor":    6000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "itemized",
		"category":        "Household",
		"items": []map[string]any{
			{
				"name":              "Towels",
				"quantity":          1,
				"amount_minor":      4000,
				"allocation_mode":   "assigned",
				"assigned_user_ids": []string{h.alex.ID, h.sam.ID},
			},
			{
				"name":              "Snacks",
				"quantity":          1,
				"amount_minor":      2000,
				"category":          "Groceries",
				"allocation_mode":   "assigned",
				"assigned_user_ids": []string{h.alex.ID, h.sam.ID},
			},
		},
	})
	// 4. Pure Groceries expense ($40), untagged.
	expGroceryID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Corner Market",
		"description":     "Weekly groceries",
		"expense_date":    d4,
		"amount_minor":    4000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
		"category":        "Groceries",
	})

	// Baseline unfiltered ledger balance: (120 + 30 + 60 + 40 - 10)/2 = 12000 (10000 old was settled with 5000).
	// Specifically open cycle net for Alex = 12000 (paid 25000, owed 12500; old refund -1000 -> -500 for Alex = 12000).
	unfilteredLedgerRec := apiGetHTTP(t, h, h.alex.ID, "/api/groups/"+groupID+"/ledger")
	if unfilteredLedgerRec.Code != http.StatusOK {
		t.Fatalf("unfiltered ledger: HTTP %d body=%s", unfilteredLedgerRec.Code, unfilteredLedgerRec.Body.String())
	}
	var unfilteredLedger LedgerResponse
	if err := json.Unmarshal(unfilteredLedgerRec.Body.Bytes(), &unfilteredLedger); err != nil {
		t.Fatalf("decode unfiltered ledger: %v", err)
	}
	if unfilteredLedger.OpenCycleNetMinor != unfilteredLedger.YourBalanceMinor {
		t.Fatalf("unfiltered balance invariant mismatch: open=%d your=%d", unfilteredLedger.OpenCycleNetMinor, unfilteredLedger.YourBalanceMinor)
	}

	t.Run("Ledger excludes categories slice-aware, tags with include, untagged, and preserves balance", func(t *testing.T) {
		// Exclude Groceries: Corner Market hides, Paddock Store (mixed Household+Groceries) stays!
		rec := apiGetHTTP(t, h, h.alex.ID, "/api/groups/"+groupID+"/ledger?exclude_category=Groceries")
		if rec.Code != http.StatusOK {
			t.Fatalf("ledger exclude_category: HTTP %d body=%s", rec.Code, rec.Body.String())
		}
		var dto LedgerResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &dto); err != nil {
			t.Fatalf("decode ledger: %v", err)
		}
		if dto.OpenCycleNetMinor != dto.YourBalanceMinor || dto.YourBalanceMinor != unfilteredLedger.YourBalanceMinor {
			t.Fatalf("ledger balance altered by exclude filter: got open=%d your=%d, want %d", dto.OpenCycleNetMinor, dto.YourBalanceMinor, unfilteredLedger.YourBalanceMinor)
		}
		openIDs := map[string]bool{}
		for _, e := range dto.OpenExpenses {
			openIDs[e.ID] = true
		}
		if !openIDs[expMixedID] {
			t.Fatalf("expected mixed-category expense %s to stay visible when only Groceries excluded", expMixedID)
		}
		if openIDs[expGroceryID] {
			t.Fatalf("expected pure Groceries expense %s to be hidden", expGroceryID)
		}
		if !openIDs[expTrackID] || !openIDs[expSimID] {
			t.Fatalf("expected non-excluded expenses to stay visible, got %v", openIDs)
		}
		if len(dto.SettledSettlements) != 0 {
			t.Fatalf("expected settled settlements hidden when exclude_category active, got %d", len(dto.SettledSettlements))
		}

		// Exclude both Household and Groceries -> mixed receipt hides too.
		rec2 := apiGetHTTP(t, h, h.alex.ID, "/api/groups/"+groupID+"/ledger?exclude_category=Groceries&exclude_category=Household")
		if rec2.Code != http.StatusOK {
			t.Fatalf("ledger multi exclude_category: HTTP %d body=%s", rec2.Code, rec2.Body.String())
		}
		var dto2 LedgerResponse
		if err := json.Unmarshal(rec2.Body.Bytes(), &dto2); err != nil {
			t.Fatalf("decode ledger2: %v", err)
		}
		for _, e := range dto2.OpenExpenses {
			if e.ID == expMixedID {
				t.Fatalf("expected mixed receipt %s hidden when all slices excluded", expMixedID)
			}
		}

		// Simultaneous include tag=racing and exclude_tag=sim-racing.
		rec3 := apiGetHTTP(t, h, h.alex.ID, "/api/groups/"+groupID+"/ledger?tag=racing&exclude_tag=sim-racing")
		if rec3.Code != http.StatusOK {
			t.Fatalf("ledger tag include+exclude: HTTP %d body=%s", rec3.Code, rec3.Body.String())
		}
		var dto3 LedgerResponse
		if err := json.Unmarshal(rec3.Body.Bytes(), &dto3); err != nil {
			t.Fatalf("decode ledger3: %v", err)
		}
		if len(dto3.OpenExpenses) != 1 || dto3.OpenExpenses[0].ID != expTrackID {
			t.Fatalf("expected only Apex Raceway (%s), got %d expenses", expTrackID, len(dto3.OpenExpenses))
		}

		// exclude_untagged=true keeps only tagged items.
		rec4 := apiGetHTTP(t, h, h.alex.ID, "/api/groups/"+groupID+"/ledger?exclude_untagged=true")
		if rec4.Code != http.StatusOK {
			t.Fatalf("ledger exclude_untagged: HTTP %d body=%s", rec4.Code, rec4.Body.String())
		}
		var dto4 LedgerResponse
		if err := json.Unmarshal(rec4.Body.Bytes(), &dto4); err != nil {
			t.Fatalf("decode ledger4: %v", err)
		}
		for _, e := range dto4.OpenExpenses {
			if len(e.Tags) == 0 {
				t.Fatalf("expected no untagged expense with exclude_untagged=true, got %s (%s)", e.ID, e.Payee)
			}
		}
		if len(dto4.OpenExpenses) != 2 {
			t.Fatalf("expected 2 tagged open expenses, got %d", len(dto4.OpenExpenses))
		}
	})

	t.Run("Spending summary, trends, and exports subtract excluded slices and conserve totals", func(t *testing.T) {
		q := url.Values{
			"period":           {"month"},
			"month":            {curMonth},
			"exclude_category": {"Groceries"},
			"include_items":    {"true"},
		}
		rec := apiGetHTTP(t, h, h.alex.ID, "/api/groups/"+groupID+"/spending?"+q.Encode())
		if rec.Code != http.StatusOK {
			t.Fatalf("spending exclude_category: HTTP %d body=%s", rec.Code, rec.Body.String())
		}
		var s SpendingSummaryDTO
		if err := json.Unmarshal(rec.Body.Bytes(), &s); err != nil {
			t.Fatalf("decode spending: %v", err)
		}
		// Travel(12000) + Subscriptions(3000) + Household slice(4000) = 19000 gross; confirmed old refund(1000) Shopping -> 18000 net.
		if s.GrossSpendMinor != 19000 || s.ConfirmedRefundsMinor != 1000 || s.NetSpendMinor != 18000 {
			t.Fatalf("unexpected totals: gross=%d confirmed=%d net=%d (want 19000/1000/18000)", s.GrossSpendMinor, s.ConfirmedRefundsMinor, s.NetSpendMinor)
		}
		var sumCats int64
		for _, c := range s.ByCategory {
			if strings.EqualFold(c.Category, "Groceries") {
				t.Fatalf("excluded category Groceries appeared in by_category: %+v", c)
			}
			sumCats += c.NetSpendMinor
		}
		if sumCats != s.NetSpendMinor {
			t.Fatalf("slice conservation failed: sum(by_category)=%d != net_spend_minor=%d", sumCats, s.NetSpendMinor)
		}
		// available_categories, available_tags, has_untagged must stay unfiltered.
		hasGroceriesAvail := false
		for _, c := range s.AvailableCategories {
			if strings.EqualFold(c, "Groceries") {
				hasGroceriesAvail = true
			}
		}
		if !hasGroceriesAvail {
			t.Fatalf("expected Groceries to remain in available_categories, got %v", s.AvailableCategories)
		}
		if !s.HasUntagged {
			t.Fatalf("expected has_untagged to remain true")
		}
		if len(s.ExcludedCategories) != 1 || s.ExcludedCategories[0] != "Groceries" {
			t.Fatalf("expected excluded_categories=[Groceries], got %v", s.ExcludedCategories)
		}
		// Verify mixed-category receipt reports filtered_category_minor = 4000.
		foundMixed := false
		for _, item := range s.Items {
			if item.ID == expMixedID {
				foundMixed = true
				if item.FilteredCategoryMinor != 4000 {
					t.Fatalf("mixed receipt filtered_category_minor: got %d, want 4000", item.FilteredCategoryMinor)
				}
			}
			if item.ID == expGroceryID {
				t.Fatalf("pure Groceries expense %s leaked into items", expGroceryID)
			}
		}
		if !foundMixed {
			t.Fatalf("expected mixed receipt %s in items", expMixedID)
		}

		// Trends echo excluded_categories and excluded_untagged.
		trRec := apiGetHTTP(t, h, h.alex.ID, "/api/groups/"+groupID+"/spending/trends?month="+curMonth+"&months=3&exclude_category=Groceries&exclude_untagged=true")
		if trRec.Code != http.StatusOK {
			t.Fatalf("trends exclude: HTTP %d body=%s", trRec.Code, trRec.Body.String())
		}
		var tr SpendingTrendsDTO
		if err := json.Unmarshal(trRec.Body.Bytes(), &tr); err != nil {
			t.Fatalf("decode trends: %v", err)
		}
		if len(tr.ExcludedCategories) != 1 || tr.ExcludedCategories[0] != "Groceries" || !tr.ExcludedUntagged {
			t.Fatalf("trends missing excluded echo: %+v", tr)
		}

		// JSON Export echoes excluded filters and conserves net spend.
		exRec := apiGetHTTP(t, h, h.alex.ID, "/api/groups/"+groupID+"/spending/export?format=json&period=month&month="+curMonth+"&exclude_category=Groceries&exclude_tag=sim-racing&exclude_untagged=true")
		if exRec.Code != http.StatusOK {
			t.Fatalf("export json exclude: HTTP %d body=%s", exRec.Code, exRec.Body.String())
		}
		var ex SpendingReportExport
		if err := json.Unmarshal(exRec.Body.Bytes(), &ex); err != nil {
			t.Fatalf("decode export json: %v", err)
		}
		if len(ex.Filters.ExcludedCategories) != 1 || len(ex.Filters.ExcludedTags) != 1 || !ex.Filters.ExcludedUntagged {
			t.Fatalf("export filters missing excludes: %+v", ex.Filters)
		}
		// Only Apex Raceway (12000) + old Shopping refund (-1000? Wait: old refund's parent has tag sim-racing, so excluded!).
		if ex.Summary.NetSpendMinor != 12000 {
			t.Fatalf("export net_spend_minor: got %d, want 12000", ex.Summary.NetSpendMinor)
		}

		// CSV Export succeeds.
		csvRec := apiGetHTTP(t, h, h.alex.ID, "/api/groups/"+groupID+"/spending/export?format=csv&period=month&month="+curMonth+"&exclude_tag=sim-racing")
		if csvRec.Code != http.StatusOK {
			t.Fatalf("export csv exclude: HTTP %d body=%s", csvRec.Code, csvRec.Body.String())
		}
		if strings.Contains(csvRec.Body.String(), "iRacing") {
			t.Fatalf("excluded expense iRacing leaked into CSV export")
		}
	})

	t.Run("MCP search_expenses, get_monthly_spending, get_spending_summary, and Section 7.6 privacy", func(t *testing.T) {
		// 1. search_expenses with tag=racing + exclude_tags=[sim-racing] must NOT leak out-of-window refund oldRefundID!
		res, body := h.callTool(t, h.alexToken, "search_expenses", map[string]any{
			"group_id":     groupID,
			"tag":          "racing",
			"exclude_tags": []string{"sim-racing"},
		})
		if res.IsError {
			t.Fatalf("search_expenses error: %v", body)
		}
		rawSearch, _ := json.Marshal(body)
		if strings.Contains(string(rawSearch), oldRefundID) {
			t.Fatalf("Section 7.6 leak: out-of-window parent refund %s appeared with exclude_tags", oldRefundID)
		}
		if !strings.Contains(string(rawSearch), expTrackID) {
			t.Fatalf("expected %s in search_expenses results: %s", expTrackID, rawSearch)
		}
		if strings.Contains(string(rawSearch), expSimID) {
			t.Fatalf("excluded expense %s leaked in search_expenses results", expSimID)
		}

		// 2. search_expenses with exclude_categories only (no include) must ALSO skip refunds with out-of-window parent!
		res2, body2 := h.callTool(t, h.alexToken, "search_expenses", map[string]any{
			"group_id":           groupID,
			"exclude_categories": []string{"Groceries"},
		})
		if res2.IsError {
			t.Fatalf("search_expenses exclude_categories error: %v", body2)
		}
		raw2, _ := json.Marshal(body2)
		if strings.Contains(string(raw2), oldRefundID) {
			t.Fatalf("Section 7.6 leak: out-of-window parent refund %s appeared with exclude_categories", oldRefundID)
		}
		if strings.Contains(string(raw2), expGroceryID) {
			t.Fatalf("pure Groceries expense %s leaked in search_expenses", expGroceryID)
		}
		summary2 := body2["summary"].(map[string]any)
		// Visible gross = 12000 + 3000 + 4000 (mixed Household slice) = 19000; no refund visible.
		if int64(summary2["gross_total_minor"].(float64)) != 19000 {
			t.Fatalf("search_expenses slice-aware gross_total_minor: got %v, want 19000", summary2["gross_total_minor"])
		}

		// 3. search_expenses with exclude_untagged=true skips out-of-window parent refund AND untagged expenses.
		res3, body3 := h.callTool(t, h.alexToken, "search_expenses", map[string]any{
			"group_id":         groupID,
			"exclude_untagged": true,
		})
		if res3.IsError {
			t.Fatalf("search_expenses exclude_untagged error: %v", body3)
		}
		raw3, _ := json.Marshal(body3)
		if strings.Contains(string(raw3), oldRefundID) || strings.Contains(string(raw3), expMixedID) || strings.Contains(string(raw3), expGroceryID) {
			t.Fatalf("unexpected untagged or out-of-window refund item in search_expenses: %s", raw3)
		}

		// 4. get_monthly_spending single-month & multi-month echo + URL serialization.
		msRes, msBody := h.callTool(t, h.alexToken, "get_monthly_spending", map[string]any{
			"group_id":           groupID,
			"month":              curMonth,
			"tags":               []string{"racing"},
			"exclude_tags":       []string{"sim-racing"},
			"exclude_categories": []string{"Groceries"},
			"exclude_untagged":   true,
		})
		if msRes.IsError {
			t.Fatalf("get_monthly_spending error: %v", msBody)
		}
		if int64(msBody["net_spend_minor"].(float64)) != 12000 {
			t.Fatalf("get_monthly_spending net_spend_minor: got %v, want 12000", msBody["net_spend_minor"])
		}
		msURL, _ := msBody["url"].(string)
		for _, want := range []string{"exclude_category=Groceries", "exclude_tag=sim-racing", "exclude_untagged=true"} {
			if !strings.Contains(msURL, want) {
				t.Fatalf("get_monthly_spending url %q missing %q", msURL, want)
			}
		}

		// 4b. get_monthly_spending multi-month echo + URL serialization.
		mmRes, mmBody := h.callTool(t, h.alexToken, "get_monthly_spending", map[string]any{
			"group_id":           groupID,
			"from_month":         curMonth,
			"to_month":           curMonth,
			"exclude_categories": []string{"Groceries"},
			"exclude_tags":       []string{"sim-racing"},
			"exclude_untagged":   true,
		})
		if mmRes.IsError {
			t.Fatalf("get_monthly_spending multi-month error: %v", mmBody)
		}
		mmTotals := mmBody["totals"].(map[string]any)
		if int64(mmTotals["net_spend_minor"].(float64)) != 12000 {
			t.Fatalf("get_monthly_spending multi-month net_spend_minor: got %v, want 12000", mmTotals["net_spend_minor"])
		}
		mmURL, _ := mmBody["url"].(string)
		for _, want := range []string{"exclude_category=Groceries", "exclude_tag=sim-racing", "exclude_untagged=true"} {
			if !strings.Contains(mmURL, want) {
				t.Fatalf("get_monthly_spending multi-month url %q missing %q", mmURL, want)
			}
		}

		// 5. get_spending_summary with my_share + include_by_payee=true must NOT include out-of-window refund oldRefundID in by_payee.
		ssRes, ssBody := h.callTool(t, h.alexToken, "get_spending_summary", map[string]any{
			"group_id":           groupID,
			"period":             "month",
			"month":              curMonth,
			"scope":              "my_share",
			"exclude_categories": []string{"Groceries"},
			"exclude_tags":       []string{"sim-racing"},
			"exclude_untagged":   true,
			"include_by_payee":   true,
		})
		if ssRes.IsError {
			t.Fatalf("get_spending_summary error: %v", ssBody)
		}
		// Only Apex Raceway ($120 equal split -> $60 Alex share).
		if int64(ssBody["net_spend_minor"].(float64)) != 6000 {
			t.Fatalf("get_spending_summary my_share net_spend_minor: got %v, want 6000", ssBody["net_spend_minor"])
		}
		ssURL, _ := ssBody["url"].(string)
		for _, want := range []string{"exclude_category=Groceries", "exclude_tag=sim-racing", "exclude_untagged=true"} {
			if !strings.Contains(ssURL, want) {
				t.Fatalf("get_spending_summary url %q missing %q", ssURL, want)
			}
		}
		rawSS, _ := json.Marshal(ssBody["by_payee"])
		if strings.Contains(string(rawSS), "Warranty rebate") || strings.Contains(string(rawSS), oldRefundID) {
			t.Fatalf("Section 7.6 mismatch: out-of-window refund appeared in by_payee: %s", rawSS)
		}

		// 6. get_spending_summary with exclude_categories=["Shopping"] drops out-of-window Shopping refund from BOTH summary and by_payee.
		ssRes2, ssBody2 := h.callTool(t, h.alexToken, "get_spending_summary", map[string]any{
			"group_id":           groupID,
			"period":             "month",
			"month":              curMonth,
			"exclude_categories": []string{"Shopping"},
			"include_by_payee":   true,
		})
		if ssRes2.IsError {
			t.Fatalf("get_spending_summary exclude Shopping error: %v", ssBody2)
		}
		rawSS2, _ := json.Marshal(ssBody2["by_payee"])
		if strings.Contains(string(rawSS2), "Warranty rebate") || strings.Contains(string(rawSS2), oldRefundID) {
			t.Fatalf("by_payee leaked out-of-window Shopping refund under exclude_categories=[Shopping]: %s", rawSS2)
		}

		// 7. Conflicting include+exclude (exclude wins) and invalid exclude_untagged query param.
		conflictRec := apiGetHTTP(t, h, h.alex.ID, "/api/groups/"+groupID+"/spending?period=month&month="+curMonth+"&category=Groceries&exclude_category=groceries")
		if conflictRec.Code != http.StatusOK {
			t.Fatalf("conflict spending: HTTP %d body=%s", conflictRec.Code, conflictRec.Body.String())
		}
		var conflictSum SpendingSummaryDTO
		if err := json.Unmarshal(conflictRec.Body.Bytes(), &conflictSum); err != nil {
			t.Fatalf("decode conflict spending: %v", err)
		}
		if conflictSum.NetSpendMinor != 0 {
			t.Fatalf("expected exclude to win on conflict category=Groceries&exclude_category=groceries, got net=%d", conflictSum.NetSpendMinor)
		}
		badBoolRec := apiGetHTTP(t, h, h.alex.ID, "/api/groups/"+groupID+"/spending?period=month&month="+curMonth+"&exclude_untagged=maybe")
		if badBoolRec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("expected 422 for invalid exclude_untagged=maybe, got HTTP %d", badBoolRec.Code)
		}

		// 8. Chronological ledger + settled view with exclude filter.
		chronoRec := apiGetHTTP(t, h, h.alex.ID, "/api/groups/"+groupID+"/ledger?view=chronological&include_settled=true&exclude_category=Groceries")
		if chronoRec.Code != http.StatusOK {
			t.Fatalf("chronological ledger exclude: HTTP %d body=%s", chronoRec.Code, chronoRec.Body.String())
		}
		var chronoDTO LedgerResponse
		if err := json.Unmarshal(chronoRec.Body.Bytes(), &chronoDTO); err != nil {
			t.Fatalf("decode chronological ledger: %v", err)
		}
		if len(chronoDTO.SettledSettlements) != 0 {
			t.Fatalf("expected settled settlements hidden in chronological exclude view, got %d", len(chronoDTO.SettledSettlements))
		}
		for _, item := range chronoDTO.SettledItems {
			if item.ExpenseID == expGroceryID {
				t.Fatalf("pure Groceries item leaked into chronological settled items")
			}
		}

		// 9. Mixed-category expense + linked proportional refund conserves sum(by_category) == net_spend_minor.
		mixedRefundID := mustCreateRefundHTTP(t, h, h.alex.ID, groupID, expMixedID, map[string]any{
			"amount_minor": 3000,
			"refund_date":  d3,
			"status":       "confirmed",
			"description":  "Partial return on paddock receipt",
			"mode":         "proportional",
		})
		mixRefRec := apiGetHTTP(t, h, h.alex.ID, "/api/groups/"+groupID+"/spending?period=month&month="+curMonth+"&exclude_category=Groceries&include_items=true")
		if mixRefRec.Code != http.StatusOK {
			t.Fatalf("mixed refund spending: HTTP %d body=%s", mixRefRec.Code, mixRefRec.Body.String())
		}
		var mixRefSum SpendingSummaryDTO
		if err := json.Unmarshal(mixRefRec.Body.Bytes(), &mixRefSum); err != nil {
			t.Fatalf("decode mixed refund spending: %v", err)
		}
		// Household slice of $60 (4000/6000) minus Household slice of $30 refund (2000/3000) = 2000 net for mixed receipt.
		// Total net = 12000 + 3000 + 2000 - 1000 (old Shopping refund) = 16000.
		if mixRefSum.NetSpendMinor != 16000 {
			t.Fatalf("mixed refund exclude net_spend_minor: got %d, want 16000", mixRefSum.NetSpendMinor)
		}
		var sumMixedCats int64
		for _, c := range mixRefSum.ByCategory {
			sumMixedCats += c.NetSpendMinor
		}
		if sumMixedCats != mixRefSum.NetSpendMinor {
			t.Fatalf("mixed refund slice conservation failed: sum(by_category)=%d != net=%d", sumMixedCats, mixRefSum.NetSpendMinor)
		}
		foundMixedRef := false
		for _, it := range mixRefSum.Items {
			if it.ID == mixedRefundID {
				foundMixedRef = true
				if it.FilteredCategoryMinor != 2000 {
					t.Fatalf("mixed refund filtered_category_minor: got %d, want 2000", it.FilteredCategoryMinor)
				}
			}
		}
		if !foundMixedRef {
			t.Fatalf("expected mixed refund %s in items", mixedRefundID)
		}
	})
}
