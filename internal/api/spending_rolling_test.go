package api

import (
	"encoding/csv"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestSpendingRollingPeriodWindowsExportsAndFilters(t *testing.T) {
	ts, sessions, _, alex, sam, _, _, _ := setupRefundAPITest(t)

	resp, body := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups", map[string]any{
		"name":           "Rolling Group",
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

	// Window: 30d ending 2027-01-02 -> [2026-12-04 .. 2027-01-02]
	// Prior 30d -> [2026-11-04 .. 2026-12-03]
	mustExp(map[string]any{
		"payee": "Prior Boundary", "amount_minor": 4000, "expense_date": "2026-12-03",
		"paid_by_user_id": alex.ID, "split_mode": "equal", "participants": []string{alex.ID, sam.ID},
		"category": "Groceries", "tags": []string{"weekly"},
	})
	eStart := mustExp(map[string]any{
		"payee": "Start Boundary", "amount_minor": 6000, "expense_date": "2026-12-04",
		"paid_by_user_id": alex.ID, "split_mode": "equal", "participants": []string{alex.ID, sam.ID},
		"category": "Groceries", "tags": []string{"weekly", "food"},
	})
	mustExp(map[string]any{
		"payee": "End Boundary", "amount_minor": 3000, "expense_date": "2027-01-02",
		"paid_by_user_id": alex.ID, "split_mode": "equal", "participants": []string{alex.ID, sam.ID},
		"category": "Dining",
	})
	mustExp(map[string]any{
		"payee": "Future Excluded", "amount_minor": 9900, "expense_date": "2027-01-03",
		"paid_by_user_id": alex.ID, "split_mode": "equal", "participants": []string{alex.ID, sam.ID},
		"category": "Travel",
	})
	mustExp(map[string]any{
		"payee": "Personal Solo", "amount_minor": 1500, "expense_date": "2026-12-20",
		"paid_by_user_id": alex.ID, "split_mode": "personal", "participants": []string{alex.ID},
		"category": "Shopping",
	})
	mustExp(map[string]any{
		"payee": "Ninety Day", "amount_minor": 5000, "expense_date": "2026-10-15",
		"paid_by_user_id": alex.ID, "split_mode": "equal", "participants": []string{alex.ID, sam.ID},
		"category": "Utilities",
	})
	mustExp(map[string]any{
		"payee": "Year Day", "amount_minor": 8000, "expense_date": "2026-02-01",
		"paid_by_user_id": alex.ID, "split_mode": "equal", "participants": []string{alex.ID, sam.ID},
		"category": "Household",
	})

	// Confirmed refund inside window reducing Groceries by 1000.
	refResp, refBody := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gid+"/expenses/"+eStart.ID+"/refunds", map[string]any{
		"amount_minor": 1000, "refund_date": "2026-12-10", "description": "Partial return", "status": "confirmed",
		"received_by_user_id": alex.ID, "mode": "proportional",
	})
	if refResp.StatusCode != http.StatusCreated {
		t.Fatalf("create refund status=%d body=%s", refResp.StatusCode, string(refBody))
	}

	getSummary := func(qs string) SpendingSummaryDTO {
		t.Helper()
		r, b := doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gid+"/spending"+qs, nil)
		if r.StatusCode != http.StatusOK {
			t.Fatalf("GET spending%s status=%d body=%s", qs, r.StatusCode, string(b))
		}
		var out SpendingSummaryDTO
		if err := json.Unmarshal(b, &out); err != nil {
			t.Fatalf("decode summary: %v", err)
		}
		return out
	}

	// Omitted period retains month default for API backward compatibility.
	defSum := getSummary("?month=2026-12")
	if defSum.Period != "month" || defSum.RollingDays != 0 {
		t.Fatalf("omitted period should default to month, got period=%q rolling_days=%d", defSum.Period, defSum.RollingDays)
	}

	// Rolling 30d: 6000 + 3000 + 1500 - 1000 = 9500 net; no daily_net, no wrapped.
	s30 := getSummary("?period=rolling&days=30&to=2027-01-02&include_items=true")
	if s30.Period != "rolling" || s30.RollingDays != 30 || s30.FromDate != "2026-12-04" || s30.ToDate != "2027-01-02" {
		t.Fatalf("unexpected 30d metadata: %+v", s30)
	}
	if !strings.Contains(s30.PeriodLabel, "Rolling 30 days") || s30.Month != "rolling-30d-2027-01-02" {
		t.Fatalf("unexpected 30d label/key: label=%q key=%q", s30.PeriodLabel, s30.Month)
	}
	if s30.NetSpendMinor != 9500 || s30.GrossSpendMinor != 10500 || s30.ConfirmedRefundsMinor != 1000 {
		t.Fatalf("unexpected 30d totals: gross=%d conf=%d net=%d", s30.GrossSpendMinor, s30.ConfirmedRefundsMinor, s30.NetSpendMinor)
	}
	if len(s30.DailyNet) != 0 || s30.Wrapped != nil {
		t.Fatalf("30d rolling should omit daily_net and wrapped: daily=%d wrapped=%v", len(s30.DailyNet), s30.Wrapped)
	}
	if len(s30.Trends) != 6 {
		t.Fatalf("expected 6 trend buckets for 30d, got %d", len(s30.Trends))
	}
	var trendSum int64
	for _, b := range s30.Trends {
		if b.Granularity != "range" {
			t.Fatalf("expected range granularity, got %q", b.Granularity)
		}
		trendSum += b.NetSpendMinor
		var catSum int64
		for _, v := range b.ByCategoryNet {
			catSum += v
		}
		if catSum != b.NetSpendMinor {
			t.Fatalf("bucket %s category sum %d != net %d", b.Key, catSum, b.NetSpendMinor)
		}
	}
	if trendSum != s30.NetSpendMinor {
		t.Fatalf("30d trend sum %d != net %d", trendSum, s30.NetSpendMinor)
	}
	// Prior 30d had Groceries 4000; current Groceries is 5000 -> delta +1000.
	if s30.Insights == nil || !strings.Contains(s30.Insights.PriorPeriodLabel, "Prior 30 days") || len(s30.Insights.CategoryMovers) == 0 {
		t.Fatalf("expected rolling insights with prior 30 days label and movers, got %+v", s30.Insights)
	}
	foundGroceriesDelta := false
	for _, c := range s30.ByCategory {
		if c.Category == "Groceries" && c.PriorNetMinor != nil && c.DeltaMinor != nil && *c.PriorNetMinor == 4000 && *c.DeltaMinor == 1000 {
			foundGroceriesDelta = true
		}
	}
	if !foundGroceriesDelta {
		t.Fatalf("expected Groceries prior=4000 delta=1000, got %+v", s30.ByCategory)
	}

	// Filter combinations: my_share + category + tag + untagged + shared_only.
	filtered := getSummary("?period=rolling&days=30&to=2027-01-02&scope=my_share&category=Groceries&category=Dining&tag=weekly&untagged=true&shared_only=true")
	// Start Boundary (Groceries, weekly) Alex share = 3000 - 500 = 2500; End Boundary (Dining, untagged) Alex share = 1500.
	if filtered.NetSpendMinor != 4000 {
		t.Fatalf("expected filtered my_share net 4000, got %d", filtered.NetSpendMinor)
	}

	// 90d includes Wrapped highlights and 6 buckets; 365d has 12 buckets and Wrapped.
	s90 := getSummary("?period=rolling&days=90&to=2027-01-02")
	if s90.RollingDays != 90 || len(s90.Trends) != 6 || s90.Wrapped == nil || s90.NetSpendMinor != 18500 {
		t.Fatalf("unexpected 90d summary: days=%d trends=%d wrapped=%v net=%d", s90.RollingDays, len(s90.Trends), s90.Wrapped, s90.NetSpendMinor)
	}
	s365 := getSummary("?period=rolling&days=365&to=2027-01-02")
	if s365.RollingDays != 365 || len(s365.Trends) != 12 || s365.Wrapped == nil || s365.NetSpendMinor != 26500 {
		t.Fatalf("unexpected 365d summary: days=%d trends=%d wrapped=%v net=%d", s365.RollingDays, len(s365.Trends), s365.Wrapped, s365.NetSpendMinor)
	}
	var sum365 int64
	for _, b := range s365.Trends {
		sum365 += b.NetSpendMinor
	}
	if sum365 != s365.NetSpendMinor {
		t.Fatalf("365d trend sum %d != net %d", sum365, s365.NetSpendMinor)
	}

	// Omitted days defaults to 30; 90d/365d populate Wrapped.ByMember.
	sDefaultDays := getSummary("?period=rolling&to=2027-01-02")
	if sDefaultDays.RollingDays != 30 || sDefaultDays.NetSpendMinor != 9500 {
		t.Fatalf("expected omitted days to default to 30 with net 9500, got days=%d net=%d", sDefaultDays.RollingDays, sDefaultDays.NetSpendMinor)
	}
	if len(s90.Wrapped.ByMember) == 0 || len(s365.Wrapped.ByMember) == 0 {
		t.Fatalf("expected Wrapped.ByMember populated for 90d/365d: 90d=%d 365d=%d", len(s90.Wrapped.ByMember), len(s365.Wrapped.ByMember))
	}

	// Invalid rolling parameters return 400 Bad Request consistently.
	for _, bad := range []string{
		"?period=rolling&days=0",
		"?period=rolling&days=00",
		"?period=rolling&days=14",
		"?period=rolling&days=-5",
		"?period=rolling&days=abc",
		"?period=rolling&days=30&to=0001-01-10",
		"?period=rolling&days=30&to=2027-02-30",
		"?period=rolling&days=30&to=not-a-date",
	} {
		r, b := doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gid+"/spending"+bad, nil)
		if r.StatusCode != http.StatusBadRequest {
			t.Fatalf("GET spending%s expected 400, got %d body=%s", bad, r.StatusCode, string(b))
		}
	}
	// Far-future valid plain date 9999-12-31 is accepted cleanly by backend.
	sMax := getSummary("?period=rolling&days=30&to=9999-12-31")
	if sMax.FromDate != "9999-12-02" || sMax.ToDate != "9999-12-31" {
		t.Fatalf("unexpected 9999-12-31 bounds: %s..%s", sMax.FromDate, sMax.ToDate)
	}

	// Exports (JSON + CSV) respect rolling days and to.
	expJSONResp, expJSONBody := doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gid+"/spending/export?format=json&period=rolling&days=30&to=2027-01-02", nil)
	if expJSONResp.StatusCode != http.StatusOK {
		t.Fatalf("JSON export status=%d body=%s", expJSONResp.StatusCode, string(expJSONBody))
	}
	var report SpendingReportExport
	if err := json.Unmarshal(expJSONBody, &report); err != nil {
		t.Fatalf("decode export JSON: %v", err)
	}
	if report.Filters.Period != "rolling" || report.Filters.RollingDays != 30 || report.Filters.FromDate != "2026-12-04" || report.Filters.ToDate != "2027-01-02" || report.Summary.NetSpendMinor != 9500 {
		t.Fatalf("unexpected JSON export: %+v %+v", report.Filters, report.Summary)
	}

	expCSVResp, expCSVBody := doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gid+"/spending/export?format=csv&period=rolling&days=30&to=2027-01-02", nil)
	if expCSVResp.StatusCode != http.StatusOK {
		t.Fatalf("CSV export status=%d body=%s", expCSVResp.StatusCode, string(expCSVBody))
	}
	if cd := expCSVResp.Header.Get("Content-Disposition"); !strings.Contains(cd, "rolling-30d-2027-01-02") {
		t.Fatalf("unexpected Content-Disposition: %q", cd)
	}
	csvText := string(expCSVBody)
	if strings.Contains(csvText, "Prior Boundary") || strings.Contains(csvText, "Future Excluded") {
		t.Fatalf("CSV export leaked out-of-window rows: %s", csvText)
	}
	if !strings.Contains(csvText, "Start Boundary") || !strings.Contains(csvText, "End Boundary") {
		t.Fatalf("CSV export missing boundary rows: %s", csvText)
	}
	rows, err := csv.NewReader(strings.NewReader(csvText)).ReadAll()
	if err != nil || len(rows) < 4 {
		t.Fatalf("unexpected CSV rows (err=%v): %d", err, len(rows))
	}
}

