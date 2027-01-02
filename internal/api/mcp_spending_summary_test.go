package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/ledger"
)

func TestMCPGetSpendingSummary_PeriodsScopesFiltersAndPrivacy(t *testing.T) {
	ctx := context.Background()
	h := newMCPTestHarness(t, []string{"alex@example.com", "sam@example.com"}, nil, 30)
	groupID := mustCreateGroup(t, h, h.alex.ID, "Household", "USD", []string{h.sam.ID})

	now := time.Now().UTC()
	curMonth := now.Format("2006-01")
	curYear := now.Year()
	curQuarter := (int(now.Month())-1)/3 + 1
	qStartMonth := (curQuarter-1)*3 + 1
	qEndMonth := qStartMonth + 2
	prevMonthTime := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC).AddDate(0, -1, 0)
	prevMonth := prevMonthTime.Format("2006-01")
	oldDate := prevMonthTime.AddDate(0, -1, 0).Format("2006-01-02")
	prevDate := prevMonth + "-10"
	curDate := curMonth + "-01"
	if curDate > now.Format("2006-01-02") {
		curDate = now.Format("2006-01-02")
	}

	// Track whether prevDate and oldDate land inside the current quarter or current year
	// so exact expected totals stay deterministic on every calendar day (including Jan 1 / Q-start).
	inCurQ := func(d string) bool {
		ym := d[:7]
		return ym >= fmt.Sprintf("%04d-%02d", curYear, qStartMonth) && ym <= fmt.Sprintf("%04d-%02d", curYear, qEndMonth)
	}
	inCurY := func(d string) bool {
		return d[:4] == fmt.Sprintf("%04d", curYear)
	}

	// Create a recurring rule so we can exercise fixed_vs_variable.
	_, err := h.queries.CreateRecurringRule(ctx, sqlc.CreateRecurringRuleParams{
		ID:              "rec_internet",
		GroupID:         groupID,
		Payee:           "Secret Fiber ISP",
		Description:     "Monthly internet",
		Category:        "Utilities",
		TagsJson:        `["bills"]`,
		AmountMinor:     6000,
		Currency:        "USD",
		PaidByUserID:    h.alex.ID,
		SplitMode:       "equal",
		SplitConfigJson: `{}`,
		Frequency:       "monthly", IntervalCount: 1, IntervalUnit: "months",
		DayOfMonth:  1,
		NextRunDate: now.AddDate(0, 0, 10).Format("2006-01-02"),
		Active:      1,
		CreatedBy:   h.alex.ID,
		CreatedAt:   db.NowRFC3339(),
		UpdatedAt:   db.NowRFC3339(),
	})
	if err != nil {
		t.Fatalf("create recurring rule: %v", err)
	}

	// Out-of-window settled expense (older than 30-day rolling cutoff and settled).
	mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Classified Vintage Store",
		"description":     "Out-of-window confidential memo",
		"expense_date":    oldDate,
		"amount_minor":    10000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
		"category":        "Shopping",
		"tags":            []string{"retro"},
	})
	mustSettle(t, h, h.alex.ID, groupID, h.sam.ID, h.alex.ID, 5000, now.AddDate(0, 0, -45).Format("2006-01-02"))

	// Prior-month expense to drive prior_net_minor, delta_minor, and category_movers.
	mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Prior Month Market",
		"expense_date":    prevDate,
		"amount_minor":    4000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
		"category":        "Groceries",
		"tags":            []string{"food"},
	})

	// Current-month expenses:
	// 1. Fixed shared equal ($60.00 -> Alex share $30.00)
	fixedExpID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Secret Fiber ISP",
		"expense_date":    curDate,
		"amount_minor":    6000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
		"category":        "Utilities",
		"tags":            []string{"bills"},
	})
	linkRes, linkBody := h.callTool(t, h.alexToken, "link_expenses_to_recurring_bill", map[string]any{
		"group_id":    groupID,
		"rule_id":     "rec_internet",
		"expense_ids": []string{fixedExpID},
	})
	if linkRes.IsError {
		t.Fatalf("link fixed expense failed: %+v", linkBody)
	}

	// 2. Variable shared equal ($100.00 -> Alex share $50.00), untagged
	grocExpID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Top Secret Grocer",
		"expense_date":    curDate,
		"amount_minor":    10000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
		"category":        "Groceries",
	})

	// 3. Variable personal expense paid by Sam ($25.00 -> Alex share $0.00, not involved)
	mustCreateExpense(t, h, h.sam.ID, groupID, map[string]any{
		"payee":           "Sam Private Cafe",
		"expense_date":    curDate,
		"amount_minor":    2500,
		"paid_by_user_id": h.sam.ID,
		"split_mode":      "personal",
		"category":        "Dining",
		"tags":            []string{"solo"},
	})

	// Confirmed refund ($20.00) and pending refund ($10.00) on grocExpID (equal -> Alex credit $10.00 confirmed, $5.00 pending).
	// Set received_by to Sam on the confirmed refund to confirm scope=my_share credits Alex (CreditedByUser), not receiver.
	refRes, refBody := h.callTool(t, h.alexToken, "add_refunds", map[string]any{
		"group_id": groupID,
		"refunds": []map[string]any{
			{"expense_id": grocExpID, "mode": "proportional", "amount": "20.00", "date": curDate, "status": "confirmed", "received_by": h.sam.ID, "description": "Spoiled produce credit"},
			{"expense_id": grocExpID, "mode": "proportional", "amount": "10.00", "date": curDate, "status": "pending", "description": "Pending rebate"},
		},
	})
	if refRes.IsError {
		t.Fatalf("add_refunds failed: %+v", refBody)
	}

	// 1. Read-only token succeeds; aggregate output omits mcp_window and leaks zero payees/notes/forbidden keys.
	_, roTok := seedOAuthGrant(t, h.queries, h.clientID, h.alex.ID, "ledger:read", now.Add(time.Hour))
	res, body := h.callTool(t, roTok, "get_spending_summary", map[string]any{
		"group_id": groupID,
		"period":   "month",
		"month":    curMonth,
	})
	if res.IsError {
		t.Fatalf("get_spending_summary (read-only) failed: %+v", body)
	}
	raw := res.Content[0].Text
	for _, forbidden := range []string{
		"top_merchants", "wrapped", "daily_net", "by_category_net",
		"biggest_expense", "most_visited_merchant", "highest_spend_month",
		"Classified Vintage Store", "Out-of-window confidential memo",
		"Prior Month Market",
		"Secret Fiber ISP", "Top Secret Grocer", "Sam Private Cafe",
		"Spoiled produce credit", "Pending rebate", "by_payee",
	} {
		if strings.Contains(raw, forbidden) {
			t.Fatalf("aggregate get_spending_summary leaked %q: %s", forbidden, raw)
		}
	}
	if _, hasWin := body["mcp_window"]; hasWin {
		t.Fatalf("aggregate get_spending_summary must omit mcp_window when include_by_payee=false: %+v", body)
	}

	if int64(body["gross_spend_minor"].(float64)) != 18500 ||
		int64(body["confirmed_refunds_minor"].(float64)) != 2000 ||
		int64(body["net_spend_minor"].(float64)) != 16500 ||
		int64(body["pending_refunds_minor"].(float64)) != 1000 ||
		int64(body["my_share_minor"].(float64)) != 7000 ||
		body["my_share_formatted"] != "$70.00" ||
		body["history_limit_applied"] != false {
		t.Fatalf("unexpected month totals: %+v", body)
	}
	if !strings.Contains(body["url"].(string), "month="+curMonth) {
		t.Fatalf("expected month deep link, got %v", body["url"])
	}

	svp := body["shared_vs_personal"].(map[string]any)
	if int64(svp["shared_net_minor"].(float64)) != 14000 || int64(svp["personal_net_minor"].(float64)) != 2500 {
		t.Fatalf("unexpected shared_vs_personal: %+v", svp)
	}
	fvv := body["fixed_vs_variable"].(map[string]any)
	if int64(fvv["fixed_net_minor"].(float64)) != 6000 || int64(fvv["variable_net_minor"].(float64)) != 10500 {
		t.Fatalf("unexpected fixed_vs_variable: %+v", fvv)
	}

	// Verify Groceries category prior-period delta (cur net 8000 vs prev net 4000 -> delta +4000).
	byCat := body["by_category"].([]any)
	foundGroc := false
	for _, item := range byCat {
		c := item.(map[string]any)
		if c["category"] == "Groceries" {
			foundGroc = true
			if int64(c["prior_net_minor"].(float64)) != 4000 || int64(c["delta_minor"].(float64)) != 4000 || c["delta_formatted"] != "+$40.00" {
				t.Fatalf("unexpected Groceries delta: %+v", c)
			}
		}
	}
	if !foundGroc {
		t.Fatalf("expected Groceries in by_category: %+v", byCat)
	}

	// Verify insights (exact category_movers and current-month pace).
	ins := body["insights"].(map[string]any)
	if ins["prior_period_label"] != prevMonthTime.Format("January 2006") {
		t.Fatalf("insights.prior_period_label = %v, want %s", ins["prior_period_label"], prevMonthTime.Format("January 2006"))
	}
	movers := ins["category_movers"].([]any)
	if len(movers) != 3 {
		t.Fatalf("expected 3 category_movers, got %+v", movers)
	}
	// Sorted by |delta_minor| desc: Utilities (+6000), Groceries (+4000), Dining (+2500).
	m0 := movers[0].(map[string]any)
	if m0["category"] != "Utilities" || int64(m0["current_net_minor"].(float64)) != 6000 ||
		int64(m0["prior_net_minor"].(float64)) != 0 || int64(m0["delta_minor"].(float64)) != 6000 ||
		m0["delta_formatted"] != "+$60.00" {
		t.Fatalf("unexpected top mover: %+v", m0)
	}
	m1 := movers[1].(map[string]any)
	if m1["category"] != "Groceries" || int64(m1["prior_net_minor"].(float64)) != 4000 ||
		int64(m1["delta_minor"].(float64)) != 4000 || m1["delta_pct"].(float64) != 100.0 {
		t.Fatalf("unexpected Groceries mover: %+v", m1)
	}
	pace := ins["pace"].(map[string]any)
	daysElapsed := int64(now.Day())
	daysInMonth := int64(time.Date(now.Year(), now.Month()+1, 0, 0, 0, 0, 0, time.UTC).Day())
	if int64(pace["days_elapsed"].(float64)) != daysElapsed ||
		int64(pace["days_in_month"].(float64)) != daysInMonth ||
		int64(pace["daily_avg_minor"].(float64)) != roundHalfAwayFromZeroDiv(16500, daysElapsed) {
		t.Fatalf("unexpected pace: %+v", pace)
	}

	// Verify chronological trend buckets (trends[1] = prevMonth, trends[2] = curMonth).
	trends := body["trends"].([]any)
	if len(trends) != 3 {
		t.Fatalf("expected 3 monthly trend buckets, got %d", len(trends))
	}
	t1 := trends[1].(map[string]any)
	if t1["key"] != prevMonth || int64(t1["gross_spend_minor"].(float64)) != 4000 ||
		int64(t1["net_spend_minor"].(float64)) != 4000 || t1["is_active"] != false {
		t.Fatalf("unexpected trends[1]: %+v", t1)
	}
	t2 := trends[2].(map[string]any)
	if t2["key"] != curMonth || int64(t2["gross_spend_minor"].(float64)) != 18500 ||
		int64(t2["confirmed_refunds_minor"].(float64)) != 2000 ||
		int64(t2["net_spend_minor"].(float64)) != 16500 ||
		int64(t2["pending_refunds_minor"].(float64)) != 1000 ||
		t2["net_spend_formatted"] != "$165.00" || t2["is_active"] != true {
		t.Fatalf("unexpected trends[2]: %+v", t2)
	}

	// Non-current month omits insights.pace.
	prevRes, prevBody := h.callTool(t, roTok, "get_spending_summary", map[string]any{
		"group_id": groupID,
		"period":   "month",
		"month":    prevMonth,
	})
	if prevRes.IsError {
		t.Fatalf("prevMonth failed: %+v", prevBody)
	}
	if pIns, ok := prevBody["insights"].(map[string]any); ok {
		if _, hasPace := pIns["pace"]; hasPace {
			t.Fatalf("expected insights.pace omitted for non-current month, got %+v", pIns)
		}
	}

	// 2. Write-only token rejected with insufficient_scope.
	_, woTok := seedOAuthGrant(t, h.queries, h.clientID, h.alex.ID, "ledger:write", now.Add(time.Hour))
	woRes, woBody := h.callTool(t, woTok, "get_spending_summary", map[string]any{"group_id": groupID})
	if !woRes.IsError || woBody["error"] != "insufficient_scope" {
		t.Fatalf("expected insufficient_scope for write-only token, got isError=%v body=%+v", woRes.IsError, woBody)
	}

	// 3. Non-member rejected with forbidden.
	privateGroupID := mustCreateGroup(t, h, h.sam.ID, "Sam Only", "USD", nil)
	nmRes, nmBody := h.callTool(t, h.alexToken, "get_spending_summary", map[string]any{"group_id": privateGroupID})
	if !nmRes.IsError || nmBody["error"] != "forbidden" {
		t.Fatalf("expected forbidden for non-member, got isError=%v body=%+v", nmRes.IsError, nmBody)
	}

	// 4. scope=my_share full slices + involved_only omitted from URL.
	msRes, msBody := h.callTool(t, roTok, "get_spending_summary", map[string]any{
		"group_id":      groupID,
		"period":        "month",
		"month":         curMonth,
		"scope":         "my_share",
		"involved_only": true,
	})
	if msRes.IsError {
		t.Fatalf("scope=my_share failed: %+v", msBody)
	}
	if int64(msBody["gross_spend_minor"].(float64)) != 8000 ||
		int64(msBody["confirmed_refunds_minor"].(float64)) != 1000 ||
		int64(msBody["net_spend_minor"].(float64)) != 7000 ||
		int64(msBody["pending_refunds_minor"].(float64)) != 500 ||
		int64(msBody["my_share_minor"].(float64)) != 7000 ||
		msBody["involved_only"] != false {
		t.Fatalf("unexpected my_share totals: %+v", msBody)
	}
	msSVP := msBody["shared_vs_personal"].(map[string]any)
	if int64(msSVP["shared_net_minor"].(float64)) != 7000 || int64(msSVP["personal_net_minor"].(float64)) != 0 {
		t.Fatalf("unexpected my_share shared_vs_personal: %+v", msSVP)
	}
	msFVV := msBody["fixed_vs_variable"].(map[string]any)
	if int64(msFVV["fixed_net_minor"].(float64)) != 3000 || int64(msFVV["variable_net_minor"].(float64)) != 4000 {
		t.Fatalf("unexpected my_share fixed_vs_variable: %+v", msFVV)
	}
	msURL := msBody["url"].(string)
	if !strings.Contains(msURL, "scope=my_share") || strings.Contains(msURL, "involved_only") {
		t.Fatalf("expected scope=my_share without involved_only in URL, got %s", msURL)
	}
	if len(msBody["by_category"].([]any)) != 2 || len(msBody["by_tag"].([]any)) != 2 {
		t.Fatalf("expected 2 my_share categories (Groceries, Utilities) and 2 tags (bills, untagged), got cat=%+v tag=%+v", msBody["by_category"], msBody["by_tag"])
	}

	// 5. Filters: category, tag, untagged, involved_only.
	catRes, catBody := h.callTool(t, roTok, "get_spending_summary", map[string]any{
		"group_id": groupID,
		"month":    curMonth,
		"category": "Groceries",
	})
	if catRes.IsError || int64(catBody["net_spend_minor"].(float64)) != 8000 || int64(catBody["my_share_minor"].(float64)) != 4000 {
		t.Fatalf("category filter unexpected: isError=%v body=%+v", catRes.IsError, catBody)
	}
	tagRes, tagBody := h.callTool(t, roTok, "get_spending_summary", map[string]any{
		"group_id": groupID,
		"month":    curMonth,
		"tag":      "bills",
	})
	if tagRes.IsError || int64(tagBody["net_spend_minor"].(float64)) != 6000 {
		t.Fatalf("tag filter unexpected: isError=%v body=%+v", tagRes.IsError, tagBody)
	}
	untagRes, untagBody := h.callTool(t, roTok, "get_spending_summary", map[string]any{
		"group_id": groupID,
		"month":    curMonth,
		"untagged": true,
	})
	if untagRes.IsError || int64(untagBody["net_spend_minor"].(float64)) != 8000 {
		t.Fatalf("untagged filter unexpected: isError=%v body=%+v", untagRes.IsError, untagBody)
	}
	invRes, invBody := h.callTool(t, roTok, "get_spending_summary", map[string]any{
		"group_id":      groupID,
		"month":         curMonth,
		"involved_only": true,
	})
	if invRes.IsError || int64(invBody["net_spend_minor"].(float64)) != 14000 {
		t.Fatalf("involved_only filter unexpected (should exclude Sam personal $25): isError=%v body=%+v", invRes.IsError, invBody)
	}

	// 6. Exact quarter, year, all_time totals + no pace + zero leaks.
	wantQNet := int64(16500)
	if inCurQ(prevDate) {
		wantQNet += 4000
	}
	if inCurQ(oldDate) {
		wantQNet += 10000
	}
	wantYNet := int64(16500)
	if inCurY(prevDate) {
		wantYNet += 4000
	}
	if inCurY(oldDate) {
		wantYNet += 10000
	}
	for _, tc := range []struct {
		name      string
		args      map[string]any
		wantNet   int64
		wantURLIn string
	}{
		{"quarter", map[string]any{"group_id": groupID, "period": "quarter", "year": curYear, "quarter": curQuarter}, wantQNet, fmt.Sprintf("period=quarter&quarter=%04d-Q%d", curYear, curQuarter)},
		{"year", map[string]any{"group_id": groupID, "period": "year", "year": curYear}, wantYNet, fmt.Sprintf("period=year&year=%04d", curYear)},
		{"all_time", map[string]any{"group_id": groupID, "period": "all_time"}, 30500, "period=all_time"},
	} {
		pRes, pBody := h.callTool(t, roTok, "get_spending_summary", tc.args)
		if pRes.IsError {
			t.Fatalf("%s failed: %+v", tc.name, pBody)
		}
		if int64(pBody["net_spend_minor"].(float64)) != tc.wantNet {
			t.Fatalf("%s net_spend_minor = %v, want %d", tc.name, pBody["net_spend_minor"], tc.wantNet)
		}
		if pIns, ok := pBody["insights"].(map[string]any); ok {
			if _, hasPace := pIns["pace"]; hasPace {
				t.Fatalf("%s must omit insights.pace, got %+v", tc.name, pIns)
			}
		}
		pRaw := pRes.Content[0].Text
		for _, forbidden := range []string{"top_merchants", "wrapped", "daily_net", "by_category_net", "Classified Vintage Store", "Prior Month Market", "Top Secret Grocer"} {
			if strings.Contains(pRaw, forbidden) {
				t.Fatalf("%s leaked %q: %s", tc.name, forbidden, pRaw)
			}
		}
		if !strings.Contains(pBody["url"].(string), tc.wantURLIn) {
			t.Fatalf("%s expected URL containing %q, got %v", tc.name, tc.wantURLIn, pBody["url"])
		}
	}

	// 7. Comprehensive validation matrix (handler-level).
	for _, bad := range []struct {
		name string
		args map[string]any
	}{
		{"blank_group_id", map[string]any{"group_id": "   "}},
		{"invalid_month", map[string]any{"group_id": groupID, "month": "2026-13"}},
		{"month_with_quarter_period", map[string]any{"group_id": groupID, "period": "quarter", "month": curMonth}},
		{"month_with_year_period", map[string]any{"group_id": groupID, "period": "year", "month": curMonth}},
		{"month_with_all_time_period", map[string]any{"group_id": groupID, "period": "all_time", "month": curMonth}},
		{"year_with_month_period", map[string]any{"group_id": groupID, "period": "month", "year": curYear}},
		{"year_with_all_time_period", map[string]any{"group_id": groupID, "period": "all_time", "year": curYear}},
		{"quarter_with_month_period", map[string]any{"group_id": groupID, "period": "month", "quarter": 2}},
		{"quarter_with_year_period", map[string]any{"group_id": groupID, "period": "year", "quarter": 2}},
		{"quarter_with_all_time_period", map[string]any{"group_id": groupID, "period": "all_time", "quarter": 2}},
	} {
		bRes, bBody := h.callTool(t, roTok, "get_spending_summary", bad.args)
		if !bRes.IsError || bBody["error"] != "validation_error" {
			t.Fatalf("%s: expected validation_error, got isError=%v body=%+v", bad.name, bRes.IsError, bBody)
		}
	}
	// Direct helper checks for invalid period/scope and out-of-range year/quarter.
	for _, tc := range []struct {
		name string
		in   mcpGetSpendingSummaryInput
	}{
		{"invalid_period", mcpGetSpendingSummaryInput{Period: "decade"}},
		{"quarter_0", mcpGetSpendingSummaryInput{Period: "quarter", Quarter: intPtr(0)}},
		{"quarter_5", mcpGetSpendingSummaryInput{Period: "quarter", Quarter: intPtr(5)}},
		{"year_0", mcpGetSpendingSummaryInput{Period: "year", Year: intPtr(0)}},
		{"year_10000", mcpGetSpendingSummaryInput{Period: "year", Year: intPtr(10000)}},
		{"quarter_year_0", mcpGetSpendingSummaryInput{Period: "quarter", Year: intPtr(0)}},
	} {
		if _, err := resolveMCPSpendingPeriod(tc.in, now); err == nil {
			t.Fatalf("expected resolveMCPSpendingPeriod to reject %s", tc.name)
		}
	}
	if _, err := parseSpendingScope("everyone"); err == nil {
		t.Fatalf("expected parseSpendingScope to reject invalid scope")
	}

	// Wire JSON-RPC schema rejection checks for quarter/year/period/scope bounds.
	for _, wire := range []struct {
		name string
		args map[string]any
	}{
		{"wire_quarter_0", map[string]any{"group_id": groupID, "period": "quarter", "quarter": 0}},
		{"wire_quarter_5", map[string]any{"group_id": groupID, "period": "quarter", "quarter": 5}},
		{"wire_year_0", map[string]any{"group_id": groupID, "period": "year", "year": 0}},
		{"wire_year_10000", map[string]any{"group_id": groupID, "period": "year", "year": 10000}},
		{"wire_invalid_period", map[string]any{"group_id": groupID, "period": "decade"}},
		{"wire_invalid_scope", map[string]any{"group_id": groupID, "scope": "everyone"}},
	} {
		rec := h.postMCP(t, roTok, "2025-11-25", map[string]any{
			"jsonrpc": "2.0",
			"id":      99,
			"method":  "tools/call",
			"params": map[string]any{
				"name":      "get_spending_summary",
				"arguments": wire.args,
			},
		}, nil)
		var rpc jsonRPCResp
		if err := json.Unmarshal(rec.Body.Bytes(), &rpc); err != nil {
			t.Fatalf("%s decode rpc: %v body=%s", wire.name, err, rec.Body.String())
		}
		var callRes struct {
			IsError bool `json:"isError"`
		}
		if err := json.Unmarshal(rpc.Result, &callRes); err != nil || !callRes.IsError {
			t.Fatalf("%s expected isError=true, got body=%s", wire.name, rec.Body.String())
		}
	}
}

