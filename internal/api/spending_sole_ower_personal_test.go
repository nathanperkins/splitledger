package api

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
)

func TestSpendingSoleOwerPersonal_HTTPAnalyticsBudgetsTrendsTagsAndExport(t *testing.T) {
	ctx := context.Background()
	ts, _, q, sessions := newInternalTestServer(t)

	alex := seedInternalTestUser(t, ctx, q, "u-so2-alex", "alex-so2@example.com", "Alex", "")
	sam := seedInternalTestUser(t, ctx, q, "u-so2-sam", "sam-so2@example.com", "Sam", "")
	pat := seedInternalTestUser(t, ctx, q, "u-so2-pat", "pat-so2@example.com", "Pat", "")

	resp, body := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups", map[string]any{
		"name":           "Sole Ower Group",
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

	// 0. Sep 2026 reimbursed sole-ower expense (exact, paid by Sam, 100% owed by Alex).
	// Must disappear from all_time min date when shared_only=true.
	mustExp(sam.ID, map[string]any{
		"payee":           "Sep Reimbursed Exact",
		"amount_minor":    3000,
		"expense_date":    "2026-09-05",
		"paid_by_user_id": sam.ID,
		"split_mode":      "exact",
		"exact_minor":     map[string]int64{sam.ID: 0, alex.ID: 3000},
		"category":        "Shopping",
		"tags":            []string{"reimbursed-only"},
	})

	// 1. Nov 2026 shared expense (Alex + Sam = 3000 each).
	mustExp(alex.ID, map[string]any{
		"payee":           "Nov Shared Bistro",
		"amount_minor":    6000,
		"expense_date":    "2026-11-10",
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"category":        "Dining",
		"tags":            []string{"shared-trip"},
	})

	// 2. Nov 2026 reimbursed sole-ower expense (percent, paid by Sam, 100% owed by Alex).
	mustExp(sam.ID, map[string]any{
		"payee":           "Nov Reimbursed Percent",
		"amount_minor":    4000,
		"expense_date":    "2026-11-20",
		"paid_by_user_id": sam.ID,
		"split_mode":      "percent",
		"percents":        map[string]float64{sam.ID: 0, alex.ID: 100},
		"category":        "Dining",
		"tags":            []string{"reimbursed-only"},
	})

	// Dec 2026 reimbursed sole-ower expenses across ALL 5 non-personal split modes (all paid by Sam, 100% owed by Alex):
	// Total personal gross = 20000 + 5000 + 3000 + 2000 + 2000 = 32000.
	sExact := mustExp(sam.ID, map[string]any{
		"payee":           "Reimbursed Exact Store",
		"amount_minor":    20000,
		"expense_date":    "2026-12-02",
		"paid_by_user_id": sam.ID,
		"split_mode":      "exact",
		"exact_minor":     map[string]int64{sam.ID: 0, alex.ID: 20000},
		"category":        "Shopping",
		"tags":            []string{"solo-reimb"},
	})
	mustRef(sam.ID, sExact.ID, map[string]any{
		"description":         "Reimbursed exact confirmed refund",
		"refund_date":         "2026-12-03",
		"mode":                "proportional",
		"status":              "confirmed",
		"received_by_user_id": sam.ID,
		"amount_minor":        4000,
	})
	mustRef(sam.ID, sExact.ID, map[string]any{
		"description":         "Reimbursed exact pending refund",
		"refund_date":         "2026-12-04",
		"mode":                "proportional",
		"status":              "pending",
		"received_by_user_id": sam.ID,
		"amount_minor":        1000,
	})

	mustExp(sam.ID, map[string]any{
		"payee":           "Reimbursed Percent Cafe",
		"amount_minor":    5000,
		"expense_date":    "2026-12-05",
		"paid_by_user_id": sam.ID,
		"split_mode":      "percent",
		"percents":        map[string]float64{sam.ID: 0, alex.ID: 100},
		"category":        "Dining",
		"tags":            []string{"solo-reimb"},
	})

	mustExp(sam.ID, map[string]any{
		"payee":           "Reimbursed Shares Ride",
		"amount_minor":    3000,
		"expense_date":    "2026-12-06",
		"paid_by_user_id": sam.ID,
		"split_mode":      "shares",
		"shares":          map[string]float64{alex.ID: 1},
		"category":        "Transport",
		"tags":            []string{"solo-reimb"},
	})

	mustExp(sam.ID, map[string]any{
		"payee":           "Reimbursed Equal Solo",
		"amount_minor":    2000,
		"expense_date":    "2026-12-07",
		"paid_by_user_id": sam.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID},
		"category":        "Groceries",
		"tags":            []string{"solo-reimb"},
	})

	mustExp(sam.ID, map[string]any{
		"payee":           "Reimbursed Itemized Solo",
		"expense_date":    "2026-12-08",
		"paid_by_user_id": sam.ID,
		"split_mode":      "itemized",
		"tax_minor":       200,
		"items": []map[string]any{
			{"name": "Jacket", "amount_minor": 1800, "quantity": 1, "assigned_user_ids": []string{alex.ID}},
		},
		"category": "Shopping",
		"tags":     []string{"solo-reimb"},
	})

	// Mixed 2-person itemized receipt (Alex 6000, Sam 4000 -> total 10000). MUST remain shared!
	mixedShared := mustExp(alex.ID, map[string]any{
		"payee":           "Mixed Shared Market",
		"expense_date":    "2026-12-10",
		"paid_by_user_id": alex.ID,
		"split_mode":      "itemized",
		"items": []map[string]any{
			{"name": "Alex groceries", "amount_minor": 6000, "quantity": 1, "assigned_user_ids": []string{alex.ID}},
			{"name": "Sam groceries", "amount_minor": 4000, "quantity": 1, "assigned_user_ids": []string{sam.ID}},
		},
		"category": "Groceries",
		"tags":     []string{"mixed-shared"},
	})
	mustRef(alex.ID, mixedShared.ID, map[string]any{
		"description":         "Shared market confirmed refund",
		"refund_date":         "2026-12-11",
		"mode":                "proportional",
		"status":              "confirmed",
		"received_by_user_id": alex.ID,
		"amount_minor":        2000, // Alex -1200, Sam -800
	})
	mustRef(alex.ID, mixedShared.ID, map[string]any{
		"description":         "Shared market pending refund",
		"refund_date":         "2026-12-12",
		"mode":                "proportional",
		"status":              "pending",
		"received_by_user_id": alex.ID,
		"amount_minor":        1000, // Alex -600, Sam -400
	})

	// A. GET /spending (scope=group, all vs shared_only=true).
	grpAll := getSummary(alex.ID, "?month=2026-12&scope=group")
	if grpAll.GrossSpendMinor != 42000 || grpAll.ConfirmedRefundsMinor != 6000 || grpAll.NetSpendMinor != 36000 || grpAll.PendingRefundsMinor != 2000 {
		t.Fatalf("group all unexpected: %+v", grpAll)
	}
	assertSpendingSlicesConserved(t, "group all", grpAll)
	wantSP := SpendingSharedPersonalDTO{
		SharedGrossMinor:              10000,
		SharedConfirmedRefundsMinor:   2000,
		SharedNetMinor:                8000,
		SharedPendingRefundsMinor:     1000,
		PersonalGrossMinor:            32000,
		PersonalConfirmedRefundsMinor: 4000,
		PersonalNetMinor:              28000,
		PersonalPendingRefundsMinor:   1000,
	}
	if grpAll.SharedVsPersonal == nil || *grpAll.SharedVsPersonal != wantSP {
		t.Fatalf("group shared_vs_personal=%+v, want %+v", grpAll.SharedVsPersonal, wantSP)
	}

	grpShared := getSummary(alex.ID, "?month=2026-12&scope=group&shared_only=true&include_items=true")
	if !grpShared.SharedOnly || grpShared.GrossSpendMinor != 10000 || grpShared.ConfirmedRefundsMinor != 2000 || grpShared.NetSpendMinor != 8000 || grpShared.PendingRefundsMinor != 1000 {
		t.Fatalf("group shared_only unexpected: %+v", grpShared)
	}
	assertSpendingSlicesConserved(t, "group shared_only", grpShared)
	if grpShared.SharedVsPersonal.PersonalGrossMinor != 0 || grpShared.SharedVsPersonal.PersonalConfirmedRefundsMinor != 0 || grpShared.SharedVsPersonal.PersonalPendingRefundsMinor != 0 {
		t.Fatalf("expected zero personal slice on group shared_only, got %+v", grpShared.SharedVsPersonal)
	}
	if len(grpShared.Items) != 3 {
		t.Fatalf("expected 3 items in group shared_only, got %d: %+v", len(grpShared.Items), grpShared.Items)
	}

	// B. GET /spending (scope=my_share, all vs shared_only=true).
	myAll := getSummary(alex.ID, "?month=2026-12&scope=my_share")
	if myAll.SharedVsPersonal.SharedNetMinor != 4800 || myAll.SharedVsPersonal.PersonalNetMinor != 28000 ||
		myAll.SharedVsPersonal.SharedPendingRefundsMinor != 600 || myAll.SharedVsPersonal.PersonalPendingRefundsMinor != 1000 {
		t.Fatalf("my_share shared_vs_personal unexpected: %+v", myAll.SharedVsPersonal)
	}
	assertSpendingSlicesConserved(t, "my_share all", myAll)

	myShared := getSummary(alex.ID, "?month=2026-12&scope=my_share&shared_only=true")
	if myShared.GrossSpendMinor != 6000 || myShared.ConfirmedRefundsMinor != 1200 || myShared.NetSpendMinor != 4800 || myShared.PendingRefundsMinor != 600 {
		t.Fatalf("my_share shared_only unexpected: %+v", myShared)
	}
	assertSpendingSlicesConserved(t, "my_share shared_only", myShared)

	// C. GET /spending?period=all_time: bounds & wrapped.by_member.
	allTime := getSummary(alex.ID, "?period=all_time&scope=group")
	if allTime.FromDate != "2026-09-05" || allTime.ToDate != "2026-12-12" {
		t.Fatalf("all_time bounds=%s..%s, want 2026-09-05..2026-12-12", allTime.FromDate, allTime.ToDate)
	}
	if allTime.Wrapped == nil {
		t.Fatalf("expected wrapped on all_time")
	}
	memberMap := map[string]SpendingMemberShareDTO{}
	for _, m := range allTime.Wrapped.ByMember {
		memberMap[m.UserID] = m
	}
	if memberMap[alex.ID].SharedNetMinor != 7800 || memberMap[alex.ID].PersonalNetMinor != 35000 {
		t.Fatalf("alex wrapped.by_member=%+v, want shared=7800 personal=35000", memberMap[alex.ID])
	}
	if memberMap[sam.ID].SharedNetMinor != 6200 || memberMap[sam.ID].PersonalNetMinor != 0 {
		t.Fatalf("sam wrapped.by_member=%+v, want shared=6200 personal=0", memberMap[sam.ID])
	}

	allTimeShared := getSummary(alex.ID, "?period=all_time&scope=group&shared_only=true")
	if allTimeShared.FromDate != "2026-11-10" || allTimeShared.ToDate != "2026-12-12" {
		t.Fatalf("all_time shared_only bounds=%s..%s, want 2026-11-10..2026-12-12", allTimeShared.FromDate, allTimeShared.ToDate)
	}
	if allTimeShared.NetSpendMinor != 14000 || allTimeShared.Wrapped == nil || allTimeShared.Wrapped.ExpenseCount != 2 || allTimeShared.Wrapped.RefundCount != 1 {
		t.Fatalf("all_time shared_only unexpected: net=%d wrapped=%+v", allTimeShared.NetSpendMinor, allTimeShared.Wrapped)
	}

	// D. GET /spending/trends?shared_only=true excludes Nov & Dec sole-ower expenses + refunds.
	r, b := doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gid+"/spending/trends?month=2026-12&months=2&shared_only=true", nil)
	if r.StatusCode != http.StatusOK {
		t.Fatalf("trends status=%d body=%s", r.StatusCode, string(b))
	}
	var trends SpendingTrendsDTO
	if err := json.Unmarshal(b, &trends); err != nil {
		t.Fatalf("decode trends: %v", err)
	}
	if !trends.SharedOnly || len(trends.Points) != 2 ||
		trends.Points[0].NetSpendMinor != 6000 ||
		trends.Points[1].NetSpendMinor != 8000 || trends.Points[1].ConfirmedRefundsMinor != 2000 || trends.Points[1].PendingRefundsMinor != 1000 {
		t.Fatalf("trends shared_only unexpected: %+v", trends)
	}

	// E. GET /spending/tags (shared_vs_personal, by_member, shared_only=true).
	r, b = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gid+"/spending/tags?scope=group&tag=solo-reimb", nil)
	if r.StatusCode != http.StatusOK {
		t.Fatalf("tags solo-reimb status=%d body=%s", r.StatusCode, string(b))
	}
	var soloTag SpendingTagsResponseDTO
	if err := json.Unmarshal(b, &soloTag); err != nil {
		t.Fatalf("decode solo tags: %v", err)
	}
	if soloTag.SharedVsPersonal == nil || soloTag.SharedVsPersonal.SharedNetMinor != 0 || soloTag.SharedVsPersonal.PersonalNetMinor != 28000 {
		t.Fatalf("solo-reimb shared_vs_personal=%+v, want shared=0 personal=28000", soloTag.SharedVsPersonal)
	}
	if len(soloTag.ByMember) != 1 || soloTag.ByMember[0].UserID != alex.ID || soloTag.ByMember[0].PersonalNetMinor != 28000 || soloTag.ByMember[0].SharedNetMinor != 0 {
		t.Fatalf("solo-reimb by_member=%+v, want alex personal=28000 shared=0", soloTag.ByMember)
	}

	r, b = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gid+"/spending/tags?scope=group&shared_only=true&tag=mixed-shared", nil)
	if r.StatusCode != http.StatusOK {
		t.Fatalf("tags shared_only status=%d body=%s", r.StatusCode, string(b))
	}
	var sharedTag SpendingTagsResponseDTO
	if err := json.Unmarshal(b, &sharedTag); err != nil {
		t.Fatalf("decode shared tags: %v", err)
	}
	if !sharedTag.SharedOnly || sharedTag.NetSpendMinor != 8000 || sharedTag.SharedVsPersonal == nil || sharedTag.SharedVsPersonal.PersonalNetMinor != 0 {
		t.Fatalf("mixed-shared shared_only unexpected: %+v", sharedTag)
	}
	for _, tg := range sharedTag.Tags {
		if tg.Tag == "solo-reimb" || tg.Tag == "reimbursed-only" {
			t.Fatalf("sole-ower tag %q leaked into shared_only tags directory", tg.Tag)
		}
	}

	// F. GET /spending/export JSON & CSV with shared_only=true.
	r, b = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gid+"/spending/export?format=json&period=month&month=2026-12&scope=group&shared_only=true", nil)
	if r.StatusCode != http.StatusOK {
		t.Fatalf("export json status=%d body=%s", r.StatusCode, string(b))
	}
	var report SpendingReportExport
	if err := json.Unmarshal(b, &report); err != nil {
		t.Fatalf("decode export json: %v", err)
	}
	if !report.Filters.SharedOnly || report.Summary.NetSpendMinor != 8000 || report.Summary.ConfirmedRefundsMinor != 2000 || report.Summary.PendingRefundsMinor != 1000 || len(report.Items) != 3 {
		t.Fatalf("export json shared_only unexpected: filters=%+v summary=%+v items=%d", report.Filters, report.Summary, len(report.Items))
	}

	r, b = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gid+"/spending/export?format=csv&period=month&month=2026-12&scope=group&shared_only=true", nil)
	if r.StatusCode != http.StatusOK {
		t.Fatalf("export csv status=%d body=%s", r.StatusCode, string(b))
	}
	csvText := string(b)
	if _, err := csv.NewReader(strings.NewReader(csvText)).ReadAll(); err != nil {
		t.Fatalf("invalid csv: %v", err)
	}
	if !strings.Contains(csvText, "Mixed Shared Market") {
		t.Fatalf("expected Mixed Shared Market in CSV export: %s", csvText)
	}
	for _, forbidden := range []string{"Reimbursed Exact Store", "Reimbursed Percent Cafe", "Reimbursed Shares Ride", "Reimbursed Equal Solo", "Reimbursed Itemized Solo", "Reimbursed exact confirmed refund"} {
		if strings.Contains(csvText, forbidden) {
			t.Fatalf("sole-ower item %q leaked into shared_only CSV export: %s", forbidden, csvText)
		}
	}

	// G. PUT + GET /budgets?month=2026-12 excludes all reimbursed sole-ower expenses + refunds, keeps mixed 2-person itemized.
	r, b = doRefundReq(t, ts, sessions, alex.ID, http.MethodPut, "/api/groups/"+gid+"/budgets", map[string]any{
		"overall_target_minor": 20000,
		"categories": []map[string]any{
			{"category": "Groceries", "target_minor": 10000},
			{"category": "Shopping", "target_minor": 10000},
		},
	})
	if r.StatusCode != http.StatusOK {
		t.Fatalf("put budgets status=%d body=%s", r.StatusCode, string(b))
	}
	r, b = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gid+"/budgets?month=2026-12", nil)
	if r.StatusCode != http.StatusOK {
		t.Fatalf("get budgets status=%d body=%s", r.StatusCode, string(b))
	}
	var budgets GroupBudgetsStatusDTO
	if err := json.Unmarshal(b, &budgets); err != nil {
		t.Fatalf("decode budgets: %v", err)
	}
	if budgets.Overall == nil || budgets.Overall.SpentMinor != 8000 {
		t.Fatalf("budgets overall=%+v, want spent=8000", budgets.Overall)
	}
	catSpent := map[string]int64{}
	for _, c := range budgets.Categories {
		catSpent[c.Category] = c.SpentMinor
	}
	if catSpent["Groceries"] != 8000 || catSpent["Shopping"] != 0 {
		t.Fatalf("budgets category spent=%v, want Groceries=8000 Shopping=0", catSpent)
	}
}