func TestMCPRollingSpendingSummary(t *testing.T) {
	h := newMCPTestHarness(t, []string{"alex@example.com", "sam@example.com"}, nil, 30)
	gid := mustCreateGroup(t, h, h.alex.ID, "MCP Rolling Group", "USD", []string{h.sam.ID})
	_, roTok := seedOAuthGrant(t, h.queries, h.clientID, h.alex.ID, "ledger:read", time.Now().UTC().Add(time.Hour))

	mustCreateExpense(t, h, h.alex.ID, gid, map[string]any{
		"payee":           "Too Old",
		"amount_minor":    7000,
		"expense_date":    "2026-11-15",
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
		"participants":    []string{h.alex.ID, h.sam.ID},
		"category":        "Groceries",
	})
	mustSettle(t, h, h.alex.ID, gid, h.sam.ID, h.alex.ID, 3500, "2026-11-20")

	expID := mustCreateExpense(t, h, h.alex.ID, gid, map[string]any{
		"payee":           "Corner Roasters",
		"amount_minor":    4500,
		"expense_date":    "2026-12-20",
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
		"participants":    []string{h.alex.ID, h.sam.ID},
		"category":        "Dining",
		"tags":            []string{"coffee"},
	})
	if _, err := h.srvDB.Exec(`UPDATE expenses SET receipt_uri = ? WHERE id = ?`, "secret-rolling-receipt.jpg", expID); err != nil {
		t.Fatalf("seed receipt_uri: %v", err)
	}

	res, body := h.callTool(t, roTok, "get_spending_summary", map[string]any{
		"group_id":         gid,
		"period":           "rolling",
		"days":             30,
		"to_date":          "2027-01-02",
		"include_by_payee": true,
	})
	if res.IsError {
		t.Fatalf("get_spending_summary rolling error: %+v", body)
	}
	if body["period"] != "rolling" || int64(body["rolling_days"].(float64)) != 30 || int64(body["net_spend_minor"].(float64)) != 4500 {
		t.Fatalf("unexpected rolling MCP payload: %+v", body)
	}
	if body["from_date"] != "2026-12-04" || body["to_date"] != "2027-01-02" {
		t.Fatalf("unexpected rolling MCP bounds: %+v", body)
	}
	u := body["url"].(string)
	if !strings.Contains(u, "period=rolling") || !strings.Contains(u, "days=30") || !strings.Contains(u, "to=2027-01-02") {
		t.Fatalf("unexpected rolling MCP URL: %q", u)
	}
	if strings.Contains(res.Content[0].Text, "receipt_uri") || strings.Contains(res.Content[0].Text, "secret-rolling-receipt.jpg") {
		t.Fatalf("MCP response leaked receipt_uri: %s", res.Content[0].Text)
	}
	// When rolling 90d extends beyond MCP_HISTORY_DAYS=30, by_payee masks the older expense count.
	res90, body90 := h.callTool(t, roTok, "get_spending_summary", map[string]any{
		"group_id":         gid,
		"period":           "rolling",
		"days":             90,
		"to_date":          "2027-01-02",
		"include_by_payee": true,
	})
	if res90.IsError {
		t.Fatalf("get_spending_summary rolling 90d error: %+v", body90)
	}
	if hidden, ok := body90["by_payee_hidden_expense_count"].(float64); !ok || int64(hidden) != 1 {
		t.Fatalf("expected by_payee_hidden_expense_count=1 for 90d rolling with 30d MCP window, got %+v", body90["by_payee_hidden_expense_count"])
	}

	// Reject mismatched/invalid rolling args.
	h.callToolExpectRejected(t, roTok, "get_spending_summary", map[string]any{
		"group_id": gid, "period": "month", "days": 30,
	}, "rolling")
	h.callToolExpectRejected(t, roTok, "get_spending_summary", map[string]any{
		"group_id": gid, "period": "rolling", "month": "2026-12",
	}, "month")
	h.callToolExpectRejected(t, roTok, "get_spending_summary", map[string]any{
		"group_id": gid, "period": "rolling", "days": 0,
	}, "30")
	h.callToolExpectRejected(t, roTok, "get_spending_summary", map[string]any{
		"group_id": gid, "period": "rolling", "days": 14,
	}, "30")
}