func intPtr(v int) *int { return &v }

func TestMCPGetSpendingSummary_ByPayeeWindowAndRefundPrivacy(t *testing.T) {
	ctx := context.Background()
	h := newMCPTestHarness(t, []string{"alex@example.com", "sam@example.com"}, nil, 30)
	groupID := mustCreateGroup(t, h, h.alex.ID, "Household", "USD", []string{h.sam.ID})

	now := time.Now().UTC()
	oldDate := now.AddDate(0, 0, -60).Format("2006-01-02")
	recentDate := now.AddDate(0, 0, -2).Format("2006-01-02")
	settleDate := now.AddDate(0, 0, -45).Format("2006-01-02")

	// Create recurring rule for one merchant.
	_, err := h.queries.CreateRecurringRule(ctx, sqlc.CreateRecurringRuleParams{
		ID:              "rec_stream",
		GroupID:         groupID,
		Payee:           "StreamFlix",
		Description:     "Monthly plan",
		Category:        "Entertainment",
		TagsJson:        `[]`,
		AmountMinor:     1500,
		Currency:        "USD",
		PaidByUserID:    h.alex.ID,
		SplitMode:       "equal",
		SplitConfigJson: `{}`,
		Frequency:       "monthly", IntervalCount: 1, IntervalUnit: "months",
		DayOfMonth:  1,
		NextRunDate: now.AddDate(0, 0, 15).Format("2006-01-02"),
		Active:      1,
		CreatedBy:   h.alex.ID,
		CreatedAt:   db.NowRFC3339(),
		UpdatedAt:   db.NowRFC3339(),
	})
	if err != nil {
		t.Fatalf("create recurring rule: %v", err)
	}

	// Out-of-window settled expense with BOTH an out-of-window settled refund and an IN-WINDOW refund attached.
	oldExpID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Hidden Secret Boutique",
		"description":     "Confidential old purchase",
		"expense_date":    oldDate,
		"amount_minor":    10000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
		"category":        "Shopping",
	})
	// Soft-deleted expense with an in-window refund attached (must not leak parent fields).
	deletedExpID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Deleted Secret Clinic",
		"description":     "Private deleted visit",
		"expense_date":    recentDate,
		"amount_minor":    8000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
		"category":        "Health",
	})
	if _, err := h.srvDB.ExecContext(ctx, `UPDATE expenses SET deleted_at = ? WHERE id = ?`, db.NowRFC3339(), deletedExpID); err != nil {
		t.Fatalf("soft-delete expense: %v", err)
	}

	// Out-of-window settled refund on oldExpID (must be excluded from by_payee).
	_, err = h.queries.CreateRefund(ctx, sqlc.CreateRefundParams{
		ID:               "ref_old_settled",
		GroupID:          groupID,
		ExpenseID:        oldExpID,
		AmountMinor:      1200,
		Currency:         "USD",
		RefundDate:       oldDate,
		Description:      "Old settled rebate",
		ReceivedByUserID: h.alex.ID,
		Mode:             "proportional",
		Status:           string(ledger.RefundConfirmed),
		SplitsJson:       fmt.Sprintf(`{"%s":600,"%s":600}`, h.alex.ID, h.sam.ID),
		CreatedBy:        h.alex.ID,
		CreatedAt:        db.NowRFC3339(),
		UpdatedAt:        db.NowRFC3339(),
	})
	if err != nil {
		t.Fatalf("create old settled refund: %v", err)
	}

	// Settle everything above so oldExpID and ref_old_settled are both out of window.
	mustSettle(t, h, h.alex.ID, groupID, h.sam.ID, h.alex.ID, 4400, settleDate)

	// In-window confirmed refund referencing out-of-window oldExpID.
	_, err = h.queries.CreateRefund(ctx, sqlc.CreateRefundParams{
		ID:               "ref_orphan_in_win",
		GroupID:          groupID,
		ExpenseID:        oldExpID,
		AmountMinor:      2500,
		Currency:         "USD",
		RefundDate:       recentDate,
		Description:      "Mystery rebate",
		ReceivedByUserID: h.sam.ID, // receiver != payer to verify my_share credits Alex via CreditedByUser
		Mode:             "proportional",
		Status:           string(ledger.RefundConfirmed),
		SplitsJson:       fmt.Sprintf(`{"%s":1250,"%s":1250}`, h.alex.ID, h.sam.ID),
		CreatedBy:        h.alex.ID,
		CreatedAt:        db.NowRFC3339(),
		UpdatedAt:        db.NowRFC3339(),
	})
	if err != nil {
		t.Fatalf("create in-window refund on old expense: %v", err)
	}
	// In-window confirmed refund referencing soft-deleted parent expense.
	_, err = h.queries.CreateRefund(ctx, sqlc.CreateRefundParams{
		ID:               "ref_deleted_parent",
		GroupID:          groupID,
		ExpenseID:        deletedExpID,
		AmountMinor:      500,
		Currency:         "USD",
		RefundDate:       recentDate,
		Description:      "Deleted parent refund",
		ReceivedByUserID: h.alex.ID,
		Mode:             "proportional",
		Status:           string(ledger.RefundConfirmed),
		SplitsJson:       fmt.Sprintf(`{"%s":250,"%s":250}`, h.alex.ID, h.sam.ID),
		CreatedBy:        h.alex.ID,
		CreatedAt:        db.NowRFC3339(),
		UpdatedAt:        db.NowRFC3339(),
	})
	if err != nil {
		t.Fatalf("create refund on deleted expense: %v", err)
	}

	// Two visits to normalized Trader Joe's (one #102 store suffix -> same merchant_key)
	// with odd sum (4001 + 10000 = 14001 -> avg 7001 via roundHalfAwayFromZeroDiv).
	mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Trader Joe's #102",
		"expense_date":    recentDate,
		"amount_minor":    4001,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
		"category":        "Groceries",
	})
	tjExp2 := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "Trader Joe's",
		"expense_date":    recentDate,
		"amount_minor":    10000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
		"category":        "Groceries",
	})
	refRes, refBody := h.callTool(t, h.alexToken, "add_refunds", map[string]any{
		"group_id": groupID,
		"refunds": []map[string]any{
			{"expense_id": tjExp2, "mode": "proportional", "amount": "10.00", "date": recentDate, "status": "confirmed", "received_by": h.sam.ID},
			{"expense_id": tjExp2, "mode": "proportional", "amount": "3.00", "date": recentDate, "status": "pending"},
		},
	})
	if refRes.IsError {
		t.Fatalf("add_refunds tjExp2: %+v", refBody)
	}

	streamExpID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "StreamFlix",
		"expense_date":    recentDate,
		"amount_minor":    1500,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
		"category":        "Entertainment",
	})
	linkRes, linkBody := h.callTool(t, h.alexToken, "link_expenses_to_recurring_bill", map[string]any{
		"group_id":    groupID,
		"rule_id":     "rec_stream",
		"expense_ids": []string{streamExpID},
	})
	if linkRes.IsError {
		t.Fatalf("link StreamFlix expense failed: %+v", linkBody)
	}

	// Add 26 distinct small merchants (amounts 100..125) to verify 25-merchant cap, sort order, and excluded tail (Corner Shop 00).
	for i := 0; i < 26; i++ {
		mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
			"payee":           fmt.Sprintf("Corner Shop %02d", i),
			"expense_date":    recentDate,
			"amount_minor":    int64(100 + i),
			"paid_by_user_id": h.alex.ID,
			"split_mode":      "equal",
			"category":        "Shopping",
		})
	}

	// 1. Default group scope with include_by_payee=true.
	res, body := h.callTool(t, h.alexToken, "get_spending_summary", map[string]any{
		"group_id":         groupID,
		"period":           "all_time",
		"include_by_payee": true,
	})
	if res.IsError {
		t.Fatalf("get_spending_summary include_by_payee failed: %+v", body)
	}
	raw := res.Content[0].Text

	for _, forbidden := range []string{
		"Hidden Secret Boutique", "Confidential old purchase",
		"Old settled rebate",
		"Deleted Secret Clinic", "Private deleted visit",
		"top_merchants", "wrapped", "daily_net", "by_category_net",
	} {
		if strings.Contains(raw, forbidden) {
			t.Fatalf("include_by_payee leaked %q: %s", forbidden, raw)
		}
	}
	if body["by_payee_window_applied"] != true {
		t.Fatalf("expected by_payee_window_applied=true")
	}
	if int64(body["by_payee_hidden_expense_count"].(float64)) != 1 {
		t.Fatalf("expected by_payee_hidden_expense_count=1, got %v", body["by_payee_hidden_expense_count"])
	}
	// Total merchants: TJ + StreamFlix + Mystery rebate + Deleted parent refund + 26 Corner Shops = 30
	if int64(body["by_payee_total_merchants"].(float64)) != 30 {
		t.Fatalf("expected by_payee_total_merchants=30, got %v", body["by_payee_total_merchants"])
	}
	winMeta := body["mcp_window"].(map[string]any)
	if int(winMeta["history_days"].(float64)) != 30 || winMeta["has_settlement_line"] != true {
		t.Fatalf("unexpected mcp_window: %+v", winMeta)
	}

	byPayee := body["by_payee"].([]any)
	if len(byPayee) != 25 {
		t.Fatalf("expected by_payee capped at 25, got %d", len(byPayee))
	}
	// Verify TJ: gross 14001, confirmed 1000, pending 300, net 13001, visits 2, refunds 2, min 4001, max 10000, avg 7001.
	tj := byPayee[0].(map[string]any)
	if int64(tj["gross_spend_minor"].(float64)) != 14001 ||
		int64(tj["confirmed_refunds_minor"].(float64)) != 1000 ||
		int64(tj["pending_refunds_minor"].(float64)) != 300 ||
		tj["pending_refunds_formatted"] != "$3.00" ||
		int64(tj["net_spend_minor"].(float64)) != 13001 ||
		int64(tj["visit_count"].(float64)) != 2 ||
		int64(tj["refund_count"].(float64)) != 2 ||
		int64(tj["min_expense_minor"].(float64)) != 4001 ||
		int64(tj["max_expense_minor"].(float64)) != 10000 ||
		int64(tj["avg_expense_minor"].(float64)) != 7001 ||
		tj["has_recurring"] != false {
		t.Fatalf("unexpected Trader Joe's stats: %+v", tj)
	}
	sf := byPayee[1].(map[string]any)
	if sf["payee"] != "StreamFlix" || sf["has_recurring"] != true {
		t.Fatalf("expected StreamFlix with has_recurring=true, got %+v", sf)
	}
	// Top Corner Shop (Corner Shop 25 = 125) is index 2; Corner Shop 03 (103) is index 24; Corner Shop 00..02 excluded.
	if byPayee[2].(map[string]any)["payee"] != "Corner Shop 25" || int64(byPayee[2].(map[string]any)["net_spend_minor"].(float64)) != 125 {
		t.Fatalf("unexpected byPayee[2]: %+v", byPayee[2])
	}
	if byPayee[24].(map[string]any)["payee"] != "Corner Shop 03" || int64(byPayee[24].(map[string]any)["net_spend_minor"].(float64)) != 103 {
		t.Fatalf("unexpected byPayee[24]: %+v", byPayee[24])
	}
	if strings.Contains(raw, "Corner Shop 00") {
		t.Fatalf("expected Corner Shop 00 to be excluded by 25-merchant cap")
	}

	// 2. Verify refund-only merchants (out-of-window & soft-deleted parents) use all_time (safe across Jan 1-2 rollover).
	roRes, roBody := h.callTool(t, h.alexToken, "get_spending_summary", map[string]any{
		"group_id":         groupID,
		"period":           "all_time",
		"category":         ledger.DefaultFallbackCategory,
		"include_by_payee": true,
	})
	if roRes.IsError {
		t.Fatalf("refund-only check failed: %+v", roBody)
	}
	foundMystery, foundDeleted := false, false
	for _, item := range roBody["by_payee"].([]any) {
		m := item.(map[string]any)
		if m["payee"] == "Mystery rebate" {
			foundMystery = true
			if int64(m["visit_count"].(float64)) != 0 ||
				int64(m["refund_count"].(float64)) != 1 ||
				int64(m["net_spend_minor"].(float64)) != -2500 ||
				int64(m["min_expense_minor"].(float64)) != 0 ||
				int64(m["max_expense_minor"].(float64)) != 0 ||
				int64(m["avg_expense_minor"].(float64)) != 0 {
				t.Fatalf("unexpected Mystery rebate stats: %+v", m)
			}
		}
		if m["payee"] == "Deleted parent refund" {
			foundDeleted = true
			if int64(m["net_spend_minor"].(float64)) != -500 || int64(m["avg_expense_minor"].(float64)) != 0 {
				t.Fatalf("unexpected Deleted parent refund stats: %+v", m)
			}
		}
	}
	if !foundMystery || !foundDeleted {
		t.Fatalf("expected both Mystery rebate (%v) and Deleted parent refund (%v) in Other: %+v", foundMystery, foundDeleted, roBody["by_payee"])
	}

	// 3. scope=my_share with include_by_payee=true credits Alex via CreditedByUser even when Sam received the refund.
	msRes, msBody := h.callTool(t, h.alexToken, "get_spending_summary", map[string]any{
		"group_id":         groupID,
		"period":           "all_time",
		"scope":            "my_share",
		"include_by_payee": true,
	})
	if msRes.IsError {
		t.Fatalf("my_share by_payee failed: %+v", msBody)
	}
	msTJ := msBody["by_payee"].([]any)[0].(map[string]any)
	// TJ Alex share: (2001 + 5000) - 500 confirmed = 6501, pending 150.
	if int64(msTJ["gross_spend_minor"].(float64)) != 7001 ||
		int64(msTJ["confirmed_refunds_minor"].(float64)) != 500 ||
		int64(msTJ["pending_refunds_minor"].(float64)) != 150 ||
		int64(msTJ["net_spend_minor"].(float64)) != 6501 {
		t.Fatalf("unexpected my_share Trader Joe's stats: %+v", msTJ)
	}
	// Mystery rebate (Sam received, Alex credited 1250) must appear under Other with net -1250 in my_share.
	msOtherRes, msOtherBody := h.callTool(t, h.alexToken, "get_spending_summary", map[string]any{
		"group_id":         groupID,
		"period":           "all_time",
		"scope":            "my_share",
		"category":         ledger.DefaultFallbackCategory,
		"include_by_payee": true,
	})
	if msOtherRes.IsError {
		t.Fatalf("my_share Other by_payee failed: %+v", msOtherBody)
	}
	foundMSMystery := false
	for _, item := range msOtherBody["by_payee"].([]any) {
		m := item.(map[string]any)
		if m["payee"] == "Mystery rebate" && int64(m["net_spend_minor"].(float64)) == -1250 {
			foundMSMystery = true
		}
	}
	if !foundMSMystery {
		t.Fatalf("expected Mystery rebate (-1250) credited to Alex in my_share by_payee: %+v", msOtherBody["by_payee"])
	}

	// 4. involved_only=true excludes orphan refunds (parent out-of-window) safely while keeping visible involved expenses.
	invRes, invBody := h.callTool(t, h.alexToken, "get_spending_summary", map[string]any{
		"group_id":         groupID,
		"period":           "all_time",
		"involved_only":    true,
		"include_by_payee": true,
	})
	if invRes.IsError {
		t.Fatalf("involved_only by_payee failed: %+v", invBody)
	}
	if strings.Contains(invRes.Content[0].Text, "Mystery rebate") || strings.Contains(invRes.Content[0].Text, "Deleted parent refund") {
		t.Fatalf("expected orphan refunds excluded under involved_only=true: %s", invRes.Content[0].Text)
	}
	_ = sql.NullString{}
}

