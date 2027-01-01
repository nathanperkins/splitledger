package api

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestSpendingSharedOnly_ScopesTrendsAllTimeWrappedAndItems(t *testing.T) {
	ctx := context.Background()
	ts, _, q, sessions := newInternalTestServer(t)

	alex := seedInternalTestUser(t, ctx, q, "u-so-alex", "alex-so@example.com", "Alex", "")
	sam := seedInternalTestUser(t, ctx, q, "u-so-sam", "sam-so@example.com", "Sam", "")
	pat := seedInternalTestUser(t, ctx, q, "u-so-pat", "pat-so@example.com", "Pat", "")

	resp, body := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups", map[string]any{
		"name":           "Shared Only Group",
		"member_ids":     []string{sam.ID, pat.ID},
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

	mustExp := func(actor string, payload map[string]any) ExpenseDetailDTO {
		t.Helper()
		r, b := doRefundReq(t, ts, sessions, actor, http.MethodPost, "/api/groups/"+gid+"/expenses", payload)
		if r.StatusCode != http.StatusCreated {
			t.Fatalf("create expense status=%d body=%s", r.StatusCode, string(b))
		}
		var out ExpenseDetailDTO
		if err := json.Unmarshal(b, &out); err != nil {
			t.Fatalf("decode expense: %v", err)
		}
		return out
	}
	mustRef := func(actor, expID string, payload map[string]any) {
		t.Helper()
		r, b := doRefundReq(t, ts, sessions, actor, http.MethodPost, "/api/groups/"+gid+"/expenses/"+expID+"/refunds", payload)
		if r.StatusCode != http.StatusCreated {
			t.Fatalf("create refund status=%d body=%s", r.StatusCode, string(b))
		}
	}
	getSummary := func(actor, qs string) SpendingSummaryDTO {
		t.Helper()
		r, b := doRefundReq(t, ts, sessions, actor, http.MethodGet, "/api/groups/"+gid+"/spending"+qs, nil)
		if r.StatusCode != http.StatusOK {
			t.Fatalf("GET spending%s status=%d body=%s", qs, r.StatusCode, string(b))
		}
		var out SpendingSummaryDTO
		if err := json.Unmarshal(b, &out); err != nil {
			t.Fatalf("decode spending: %v", err)
		}
		return out
	}

	// Earlier personal-only expense by Alex (2026-09-05) — should vanish from all_time min date when shared_only=true.
	mustExp(alex.ID, map[string]any{
		"payee":           "Old Personal",
		"description":     "Personal hobby",
		"amount_minor":    5000,
		"expense_date":    "2026-09-05",
		"paid_by_user_id": alex.ID,
		"split_mode":      "personal",
		"participants":    []string{alex.ID},
		"category":        "Shopping",
		"tags":            []string{"solo-only"},
	})

	// Shared expense in Nov 2026 (Alex + Sam = 3000 each) for trend & prior-period verification.
	mustExp(alex.ID, map[string]any{
		"payee":           "Nov Bistro",
		"description":     "Shared dinner",
		"amount_minor":    6000,
		"expense_date":    "2026-11-10",
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"category":        "Dining",
		"tags":            []string{"trip"},
	})

	// Personal expense by Alex in Nov 2026 (4000) — must be excluded from prior period & trends when shared_only=true.
	mustExp(alex.ID, map[string]any{
		"payee":           "Nov Solo Cafe",
		"description":     "Personal lunch",
		"amount_minor":    4000,
		"expense_date":    "2026-11-15",
		"paid_by_user_id": alex.ID,
		"split_mode":      "personal",
		"participants":    []string{alex.ID},
		"category":        "Dining",
		"tags":            []string{"solo-only"},
	})

	// Dec 2026:
	// 1. Shared expense involving Alex & Sam ($100.00 -> $50.00 each) + confirmed refund $20.00 ($10.00 each) + pending $10.00 ($5.00 each).
	sharedAB := mustExp(alex.ID, map[string]any{
		"payee":           "Market Co",
		"description":     "Shared groceries",
		"amount_minor":    10000,
		"expense_date":    "2026-12-03",
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"category":        "Groceries",
		"tags":            []string{"trip", "home"},
	})
	mustRef(sam.ID, sharedAB.ID, map[string]any{
		"description":         "Damaged milk",
		"refund_date":         "2026-12-04",
		"mode":                "proportional",
		"status":              "confirmed",
		"received_by_user_id": sam.ID,
		"amount_minor":        2000,
	})
	mustRef(alex.ID, sharedAB.ID, map[string]any{
		"description":         "Pending return",
		"refund_date":         "2026-12-05",
		"mode":                "proportional",
		"status":              "pending",
		"received_by_user_id": alex.ID,
		"amount_minor":        1000,
	})

	// 2. Shared expense NOT involving Alex (Sam + Pat, $40.00).
	mustExp(sam.ID, map[string]any{
		"payee":           "SamPat Coffee",
		"description":     "Shared drinks",
		"amount_minor":    4000,
		"expense_date":    "2026-12-06",
		"paid_by_user_id": sam.ID,
		"split_mode":      "equal",
		"participants":    []string{sam.ID, pat.ID},
		"category":        "Dining",
		"tags":            []string{"trip"},
	})

	// 3. Alex's own personal expense ($70.00) + confirmed refund ($15.00) + pending refund ($5.00).
	alexPersonal := mustExp(alex.ID, map[string]any{
		"payee":           "Solo Electronics",
		"description":     "Alex headphones",
		"amount_minor":    7000,
		"expense_date":    "2026-12-07",
		"paid_by_user_id": alex.ID,
		"split_mode":      "personal",
		"participants":    []string{alex.ID},
		"category":        "Shopping",
		"tags":            []string{"solo-only"},
	})
	mustRef(alex.ID, alexPersonal.ID, map[string]any{
		"description":         "Headphone rebate",
		"refund_date":         "2026-12-08",
		"mode":                "proportional",
		"status":              "confirmed",
		"received_by_user_id": alex.ID,
		"amount_minor":        1500,
	})
	mustRef(alex.ID, alexPersonal.ID, map[string]any{
		"description":         "Pending personal credit",
		"refund_date":         "2026-12-09",
		"mode":                "proportional",
		"status":              "pending",
		"received_by_user_id": alex.ID,
		"amount_minor":        500,
	})

	// 4. Sam's personal expense ($90.00) — must be excluded from group+shared_only.
	mustExp(sam.ID, map[string]any{
		"payee":           "Sam Solo Bike",
		"description":     "Sam tuneup",
		"amount_minor":    9000,
		"expense_date":    "2026-12-10",
		"paid_by_user_id": sam.ID,
		"split_mode":      "personal",
		"participants":    []string{sam.ID},
		"category":        "Transport",
		"tags":            []string{"sam-personal"},
	})

	// A. scope=my_share&shared_only=true -> excludes Alex's personal ($70-$15=$55, $5 pending) AND Sam's personal.
	// Keeps Alex's share of sharedAB: gross 5000, confirmed 1000, net 4000, pending 500.
	myShared := getSummary(alex.ID, "?month=2026-12&scope=my_share&shared_only=true&include_items=true")
	if !myShared.SharedOnly {
		t.Fatalf("expected shared_only=true on myShared response")
	}
	if myShared.GrossSpendMinor != 5000 || myShared.ConfirmedRefundsMinor != 1000 ||
		myShared.NetSpendMinor != 4000 || myShared.PendingRefundsMinor != 500 {
		t.Fatalf("my_share+shared_only totals=%+v, want gross=5000 confirmed=1000 net=4000 pending=500", myShared)
	}
	assertSpendingSlicesConserved(t, "my_share+shared_only", myShared)
	if myShared.SharedVsPersonal.PersonalGrossMinor != 0 || myShared.SharedVsPersonal.PersonalConfirmedRefundsMinor != 0 || myShared.SharedVsPersonal.PersonalPendingRefundsMinor != 0 {
		t.Fatalf("expected zero personal slice, got %+v", myShared.SharedVsPersonal)
	}
	var catSum int64
	for _, c := range myShared.ByCategory {
		catSum += c.NetSpendMinor
	}
	if catSum != myShared.NetSpendMinor {
		t.Fatalf("by_category net sum=%d != %d", catSum, myShared.NetSpendMinor)
	}
	if len(myShared.Items) != 3 { // sharedAB expense + confirmed refund + pending refund
		t.Fatalf("expected 3 shared items for Alex, got %d: %+v", len(myShared.Items), myShared.Items)
	}
	for _, it := range myShared.Items {
		if it.ExpenseID == alexPersonal.ID {
			t.Fatalf("personal expense/refund leaked into my_share+shared_only items: %+v", it)
		}
	}
	// Verify prior-month trend bucket excludes Nov personal expense ($40): Nov my_share = 3000, Dec my_share = 4000.
	if len(myShared.Trends) != 3 {
		t.Fatalf("expected 3 trend buckets, got %d", len(myShared.Trends))
	}
	if myShared.Trends[1].Key != "2026-11" || myShared.Trends[1].NetSpendMinor != 3000 || myShared.Trends[2].NetSpendMinor != 4000 {
		t.Fatalf("unexpected trends for my_share+shared_only: %+v", myShared.Trends)
	}

	// B. scope=group&shared_only=true -> sharedAB (10000 - 2000 = 8000, pending 1000) + samPat (4000) = gross 14000, confirmed 2000, net 12000, pending 1000.
	grpShared := getSummary(alex.ID, "?month=2026-12&scope=group&shared_only=true")
	if !grpShared.SharedOnly || grpShared.GrossSpendMinor != 14000 || grpShared.ConfirmedRefundsMinor != 2000 || grpShared.NetSpendMinor != 12000 || grpShared.PendingRefundsMinor != 1000 {
		t.Fatalf("group+shared_only unexpected: %+v", grpShared)
	}
	assertSpendingSlicesConserved(t, "group+shared_only", grpShared)

	// C. scope=group&involved_only=true&shared_only=true -> only sharedAB (gross 10000, confirmed 2000, net 8000, pending 1000).
	invShared := getSummary(alex.ID, "?month=2026-12&scope=group&involved_only=true&shared_only=true")
	if !invShared.SharedOnly || !invShared.InvolvedOnly || invShared.GrossSpendMinor != 10000 || invShared.ConfirmedRefundsMinor != 2000 || invShared.NetSpendMinor != 8000 || invShared.PendingRefundsMinor != 1000 {
		t.Fatalf("group+involved_only+shared_only unexpected: %+v", invShared)
	}
	assertSpendingSlicesConserved(t, "group+involved_only+shared_only", invShared)

	// D. all_time date bounds exclude 2026-09-05 personal expense and start at 2026-11-10; wrapped excludes personal expenses.
	// Latest record in Alex's share is the 2026-12-05 pending refund on sharedAB (2026-12-06 is Sam+Pat only).
	allTimeShared := getSummary(alex.ID, "?period=all_time&scope=my_share&shared_only=true")
	if allTimeShared.FromDate != "2026-11-10" || allTimeShared.ToDate != "2026-12-05" {
		t.Fatalf("expected all_time shared bounds 2026-11-10..2026-12-05, got %s..%s", allTimeShared.FromDate, allTimeShared.ToDate)
	}
	if allTimeShared.GrossSpendMinor != 8000 || allTimeShared.ConfirmedRefundsMinor != 1000 || allTimeShared.NetSpendMinor != 7000 {
		t.Fatalf("all_time my_share+shared_only unexpected: %+v", allTimeShared)
	}
	if allTimeShared.Wrapped == nil || allTimeShared.Wrapped.ExpenseCount != 2 || allTimeShared.Wrapped.RefundCount != 1 {
		t.Fatalf("unexpected wrapped counts for all_time my_share+shared_only: %+v", allTimeShared.Wrapped)
	}

	// E. /spending/trends with shared_only=true.
	r, b := doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gid+"/spending/trends?month=2026-12&months=2&shared_only=true", nil)
	if r.StatusCode != http.StatusOK {
		t.Fatalf("GET spending/trends status=%d body=%s", r.StatusCode, string(b))
	}
	var trends SpendingTrendsDTO
	if err := json.Unmarshal(b, &trends); err != nil {
		t.Fatalf("decode trends: %v", err)
	}
	if !trends.SharedOnly || len(trends.Points) != 2 || trends.Points[0].NetSpendMinor != 6000 || trends.Points[1].NetSpendMinor != 12000 {
		t.Fatalf("unexpected trends with shared_only=true: %+v", trends)
	}

	// F. /spending/tags with scope=my_share&shared_only=true omits personal-only tags & excludes personal spend from totals.
	r, b = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gid+"/spending/tags?scope=my_share&shared_only=true&tag=trip", nil)
	if r.StatusCode != http.StatusOK {
		t.Fatalf("GET spending/tags status=%d body=%s", r.StatusCode, string(b))
	}
	var tagsResp SpendingTagsResponseDTO
	if err := json.Unmarshal(b, &tagsResp); err != nil {
		t.Fatalf("decode tags: %v", err)
	}
	if !tagsResp.SharedOnly || tagsResp.NetSpendMinor != 7000 { // Nov 3000 + Dec 4000
		t.Fatalf("unexpected tags my_share+shared_only response: %+v", tagsResp)
	}
	for _, tg := range tagsResp.Tags {
		if tg.Tag == "solo-only" || tg.Tag == "sam-personal" {
			t.Fatalf("personal-only tag %q leaked into shared_only tags directory", tg.Tag)
		}
	}

	// G. Export JSON & CSV with shared_only=true (plus 400 on invalid bool).
	r, b = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gid+"/spending/export?format=json&period=month&month=2026-12&scope=my_share&shared_only=true", nil)
	if r.StatusCode != http.StatusOK {
		t.Fatalf("export json status=%d body=%s", r.StatusCode, string(b))
	}
	if disp := r.Header.Get("Content-Disposition"); !strings.Contains(disp, "-my-share-shared-only-spending.json") {
		t.Fatalf("expected -my-share-shared-only-spending.json filename, got %q", disp)
	}
	var report SpendingReportExport
	if err := json.Unmarshal(b, &report); err != nil {
		t.Fatalf("decode export json: %v", err)
	}
	if !report.Filters.SharedOnly || report.Summary.NetSpendMinor != 4000 || len(report.Items) != 3 {
		t.Fatalf("unexpected export json report: filters=%+v summary=%+v items=%d", report.Filters, report.Summary, len(report.Items))
	}

	r, b = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gid+"/spending/export?format=csv&period=month&month=2026-12&scope=my_share&shared_only=true", nil)
	if r.StatusCode != http.StatusOK {
		t.Fatalf("export csv status=%d body=%s", r.StatusCode, string(b))
	}
	if disp := r.Header.Get("Content-Disposition"); !strings.Contains(disp, "-my-share-shared-only.csv") {
		t.Fatalf("expected -my-share-shared-only.csv filename, got %q", disp)
	}
	rows, err := csv.NewReader(strings.NewReader(string(b))).ReadAll()
	if err != nil {
		t.Fatalf("parse csv: %v", err)
	}
	if len(rows) != 4 { // header + 3 shared rows
		t.Fatalf("expected 4 CSV rows (header + 3 shared items), got %d: %v", len(rows), rows)
	}
	csvText := string(b)
	for _, forbidden := range []string{"Solo Electronics", "Alex headphones", "Sam Solo Bike"} {
		if strings.Contains(csvText, forbidden) {
			t.Fatalf("personal item %q leaked into shared_only CSV export: %s", forbidden, csvText)
		}
	}

	r, _ = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gid+"/spending/export?format=csv&shared_only=maybe", nil)
	if r.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid shared_only param, got %d", r.StatusCode)
	}
}