func TestMCPSoleOwerPersonal_AnalyticsBudgetsAndSearchPrivacy(t *testing.T) {
	ctx := context.Background()
	h := newMCPTestHarness(t, []string{"alex@example.com", "sam@example.com"}, nil, 40)
	groupID := mustCreateGroup(t, h, h.alex.ID, "MCP Sole Ower", "USD", []string{h.sam.ID})

	now := time.Now().UTC()
	firstOfCurMonth := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	curYM := firstOfCurMonth.Format("2006-01")
	prevYM := firstOfCurMonth.AddDate(0, -1, 0).Format("2006-01")
	curDate := firstOfCurMonth.Format("2006-01-02")
	oldDate := now.AddDate(0, 0, -60).Format("2006-01-02")
	settleDate := now.AddDate(0, 0, -55).Format("2006-01-02")

	// Set budgets via HTTP.
	ts := httptest.NewServer(h.router)
	t.Cleanup(ts.Close)
	r, b := doRefundReq(t, ts, h.sessions, h.alex.ID, http.MethodPut, "/api/groups/"+groupID+"/budgets", map[string]any{
		"overall_target_minor": 25000,
		"categories": []map[string]any{
			{"category": "Groceries", "target_minor": 12000},
			{"category": "Shopping", "target_minor": 10000},
		},
	})
	if r.StatusCode != http.StatusOK {
		t.Fatalf("put budgets status=%d body=%s", r.StatusCode, string(b))
	}

	// Out-of-window settled reimbursed sole-ower expense (paid by Sam, 100% owed by Alex) + in-window confirmed refund.
	oldSoleID := mustCreateExpense(t, h, h.sam.ID, groupID, map[string]any{
		"payee":           "Secret Old Reimbursed",
		"amount_minor":    12000,
		"expense_date":    oldDate,
		"paid_by_user_id": h.sam.ID,
		"split_mode":      "exact",
		"exact_minor":     map[string]int64{h.sam.ID: 0, h.alex.ID: 12000},
		"category":        "Shopping",
	})
	mustSettle(t, h, h.alex.ID, groupID, h.alex.ID, h.sam.ID, 12000, settleDate)

	nowTS := db.NowRFC3339()
	oldRefID := "rf_old_reimb_conf"
	if _, err := h.queries.CreateRefund(ctx, sqlc.CreateRefundParams{
		ID:                oldRefID,
		GroupID:           groupID,
		ExpenseID:         oldSoleID,
		Description:       "Mystery In-Window Credit",
		RefundDate:        curDate,
		AmountMinor:       1500,
		Currency:          "USD",
		ReceivedByUserID:  h.sam.ID,
		Mode:              "proportional",
		RefundedItemsJson: "[]",
		SplitsJson:        fmt.Sprintf(`{%q:1500}`, h.alex.ID),
		Status:            "confirmed",
		Note:              "",
		CreatedBy:         h.sam.ID,
		CreatedAt:         nowTS,
		UpdatedAt:         nowTS,
	}); err != nil {
		t.Fatalf("create orphan-parent confirmed refund: %v", err)
	}

	// In-window reimbursed sole-ower expenses (all paid by Sam, 100% owed by Alex).
	sExactID := mustCreateExpense(t, h, h.sam.ID, groupID, map[string]any{
		"payee":           "MCP Reimbursed Exact",
		"amount_minor":    20000,
		"expense_date":    curDate,
		"paid_by_user_id": h.sam.ID,
		"split_mode":      "exact",
		"exact_minor":     map[string]int64{h.sam.ID: 0, h.alex.ID: 20000},
		"category":        "Shopping",
	})
	r, b = doRefundReq(t, ts, h.sessions, h.sam.ID, http.MethodPost, "/api/groups/"+groupID+"/expenses/"+sExactID+"/refunds", map[string]any{
		"description":         "Exact reimb confirmed",
		"refund_date":         curDate,
		"mode":                "proportional",
		"status":              "confirmed",
		"received_by_user_id": h.sam.ID,
		"amount_minor":        4000,
	})
	if r.StatusCode != http.StatusCreated {
		t.Fatalf("create sExact confirmed refund status=%d body=%s", r.StatusCode, string(b))
	}
	var sExactConf RefundDTO
	_ = json.Unmarshal(b, &sExactConf)

	r, b = doRefundReq(t, ts, h.sessions, h.sam.ID, http.MethodPost, "/api/groups/"+groupID+"/expenses/"+sExactID+"/refunds", map[string]any{
		"description":         "Exact reimb pending",
		"refund_date":         curDate,
		"mode":                "proportional",
		"status":              "pending",
		"received_by_user_id": h.sam.ID,
		"amount_minor":        1000,
	})
	if r.StatusCode != http.StatusCreated {
		t.Fatalf("create sExact pending refund status=%d body=%s", r.StatusCode, string(b))
	}
	var sExactPend RefundDTO
	_ = json.Unmarshal(b, &sExactPend)

	sPctID := mustCreateExpense(t, h, h.sam.ID, groupID, map[string]any{
		"payee":           "MCP Reimbursed Percent",
		"amount_minor":    5000,
		"expense_date":    curDate,
		"paid_by_user_id": h.sam.ID,
		"split_mode":      "percent",
		"percents":        map[string]float64{h.sam.ID: 0, h.alex.ID: 100},
		"category":        "Dining",
	})
	sSharesID := mustCreateExpense(t, h, h.sam.ID, groupID, map[string]any{
		"payee":           "MCP Reimbursed Shares",
		"amount_minor":    3000,
		"expense_date":    curDate,
		"paid_by_user_id": h.sam.ID,
		"split_mode":      "shares",
		"shares":          map[string]float64{h.alex.ID: 1},
		"category":        "Transport",
	})
	sEqualID := mustCreateExpense(t, h, h.sam.ID, groupID, map[string]any{
		"payee":           "MCP Reimbursed Equal",
		"amount_minor":    2000,
		"expense_date":    curDate,
		"paid_by_user_id": h.sam.ID,
		"split_mode":      "equal",
		"participants":    []string{h.alex.ID},
		"category":        "Groceries",
	})
	sItemID := mustCreateExpense(t, h, h.sam.ID, groupID, map[string]any{
		"payee":           "MCP Reimbursed Itemized",
		"expense_date":    curDate,
		"paid_by_user_id": h.sam.ID,
		"split_mode":      "itemized",
		"items":           []map[string]any{{"name": "Boots", "amount_minor": 2000, "quantity": 1, "assigned_user_ids": []string{h.alex.ID}}},
		"category":        "Shopping",
	})

	// Mixed 2-person itemized receipt (shared!).
	mixedID := mustCreateExpense(t, h, h.alex.ID, groupID, map[string]any{
		"payee":           "MCP Mixed Itemized",
		"expense_date":    curDate,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "itemized",
		"items": []map[string]any{
			{"name": "Alex share", "amount_minor": 6000, "quantity": 1, "assigned_user_ids": []string{h.alex.ID}},
			{"name": "Sam share", "amount_minor": 4000, "quantity": 1, "assigned_user_ids": []string{h.sam.ID}},
		},
		"category": "Groceries",
	})
	r, b = doRefundReq(t, ts, h.sessions, h.alex.ID, http.MethodPost, "/api/groups/"+groupID+"/expenses/"+mixedID+"/refunds", map[string]any{
		"description":         "Mixed confirmed refund",
		"refund_date":         curDate,
		"mode":                "proportional",
		"status":              "confirmed",
		"received_by_user_id": h.alex.ID,
		"amount_minor":        2000,
	})
	if r.StatusCode != http.StatusCreated {
		t.Fatalf("create mixed confirmed refund status=%d body=%s", r.StatusCode, string(b))
	}
	var mixedConf RefundDTO
	_ = json.Unmarshal(b, &mixedConf)
	r, b = doRefundReq(t, ts, h.sessions, h.alex.ID, http.MethodPost, "/api/groups/"+groupID+"/expenses/"+mixedID+"/refunds", map[string]any{
		"description":         "Mixed pending refund",
		"refund_date":         curDate,
		"mode":                "proportional",
		"status":              "pending",
		"received_by_user_id": h.alex.ID,
		"amount_minor":        1000,
	})
	if r.StatusCode != http.StatusCreated {
		t.Fatalf("create mixed pending refund status=%d body=%s", r.StatusCode, string(b))
	}
	var mixedPend RefundDTO
	_ = json.Unmarshal(b, &mixedPend)

	// 1. get_group_budgets excludes all sole-ower expenses + refunds, keeps mixed 2-person itemized (net 8000).
	bRes, bBody := h.callTool(t, h.alexToken, "get_group_budgets", map[string]any{
		"group_id": groupID,
		"month":    curYM,
	})
	if bRes.IsError {
		t.Fatalf("get_group_budgets failed: %+v", bBody)
	}
	overall, _ := bBody["overall"].(map[string]any)
	if overall["spent_minor"] != float64(8000) {
		t.Fatalf("get_group_budgets overall=%+v, want spent_minor=8000", overall)
	}

	// 2. get_spending_summary: shared_vs_personal counts all sole-ower + out-of-window parent's refund as personal.
	sumAllRes, sumAllBody := h.callTool(t, h.alexToken, "get_spending_summary", map[string]any{
		"group_id":         groupID,
		"period":           "month",
		"month":            curYM,
		"scope":            "group",
		"include_by_payee": true,
	})
	if sumAllRes.IsError {
		t.Fatalf("get_spending_summary all failed: %+v", sumAllBody)
	}
	if strings.Contains(sumAllRes.Content[0].Text, "Secret Old Reimbursed") {
		t.Fatalf("out-of-window parent payee leaked in get_spending_summary: %s", sumAllRes.Content[0].Text)
	}
	sp, _ := sumAllBody["shared_vs_personal"].(map[string]any)
	if sp["shared_net_minor"] != float64(8000) || sp["personal_gross_minor"] != float64(32000) ||
		sp["personal_confirmed_refunds_minor"] != float64(5500) || sp["personal_net_minor"] != float64(26500) ||
		sp["personal_pending_refunds_minor"] != float64(1000) {
		t.Fatalf("unexpected shared_vs_personal: %+v", sp)
	}

	sumSharedRes, sumSharedBody := h.callTool(t, h.alexToken, "get_spending_summary", map[string]any{
		"group_id":         groupID,
		"period":           "month",
		"month":            curYM,
		"scope":            "group",
		"shared_only":      true,
		"include_by_payee": true,
	})
	if sumSharedRes.IsError {
		t.Fatalf("get_spending_summary shared_only failed: %+v", sumSharedBody)
	}
	if sumSharedBody["gross_spend_minor"] != float64(10000) || sumSharedBody["confirmed_refunds_minor"] != float64(2000) ||
		sumSharedBody["net_spend_minor"] != float64(8000) || sumSharedBody["pending_refunds_minor"] != float64(1000) {
		t.Fatalf("get_spending_summary shared_only unexpected: %+v", sumSharedBody)
	}
	for _, forbidden := range []string{"Secret Old Reimbursed", "MCP Reimbursed Exact", "MCP Reimbursed Percent", "MCP Reimbursed Shares", "MCP Reimbursed Equal", "MCP Reimbursed Itemized", "Exact reimb confirmed", "Exact reimb pending"} {
		if strings.Contains(sumSharedRes.Content[0].Text, forbidden) {
			t.Fatalf("forbidden %q leaked in shared_only by_payee: %s", forbidden, sumSharedRes.Content[0].Text)
		}
	}
	foundMystery := false
	for _, raw := range sumSharedBody["by_payee"].([]any) {
		entry := raw.(map[string]any)
		if entry["payee"] == "Mystery In-Window Credit" {
			foundMystery = true
			if entry["confirmed_refunds_minor"] != float64(1500) || entry["pending_refunds_minor"] != float64(0) {
				t.Fatalf("unexpected Mystery In-Window Credit stats under shared_only=true: %+v", entry)
			}
		}
	}
	if !foundMystery {
		t.Fatalf("expected out-of-window parent refund Mystery In-Window Credit to stay in shared_only by_payee (Section 7.6 privacy), got: %+v", sumSharedBody["by_payee"])
	}

	// 3. get_monthly_spending single-month & multi-month range with shared_only=true.
	msRes, msBody := h.callTool(t, h.alexToken, "get_monthly_spending", map[string]any{
		"group_id":    groupID,
		"month":       curYM,
		"shared_only": true,
	})
	if msRes.IsError || msBody["net_spend_minor"] != float64(8000) || msBody["confirmed_refunds_minor"] != float64(2000) || msBody["pending_refunds_minor"] != float64(1000) {
		t.Fatalf("get_monthly_spending single shared_only unexpected: isErr=%v body=%+v", msRes.IsError, msBody)
	}
	mrRes, mrBody := h.callTool(t, h.alexToken, "get_monthly_spending", map[string]any{
		"group_id":    groupID,
		"from_month":  prevYM,
		"to_month":    curYM,
		"shared_only": true,
	})
	totals, _ := mrBody["totals"].(map[string]any)
	if mrRes.IsError || totals["net_spend_minor"] != float64(8000) || totals["confirmed_refunds_minor"] != float64(2000) || totals["pending_refunds_minor"] != float64(1000) {
		t.Fatalf("get_monthly_spending range shared_only unexpected: isErr=%v body=%+v", mrRes.IsError, mrBody)
	}

	// 4. search_expenses split_mode semantic filters + privacy guard.
	collectIDs := func(splitMode string) []string {
		t.Helper()
		res, body := h.callTool(t, h.alexToken, "search_expenses", map[string]any{
			"group_id":   groupID,
			"split_mode": splitMode,
			"limit":      100,
		})
		if res.IsError {
			t.Fatalf("search_expenses split_mode=%s failed: %+v", splitMode, body)
		}
		if strings.Contains(res.Content[0].Text, "Secret Old Reimbursed") {
			t.Fatalf("out-of-window parent leaked in search_expenses split_mode=%s", splitMode)
		}
		rawItems, _ := body["items"].([]any)
		ids := make([]string, 0, len(rawItems))
		for _, it := range rawItems {
			m := it.(map[string]any)
			ids = append(ids, m["id"].(string))
		}
		slices.Sort(ids)
		return ids
	}

	wantPersonal := []string{sExactID, sExactConf.ID, sExactPend.ID, sPctID, sSharesID, sEqualID, sItemID}
	slices.Sort(wantPersonal)
	if got := collectIDs("personal"); !slices.Equal(got, wantPersonal) {
		t.Fatalf("search_expenses personal ids=%v, want %v (must exclude mixed & out-of-window parent refund %s)", got, wantPersonal, oldRefID)
	}

	wantShared := []string{mixedID, mixedConf.ID, mixedPend.ID}
	slices.Sort(wantShared)
	if got := collectIDs("shared"); !slices.Equal(got, wantShared) {
		t.Fatalf("search_expenses shared ids=%v, want %v (must exclude sole-ower & out-of-window parent refund %s)", got, wantShared, oldRefID)
	}

	wantExact := []string{sExactID, sExactConf.ID, sExactPend.ID}
	slices.Sort(wantExact)
	if got := collectIDs("exact"); !slices.Equal(got, wantExact) {
		t.Fatalf("search_expenses exact ids=%v, want %v", got, wantExact)
	}
}