func TestMCPListRecurringBills_UpcomingSchedule(t *testing.T) {
	ctx := context.Background()
	h := newMCPTestHarness(t, []string{"alex@example.com", "sam@example.com"}, nil, 30)
	groupID := mustCreateGroup(t, h, h.alex.ID, "Bills", "USD", []string{h.sam.ID})
	emptyGroupID := mustCreateGroup(t, h, h.alex.ID, "Empty Bills", "USD", []string{h.sam.ID})

	// 0. Zero active rules returns empty arrays and no truncation flag.
	emptyRes, emptyBody := h.callTool(t, h.alexToken, "list_recurring_bills", map[string]any{
		"group_id": emptyGroupID,
		"as_of":    "2026-01-15",
	})
	if emptyRes.IsError {
		t.Fatalf("empty list_recurring_bills failed: %+v", emptyBody)
	}
	emptySched := emptyBody["upcoming_schedule"].(map[string]any)
	if _, hasTrunc := emptySched["has_truncated_rules"]; hasTrunc {
		t.Fatalf("expected no has_truncated_rules on empty schedule: %+v", emptySched)
	}
	empty90 := emptySched["next_90_days"].(map[string]any)
	if int(empty90["occurrence_count"].(float64)) != 0 || int64(empty90["total_minor"].(float64)) != 0 ||
		len(empty90["by_payer"].([]any)) != 0 || len(empty90["by_category"].([]any)) != 0 ||
		len(emptySched["occurrences_90d"].([]any)) != 0 {
		t.Fatalf("expected empty upcoming_schedule, got %+v", emptySched)
	}

	asOf := "2026-01-15"
	seedRule := func(id, payee, cat, paidBy, freq string, intervalCount int64, intervalUnit string, dayOfMonth int64, nextRun string, amount int64, active int64) {
		_, err := h.queries.CreateRecurringRule(ctx, sqlc.CreateRecurringRuleParams{
			ID:              id,
			GroupID:         groupID,
			Payee:           payee,
			Description:     payee + " bill",
			Category:        cat,
			TagsJson:        `[]`,
			AmountMinor:     amount,
			Currency:        "USD",
			PaidByUserID:    paidBy,
			SplitMode:       "equal",
			SplitConfigJson: `{}`,
			Frequency:       freq, IntervalCount: intervalCount, IntervalUnit: intervalUnit,
			DayOfMonth:  dayOfMonth,
			NextRunDate: nextRun,
			Active:      active,
			CreatedBy:   h.alex.ID,
			CreatedAt:   db.NowRFC3339(),
			UpdatedAt:   db.NowRFC3339(),
		})
		if err != nil {
			t.Fatalf("seed rule %s: %v", id, err)
		}
	}

	// asOf = 2026-01-15 -> end30 = 2026-02-14, end60 = 2026-03-16, end90 = 2026-04-15.
	// Boundary rules + preset and custom cadences + same-date tie-break + inactive exclusion:
	seedRule("r_on_asof_b", "Alpha", "Housing", h.alex.ID, "yearly", 1, "years", 15, "2026-01-15", 5000, 1) // due on asOf (tie-break payee)
	seedRule("r_on_asof_a", "Alpha", "Housing", h.alex.ID, "yearly", 1, "years", 15, "2026-01-15", 5000, 1) // due on asOf (tie-break rule_id)
	seedRule("r_end30", "Day30", "Utilities", h.sam.ID, "yearly", 1, "years", 14, "2026-02-14", 3000, 1)    // exact +30 boundary
	seedRule("r_end60", "Day60", "Utilities", h.sam.ID, "yearly", 1, "years", 16, "2026-03-16", 6000, 1)    // exact +60 boundary
	seedRule("r_end90", "Day90", "Utilities", h.sam.ID, "yearly", 1, "years", 15, "2026-04-15", 9000, 1)    // exact +90 boundary
	seedRule("r_end91", "Day91", "Utilities", h.sam.ID, "yearly", 1, "years", 16, "2026-04-16", 99999, 1)   // excluded (+91)
	seedRule("r_rent", "Rent", "Housing", h.alex.ID, "monthly", 1, "months", 10, "2026-01-10", 100000, 1)   // overdue + 02-10, 03-10, 04-10
	seedRule("r_clean", "Cleaning", "Home", h.sam.ID, "weekly", 1, "weeks", 20, "2026-01-20", 5000, 1)      // 4 in 30d, 8 in 60d, 13 in 90d
	seedRule("r_box", "Box", "Groceries", h.sam.ID, "custom", 2, "weeks", 25, "2026-01-25", 8000, 1)        // 2 in 30d, 4 in 60d, 6 in 90d
	seedRule("r_water", "Water", "Utilities", h.alex.ID, "custom", 3, "months", 31, "2026-02-28", 12000, 1)
	seedRule("r_eom", "EOM", "Software", h.alex.ID, "monthly", 1, "months", 31, "2026-01-31", 1000, 1) // 01-31 -> 02-28 -> 03-31 anchor recovery
	seedRule("r_inactive", "Stopped", "Health", h.alex.ID, "monthly", 1, "months", 1, "2026-01-16", 9999, 0)

	res, body := h.callTool(t, h.alexToken, "list_recurring_bills", map[string]any{
		"group_id": groupID,
		"as_of":    asOf,
	})
	if res.IsError {
		t.Fatalf("list_recurring_bills failed: %+v", body)
	}
	for _, field := range []string{"group_id", "group_name", "as_of", "rules", "mcp_window", "url", "upcoming_schedule"} {
		if _, ok := body[field]; !ok {
			t.Fatalf("missing field %q in list_recurring_bills response", field)
		}
	}

	sched := body["upcoming_schedule"].(map[string]any)
	if _, hasTrunc := sched["has_truncated_rules"]; hasTrunc {
		t.Fatalf("unexpected truncation flag on normal schedule: %+v", sched)
	}

	// Expected totals:
	// 30d (<= 2026-02-14):
	//   Alex: Alpha*2 (10000) + Rent*2 (200000) + EOM*1 (1000) = 211000 (5 occ)
	//   Sam:  Day30*1 (3000) + Clean*4 (20000) + Box*2 (16000) = 39000 (7 occ)
	//   Total: 250000 (12 occ)
	// 60d (<= 2026-03-16):
	//   30d + Rent(100000) + Clean*4(20000) + Box*2(16000) + Water(12000) + EOM(1000) + Day60(6000)
	//   Total: 405000 (22 occ)
	// 90d (<= 2026-04-15):
	//   60d + Rent(100000) + Clean*5(25000) + Box*2(16000) + EOM(1000) + Day90(9000)
	//   Alex: 211000 + 100000 + 12000 + 1000 + 100000 + 1000 = 425000 (10 occ)
	//   Sam:  39000 + 20000 + 16000 + 6000 + 25000 + 16000 + 9000 = 131000 (22 occ)
	//   Total: 556000 (32 occ)
	checkBucket := func(name, wantEnd string, wantCount int, wantTotal int64) map[string]any {
		t.Helper()
		b := sched[name].(map[string]any)
		if b["end_date"] != wantEnd || int(b["occurrence_count"].(float64)) != wantCount || int64(b["total_minor"].(float64)) != wantTotal {
			t.Fatalf("%s mismatch: got end=%v count=%v total=%v, want %s/%d/%d", name, b["end_date"], b["occurrence_count"], b["total_minor"], wantEnd, wantCount, wantTotal)
		}
		var payerSum, catSum int64
		for _, item := range b["by_payer"].([]any) {
			payerSum += int64(item.(map[string]any)["total_minor"].(float64))
		}
		for _, item := range b["by_category"].([]any) {
			catSum += int64(item.(map[string]any)["total_minor"].(float64))
		}
		if payerSum != wantTotal || catSum != wantTotal {
			t.Fatalf("%s conservation mismatch: payerSum=%d catSum=%d want=%d", name, payerSum, catSum, wantTotal)
		}
		return b
	}

	b30 := checkBucket("next_30_days", "2026-02-14", 12, 250000)
	checkBucket("next_60_days", "2026-03-16", 22, 405000)
	b90 := checkBucket("next_90_days", "2026-04-15", 32, 556000)

	// Assert exact payer attribution & descending sort on 30d and 90d.
	p30 := b30["by_payer"].([]any)
	if p30[0].(map[string]any)["user_id"] != h.alex.ID || int64(p30[0].(map[string]any)["total_minor"].(float64)) != 211000 || int(p30[0].(map[string]any)["occurrence_count"].(float64)) != 5 {
		t.Fatalf("unexpected b30 by_payer[0]: %+v", p30[0])
	}
	if p30[1].(map[string]any)["user_id"] != h.sam.ID || int64(p30[1].(map[string]any)["total_minor"].(float64)) != 39000 || int(p30[1].(map[string]any)["occurrence_count"].(float64)) != 7 {
		t.Fatalf("unexpected b30 by_payer[1]: %+v", p30[1])
	}
	p90 := b90["by_payer"].([]any)
	if p90[0].(map[string]any)["user_id"] != h.alex.ID || int64(p90[0].(map[string]any)["total_minor"].(float64)) != 425000 || int(p90[0].(map[string]any)["occurrence_count"].(float64)) != 10 {
		t.Fatalf("unexpected b90 by_payer[0]: %+v", p90[0])
	}
	if p90[1].(map[string]any)["user_id"] != h.sam.ID || int64(p90[1].(map[string]any)["total_minor"].(float64)) != 131000 || int(p90[1].(map[string]any)["occurrence_count"].(float64)) != 22 {
		t.Fatalf("unexpected b90 by_payer[1]: %+v", p90[1])
	}
	c90 := b90["by_category"].([]any)
	// Housing: 4*100000 + 2*5000 = 410000 (6 occ); Home: 65000 (13); Groceries: 48000 (6); Utilities: 30000 (4); Software: 3000 (3).
	if c90[0].(map[string]any)["category"] != "Housing" || int64(c90[0].(map[string]any)["total_minor"].(float64)) != 410000 || int(c90[0].(map[string]any)["occurrence_count"].(float64)) != 6 {
		t.Fatalf("unexpected b90 by_category[0]: %+v", c90[0])
	}
	if c90[len(c90)-1].(map[string]any)["category"] != "Software" || int64(c90[len(c90)-1].(map[string]any)["total_minor"].(float64)) != 3000 {
		t.Fatalf("unexpected b90 last category: %+v", c90[len(c90)-1])
	}

	// Verify occurrences_90d ordering, tie-breaking, is_due flag, Day91 exclusion, and EOM anchor recovery.
	occs := sched["occurrences_90d"].([]any)
	if len(occs) != 32 {
		t.Fatalf("occurrences_90d len = %d, want 32", len(occs))
	}
	if occs[1].(map[string]any)["rule_id"] != "r_on_asof_a" || occs[2].(map[string]any)["rule_id"] != "r_on_asof_b" {
		t.Fatalf("expected same-date/payee tie-break r_on_asof_a before r_on_asof_b, got %+v and %+v", occs[1], occs[2])
	}
	var eomDates []string
	for i, item := range occs {
		o := item.(map[string]any)
		d := o["date"].(string)
		wantDue := d <= asOf
		if o["is_due"] != wantDue {
			t.Fatalf("occ[%d] (%s) is_due = %v, want %v", i, d, o["is_due"], wantDue)
		}
		if o["rule_id"] == "r_end91" {
			t.Fatalf("day +91 rule must be excluded from occurrences_90d")
		}
		if o["rule_id"] == "r_eom" {
			eomDates = append(eomDates, d)
		}
		if i > 0 {
			prev := occs[i-1].(map[string]any)
			if d < prev["date"].(string) {
				t.Fatalf("occurrences_90d out of order: %v before %v", prev["date"], d)
			}
		}
	}
	if strings.Join(eomDates, ",") != "2026-01-31,2026-02-28,2026-03-31" {
		t.Fatalf("unexpected EOM anchor recovery dates: %v", eomDates)
	}

	// Unit check: truncation flag, malformed date skip, leap-day recovery, and 9999-12-31 clamp.
	capSched := buildMCPRecurringUpcomingSchedule([]RecurringRuleDTO{
		{ID: "r_cap", Payee: "Ancient Weekly", Category: "Other", PaidByUserID: "u1", PaidByName: "Alex", AmountMinor: 100, Currency: "USD", Frequency: "weekly", DayOfMonth: 1, NextRunDate: "2020-01-01"},
		{ID: "r_bad", Payee: "Bad Date", Category: "Other", PaidByUserID: "u1", PaidByName: "Alex", AmountMinor: 100, Currency: "USD", Frequency: "weekly", DayOfMonth: 1, NextRunDate: "not-a-date"},
	}, "2026-01-15", "USD")
	if got := len(capSched["occurrences_90d"].([]map[string]any)); got != maxRecurringScheduleIterations {
		t.Fatalf("expected safety cap %d iterations, got %d", maxRecurringScheduleIterations, got)
	}
	if capSched["has_truncated_rules"] != true {
		t.Fatalf("expected has_truncated_rules=true, got %+v", capSched["has_truncated_rules"])
	}
	truncIDs := capSched["truncated_rule_ids"].([]string)
	if len(truncIDs) != 1 || truncIDs[0] != "r_cap" {
		t.Fatalf("expected truncated_rule_ids=[r_cap], got %v", truncIDs)
	}

	clampSched := buildMCPRecurringUpcomingSchedule([]RecurringRuleDTO{
		{ID: "r_max", Payee: "Far Future", Category: "Other", PaidByUserID: "u1", PaidByName: "Alex", AmountMinor: 500, Currency: "USD", Frequency: "monthly", DayOfMonth: 31, NextRunDate: "9999-12-20"},
	}, "9999-12-15", "USD")
	for _, k := range []string{"next_30_days", "next_60_days", "next_90_days"} {
		if got := clampSched[k].(map[string]any)["end_date"]; got != "9999-12-31" {
			t.Fatalf("expected %s.end_date clamped to 9999-12-31, got %v", k, got)
		}
	}
	if len(clampSched["occurrences_90d"].([]map[string]any)) != 1 {
		t.Fatalf("expected 1 occurrence at 9999-12-20 without overflow/break error, got %+v", clampSched["occurrences_90d"])
	}
}