func TestMCPSpending_SharedOnly(t *testing.T) {
	ctx := context.Background()
	h := newMCPTestHarness(t, []string{"alex@example.com", "sam@example.com"}, nil, 30)
	groupID := mustCreateGroup(t, h, h.alex.ID, "MCP Shared Only", "USD", []string{h.sam.ID})

	// Shared expense in Jan 2026 ($100.01 odd split -> Alex owes 5001, Sam owes 5000).
	mustAddExpenseMCP(t, h, h.alexToken, groupID, "2026-01-10", "Shared Market", "100.01", "Groceries", "equal")
	// Personal expense in Jan 2026 ($60, Alex only) with a confirmed refund ($15).
	soloExpID := mustAddPersonalExpenseMCP(t, h, h.alexToken, groupID, "2026-01-12", "Solo Shop", "60.00", "Shopping")
	rfRes, rfBody := h.callTool(t, h.alexToken, "add_refunds", map[string]any{
		"group_id": groupID,
		"refunds": []map[string]any{{
			"expense_id":  soloExpID,
			"description": "Solo rebate",
			"date":        "2026-01-15",
			"mode":        "proportional",
			"status":      "confirmed",
			"amount":      "15.00",
		}},
	})
	if rfRes.IsError {
		t.Fatalf("add_refunds personal failed: %+v", rfBody)
	}

	// get_spending_summary with scope=my_share & shared_only=true & include_by_payee=true.
	res, body := h.callTool(t, h.alexToken, "get_spending_summary", map[string]any{
		"group_id":         groupID,
		"period":           "month",
		"month":            "2026-01",
		"scope":            "my_share",
		"shared_only":      true,
		"include_by_payee": true,
	})
	if res.IsError {
		t.Fatalf("get_spending_summary failed: %+v", body)
	}
	if body["shared_only"] != true || body["net_spend_minor"] != float64(5001) || body["my_share_minor"] != float64(5001) || body["confirmed_refunds_minor"] != float64(0) {
		t.Fatalf("unexpected get_spending_summary shared_only payload: %+v", body)
	}
	if urlStr, _ := body["url"].(string); !strings.Contains(urlStr, "scope=my_share") || !strings.Contains(urlStr, "shared_only=true") {
		t.Fatalf("expected scope=my_share & shared_only=true in url, got %q", urlStr)
	}
	if strings.Contains(res.Content[0].Text, "Solo Shop") || strings.Contains(res.Content[0].Text, "Solo rebate") {
		t.Fatalf("personal merchant/refund leaked into shared_only by_payee: %s", res.Content[0].Text)
	}

	// get_monthly_spending single-month & multi-month range with shared_only=true.
	sRes, sBody := h.callTool(t, h.alexToken, "get_monthly_spending", map[string]any{
		"group_id":    groupID,
		"month":       "2026-01",
		"shared_only": true,
	})
	if sRes.IsError || sBody["shared_only"] != true || sBody["net_spend_minor"] != float64(10001) || sBody["confirmed_refunds_minor"] != float64(0) {
		t.Fatalf("get_monthly_spending single shared_only unexpected: isErr=%v body=%+v", sRes.IsError, sBody)
	}
	if urlStr, _ := sBody["url"].(string); !strings.Contains(urlStr, "shared_only=true") {
		t.Fatalf("expected shared_only=true in get_monthly_spending url, got %q", urlStr)
	}

	rRes, rBody := h.callTool(t, h.alexToken, "get_monthly_spending", map[string]any{
		"group_id":    groupID,
		"from_month":  "2026-01",
		"to_month":    "2026-02",
		"shared_only": true,
	})
	totals, _ := rBody["totals"].(map[string]any)
	if rRes.IsError || rBody["shared_only"] != true || totals["net_spend_minor"] != float64(10001) || totals["confirmed_refunds_minor"] != float64(0) {
		t.Fatalf("get_monthly_spending range shared_only unexpected: isErr=%v body=%+v", rRes.IsError, rBody)
	}
	_ = ctx
}

func mustAddExpenseMCP(t *testing.T, h *mcpTestHarness, token, groupID, date, desc, amount, category, splitMode string) {
	t.Helper()
	res, body := h.callTool(t, token, "add_expenses", map[string]any{
		"group_id": groupID,
		"expenses": []map[string]any{{
			"payee":       desc,
			"description": desc,
			"amount":      amount,
			"date":        date,
			"category":    category,
			"split_mode":  splitMode,
			"paid_by":     "Alex",
		}},
	})
	if res.IsError {
		t.Fatalf("add_expenses %s failed: %+v", desc, body)
	}
}

func mustAddPersonalExpenseMCP(t *testing.T, h *mcpTestHarness, token, groupID, date, desc, amount, category string) string {
	t.Helper()
	res, body := h.callTool(t, token, "add_expenses", map[string]any{
		"group_id": groupID,
		"expenses": []map[string]any{{
			"payee":       desc,
			"description": desc,
			"amount":      amount,
			"date":        date,
			"category":    category,
			"split_mode":  "personal",
			"paid_by":     "Alex",
		}},
	})
	if res.IsError {
		t.Fatalf("add_expenses personal %s failed: %+v", desc, body)
	}
	r0 := body["results"].([]any)[0].(map[string]any)
	return r0["expense_id"].(string)
}
